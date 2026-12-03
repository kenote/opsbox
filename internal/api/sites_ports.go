package api

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

// ensureCaddyPorts 确保 opsbox-caddy 容器：
//  1. 挂载了 /opt/opsbox/static（静态站点需要容器内可读）；
//  2. 挂载了各个静态站点自定义的内容目录（如 /home），否则容器里看到的是它自己的空目录；
//  3. 发布了指定端口（80/443 之外需要额外 -p）。
//
// 条件不满足时按现有已发布端口、固定挂载 + 站点目录重建容器，数据卷不变。
func ensureCaddyPorts(cl *ssh.Client, needPort int, siteRoots []string) (string, error) {
	if caddyKind(cl) != "container" {
		return "", nil
	}
	mounts := sshx.RunSoft(cl, "docker inspect opsbox-caddy --format '{{range .Mounts}}{{.Source}} {{end}}' 2>/dev/null")
	portOut := sshx.RunSoft(cl, "docker port opsbox-caddy 2>/dev/null")

	roots := map[string]bool{}
	for _, r := range siteRoots {
		r = strings.TrimSpace(r)
		if r == "" || r == "/" || strings.Contains(r, "..") || r == "/opt/opsbox/static" || strings.HasPrefix(r, "/opt/opsbox/static/") {
			continue
		}
		roots[r] = true
	}

	ports := map[int]bool{80: true, 443: true}
	for _, line := range strings.Split(portOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		last := fields[len(fields)-1]
		if i := strings.LastIndex(last, ":"); i >= 0 {
			if p, err := strconv.Atoi(last[i+1:]); err == nil && p > 0 {
				ports[p] = true
			}
		}
	}
	hasPort := false
	if needPort > 0 {
		ports[needPort] = true
		hasPort = strings.Contains(portOut, ":"+strconv.Itoa(needPort))
	}
	ok := strings.Contains(mounts, "/opt/opsbox/static") && strings.Contains(mounts, "/opt/opsbox/edge ") && strings.Contains(mounts, "/opt/opsbox/logs ") && (needPort <= 0 || hasPort)
	for r := range roots {
		if !strings.Contains(mounts, r+" ") && !strings.HasSuffix(strings.TrimSpace(mounts), r) {
			ok = false
		}
	}
	if ok {
		return "", nil
	}

	list := make([]int, 0, len(ports))
	for p := range ports {
		list = append(list, p)
	}
	sort.Ints(list)
	var pub strings.Builder
	for _, p := range list {
		fmt.Fprintf(&pub, "-p %d:%d ", p, p)
	}
	rootList := make([]string, 0, len(roots))
	for r := range roots {
		rootList = append(rootList, r)
	}
	sort.Strings(rootList)
	var vols strings.Builder
	for _, r := range rootList {
		fmt.Fprintf(&vols, "  -v %s:%s:ro \\\n", r, r)
	}
	cmd := "set -e\n" +
		"mkdir -p /opt/opsbox/static /opt/opsbox/logs " + strings.Join(rootList, " ") + "\n" +
		"docker rm -f opsbox-caddy >/dev/null 2>&1 || true\n" +
		"docker run -d --name opsbox-caddy --restart unless-stopped " + pub.String() + "\\\n" +
		"  -v /opt/opsbox/edge/Caddyfile:/etc/caddy/Caddyfile:ro -v /opt/opsbox/edge/apps:/etc/caddy/apps \\\n" +
		"  -v /opt/opsbox/static:/opt/opsbox/static:ro \\\n" +
		"  -v /opt/opsbox/edge:/etc/caddy/edge:ro \\\n" +
		"  -v /opt/opsbox/logs:/var/log/caddy \\\n" +
		vols.String() +
		"  -v opsbox-caddy-data:/data -v opsbox-caddy-config:/config caddy:2.8\n"
	return sshx.Run(cl, cmd)
}

// sitePortOf 从站点地址里取端口；没有端口返回 0。
func sitePortOf(addr string) int {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		if p, err := strconv.Atoi(addr[i+1:]); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return 0
}

// normalizeCIDR 只接受 IPv4 或 IPv4 CIDR，统一成 /32 或规范网段。
func normalizeCIDR(s string) (string, error) {
	if ip := net.ParseIP(s); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.String() + "/32", nil
		}
		return "", fmt.Errorf("暂只支持 IPv4 来源，例如 1.2.3.4 或 1.2.3.0/24")
	}
	_, n, err := net.ParseCIDR(s)
	if err != nil || n.IP.To4() == nil {
		return "", fmt.Errorf("来源不合法：%s（IPv4 或 CIDR）", s)
	}
	return n.String(), nil
}

// applySiteACL 用 DOCKER-USER 链限制某个发布端口的来源。
// Docker 发布的端口不经过 UFW，只能在 DOCKER-USER 里拦。
// cidrs 为空时只清理规则，端口恢复公网可访问。
func applySiteACL(cl *ssh.Client, port int, cidrs []string) (string, error) {
	if port <= 0 || port == 80 || port == 443 {
		return "", nil
	}
	tag := fmt.Sprintf("opsbox-port-%d", port)
	// 先删掉该端口之前由 OpsBox 写入的规则，保证可重复执行。
	list := sshx.RunSoft(cl, "iptables -S DOCKER-USER 2>/dev/null")
	for _, line := range strings.Split(list, "\n") {
		if !strings.Contains(line, tag) || !strings.HasPrefix(line, "-A ") {
			continue
		}
		drop := strings.Replace(line, "-A ", "-D ", 1)
		if out, err := sshx.Run(cl, "iptables "+drop); err != nil {
			return out, err
		}
	}
	if len(cidrs) == 0 {
		return "", nil
	}
	var sb strings.Builder
	for _, c := range cidrs {
		fmt.Fprintf(&sb, "iptables -I DOCKER-USER -p tcp --dport %d -s %s -m comment --comment %s-allow -j RETURN\n", port, c, tag)
	}
	fmt.Fprintf(&sb, "iptables -A DOCKER-USER -p tcp --dport %d -m comment --comment %s-drop -j DROP\n", port, tag)
	return sshx.Run(cl, sb.String())
}

// blockPort 把某个发布端口在 DOCKER-USER 里整体 DROP（UFW 未放行时使用）。
func blockPort(cl *ssh.Client, port int) (string, error) {
	if port <= 0 || port == 80 || port == 443 {
		return "", nil
	}
	tag := fmt.Sprintf("opsbox-port-%d", port)
	list := sshx.RunSoft(cl, "iptables -S DOCKER-USER 2>/dev/null")
	for _, line := range strings.Split(list, "\n") {
		if !strings.Contains(line, tag) || !strings.HasPrefix(line, "-A ") {
			continue
		}
		if out, err := sshx.Run(cl, "iptables "+strings.Replace(line, "-A ", "-D ", 1)); err != nil {
			return out, err
		}
	}
	return sshx.Run(cl, fmt.Sprintf("iptables -A DOCKER-USER -p tcp --dport %d -m comment --comment %s-drop -j DROP", port, tag))
}
