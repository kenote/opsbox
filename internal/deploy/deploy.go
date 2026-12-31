// Package deploy 在远端 VPS 上执行应用部署与 Docker 环境安装，全过程写入任务日志。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	"github.com/kenote/opsbox/internal/gateway"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/projectconf"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

const remoteRoot = "/opt/opsbox"

type Deployer struct {
	Store *store.Store
	Tasks *task.Manager
}

func New(st *store.Store) *Deployer {
	return &Deployer{Store: st, Tasks: task.NewManager(st)}
}

// Request 是一次部署请求。
type Request struct {
	HostID     string
	Pkg        string
	Domain     string
	Port       int
	Params     map[string]string
	Passphrase string
	SkipCaddy  bool
	Dir        string
}

// reservedDeployDirs 禁止部署到这些系统目录（及其子目录）。
var reservedDeployDirs = []string{
	"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/usr", "/var/lib",
	remoteRoot + "/edge", remoteRoot + "/backups",
}

// ValidateDir 校验自定义部署目录。
func ValidateDir(dir string) error {
	if !path.IsAbs(dir) {
		return errors.New("部署目录必须是绝对路径")
	}
	dir = path.Clean(dir)
	if dir == "/" {
		return errors.New("部署目录不能是根目录")
	}
	for _, p := range reservedDeployDirs {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			return fmt.Errorf("部署目录不能位于 %s 下", p)
		}
	}
	return nil
}

// Start 创建异步任务并在后台执行部署；dep 由调用方预先创建。
func (d *Deployer) Start(ctx context.Context, req Request, dep *store.Deployment) (*task.Task, error) {
	pkg, err := packages.Get(req.Pkg)
	if err != nil {
		return nil, err
	}
	host, err := d.Store.GetHost(ctx, req.HostID)
	if err != nil {
		return nil, errors.New("主机不存在")
	}
	t := d.Tasks.Start("deploy", fmt.Sprintf("部署 %s → %s", pkg.Title, host.Alias), host.ID)
	go func() {
		err := d.run(context.Background(), req, pkg, host, dep, t)
		status, msg := "done", ""
		if err != nil {
			status, msg = "failed", err.Error()
			t.Logf("失败：%v", err)
		}
		_ = d.Store.SetDeploymentStatus(context.Background(), dep.ID, status, msg)
		t.Finish(err)
		d.Tasks.Record(t, "deployment", dep.ID)
	}()
	return t, nil
}

func (d *Deployer) run(ctx context.Context, req Request, pkg *packages.Package, host *store.Host, dep *store.Deployment, t *task.Task) error {
	target, err := sshx.TargetFromHost(ctx, d.Store, host, req.Passphrase)
	if err != nil {
		return err
	}
	target.OnHostKey = func(fp string) error {
		host.HostKeyFP = fp
		return d.Store.SaveHost(context.Background(), host)
	}
	t.Logf("连接 %s@%s:%d", host.Username, host.IP, host.Port)
	client, fp, err := sshx.Dial(target)
	if err != nil {
		return fmt.Errorf("SSH 连接失败：%s", friendly(err))
	}
	defer client.Close()
	if fp != "" {
		t.Logf("主机指纹 %s", fp)
	}

	// 1. 前置检查
	t.Log("检查容器环境…")
	if v := sshx.RunSoft(client, "docker --version 2>/dev/null"); v == "" {
		return errors.New("目标未安装容器引擎，请先在主机上执行「部署基础环境」")
	} else {
		t.Logf("  %s", v)
	}
	if v := sshx.RunSoft(client, "docker compose version 2>/dev/null"); v == "" {
		return errors.New("缺少 docker compose v2 插件，请先执行「安装基础环境」")
	} else {
		t.Logf("  %s", v)
	}

	dir := path.Join(remoteRoot, "apps", pkg.DefaultDirName())
	if req.Dir != "" {
		if err := ValidateDir(req.Dir); err != nil {
			return err
		}
		dir = path.Clean(req.Dir)
	}

	port := req.Port
	if port <= 0 {
		port = pkg.Port
	}
	if port > 0 {
		used := sshx.RunSoft(client, fmt.Sprintf(`ss -ltn 2>/dev/null | awk 'NR>1 {print $4}' | grep -q ':%d$' && echo BUSY || echo FREE`, port))
		if strings.Contains(used, "BUSY") {
			// 同目录的旧部署容器仍占着端口是正常的重新部署场景，compose up 会重建它
			own := sshx.RunSoft(client, fmt.Sprintf(`docker ps -q --filter label=com.docker.compose.project=%s --filter publish=%d 2>/dev/null | head -1`, shellQuote(path.Base(dir)), port))
			if strings.TrimSpace(own) == "" {
				return fmt.Errorf("端口 %d 已被占用，请换一个端口", port)
			}
			t.Logf("端口 %d 由本应用旧容器占用，将随重新部署重建", port)
		} else {
			t.Logf("端口 %d 可用", port)
		}
	}

	// 2. 渲染并写入
	params, err := pkg.ResolveParams(req.Params)
	if err != nil {
		return err
	}
	compose, err := pkg.Render(packages.RenderCtx{Domain: req.Domain, Port: port, Host: host.IP, Image: pkg.Image, Container: pkg.Container, Params: params})
	if err != nil {
		return err
	}
	if req.Domain != "" {
		compose = strings.ReplaceAll(compose, "127.0.0.1", "127.0.0.1")
	}
	t.Logf("写入 %s/compose.yaml", dir)
	if err := writeRemote(client, path.Join(dir, "compose.yaml"), compose, "600"); err != nil {
		return err
	}
	if err := projectconf.Upsert(client, pkg.Name, projectconf.Entry{
		Project: pkg.Title, Port: port, Version: pkg.Version, Domain: req.Domain,
		ConfigFile: path.Join(dir, "compose.yaml"), Compose: compose,
	}); err != nil {
		t.Logf("写入 project.json 失败（可忽略）：%v", err)
	}
	if err := writePkgFiles(client, pkg, dir, t); err != nil {
		return err
	}
	ensureDataOwner(client, pkg, dir, params, t)

	if pkg.MemoryMB > 0 {
		mem := strings.TrimSpace(sshx.RunSoft(client, "awk '/MemTotal/{printf \"%d\", $2/1024}' /proc/meminfo"))
		if n, _ := strconv.Atoi(mem); n > 0 && n < pkg.MemoryMB {
			t.Logf("提示：目标 VPS 内存 %d MB，低于应用建议的 %d MB，可能因内存不足反复重启", n, pkg.MemoryMB)
		}
	}

	// 3. 拉取并启动
	if pkg.Registry != "" && strings.TrimSpace(params["registry_token"]) != "" {
		user := strings.TrimSpace(params["registry_username"])
		if user == "" {
			user = "x-access-token"
		}
		t.Logf("登录镜像仓库 %s …", pkg.Registry)
		login := fmt.Sprintf("printf '%%s\\n' %s | docker login %s -u %s --password-stdin", shellQuote(strings.TrimSpace(params["registry_token"])), shellQuote(pkg.Registry), shellQuote(user))
		if out, err := sshx.Run(client, login); err != nil {
			t.Logf("镜像仓库登录失败：%s", strings.TrimSpace(out))
		}
	}
	t.Log("拉取镜像（首次可能较慢）…")
	skipPull := false
	if pkg.Image != "" {
		have := sshx.RunSoft(client, fmt.Sprintf("docker image inspect %s >/dev/null 2>&1 && echo HAVE || echo MISSING", shellQuote(pkg.Image)))
		if strings.TrimSpace(have) == "HAVE" {
			skipPull = true
			t.Logf("本机已有镜像 %s，跳过拉取", pkg.Image)
		}
	}
	if skipPull {
		// 镜像已存在，直接启动；离线/镜像源不稳定时也能部署。
	} else if err := streamCmd(client, fmt.Sprintf("cd %s && timeout 900 docker compose pull", shellQuote(dir)), t); err != nil {
		// 离线或镜像仓库不可达时，退回本机已缓存的镜像，避免把“网络问题”当成“部署失败”。
		if pkg.Image != "" {
			have := sshx.RunSoft(client, fmt.Sprintf("docker image inspect %s >/dev/null 2>&1 && echo HAVE || echo MISSING", shellQuote(pkg.Image)))
			if strings.TrimSpace(have) == "HAVE" {
				t.Logf("拉取失败，使用本机已有镜像 %s", pkg.Image)
			} else if pkg.Registry != "" && strings.TrimSpace(params["registry_token"]) == "" {
				return fmt.Errorf("拉取镜像失败：该应用使用私有镜像（%s），请在部署参数里填写「镜像仓库 Token」（GitHub PAT，勾选 read:packages）", pkg.Registry)
			} else if strings.Contains(err.Error(), "status 124") {
				return fmt.Errorf("拉取镜像超时（10 分钟）：镜像源不可用或网络太慢，请稍后重试，或在主机的「容器」里更换镜像源")
			} else {
				return fmt.Errorf("拉取镜像失败：%v", err)
			}
		} else {
			return fmt.Errorf("拉取镜像失败：%v", err)
		}
	}
	t.Log("启动容器…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans --force-recreate", shellQuote(dir)), t); err != nil {
		return fmt.Errorf("启动失败：%v", err)
	}

	container := pkg.Container
	if container == "" {
		container = "opsbox-" + pkg.Name
	}
	if err := waitHealthy(ctx, client, container, port, pkg.Health, t, req.Domain, params); err != nil {
		return err
	}

	// 4. 初始化命令（失败只告警，例如管理员已存在）
	for _, cmd := range pkg.Post {
		rendered, err := renderText(cmd, packages.RenderCtx{Domain: req.Domain, Port: port, Host: host.IP, Image: pkg.Image, Container: pkg.Container, Params: params})
		if err != nil {
			t.Logf("初始化命令模板错误：%v", err)
			continue
		}
		t.Log("执行初始化命令…")
		if out, err := sshx.Run(client, rendered); err != nil {
			t.Logf("  告警：%s", strings.TrimSpace(out))
		} else if strings.TrimSpace(out) != "" {
			t.Logf("  %s", strings.TrimSpace(out))
		}
	}

	// 5. Caddy（需要域名且未跳过）
	if (pkg.NeedsDomain || pkg.OptionalDomain) && req.Domain != "" && !req.SkipCaddy {
		if err := d.installSite(client, pkg, req.Domain, port, t); err != nil {
			return err
		}
		// 依赖 Caddy 证书的应用（如邮件服务）：等证书签发后重启容器加载证书
		if pkg.CaddyCert {
			t.Log("等待 Caddy 为 " + req.Domain + " 签发证书…")
			if err := waitCaddyCert(ctx, client, req.Domain, t, 240*time.Second); err != nil {
				return err
			}
			t.Log("证书已签发，重启容器加载证书…")
			if err := streamCmd(client, fmt.Sprintf("docker restart %s", shellQuote(container)), t); err != nil {
				return fmt.Errorf("重启容器失败：%v", err)
			}
			if err := waitHealthy(ctx, client, container, port, pkg.Health, t, req.Domain, params); err != nil {
				return err
			}
		}
	} else if !pkg.NeedsDomain && !pkg.OptionalDomain {
		t.Log("该应用无需域名，跳过 Caddy")
	}

	// 6. 回写部署记录
	dep.Dir = dir
	dep.Port = port
	dep.Domain = req.Domain
	dep.Status = "running"
	dep.LastError = ""
	return d.Store.UpdateDeployment(context.Background(), dep)
}

// installSite 确保边缘 Caddy 在跑，并写入站点配置后 reload。
func (d *Deployer) ensureCaddy(c *ssh.Client, t *task.Task) error {
	edge := remoteRoot + "/edge"
	busy := sshx.RunSoft(c, `ss -ltn 2>/dev/null | awk 'NR>1 {print $4}' | grep -Eq ':(80|443)$' && echo BUSY`)
	hasCaddy := strings.Contains(sshx.RunSoft(c, "docker inspect opsbox-caddy >/dev/null 2>&1 && echo yes"), "yes")
	if strings.Contains(busy, "BUSY") && !hasCaddy {
		return errors.New("80/443 已被其他服务占用（常见于 nginx/宝塔），请先停用它们，或部署时勾选「跳过 Caddy」手动配置")
	}

	email := strings.TrimSpace(d.Store.GetSetting(context.Background(), "caddy_email", ""))
	if email == "opsbox@localhost" {
		email = ""
	}
	caddyfile := "import /etc/caddy/apps/*.caddy\n"
	if email != "" {
		caddyfile = fmt.Sprintf("{\n\temail %s\n}\n\nimport /etc/caddy/apps/*.caddy\n", email)
	}
	image := strings.TrimSpace(d.Store.GetSetting(context.Background(), "caddy_image", ""))
	if image == "" {
		image = "caddy:2.8"
	}
	if err := pullImageWithFallback(c, image, t); err != nil {
		return fmt.Errorf("启动 Caddy 失败：%v\n可在「设置 → Caddy 镜像」填写可用的镜像地址，或在主机「容器 → 设置镜像源」配置镜像源后重试", err)
	}
	t.Log("准备 Caddy 网关…")
	ensure := fmt.Sprintf(`set -e
mkdir -p %q %q %q
mode=$(docker inspect -f '{{.HostConfig.NetworkMode}}' opsbox-caddy 2>/dev/null || true)
if [ -n "$mode" ] && [ "$mode" != "host" ]; then
  # 旧版本用 bridge 网络，127.0.0.1:端口 指向容器自身而不是宿主机，必须重建为 host 网络
  docker rm -f opsbox-caddy >/dev/null 2>&1 || true
fi
cat > %q <<'OPSBOX_EOF'
%s
OPSBOX_EOF
if ! docker inspect opsbox-caddy >/dev/null 2>&1; then
  docker run -d --name opsbox-caddy --restart unless-stopped --network host \
    -v %q:/etc/caddy/Caddyfile:ro -v %q:/etc/caddy/apps \
    -v %q:/opt/opsbox/static:ro \
    -v opsbox-caddy-data:/data -v opsbox-caddy-config:/config %s
elif [ "$(docker inspect -f '{{.State.Status}}' opsbox-caddy 2>/dev/null)" != "running" ]; then
  docker restart opsbox-caddy >/dev/null 2>&1 || true
fi`, edge, edge+"/apps", remoteRoot+"/static", edge+"/Caddyfile", caddyfile, edge+"/Caddyfile", edge+"/apps", remoteRoot+"/static", shellQuote(image))
	if err := streamCmd(c, ensure, t); err != nil {
		return fmt.Errorf("启动 Caddy 失败：%v", err)
	}
	t.Log("Caddy 已启动（host 网络，80/443，证书将自动申请）")
	return nil
}

// waitCaddyCert 等待 Caddy 为域名签发证书（HTTP-01 通过后写入 /data/caddy/certificates）。
func waitCaddyCert(ctx context.Context, c *ssh.Client, domain string, t *task.Task, timeout time.Duration) error {
	info := gateway.Detect(c)
	if info.Container == "" {
		return errors.New("未找到运行中的 Caddy 容器，无法等待证书签发")
	}
	glob := fmt.Sprintf("/data/caddy/certificates/*/%s/%s.crt", domain, domain)
	deadline := time.Now().Add(timeout)
	for {
		out := sshx.RunSoft(c, fmt.Sprintf("docker exec %s sh -c %s", shellQuote(info.Container), shellQuote("ls "+glob+" 2>/dev/null")))
		if strings.TrimSpace(out) != "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 Caddy 为 %s 签发证书超时：请确认域名 DNS 已解析到本机，且 80/443 可从公网访问", domain)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (d *Deployer) installSite(c *ssh.Client, pkg *packages.Package, domain string, port int, t *task.Task) error {
	info := gateway.Detect(c)
	if info.Type == "systemd" || info.Type == "docker" {
		if info.Version != "" {
			t.Logf("检测到现有 Caddy %s（%s），直接接入", info.Version, info.Type)
		} else {
			t.Logf("检测到现有 Caddy 网关（%s），直接接入", info.Type)
		}
		if err := gateway.EnsureSite(c, info, domain, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			return fmt.Errorf("接入现有 Caddy 失败：%v", err)
		}
		t.Logf("已写入站点 %s，Caddy 已 reload（证书将自动申请）", domain)
		return nil
	}
	if err := d.ensureCaddy(c, t); err != nil {
		return err
	}
	edge := remoteRoot + "/edge"
	site := fmt.Sprintf("%s {\n\tencode gzip\n\treverse_proxy 127.0.0.1:%d\n}\n", domain, port)
	sitePath := fmt.Sprintf("%s/apps/%s.caddy", edge, pkg.Name)
	if err := writeRemote(c, sitePath, site, "644"); err != nil {
		return err
	}
	t.Logf("已写入站点 %s，reload Caddy（证书将自动申请）", domain)
	if err := streamCmd(c, "docker exec opsbox-caddy caddy reload --config /etc/caddy/Caddyfile", t); err != nil {
		return fmt.Errorf("reload Caddy 失败：%v", err)
	}
	return nil
}

// paramTruthy 判断部署参数是否为真值（用于按参数切换健康检查协议等）。
func paramTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on", "https":
		return true
	}
	return false
}

func waitHealthy(ctx context.Context, c *ssh.Client, container string, port int, h packages.Health, t *task.Task, domain string, params map[string]string) error {
	t.Log("等待健康检查…")
	timeout := h.TimeoutSeconds
	if timeout <= 0 {
		timeout = 150
	}
	if timeout < 30 {
		timeout = 30
	}
	if timeout > 900 {
		timeout = 900
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	var last string
	base, crashes := -1, 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		st := strings.TrimSpace(sshx.RunSoft(c, fmt.Sprintf("docker inspect -f '{{.State.Status}}|{{.RestartCount}}|{{.State.OOMKilled}}' %q 2>/dev/null", container)))
		state, restarts, oom := "", "", "false"
		if parts := strings.Split(st, "|"); len(parts) == 3 {
			state, restarts, oom = parts[0], parts[1], parts[2]
		}
		if oom == "true" && state != "running" {
			return fmt.Errorf("容器因内存不足被 OOM 杀死（OOMKilled）\n建议给这台 VPS 增加内存，或换用内存更大的主机后再部署")
		}
		if n, err := strconv.Atoi(restarts); err == nil {
			if base < 0 {
				base = n
			} else if n > base {
				crashes += n - base
				base = n
			}
		}
		if crashes >= 3 {
			tail := strings.TrimSpace(sshx.RunSoft(c, fmt.Sprintf("docker logs --tail 20 %q 2>&1", container)))
			return fmt.Errorf("容器反复重启（本次等待期间重启 %d 次，可能内存不足或启动即崩溃）\n最近日志：\n%s", crashes, tail)
		}
		if state == "running" {
			if h.Type != "http" {
				t.Logf("容器 %s 运行中", container)
				return nil
			}
			scheme, insecure := "http", ""
			if h.TLSParam != "" && paramTruthy(params[h.TLSParam]) {
				scheme, insecure = "https", " -k"
			}
			curl := fmt.Sprintf("curl -s%s -o /dev/null -w '%%{http_code}' -m 3 %s://127.0.0.1:%d%s", insecure, scheme, port, h.Path)
			if h.DomainHost && domain != "" {
				curl = fmt.Sprintf("curl -s%s -o /dev/null -w '%%{http_code}' -m 3 -H %s -H 'X-Forwarded-Proto: https' %s://127.0.0.1:%d%s", insecure, shellQuote("Host: "+domain), scheme, port, h.Path)
			}
			code := strings.TrimSpace(sshx.RunSoft(c, curl))
			if n, err := strconv.Atoi(code); err == nil && ((n >= 200 && n < 400) || n == 401) {
				t.Logf("健康检查通过（HTTP %d）", n)
				return nil
			}
			if code == "" || code == "000" {
				last = fmt.Sprintf("端口 %d 无 HTTP 响应（服务可能还没开始监听）", port)
			} else {
				last = "HTTP " + code
			}
		} else if state != "" {
			last = "容器状态 " + state
		}
		if time.Now().After(deadline) {
			if last == "" {
				last = "容器未创建"
			}
			tail := strings.TrimSpace(sshx.RunSoft(c, fmt.Sprintf("docker logs --tail 20 %q 2>&1", container)))
			return fmt.Errorf("健康检查超时（%s）\n最近日志：\n%s", last, tail)
		}
		time.Sleep(3 * time.Second)
	}
}

// ---------- 基础环境 ----------

// Bootstrap 异步安装 Docker 与 compose 插件。
// BootstrapOptions 基础环境里要装哪些组件。
type BootstrapOptions struct {
	Docker   bool
	Caddy    bool
	Firewall bool
	Tools    bool
}

// Bootstrap 异步安装选中的基础组件。
func (d *Deployer) Bootstrap(ctx context.Context, hostID, passphrase string, opts BootstrapOptions) (*task.Task, error) {
	host, err := d.Store.GetHost(ctx, hostID)
	if err != nil {
		return nil, errors.New("主机不存在")
	}
	t := d.Tasks.Start("bootstrap", "安装基础环境 → "+host.Alias, host.ID)
	go func() {
		err := d.bootstrapRun(context.Background(), host, passphrase, opts, t)
		t.Finish(err)
		d.Tasks.Record(t, "host", host.ID)
	}()
	return t, nil
}

func (d *Deployer) bootstrapRun(ctx context.Context, host *store.Host, passphrase string, opts BootstrapOptions, t *task.Task) error {
	target, err := sshx.TargetFromHost(ctx, d.Store, host, passphrase)
	if err != nil {
		return err
	}
	target.OnHostKey = func(fp string) error {
		host.HostKeyFP = fp
		return d.Store.SaveHost(context.Background(), host)
	}
	t.Logf("连接 %s@%s:%d", host.Username, host.IP, host.Port)
	client, _, err := sshx.Dial(target)
	if err != nil {
		return fmt.Errorf("SSH 连接失败：%s", friendly(err))
	}
	defer client.Close()

	var want []string
	if opts.Docker {
		want = append(want, "容器引擎")
	}
	if opts.Caddy {
		want = append(want, "Caddy 网关")
	}
	if opts.Firewall {
		want = append(want, "UFW 防火墙")
	}
	if opts.Tools {
		want = append(want, "基础工具")
	}
	if len(want) == 0 {
		return errors.New("没有选择要安装的组件")
	}
	t.Logf("本次安装：%s", strings.Join(want, "、"))

	if opts.Tools {
		if err := installTools(client, t); err != nil {
			return err
		}
	}

	hasDocker := dockerReady(client)
	if opts.Docker {
		if hasDocker {
			t.Log("容器引擎已就绪，跳过安装")
		} else {
			if err := installDocker(client, t); err != nil {
				return err
			}
			hasDocker = dockerReady(client)
		}
	}
	if opts.Caddy {
		if !hasDocker {
			return errors.New("Caddy 依赖容器引擎，请勾选容器引擎一起安装")
		}
		if err := d.ensureCaddy(client, t); err != nil {
			return err
		}
	}
	if opts.Firewall {
		if err := installFirewall(client, host.Port, t); err != nil {
			return err
		}
	}
	return nil
}

func dockerReady(c *ssh.Client) bool {
	if sshx.RunSoft(c, "command -v docker >/dev/null 2>&1 && echo yes") != "yes" {
		return false
	}
	return sshx.RunSoft(c, "docker compose version >/dev/null 2>&1 && echo yes") == "yes"
}

func installDocker(client *ssh.Client, t *task.Task) error {
	if sshx.RunSoft(client, "command -v apt-get 2>/dev/null") == "" {
		return errors.New("仅支持 Debian/Ubuntu（apt）系统")
	}
	script := `set -e
SUDO=""
if [ "$(id -u)" -ne 0 ]; then
  if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then SUDO="sudo -n"; else
    echo "需要 root 或免密 sudo 权限"; exit 1
  fi
fi
export DEBIAN_FRONTEND=noninteractive
$SUDO apt-get update -y
$SUDO apt-get install -y ca-certificates curl
$SUDO install -m 0755 -d /etc/apt/keyrings
$SUDO curl -fsSL "https://download.docker.com/linux/$(. /etc/os-release && echo "$ID")/gpg" -o /etc/apt/keyrings/docker.asc
$SUDO chmod a+r /etc/apt/keyrings/docker.asc
. /etc/os-release
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/${ID} ${VERSION_CODENAME} stable" | $SUDO tee /etc/apt/sources.list.d/docker.list >/dev/null
$SUDO apt-get update -y
$SUDO apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
$SUDO systemctl enable --now docker
if [ -n "$SUDO" ]; then $SUDO usermod -aG docker "$USER" || true; fi
docker --version
docker compose version
`
	if err := writeRemote(client, "/tmp/opsbox-bootstrap.sh", script, "700"); err != nil {
		return err
	}
	t.Log("开始安装容器引擎（apt 源，约 1–3 分钟）…")
	if err := streamCmd(client, "bash /tmp/opsbox-bootstrap.sh", t); err != nil {
		return fmt.Errorf("安装失败：%v", err)
	}
	v := sshx.RunSoft(client, "docker --version 2>/dev/null")
	if v == "" {
		return errors.New("安装脚本执行完毕，但 docker 仍不可用")
	}
	t.Logf("完成：%s", v)
	return nil
}

func installFirewall(c *ssh.Client, sshPort int, t *task.Task) error {
	t.Logf("配置 UFW 防火墙（放行 %d/80/443）…", sshPort)
	script := fmt.Sprintf(`set -e
SUDO=""
if [ "$(id -u)" -ne 0 ]; then
  if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then SUDO="sudo -n"; else
    echo "需要 root 或免密 sudo 权限"; exit 1
  fi
fi
export DEBIAN_FRONTEND=noninteractive
if ! command -v ufw >/dev/null 2>&1; then
  $SUDO apt-get update -y >/dev/null 2>&1 || true
  $SUDO apt-get install -y ufw
fi
$SUDO ufw allow %d/tcp >/dev/null
$SUDO ufw allow 80/tcp >/dev/null
$SUDO ufw allow 443/tcp >/dev/null
$SUDO ufw --force enable
$SUDO ufw status | head -20
`, sshPort)
	if err := writeRemote(c, "/tmp/opsbox-firewall.sh", script, "700"); err != nil {
		return err
	}
	if err := streamCmd(c, "bash /tmp/opsbox-firewall.sh", t); err != nil {
		return fmt.Errorf("防火墙配置失败：%v", err)
	}
	t.Log("UFW 已启用（云厂商安全组仍需另行放行）")
	return nil
}

// Restart 异步重启一个已部署应用。
// adoptedName 从部署 meta（docker inspect JSON）里取容器名。
func adoptedName(meta string) string {
	var arr []struct {
		Name string `json:"Name"`
	}
	if meta == "" || json.Unmarshal([]byte(meta), &arr) != nil || len(arr) == 0 {
		return ""
	}
	return strings.TrimPrefix(arr[0].Name, "/")
}

func (d *Deployer) Restart(ctx context.Context, depID, passphrase string) (*task.Task, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return nil, errors.New("主机不存在")
	}
	t := d.Tasks.Start("restart", "重启 "+dep.PkgTitle+" → "+host.Alias, host.ID)
	go func() {
		err := func() error {
			target, err := sshx.TargetFromHost(context.Background(), d.Store, host, passphrase)
			if err != nil {
				return err
			}
			client, _, err := sshx.Dial(target)
			if err != nil {
				return fmt.Errorf("SSH 连接失败：%s", friendly(err))
			}
			defer client.Close()
			dir := dep.Dir
			if dir == "" {
				dir = path.Join(remoteRoot, "apps", dep.Pkg)
			}
			if dep.Kind == "" || dep.Kind == "native" {
				if pkg, perr := packages.Get(dep.Pkg); perr == nil {
					if err := writePkgFiles(client, pkg, dir, t); err != nil {
						return err
					}
					if params, derr := d.decryptParams(dep); derr == nil {
						ensureDataOwner(client, pkg, dir, params, t)
					}
				}
			}
			// 用 up -d --force-recreate 而不是 restart：compose 文件（environment/镜像/端口等）改动后
			// 需要重建容器；也顺便重跑入口脚本，把容器内被手动改掉的配置（如 3x-ui 面板端口）恢复为部署参数。
			if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dir)), t); err != nil {
				return err
			}
			t.Log("已按当前 compose 应用变更")
			if dep.Kind == "project" {
				var meta struct {
					ConfigFile string `json:"configFile"`
				}
				_ = json.Unmarshal([]byte(dep.Meta), &meta)
				if meta.ConfigFile == "" {
					return errors.New("项目缺少 compose 配置路径")
				}
				if err := streamCmd(client, fmt.Sprintf("docker compose -f %s up -d --remove-orphans 2>&1", shellQuote(meta.ConfigFile)), t); err != nil {
					return err
				}
				t.Logf("Compose 项目已重启")
				return nil
			}
			if dep.Kind == "adopted" {
				name := adoptedName(dep.Meta)
				if name == "" {
					return errors.New("找不到接管的容器名")
				}
				st := strings.TrimSpace(sshx.RunSoft(client, fmt.Sprintf("docker inspect -f '{{.State.Status}}' %s 2>/dev/null", shellQuote(name))))
				if st != "running" {
					return fmt.Errorf("容器状态为 %q", st)
				}
				t.Logf("容器 %s 运行中", name)
				return nil
			}
			pkg, err := packages.Get(dep.Pkg)
			if err != nil {
				return err
			}
			params, _ := d.decryptParams(dep)
			return waitHealthy(context.Background(), client, pkg.Container, dep.Port, pkg.Health, t, dep.Domain, params)
		}()
		status, msg := "done", ""
		if err != nil {
			status, msg = "failed", err.Error()
		}
		_ = d.Store.SetDeploymentStatus(context.Background(), dep.ID, status, msg)
		t.Finish(err)
		d.Tasks.Record(t, "deployment", dep.ID)
	}()
	return t, nil
}

var (
	imageRefRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{1,200}$`)
	composeImageRe = regexp.MustCompile(`(?m)^[ \t]*image:[ \t]*['"]?([^'"\s]+)['"]?[ \t]*$`)
)

// ensureDataOwner 在启动前把数据目录交给容器内运行用户，避免非 root 镜像
// 写 bind mount 时出现 EACCES（如 OpenMausBot 以 uid 1001 运行）。
func ensureDataOwner(c *ssh.Client, pkg *packages.Package, dir string, params map[string]string, t *task.Task) {
	if pkg.DataOwner == "" {
		return
	}
	target := strings.TrimSpace(params["data_dir"])
	if target == "" {
		target = path.Join(dir, "data")
	}
	cmd := fmt.Sprintf("mkdir -p %s && chown -R %s %s", shellQuote(target), pkg.DataOwner, shellQuote(target))
	if out, err := sshx.Run(c, cmd); err != nil {
		t.Logf("调整数据目录所有者失败（可忽略）：%s", strings.TrimSpace(out))
	}
}

func composeImage(compose string) string {
	if m := composeImageRe.FindStringSubmatch(compose); len(m) > 1 {
		return m[1]
	}
	return ""
}

func replaceFirstImage(compose, image string) string {
	done := false
	return composeImageRe.ReplaceAllStringFunc(compose, func(m string) string {
		if done {
			return m
		}
		done = true
		return "    image: " + image
	})
}

func imageTag(image string) string {
	if i := strings.LastIndex(image, "@"); i > 0 {
		image = image[:i]
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return "latest"
}

func (d *Deployer) connect(host *store.Host, passphrase string) (*ssh.Client, error) {
	target, err := sshx.TargetFromHost(context.Background(), d.Store, host, passphrase)
	if err != nil {
		return nil, err
	}
	target.OnHostKey = func(fp string) error {
		host.HostKeyFP = fp
		return d.Store.SaveHost(context.Background(), host)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		return nil, fmt.Errorf("SSH 连接失败：%s", friendly(err))
	}
	return client, nil
}

// Upgrade 切换应用镜像并重建容器：先把当前 compose 存为快照，再渲染新 compose、拉取镜像、启动并健康检查。
func (d *Deployer) Upgrade(ctx context.Context, depID, image, passphrase string) (*task.Task, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return nil, errors.New("主机不存在")
	}
	if dep.Kind == "adopted" || dep.Kind == "project" {
		image = strings.TrimSpace(image)
		if image != "" && !imageRefRe.MatchString(image) {
			return nil, errors.New("镜像地址不合法，例如 gitea/gitea:1.23.0")
		}
		t := d.Tasks.Start("upgrade", "升级 "+dep.PkgTitle+" → "+host.Alias, host.ID)
		go func() {
			err := d.upgradeProject(context.Background(), dep, host, image, passphrase, t)
			t.Finish(err)
			d.Tasks.Record(t, "deployment", dep.ID)
		}()
		return t, nil
	}
	pkg, err := packages.Get(dep.Pkg)
	if err != nil {
		return nil, errors.New("找不到应用包定义")
	}
	image = strings.TrimSpace(image)
	if !imageRefRe.MatchString(image) {
		return nil, errors.New("镜像地址不合法，例如 gitea/gitea:1.23.0")
	}
	t := d.Tasks.Start("upgrade", "升级 "+dep.PkgTitle+" → "+host.Alias, host.ID)
	go func() {
		err := d.upgradeRun(context.Background(), dep, host, pkg, image, passphrase, t)
		t.Finish(err)
		d.Tasks.Record(t, "deployment", dep.ID)
	}()
	return t, nil
}

func (d *Deployer) upgradeRun(ctx context.Context, dep *store.Deployment, host *store.Host, pkg *packages.Package, image, passphrase string, t *task.Task) error {
	client, err := d.connect(host, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	composePath := path.Join(dep.Dir, "compose.yaml")
	cur, err := sshx.Run(client, "cat "+shellQuote(composePath))
	if err != nil {
		return fmt.Errorf("读取当前 compose 失败：%v", err)
	}
	curImage := composeImage(cur)
	if curImage == "" {
		curImage = pkg.Image
	}
	if strings.TrimSpace(curImage) == image {
		return fmt.Errorf("目标镜像与当前一致（%s），无需升级", image)
	}
	if err := d.Store.AddDeploymentVersion(ctx, &store.DeploymentVersion{
		DeploymentID: dep.ID, Image: curImage, Version: dep.Version, Compose: cur, ParamsEnc: dep.ParamsEnc, Note: "升级前快照",
	}); err != nil {
		return fmt.Errorf("保存快照失败：%v", err)
	}
	t.Logf("已保存升级前快照（%s）", curImage)

	params := DecryptParams(d.Store, dep)
	compose, err := pkg.Render(packages.RenderCtx{Domain: dep.Domain, Port: dep.Port, Host: host.IP, Image: image, Container: pkg.Container, Params: params})
	if err != nil {
		return fmt.Errorf("渲染 compose 失败：%v", err)
	}
	compose = replaceFirstImage(compose, image)
	if image == "" || !strings.Contains(compose, "image: "+image) {
		return errors.New("升级失败：无法在 compose 中定位镜像行")
	}
	t.Logf("升级镜像：%s → %s", curImage, image)
	if err := writeRemote(client, composePath, compose, "600"); err != nil {
		return err
	}
	if err := writePkgFiles(client, pkg, dep.Dir, t); err != nil {
		return err
	}

	t.Log("拉取新镜像…")
	haveImage := strings.TrimSpace(sshx.RunSoft(client, fmt.Sprintf("docker image inspect %s >/dev/null 2>&1 && echo HAVE || echo MISSING", shellQuote(image))))
	if strings.Contains(haveImage, "HAVE") {
		t.Logf("本机已有镜像 %s，跳过拉取", image)
	} else if err := streamCmd(client, fmt.Sprintf("cd %s && timeout 900 docker compose pull", shellQuote(dep.Dir)), t); err != nil {
		if strings.Contains(err.Error(), "status 124") {
			return fmt.Errorf("拉取镜像超时（10 分钟）：镜像源不可用或网络太慢，请稍后重试，或在主机的「容器」里更换镜像源")
		}
		return fmt.Errorf("拉取镜像失败：%v", err)
	}
	t.Log("重建容器…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); err != nil {
		return fmt.Errorf("启动失败：%v", err)
	}
	if err := waitHealthy(ctx, client, pkg.Container, dep.Port, pkg.Health, t, dep.Domain, params); err != nil {
		t.Log("升级后健康检查失败，正在恢复升级前的版本…")
		if werr := writeRemote(client, composePath, cur, "600"); werr == nil {
			if uerr := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); uerr == nil {
				if herr := waitHealthy(ctx, client, pkg.Container, dep.Port, pkg.Health, t, dep.Domain, params); herr != nil {
					t.Logf("恢复失败：%v", herr)
				} else {
					t.Log("已恢复升级前版本")
					_ = projectconf.Upsert(client, pkg.Name, projectconf.Entry{
						Project: pkg.Title, Port: dep.Port, Version: imageTag(curImage), Domain: dep.Domain,
						ConfigFile: composePath, Compose: cur,
					})
				}
			}
		}
		return err
	}
	if err := projectconf.Upsert(client, pkg.Name, projectconf.Entry{
		Project: pkg.Title, Port: dep.Port, Version: imageTag(image), Domain: dep.Domain,
		ConfigFile: composePath, Compose: compose,
	}); err != nil {
		t.Logf("更新 project.json 失败（可忽略）：%v", err)
	}
	if err := d.Store.SetDeploymentVersion(ctx, dep.ID, imageTag(image)); err != nil {
		return err
	}
	dep.Status = "running"
	dep.LastError = ""
	_ = d.Store.UpdateDeployment(ctx, dep)
	_ = d.Store.PruneDeploymentVersions(ctx, dep.ID, 10)
	t.Log("升级完成")
	return nil
}

// Rollback 把 compose 恢复到某次升级前的快照，并重建容器。
func (d *Deployer) Rollback(ctx context.Context, depID, versionID, passphrase string) (*task.Task, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return nil, errors.New("主机不存在")
	}
	ver, err := d.Store.GetDeploymentVersion(ctx, versionID)
	if err != nil || ver.DeploymentID != dep.ID {
		return nil, errors.New("版本快照不存在")
	}
	if dep.Kind == "adopted" || dep.Kind == "project" {
		t := d.Tasks.Start("rollback", "回滚 "+dep.PkgTitle+" → "+host.Alias, host.ID)
		go func() {
			err := d.rollbackProject(context.Background(), dep, host, ver, passphrase, t)
			t.Finish(err)
			d.Tasks.Record(t, "deployment", dep.ID)
		}()
		return t, nil
	}
	pkg, err := packages.Get(dep.Pkg)
	if err != nil {
		return nil, errors.New("找不到应用包定义")
	}
	t := d.Tasks.Start("rollback", "回滚 "+dep.PkgTitle+" → "+host.Alias, host.ID)
	go func() {
		err := d.rollbackRun(context.Background(), dep, host, pkg, ver, passphrase, t)
		t.Finish(err)
		d.Tasks.Record(t, "deployment", dep.ID)
	}()
	return t, nil
}

func (d *Deployer) rollbackRun(ctx context.Context, dep *store.Deployment, host *store.Host, pkg *packages.Package, ver *store.DeploymentVersion, passphrase string, t *task.Task) error {
	client, err := d.connect(host, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	composePath := path.Join(dep.Dir, "compose.yaml")
	cur, _ := sshx.Run(client, "cat "+shellQuote(composePath))
	params := DecryptParams(d.Store, dep)
	t.Logf("回滚到 %s（%s）", ver.Image, time.Unix(ver.CreatedAt, 0).Format("2006-01-02 15:04"))
	if err := writeRemote(client, composePath, ver.Compose, "600"); err != nil {
		return err
	}
	if err := writePkgFiles(client, pkg, dep.Dir, t); err != nil {
		return err
	}
	t.Log("重建容器…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && timeout 900 docker compose pull", shellQuote(dep.Dir)), t); err != nil {
		t.Logf("拉取失败，继续尝试本机镜像：%v", err)
	}
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); err != nil {
		return fmt.Errorf("启动失败：%v", err)
	}
	if err := waitHealthy(ctx, client, pkg.Container, dep.Port, pkg.Health, t, dep.Domain, params); err != nil {
		if strings.TrimSpace(cur) != "" {
			t.Log("回滚失败，正在恢复回滚前的版本…")
			if werr := writeRemote(client, composePath, cur, "600"); werr == nil {
				if uerr := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); uerr == nil {
					if herr := waitHealthy(ctx, client, pkg.Container, dep.Port, pkg.Health, t, dep.Domain, params); herr != nil {
						t.Logf("恢复失败：%v", herr)
					} else {
						t.Log("已恢复回滚前版本")
						_ = projectconf.Upsert(client, pkg.Name, projectconf.Entry{
							Project: pkg.Title, Port: dep.Port, Version: imageTag(composeImage(cur)), Domain: dep.Domain,
							ConfigFile: composePath, Compose: cur,
						})
					}
				}
			}
		}
		return err
	}
	if err := projectconf.Upsert(client, pkg.Name, projectconf.Entry{
		Project: pkg.Title, Port: dep.Port, Version: ver.Version, Domain: dep.Domain,
		ConfigFile: composePath, Compose: ver.Compose,
	}); err != nil {
		t.Logf("更新 project.json 失败（可忽略）：%v", err)
	}
	if err := d.Store.SetDeploymentVersion(ctx, dep.ID, ver.Version); err != nil {
		return err
	}
	dep.Status = "running"
	dep.LastError = ""
	_ = d.Store.UpdateDeployment(ctx, dep)
	t.Log("回滚完成")
	return nil
}

// ---------- 辅助 ----------

func renderText(src string, c packages.RenderCtx) (string, error) {
	pkg := &packages.Package{Compose: src}
	return pkg.Render(c)
}

// writePkgFiles 把应用包自带的文件（如 seccomp.json）写入应用目录。
func writePkgFiles(c *ssh.Client, pkg *packages.Package, dir string, t *task.Task) error {
	for name, data := range pkg.Files {
		p := path.Join(dir, name)
		if err := writeRemote(c, p, string(data), "644"); err != nil {
			return err
		}
		t.Logf("写入 %s", p)
	}
	return nil
}

func writeRemote(c *ssh.Client, p, content, mode string) error {
	cmd := fmt.Sprintf("mkdir -p %s && cat > %s <<'OPSBOX_EOF'\n%s\nOPSBOX_EOF\nchmod %s %s",
		shellQuote(path.Dir(p)), shellQuote(p), strings.TrimRight(content, "\n"), mode, shellQuote(p))
	out, err := sshx.Run(c, cmd)
	if err != nil {
		return fmt.Errorf("写入 %s 失败：%v %s", p, err, strings.TrimSpace(out))
	}
	return nil
}

// streamCmd 执行命令并逐行转发输出到任务日志。
func streamCmd(c *ssh.Client, cmd string, t *task.Task) error {
	w := &lineWriter{t: t}
	return sshx.ExecStream(c, cmd, w)
}

type lineWriter struct {
	t   *task.Task
	buf strings.Builder
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	for {
		s := w.buf.String()
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(s[:i], "\r")
		if strings.TrimSpace(line) != "" {
			w.t.Logf("  %s", line)
		}
		w.buf.Reset()
		w.buf.WriteString(s[i+1:])
	}
	return len(p), nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func friendly(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, sshx.ErrPassphraseRequired):
		return "私钥带口令，请在测试连接时输入 passphrase"
	case errors.Is(err, sshx.ErrKeyNotFound):
		return "私钥文件不存在"
	case strings.Contains(msg, "unable to authenticate"):
		return "认证失败，请检查私钥或用户名"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝，请检查 SSH 端口"
	case strings.Contains(msg, "i/o timeout"):
		return "连接超时，请检查网络"
	}
	return msg
}

// DecryptParams 解密部署参数（供接口展示非敏感字段时使用）。
func DecryptParams(st *store.Store, dep *store.Deployment) map[string]string {
	if len(dep.ParamsEnc) == 0 {
		return recoverProjectParams(dep)
	}
	plain, err := st.Decrypt(dep.ParamsEnc)
	if err != nil {
		return recoverProjectParams(dep)
	}
	var m map[string]string
	if json.Unmarshal([]byte(plain), &m) != nil {
		return recoverProjectParams(dep)
	}
	if len(m) == 0 {
		if r := recoverProjectParams(dep); len(r) > 0 {
			return r
		}
	}
	return m
}

// PkgMatches 判断部署对应的应用包名：既接受原生部署（pkg=name），
// 也接受从 project.json 同步来的同名 Compose 项目记录（pkg=project:name）。
// 这样 SYNC 记录也能复用应用包的用户管理、参数查看等功能。
func PkgMatches(pkg, name string) bool {
	return pkg == name || pkg == "project:"+name
}

// projectComposeEnv 从项目记录 meta 里保存的 compose 内容解析各服务的环境变量、卷与镜像。
func projectComposeEnv(dep *store.Deployment) (map[string]string, []string, []string) {
	var meta struct {
		Compose string `json:"compose"`
	}
	if json.Unmarshal([]byte(dep.Meta), &meta) != nil || strings.TrimSpace(meta.Compose) == "" {
		return nil, nil, nil
	}
	var doc struct {
		Services map[string]struct {
			Image       string            `yaml:"image"`
			Environment map[string]string `yaml:"environment"`
			Volumes     []string          `yaml:"volumes"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal([]byte(meta.Compose), &doc) != nil {
		return nil, nil, nil
	}
	keys := make([]string, 0, len(doc.Services))
	for k := range doc.Services {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := map[string]string{}
	var vols, images []string
	for _, k := range keys {
		svc := doc.Services[k]
		for ek, ev := range svc.Environment {
			if _, ok := env[ek]; !ok {
				env[ek] = ev
			}
		}
		vols = append(vols, svc.Volumes...)
		if svc.Image != "" {
			images = append(images, svc.Image)
		}
	}
	return env, vols, images
}

// bindSourceFor 返回卷列表中挂载到 target 的宿主路径（仅绝对路径绑定）。
func bindSourceFor(vols []string, target string) string {
	for _, vol := range vols {
		parts := strings.SplitN(vol, ":", 2)
		if len(parts) == 2 && parts[1] == target && strings.HasPrefix(parts[0], "/") {
			return parts[0]
		}
	}
	return ""
}

// trimVolSuffix 去掉 data_dir 子目录挂载前缀（如 /mnt/data/joplin/postgres → /mnt/data/joplin）。
func trimVolSuffix(p, suffix string) string {
	if suffix != "" && strings.HasSuffix(p, suffix) {
		return strings.TrimSuffix(p, suffix)
	}
	return p
}

// recoverProjectParams 为没有保存 ParamsEnc 的 Compose 项目记录，从 compose 环境与卷里
// 还原各内置应用的参数，使用户管理/查看参数与原生部署保持一致。
func recoverProjectParams(dep *store.Deployment) map[string]string {
	if !strings.HasPrefix(dep.Pkg, "project:") {
		return map[string]string{}
	}
	name := strings.TrimPrefix(dep.Pkg, "project:")
	env, vols, images := projectComposeEnv(dep)
	out := map[string]string{}
	set := func(key, val string) {
		if v := strings.TrimSpace(val); v != "" {
			out[key] = v
		}
	}
	setEnv := func(key, envKey string) { set(key, env[envKey]) }
	setVol := func(key, target string) { set(key, bindSourceFor(vols, target)) }
	hasImage := func(substr string) bool {
		for _, img := range images {
			if strings.Contains(strings.ToLower(img), substr) {
				return true
			}
		}
		return false
	}
	switch name {
	case "l2tp":
		setEnv("ipsec_psk", "VPN_IPSEC_PSK")
		setEnv("vpn_user", "VPN_USER")
		setEnv("vpn_password", "VPN_PASSWORD")
		setEnv("l2tp_net", "VPN_L2TP_NET")
		setEnv("l2tp_local", "VPN_L2TP_LOCAL")
		setEnv("l2tp_pool", "VPN_L2TP_POOL")
		us := strings.Fields(env["VPN_ADDL_USERS"])
		ps := strings.Fields(env["VPN_ADDL_PASSWORDS"])
		var lines []string
		for i := 0; i < len(us) && i < len(ps); i++ {
			lines = append(lines, us[i]+" "+ps[i])
		}
		if len(lines) > 0 {
			out["add_users"] = strings.Join(lines, "\n")
		}
	case "ftp":
		setEnv("ftp_users", "USERS")
		setEnv("pasv_min", "MIN_PORT")
		setEnv("pasv_max", "MAX_PORT")
		setVol("data_dir", "/ftp")
	case "3x-ui":
		setVol("data_dir", "/etc/x-ui")
	case "bitwarden":
		setEnv("signups_allowed", "SIGNUPS_ALLOWED")
		setEnv("admin_token", "ADMIN_TOKEN")
		setVol("data_dir", "/data")
	case "gitea":
		setEnv("ssh_port", "GITEA__server__SSH_PORT")
		setEnv("secret_key", "GITEA__security__SECRET_KEY")
		setEnv("disable_registration", "GITEA__service__DISABLE_REGISTRATION")
		setVol("data_dir", "/data")
	case "halo":
		switch {
		case hasImage("postgres"):
			out["db_type"] = "postgres"
		case hasImage("mysql") || hasImage("mariadb"):
			out["db_type"] = "mysql"
		default:
			out["db_type"] = "h2"
		}
		if env["POSTGRES_PASSWORD"] != "" {
			setEnv("db_password", "POSTGRES_PASSWORD")
		} else {
			setEnv("db_password", "MYSQL_PASSWORD")
		}
		setVol("data_dir", "/root/.halo2")
	case "hermes-agent":
		setEnv("dashboard_user", "HERMES_DASHBOARD_BASIC_AUTH_USERNAME")
		setEnv("dashboard_password", "HERMES_DASHBOARD_BASIC_AUTH_PASSWORD")
		setEnv("dashboard_secret", "HERMES_DASHBOARD_BASIC_AUTH_SECRET")
		setVol("data_dir", "/opt/data")
	case "joplin":
		setEnv("pg_password", "POSTGRES_PASSWORD")
		set("data_dir", trimVolSuffix(bindSourceFor(vols, "/var/lib/postgresql/data"), "/postgres"))
	case "lskypro":
		if env["MYSQL_ROOT_PASSWORD"] != "" {
			setEnv("db_password", "MYSQL_ROOT_PASSWORD")
		} else {
			setEnv("db_password", "MYSQL_PASSWORD")
		}
		set("data_dir", trimVolSuffix(bindSourceFor(vols, "/var/www/html"), "/html"))
	case "mail":
		setEnv("mail_domain", "DOMAIN")
		setEnv("admin_password", "INITIAL_ADMIN_PW")
		setEnv("secret_key", "SECRET_KEY")
		if rh := strings.TrimSpace(env["RELAYHOST"]); rh != "" {
			host, port := splitRelayHost(rh)
			set("relay_host", host)
			set("relay_port", port)
		}
		setEnv("relay_user", "RELAYUSER")
		setEnv("relay_password", "RELAYPASSWORD")
		setEnv("subnet", "SUBNET")
		set("data_dir", trimVolSuffix(bindSourceFor(vols, "/mail"), "/mail"))
	case "navidrome":
		setVol("data_dir", "/data")
		setVol("music_dir", "/music")
	case "openbot":
		setVol("data_dir", "/data")
	case "shiqu":
		setEnv("admin_email", "SHIQ_ADMIN_EMAIL")
		setEnv("admin_password", "SHIQ_ADMIN_PASSWORD")
		setEnv("app_secret", "APP_SECRET")
		setEnv("cookie_secret", "COOKIE_SECRET")
		setEnv("aria2_secret", "ARIA2_RPC_SECRET")
		setEnv("internal_token", "INTERNAL_TOKEN")
		if db := strings.TrimSpace(env["DATABASE_URL"]); db != "" {
			if i := strings.Index(db, "://"); i >= 0 {
				rest := db[i+3:]
				if at := strings.Index(rest, "@"); at >= 0 {
					cred := rest[:at]
					if c := strings.Index(cred, ":"); c >= 0 {
						set("postgres_password", cred[c+1:])
					}
				}
			}
		}
	case "svn":
		setVol("data_dir", "/var/svn")
	case "webtop":
		setEnv("username", "CUSTOM_USER")
		setEnv("password", "PASSWORD")
		setVol("data_dir", "/config")
	case "wireguard":
		setEnv("wg_host", "WG_HOST")
		setEnv("admin_password", "PASSWORD")
		setEnv("wg_port", "WG_PORT")
		setEnv("default_dns", "WG_DEFAULT_DNS")
		setEnv("wg_default_address", "WG_DEFAULT_ADDRESS")
		setEnv("wg_allowed_ips", "WG_ALLOWED_IPS")
		setEnv("wg_persistent_keepalive", "WG_PERSISTENT_KEEPALIVE")
		setEnv("wg_device", "WG_DEVICE")
		setEnv("wg_pre_up", "WG_PRE_UP")
		setEnv("wg_post_up", "WG_POST_UP")
		setEnv("wg_pre_down", "WG_PRE_DOWN")
		setEnv("wg_post_down", "WG_POST_DOWN")
		setVol("data_dir", "/etc/wireguard")
	case "wordpress":
		setEnv("db_password", "WORDPRESS_DB_PASSWORD")
		setVol("data_dir", "/var/www/html")
	}
	return out
}

// splitRelayHost 拆分 [host]:port / host:port 形式的中继地址。
func splitRelayHost(v string) (string, string) {
	if i := strings.LastIndex(v, ":"); i > 0 {
		host := strings.Trim(v[:i], "[]")
		return host, v[i+1:]
	}
	return v, ""
}

// toolPkgs 把命令名映射到 apt 包名。
var toolPkgs = map[string]string{
	"git": "git", "unzip": "unzip", "zip": "zip", "curl": "curl",
	"wget": "wget", "rsync": "rsync", "jq": "jq", "7z": "p7zip-full",
	"tar": "tar", "gzip": "gzip", "xz": "xz-utils", "bzip2": "bzip2",
}

// installTools 检测并安装常用基础工具（git/unzip/zip/curl/wget/rsync/jq/7z 等）。
func installTools(c *ssh.Client, t *task.Task) error {
	if _, err := sshx.Run(c, "command -v apt-get"); err != nil {
		t.Log("非 Debian/Ubuntu 系统，跳过基础工具安装")
		return nil
	}
	t.Log("检测基础工具（git/unzip/zip/curl/wget/rsync/jq/7z 等）…")
	script := `for b in git unzip zip curl wget rsync jq 7z tar gzip xz bzip2; do command -v "$b" >/dev/null 2>&1 || printf '%s ' "$b"; done`
	out, err := sshx.Run(c, script)
	if err != nil {
		return fmt.Errorf("检测基础工具失败：%v", err)
	}
	missing := strings.Fields(strings.TrimSpace(out))
	if len(missing) == 0 {
		t.Log("基础工具齐全，跳过安装")
		return nil
	}
	var pkgs []string
	for _, b := range missing {
		if p, ok := toolPkgs[b]; ok {
			pkgs = append(pkgs, p)
		}
	}
	t.Logf("缺少：%s", strings.Join(missing, "、"))
	cmd := "export DEBIAN_FRONTEND=noninteractive; apt-get update -qq >/dev/null 2>&1; apt-get install -y -q " + strings.Join(pkgs, " ") + " 2>&1 | tail -n 6"
	if out, err := sshx.Run(c, cmd); err != nil {
		return fmt.Errorf("安装基础工具失败：%v（%s）", err, strings.TrimSpace(out))
	}
	t.Logf("已安装：%s", strings.Join(pkgs, "、"))
	return nil
}
