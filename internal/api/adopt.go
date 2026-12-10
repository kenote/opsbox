package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kenote/opsbox/internal/gateway"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"
)

// ---------- 扫描 ----------

type adoptContainer struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Ports   string `json:"ports"`
	Project string `json:"project"`
	Managed bool   `json:"managed"`
	Caddy   bool   `json:"caddy"`
}

type adoptScanResult struct {
	Docker     bool             `json:"docker"`
	DockerVer  string           `json:"dockerVersion"`
	Containers []adoptContainer `json:"containers"`
	Projects   []adoptProject   `json:"projects"`
	Units      []string         `json:"units"`
	Gateway    gateway.Info     `json:"gateway"`
}

type adoptProject struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ConfigFile string `json:"configFile"`
	WorkingDir string `json:"workingDir"`
}

var systemUnits = map[string]bool{
	"systemd-journald.service": true, "systemd-udevd.service": true, "systemd-logind.service": true,
	"systemd-networkd.service": true, "systemd-resolved.service": true, "systemd-timesyncd.service": true,
	"dbus.service": true, "ssh.service": true, "sshd.service": true, "cron.service": true,
	"rsyslog.service": true, "polkit.service": true, "snapd.service": true, "docker.service": true,
	"containerd.service": true, "unattended-upgrades.service": true, "networkd-dispatcher.service": true,
}

func (s *Server) adoptScan(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	h, err := s.Store.GetHost(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	target, err := s.target(r.Context(), h, r.URL.Query().Get("passphrase"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
		return
	}
	defer c.Close()

	out := adoptScanResult{Containers: []adoptContainer{}, Projects: []adoptProject{}, Units: []string{}}
	ver := strings.TrimSpace(sshx.RunSoft(c, `docker version --format '{{.Server.Version}}' 2>/dev/null`))
	if ver != "" {
		out.Docker = true
		out.DockerVer = ver
		if lsJSON := strings.TrimSpace(sshx.RunSoft(c, `docker compose ls --format json 2>/dev/null`)); strings.HasPrefix(lsJSON, "[") {
			var arr []struct {
				Name        string `json:"Name"`
				Status      string `json:"Status"`
				ConfigFiles string `json:"ConfigFiles"`
			}
			if json.Unmarshal([]byte(lsJSON), &arr) == nil {
				for _, p := range arr {
					cf := strings.TrimSpace(strings.Split(p.ConfigFiles, ",")[0])
					if cf == "" {
						continue
					}
					if strings.HasPrefix(filepath.Dir(cf), "/opt/opsbox/apps/") {
						continue
					}
					out.Projects = append(out.Projects, adoptProject{
						Name: p.Name, Status: p.Status, ConfigFile: cf, WorkingDir: filepath.Dir(cf),
					})
				}
			}
		}
		ps := sshx.RunSoft(c, `docker ps -a --format '{{.Names}}\t{{.Image}}\t{{.State}}\t{{.Ports}}\t{{.Label "com.docker.compose.project"}}\t{{.Label "opsbox.managed"}}' 2>/dev/null`)
		for _, line := range strings.Split(ps, "\n") {
			f := strings.Split(line, "\t")
			if len(f) < 4 || strings.TrimSpace(f[0]) == "" {
				continue
			}
			ac := adoptContainer{
				Name:    strings.TrimSpace(f[0]),
				Image:   strings.TrimSpace(f[1]),
				State:   strings.TrimSpace(f[2]),
				Ports:   strings.TrimSpace(f[3]),
				Managed: len(f) > 5 && strings.TrimSpace(f[5]) == "true",
			}
			if len(f) > 4 {
				ac.Project = strings.TrimSpace(f[4])
			}
			ac.Caddy = strings.Contains(strings.ToLower(ac.Image), "caddy") || strings.HasPrefix(ac.Name, "caddy")
			out.Containers = append(out.Containers, ac)
		}
	}
	units := sshx.RunSoft(c, `systemctl list-units --type=service --state=running --no-legend --plain 2>/dev/null | awk '{print $1}'`)
	for _, u := range strings.Split(units, "\n") {
		u = strings.TrimSpace(u)
		if u == "" || systemUnits[u] || strings.HasPrefix(u, "systemd-") || strings.HasSuffix(u, "@.service") {
			continue
		}
		out.Units = append(out.Units, u)
	}
	out.Gateway = gateway.Detect(c)
	managedNames := s.managedContainerNames(r.Context(), hostID)
	for i := range out.Containers {
		if managedNames[out.Containers[i].Name] {
			out.Containers[i].Managed = true
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- 预览 ----------

type dockerInspect struct {
	Name  string `json:"Name"`
	State struct {
		Status  string `json:"Status"`
		Running bool   `json:"Running"`
	} `json:"State"`
	Config struct {
		Image        string            `json:"Image"`
		Cmd          []string          `json:"Cmd"`
		Entrypoint   []string          `json:"Entrypoint"`
		Env          []string          `json:"Env"`
		Labels       map[string]string `json:"Labels"`
		ExposedPorts map[string]any    `json:"ExposedPorts"`
	} `json:"Config"`
	HostConfig struct {
		Binds        []string `json:"Binds"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		NetworkMode string `json:"NetworkMode"`
		PidMode     string `json:"PidMode"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		Mode        string `json:"Mode"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
}

type composeService struct {
	Image         string            `yaml:"image"`
	ContainerName string            `yaml:"container_name"`
	Restart       string            `yaml:"restart,omitempty"`
	Command       []string          `yaml:"command,omitempty"`
	Entrypoint    []string          `yaml:"entrypoint,omitempty"`
	Environment   []string          `yaml:"environment,omitempty"`
	Ports         []string          `yaml:"ports,omitempty"`
	Volumes       []string          `yaml:"volumes,omitempty"`
	Labels        map[string]string `yaml:"labels,omitempty"`
	NetworkMode   string            `yaml:"network_mode,omitempty"`
	Pid           string            `yaml:"pid,omitempty"`
	Networks      []string          `yaml:"networks,omitempty"`
}

type composeFile struct {
	Services map[string]*composeService `yaml:"services"`
	Networks map[string]composeNetwork  `yaml:"networks,omitempty"`
}

type composeNetwork struct {
	External bool `yaml:"external"`
}

var secretKeyRe = regexp.MustCompile(`(?i)(PASS|PWD|TOKEN|SECRET|KEY|CREDENTIAL|AUTH|PRIVATE|API)`)
var invalidSvcRe = regexp.MustCompile(`[^a-z0-9_-]+`)
var composeNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func sanitizeService(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = invalidSvcRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		s = "adopted"
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func inspectJSON(c *ssh.Client, name string) (string, error) {
	out, err := sshx.Run(c, fmt.Sprintf(`docker inspect %s 2>/dev/null`, shellQuoteAdopt(name)))
	if err != nil || strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取容器信息失败：%s", firstLineAdopt(out))
	}
	return out, nil
}

func shellQuoteAdopt(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func firstLineAdopt(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func dirOfAdopt(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

func writeRemoteFile(c *ssh.Client, path, content, mode string) error {
	b64 := base64.StdEncoding.EncodeToString([]byte(content))
	script := fmt.Sprintf(`mkdir -p %s && printf %%s %s | base64 -d > %s && chmod %s %s`,
		shellQuoteAdopt(dirOfAdopt(path)), shellQuoteAdopt(b64), shellQuoteAdopt(path), mode, shellQuoteAdopt(path))
	if out, err := sshx.Run(c, script); err != nil {
		return fmt.Errorf("写入 %s 失败：%v %s", path, err, firstLineAdopt(out))
	}
	return nil
}

// buildCompose 从 docker inspect 生成 compose 配置；masked 时把疑似密钥的值替换为 ***。
func buildCompose(raw, serviceName string, masked bool) (*composeFile, *dockerInspect, []string, error) {
	var arr []dockerInspect
	if err := json.Unmarshal([]byte(raw), &arr); err != nil || len(arr) == 0 {
		return nil, nil, nil, fmt.Errorf("解析容器信息失败")
	}
	d := arr[0]
	svc := &composeService{
		Image:         d.Config.Image,
		ContainerName: strings.TrimPrefix(d.Name, "/"),
		Ports:         []string{},
		Volumes:       []string{},
		Labels:        map[string]string{},
	}
	switch d.HostConfig.RestartPolicy.Name {
	case "always", "unless-stopped":
		svc.Restart = d.HostConfig.RestartPolicy.Name
	case "on-failure":
		if d.HostConfig.RestartPolicy.MaximumRetryCount > 0 {
			svc.Restart = fmt.Sprintf("on-failure:%d", d.HostConfig.RestartPolicy.MaximumRetryCount)
		} else {
			svc.Restart = "on-failure"
		}
	default:
		svc.Restart = "no"
	}
	if len(d.Config.Entrypoint) > 0 {
		svc.Entrypoint = d.Config.Entrypoint
	}
	if len(d.Config.Cmd) > 0 {
		svc.Command = d.Config.Cmd
	}
	var warnings []string
	hasSecret := false
	for _, kv := range d.Config.Env {
		parts := strings.SplitN(kv, "=", 2)
		val := ""
		if len(parts) == 2 {
			val = parts[1]
		}
		if masked && secretKeyRe.MatchString(parts[0]) && val != "" {
			hasSecret = true
			val = "***"
		}
		svc.Environment = append(svc.Environment, parts[0]+"="+val)
	}
	if hasSecret {
		warnings = append(warnings, "环境变量里包含疑似密钥，接管后会写入 0600 的 compose 文件")
	}

	if d.HostConfig.PidMode != "" {
		svc.Pid = d.HostConfig.PidMode
	}
	mode := d.HostConfig.NetworkMode
	networkMode := ""
	networks := map[string]composeNetwork{}
	switch {
	case mode == "host":
		networkMode = "host"
	case mode == "none":
		networkMode = "none"
	case strings.HasPrefix(mode, "container:"):
		networkMode = mode
	case mode == "" || mode == "bridge" || mode == "default":
		// 默认桥接，保留 ports
	default:
		networks[mode] = composeNetwork{External: true}
		svc.Networks = []string{mode}
		warnings = append(warnings, "使用了自定义网络 "+mode+"，按 external 处理，需确保网络已存在")
	}
	if networkMode != "" {
		svc.NetworkMode = networkMode
	}
	if networkMode == "" || networkMode == "none" {
		keys := make([]string, 0, len(d.HostConfig.PortBindings))
		for k := range d.HostConfig.PortBindings {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			for _, b := range d.HostConfig.PortBindings[k] {
				if b.HostPort == "" {
					continue
				}
				if b.HostIP != "" && b.HostIP != "0.0.0.0" && b.HostIP != "::" {
					svc.Ports = append(svc.Ports, fmt.Sprintf("%s:%s:%s", b.HostIP, b.HostPort, k))
				} else {
					svc.Ports = append(svc.Ports, fmt.Sprintf("%s:%s", b.HostPort, k))
				}
			}
		}
		if len(svc.Ports) == 0 {
			for k := range d.Config.ExposedPorts {
				svc.Ports = append(svc.Ports, k)
			}
			sort.Strings(svc.Ports)
		}
	}

	for _, m := range d.Mounts {
		switch m.Type {
		case "volume":
			if m.Name != "" {
				svc.Volumes = append(svc.Volumes, m.Name+":"+m.Destination)
			}
		case "bind":
			vol := m.Source + ":" + m.Destination
			if !m.RW || strings.Contains(m.Mode, "ro") {
				vol += ":ro"
			}
			svc.Volumes = append(svc.Volumes, vol)
		}
	}

	for k, v := range d.Config.Labels {
		if strings.HasPrefix(k, "com.docker.") || strings.HasPrefix(k, "opsbox.") {
			continue
		}
		svc.Labels[k] = v
	}
	svc.Labels["opsbox.managed"] = "true"
	svc.Labels["opsbox.adopted.from"] = svc.ContainerName
	if d.HostConfig.RestartPolicy.Name == "" || d.HostConfig.RestartPolicy.Name == "no" {
		warnings = append(warnings, "原容器没有自动重启策略，接管后 restart: no")
	}
	if len(svc.Volumes) > 0 {
		warnings = append(warnings, fmt.Sprintf("将沿用 %d 个挂载（数据不变）", len(svc.Volumes)))
	}

	out := &composeFile{Services: map[string]*composeService{serviceName: svc}}
	if len(networks) > 0 {
		out.Networks = networks
	}
	return out, &d, warnings, nil
}

func composeYAML(cf *composeFile) (string, error) {
	b, err := yaml.Marshal(cf)
	if err != nil {
		return "", err
	}
	return "# adopted by OpsBox; 原容器配置已备份到同主机 /opt/opsbox/adopt/\n" + string(b), nil
}

func publishedPort(d *dockerInspect) int {
	keys := make([]string, 0, len(d.HostConfig.PortBindings))
	for k := range d.HostConfig.PortBindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, b := range d.HostConfig.PortBindings[k] {
			if p := b.HostPort; p != "" {
				var n int
				fmt.Sscanf(p, "%d", &n)
				if n > 0 {
					return n
				}
			}
		}
	}
	return 0
}

// managedContainerNames 汇总该主机上已由 OpsBox 部署的容器名。
func (s *Server) managedContainerNames(ctx context.Context, hostID string) map[string]bool {
	out := map[string]bool{}
	deps, err := s.Store.ListDeployments(ctx, hostID)
	if err != nil {
		return out
	}
	for _, d := range deps {
		if strings.HasPrefix(d.Pkg, "adopted:") {
			var arr []dockerInspect
			if d.Meta != "" && json.Unmarshal([]byte(d.Meta), &arr) == nil && len(arr) > 0 {
				out[strings.TrimPrefix(arr[0].Name, "/")] = true
			}
			continue
		}
		if p, err := packages.Get(d.Pkg); err == nil && p != nil && p.Container != "" {
			out[p.Container] = true
		}
	}
	return out
}

func (s *Server) adoptPreview(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	name := strings.TrimSpace(r.URL.Query().Get("container"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "缺少 container 参数")
		return
	}
	h, err := s.Store.GetHost(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	target, err := s.target(r.Context(), h, r.URL.Query().Get("passphrase"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
		return
	}
	defer c.Close()
	raw, err := inspectJSON(c, name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	svcName := sanitizeService(strings.TrimPrefix(name, "/"))
	real, _, warnings, err := buildCompose(raw, svcName, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	masked, d, _, _ := buildCompose(raw, svcName, true)
	maskedYAML, _ := composeYAML(masked)
	if d == nil {
		d = &dockerInspect{}
	}
	composeStr, _ := composeYAML(real)
	_ = composeStr
	writeJSON(w, http.StatusOK, map[string]any{
		"container":   strings.TrimPrefix(d.Name, "/"),
		"service":     svcName,
		"image":       d.Config.Image,
		"state":       d.State.Status,
		"suggestPort": publishedPort(d),
		"ports":       real.Services[svcName].Ports,
		"volumes":     real.Services[svcName].Volumes,
		"envKeys":     len(real.Services[svcName].Environment),
		"compose":     maskedYAML,
		"warnings":    warnings,
	})
}

// ---------- 执行接管 ----------

// adoptProject 登记已有的 compose 项目：不删容器、不改配置，只作为应用纳入管理。
func (s *Server) adoptProject(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var req struct {
		Project    string `json:"project"`
		Name       string `json:"name"`
		ConfigFile string `json:"configFile"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" || !composeNameRe.MatchString(req.Project) {
		writeErr(w, http.StatusBadRequest, "项目名不合法")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = req.Project
	}
	h, err := s.Store.GetHost(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	deps, _ := s.Store.ListDeployments(r.Context(), hostID)
	for _, d := range deps {
		if d.Pkg == "project:"+req.Project {
			writeErr(w, http.StatusConflict, "该项目已纳入管理")
			return
		}
	}
	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
		return
	}
	defer c.Close()

	lsJSON := strings.TrimSpace(sshx.RunSoft(c, `docker compose ls --format json 2>/dev/null`))
	var cfg string
	var arr []struct {
		Name        string `json:"Name"`
		ConfigFiles string `json:"ConfigFiles"`
	}
	if json.Unmarshal([]byte(lsJSON), &arr) == nil {
		for _, p := range arr {
			if p.Name == req.Project {
				cfg = strings.TrimSpace(strings.Split(p.ConfigFiles, ",")[0])
				break
			}
		}
	}
	if cfg == "" {
		writeErr(w, http.StatusNotFound, "项目不存在，请重新扫描")
		return
	}
	dir := filepath.Dir(cfg)
	warn := ""
	entry, aerr := upsertProjectEntry(c, req.Project, cfg)
	m := projectMetaFromEntry(entry)
	if aerr != nil {
		warn = "项目配置写入 " + projectRegistryPath + " 失败（不影响接管）：" + aerr.Error()
		m = projectMeta{Project: req.Project, ConfigFile: cfg, SourceDir: dir, ArchiveDir: projectRegistryPath}
	}
	dep := &store.Deployment{
		HostID: hostID, Pkg: "project:" + req.Project, PkgTitle: name,
		Version: "", Domain: "", Port: 0, Dir: dir,
		Status: "running", Kind: "project", Meta: encodeProjectMeta(m),
	}
	if err := s.Store.CreateDeployment(r.Context(), dep); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "deploy.adopt.project", "deployment", dep.ID, "接管 compose 项目 "+req.Project, "ok", 0)
	resp := map[string]any{"deployment": dep}
	if warn != "" {
		resp["warning"] = warn
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) adoptContainer(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var req struct {
		Container  string `json:"container"`
		Name       string `json:"name"`
		Domain     string `json:"domain"`
		Port       int    `json:"port"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Container = strings.TrimPrefix(strings.TrimSpace(req.Container), "/")
	if req.Container == "" {
		writeErr(w, http.StatusBadRequest, "缺少 container")
		return
	}
	if req.Container == "opsbox-caddy" {
		writeErr(w, http.StatusBadRequest, "OpsBox 网关容器不需要接管")
		return
	}
	h, err := s.Store.GetHost(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
		return
	}
	defer c.Close()

	raw, err := inspectJSON(c, req.Container)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var arr []dockerInspect
	_ = json.Unmarshal([]byte(raw), &arr)
	managed := false
	if len(arr) > 0 {
		managed = arr[0].Config.Labels["opsbox.managed"] == "true"
	}
	if !managed && s.managedContainerNames(r.Context(), hostID)[req.Container] {
		managed = true
	}
	if managed {
		writeErr(w, http.StatusBadRequest, "该容器已由 OpsBox 管理")
		return
	}
	svc := sanitizeService(req.Name)
	real, d, warnings, err := buildCompose(raw, svc, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if d == nil {
		writeErr(w, http.StatusBadRequest, "解析容器信息失败")
		return
	}
	composeStr, err := composeYAML(real)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	port := req.Port
	if port <= 0 {
		port = publishedPort(d)
	}
	appDir := "/opt/opsbox/apps/" + svc
	backupDir := "/opt/opsbox/adopt/" + svc
	if out, err := sshx.Run(c, fmt.Sprintf(`mkdir -p %s %s`, shellQuoteAdopt(backupDir), shellQuoteAdopt(appDir))); err != nil {
		writeErr(w, http.StatusBadGateway, "创建目录失败："+firstLineAdopt(out))
		return
	}
	if err := writeRemoteFile(c, backupDir+"/inspect.json", raw, "600"); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := writeRemoteFile(c, appDir+"/compose.yaml", composeStr, "600"); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	// 停掉旧容器并交给 compose
	script := fmt.Sprintf(`set -e
docker rm -f %s >/dev/null 2>&1 || true
cd %s && docker compose up -d --remove-orphans`, shellQuoteAdopt(req.Container), shellQuoteAdopt(appDir))
	if out, err := sshx.Run(c, script); err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("重建容器失败：%v %s（原配置已备份到 %s/inspect.json）", err, firstLineAdopt(out), backupDir))
		return
	}
	// 等容器 running
	deadline := time.Now().Add(40 * time.Second)
	state := ""
	for time.Now().Before(deadline) {
		state = strings.TrimSpace(sshx.RunSoft(c, fmt.Sprintf(`docker inspect -f '{{.State.Status}}' %s 2>/dev/null`, shellQuoteAdopt(req.Container))))
		if state == "running" {
			break
		}
		time.Sleep(time.Second)
	}
	if state != "running" {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("容器未进入 running（当前 %s），请检查 %s/compose.yaml", state, appDir))
		return
	}
	// 域名接入（失败不阻断接管）
	var siteWarn string
	if req.Domain = strings.TrimSpace(req.Domain); req.Domain != "" && port > 0 {
		info := gateway.Detect(c)
		if info.Available() {
			if err := gateway.EnsureSite(c, info, req.Domain, fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
				siteWarn = "站点写入失败：" + err.Error()
			}
		} else {
			siteWarn = "未检测到 Caddy 网关，域名暂未接入"
		}
	}
	ver := d.Config.Image
	if i := strings.LastIndex(ver, ":"); i >= 0 {
		ver = ver[i+1:]
	}
	dep := &store.Deployment{
		HostID: hostID, Pkg: "adopted:" + svc, PkgTitle: req.Container,
		Version: ver, Domain: req.Domain, Port: port, Dir: appDir,
		Status: "running", Kind: "adopted", Meta: raw,
	}
	if err := s.Store.CreateDeployment(r.Context(), dep); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "deploy.adopt", "deployment", dep.ID, fmt.Sprintf("接管容器 %s → %s", req.Container, svc), "ok", 0)
	resp := map[string]any{"deployment": dep, "warnings": warnings}
	if siteWarn != "" {
		resp["siteWarning"] = siteWarn
	}
	writeJSON(w, http.StatusOK, resp)
}
