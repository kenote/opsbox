package packages

import (
	"strconv"
	"strings"
)

// frpcProxy 是 frpc.toml 中的一个 [[proxies]]（支持 TCP / UDP）。
type frpcProxy struct {
	Name       string
	ProxyType  string
	LocalIP    string
	LocalPort  int
	RemotePort int
}

// FRPCProxies 把主代理（proxy_name/local_ip/local_port/remote_port）与
// extra_proxies（每行「名称 本机端口 远程端口」或「名称 本地IP 本机端口 远程端口」）
// 渲染为 frpc.toml 的 [[proxies]] 段；多行结果按 compose 模板里的缩进对齐后续行。
func (c RenderCtx) FRPCProxies() string {
	blocks := c.frpcProxyBlocks()
	lines := make([]string, 0, len(blocks))
	for _, b := range blocks {
		lines = append(lines, b...)
	}
	return strings.Join(lines, "\n        ")
}

func (c RenderCtx) frpcProxyBlocks() [][]string {
	var out [][]string
	add := func(p frpcProxy) {
		if p.ProxyType != "udp" {
			p.ProxyType = "tcp"
		}
		out = append(out, []string{
			"[[proxies]]",
			`name = "` + p.Name + `"`,
			`type = "` + p.ProxyType + `"`,
			`localIP = "` + p.LocalIP + `"`,
			"localPort = " + strconv.Itoa(p.LocalPort),
			"remotePort = " + strconv.Itoa(p.RemotePort),
		})
	}
	if strings.TrimSpace(c.Params["local_port"]) != "" && strings.TrimSpace(c.Params["remote_port"]) != "" {
		name := strings.TrimSpace(c.Params["proxy_name"])
		if name == "" {
			name = "web"
		}
		localIP := strings.TrimSpace(c.Params["local_ip"])
		if localIP == "" {
			localIP = "127.0.0.1"
		}
		if lp, err := strconv.Atoi(strings.TrimSpace(c.Params["local_port"])); err == nil {
			if rp, err := strconv.Atoi(strings.TrimSpace(c.Params["remote_port"])); err == nil {
				if validFRPCPort(lp) && validFRPCPort(rp) {
					add(frpcProxy{Name: name, ProxyType: frpcProxyType(c.Params["proxy_type"]), LocalIP: localIP, LocalPort: lp, RemotePort: rp})
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, b := range out {
		seen[b[1]] = true
	}
	for _, line := range strings.Split(strings.ReplaceAll(c.Params["extra_proxies"], ";", "\n"), "\n") {
		f := strings.Fields(line)
		var p frpcProxy
		switch len(f) {
		case 3:
			p = frpcProxy{Name: f[0], ProxyType: "tcp", LocalIP: "127.0.0.1"}
			p.LocalPort, _ = strconv.Atoi(f[1])
			p.RemotePort, _ = strconv.Atoi(f[2])
		case 4:
			p = frpcProxy{Name: f[0], ProxyType: "tcp", LocalIP: f[1]}
			p.LocalPort, _ = strconv.Atoi(f[2])
			p.RemotePort, _ = strconv.Atoi(f[3])
		case 5:
			p = frpcProxy{Name: f[0], ProxyType: frpcProxyType(f[4]), LocalIP: f[1]}
			p.LocalPort, _ = strconv.Atoi(f[2])
			p.RemotePort, _ = strconv.Atoi(f[3])
		default:
			continue
		}
		if p.Name == "" || p.LocalIP == "" || !validFRPCPort(p.LocalPort) || !validFRPCPort(p.RemotePort) {
			continue
		}
		if seen[`name = "`+p.Name+`"`] {
			continue
		}
		seen[`name = "`+p.Name+`"`] = true
		add(p)
	}
	return out
}

func validFRPCPort(p int) bool { return p > 0 && p < 65536 }

func frpcProxyType(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), "udp") {
		return "udp"
	}
	return "tcp"
}
