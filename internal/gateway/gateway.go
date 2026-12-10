// Package gateway 探测并驱动主机上的 Caddy 网关。
// 支持三类：OpsBox 自己起的容器、别人起的 Caddy 容器、systemd 装的 Caddy。
package gateway

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"

	"github.com/kenote/opsbox/internal/sshx"
	"golang.org/x/crypto/ssh"
)

// Info 描述主机上的网关形态。
type Info struct {
	Type       string `json:"type"` // opsbox-docker | docker | systemd | none
	Container  string `json:"container,omitempty"`
	SiteDir    string `json:"siteDir,omitempty"`
	ConfigPath string `json:"configPath,omitempty"`
	Version    string `json:"version,omitempty"`
	Note       string `json:"note,omitempty"`
}

// Available 表示有可用的网关。
func (i Info) Available() bool { return i.Type != "" && i.Type != "none" }

var versionRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+)`)

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func caddyVersionFrom(out string) string {
	if m := versionRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// Detect 识别主机上的 Caddy 网关。
func Detect(c *ssh.Client) Info {
	// 1) OpsBox 自己的容器
	if strings.TrimSpace(sshx.RunSoft(c, `docker inspect -f '{{.State.Status}}' opsbox-caddy 2>/dev/null`)) == "running" {
		ver := caddyVersionFrom(sshx.RunSoft(c, `docker exec opsbox-caddy caddy version 2>/dev/null`))
		return Info{Type: "opsbox-docker", Container: "opsbox-caddy", SiteDir: "/opt/opsbox/edge/apps",
			ConfigPath: "/opt/opsbox/edge/Caddyfile", Version: ver}
	}

	// 2) 其他 Caddy 容器
	ps := sshx.RunSoft(c, `docker ps --format '{{.Names}}|{{.Image}}' 2>/dev/null`)
	for _, line := range strings.Split(ps, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) != 2 {
			continue
		}
		name, image := strings.TrimSpace(parts[0]), strings.ToLower(strings.TrimSpace(parts[1]))
		if name == "" || !strings.Contains(image, "caddy") {
			continue
		}
		info := Info{Type: "docker", Container: name}
		mounts := sshx.RunSoft(c, fmt.Sprintf(`docker inspect -f '{{range .Mounts}}{{.Source}}:{{.Destination}};{{end}}' %s 2>/dev/null`, shellQuote(name)))
		for _, m := range strings.Split(strings.TrimSpace(mounts), ";") {
			kv := strings.SplitN(m, ":", 2)
			if len(kv) != 2 {
				continue
			}
			src, dst := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
			switch dst {
			case "/etc/caddy/apps":
				info.SiteDir = src
			case "/etc/caddy/Caddyfile":
				info.ConfigPath = src
			}
		}
		if info.SiteDir == "" {
			info.Note = "容器没有把 /etc/caddy/apps 挂载到宿主机，无法写入站点文件"
		}
		info.Version = caddyVersionFrom(sshx.RunSoft(c, fmt.Sprintf(`docker exec %s caddy version 2>/dev/null`, shellQuote(name))))
		return info
	}

	// 3) systemd
	if firstLine(sshx.RunSoft(c, `systemctl is-active caddy 2>/dev/null`)) == "active" {
		ver := caddyVersionFrom(sshx.RunSoft(c, `caddy version 2>/dev/null`))
		return Info{Type: "systemd", ConfigPath: "/etc/caddy/Caddyfile", SiteDir: "/etc/caddy/opsbox-apps", Version: ver}
	}
	return Info{Type: "none", Note: "未检测到运行中的 Caddy"}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// writeFile 以 base64 写入远程文件，避免引号/换行转义问题。
func writeFile(c *ssh.Client, path, content string, mode string) error {
	b64 := base64.StdEncoding.EncodeToString([]byte(content))
	script := fmt.Sprintf(`mkdir -p %s && printf %%s %s | base64 -d > %s && chmod %s %s`,
		shellQuote(dirOf(path)), shellQuote(b64), shellQuote(path), mode, shellQuote(path))
	if out, err := sshx.Run(c, script); err != nil {
		return fmt.Errorf("写入 %s 失败: %v %s", path, err, firstLine(out))
	}
	return nil
}

func dirOf(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

// EnsureSite 写入站点文件并 reload；target 是 localhost 端口。
func EnsureSite(c *ssh.Client, info Info, domain, target string) error {
	site := fmt.Sprintf("%s {\n\treverse_proxy %s\n}\n", domain, target)
	switch info.Type {
	case "opsbox-docker", "docker":
		dir := info.SiteDir
		if dir == "" {
			return fmt.Errorf("网关容器 %s 没有可写的站点目录", info.Container)
		}
		// docker 容器的站点目录映射到容器内同名路径
		if err := writeFile(c, dir+"/"+domain+".caddy", site, "644"); err != nil {
			return err
		}
		cfg := info.ConfigPath
		if cfg == "" {
			cfg = "/etc/caddy/Caddyfile"
		}
		// 容器内配置路径恒为 /etc/caddy/Caddyfile（宿主机路径不能直接给容器用）
		innerCfg := "/etc/caddy/Caddyfile"
		if out, err := sshx.Run(c, fmt.Sprintf(`docker exec %s caddy reload --config %s`, shellQuote(info.Container), shellQuote(innerCfg))); err != nil {
			return fmt.Errorf("reload Caddy 失败: %v %s", err, firstLine(out))
		}
		return nil
	case "systemd":
		cfg := info.ConfigPath
		if cfg == "" {
			cfg = "/etc/caddy/Caddyfile"
		}
		dir := info.SiteDir
		if dir == "" {
			dir = "/etc/caddy/opsbox-apps"
		}
		importLine := "import " + dir + "/*.caddy"
		if strings.TrimSpace(sshx.RunSoft(c, fmt.Sprintf(`grep -qF %s %s && echo yes`, shellQuote(importLine), shellQuote(cfg)))) != "yes" {
			if out, err := sshx.Run(c, fmt.Sprintf(`cp -a %s %s.opsbox.bak && printf '\n# opsbox managed sites\n%s\n' >> %s`, shellQuote(cfg), shellQuote(cfg), importLine, shellQuote(cfg))); err != nil {
				return fmt.Errorf("写入 import 失败: %v %s", err, firstLine(out))
			}
		}
		if err := writeFile(c, dir+"/"+domain+".caddy", site, "644"); err != nil {
			return err
		}
		if out, err := sshx.Run(c, `systemctl reload caddy`); err != nil {
			if out2, err2 := sshx.Run(c, fmt.Sprintf(`caddy reload --config %s`, shellQuote(cfg))); err2 != nil {
				return fmt.Errorf("reload Caddy 失败: %v %s / %s", err, firstLine(out), firstLine(out2))
			}
		}
		return nil
	default:
		return fmt.Errorf("未检测到可用的 Caddy 网关")
	}
}

// RemoveSite 删除站点文件并 reload；用于解除域名绑定。
func RemoveSite(c *ssh.Client, info Info, domain string) error {
	switch info.Type {
	case "opsbox-docker", "docker":
		dir := info.SiteDir
		if dir == "" {
			return fmt.Errorf("网关容器 %s 没有可写的站点目录", info.Container)
		}
		sshx.RunSoft(c, fmt.Sprintf(`rm -f %s`, shellQuote(dir+"/"+domain+".caddy")))
		if out, err := sshx.Run(c, fmt.Sprintf(`docker exec %s caddy reload --config /etc/caddy/Caddyfile`, shellQuote(info.Container))); err != nil {
			return fmt.Errorf("reload Caddy 失败: %v %s", err, firstLine(out))
		}
		return nil
	case "systemd":
		dir := info.SiteDir
		if dir == "" {
			dir = "/etc/caddy/opsbox-apps"
		}
		sshx.RunSoft(c, fmt.Sprintf(`rm -f %s`, shellQuote(dir+"/"+domain+".caddy")))
		if out, err := sshx.Run(c, `systemctl reload caddy`); err != nil {
			if out2, err2 := sshx.Run(c, `caddy reload --config /etc/caddy/Caddyfile`); err2 != nil {
				return fmt.Errorf("reload Caddy 失败: %v %s / %s", err, firstLine(out), firstLine(out2))
			}
		}
		return nil
	default:
		return fmt.Errorf("未检测到可用的 Caddy 网关")
	}
}
