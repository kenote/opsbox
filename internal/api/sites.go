package api

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

const siteDir = "/opt/opsbox/edge/apps"

const siteListCmd = "for f in " + siteDir + "/*.caddy; do [ -f \"$f\" ] || continue; echo \"=== $f\"; cat \"$f\"; done 2>/dev/null"

var (
	siteDomainRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$`)
	siteUpRe     = regexp.MustCompile(`^[A-Za-z0-9_.:\[\]-]+:\d{1,5}$`)
	siteUpBody   = regexp.MustCompile(`(?m)^\s*reverse_proxy\s+(\S+)`)
	siteRootRe   = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	sitePortRe   = regexp.MustCompile(`^\d{1,5}$`)
	siteFileRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	siteAllowRe  = regexp.MustCompile(`(?m)^#\s*opsbox-allow:\s*(.+)$`)
	siteRootBody = regexp.MustCompile(`(?m)^\s*root\s+\*\s+(\S+)`)
	maxSizeRe    = regexp.MustCompile(`max_size\s+([^\s}]+)`)
	maxBodyRe    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)?$`)
)

type siteRule struct {
	Name     string   `json:"name"`
	Domain   string   `json:"domain"`
	Type     string   `json:"type"`
	Upstream string   `json:"upstream"`
	Root     string   `json:"root"`
	Allowed  []string `json:"allowed,omitempty"`
	Browse   bool     `json:"browse,omitempty"`
	Encode   bool     `json:"encode,omitempty"`
	MaxBody  string   `json:"maxBody,omitempty"`
	Stream   bool     `json:"stream,omitempty"`
	Extra    string   `json:"extra,omitempty"`
	File     string   `json:"file"`
}

func siteName(domain string) string { return strings.ToLower(domain) }

// siteKey 把站点地址变成安全的文件名/目录名：域名原样，IP:端口把冒号换成下划线。
func siteKey(addr string) string {
	a := strings.ToLower(strings.TrimSpace(addr))
	a = strings.ReplaceAll(a, ":", "_")
	a = strings.ReplaceAll(a, "[", "")
	a = strings.ReplaceAll(a, "]", "")
	return a
}

// normalizeSiteAddr 校验并规范化站点地址，支持：
//
//	ops.example.com            → 域名，Caddy 自动 HTTPS（443）
//	ops.example.com:8080       → 域名 + 指定端口（明文 HTTP）
//	203.0.113.10:8080       → IP + 端口（明文 HTTP，IP 必须带端口）
//	:8080                      → 所有网卡的 8080（明文 HTTP）
func normalizeSiteAddr(raw string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(raw))
	a = strings.TrimPrefix(a, "http://")
	a = strings.TrimPrefix(a, "https://")
	a = strings.TrimSuffix(a, "/")
	if a == "" {
		return "", fmt.Errorf("请填写域名或 IP:端口")
	}
	host, port := a, ""
	if i := strings.LastIndex(a, ":"); i >= 0 {
		host, port = a[:i], a[i+1:]
		if !sitePortRe.MatchString(port) {
			return "", fmt.Errorf("端口不合法，例如 8080")
		}
		n, _ := strconv.Atoi(port)
		if n < 1 || n > 65535 {
			return "", fmt.Errorf("端口需在 1-65535 之间")
		}
	}
	if host == "" {
		if port == "" {
			return "", fmt.Errorf("请填写域名或 IP:端口")
		}
		return ":" + port, nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if port == "" {
			return "", fmt.Errorf("IP 站点需要带端口，例如 203.0.113.10:8080（IP 无法自动签发 HTTPS 证书）")
		}
		return host + ":" + port, nil
	}
	if !siteDomainRe.MatchString(host) {
		return "", fmt.Errorf("域名不合法，例如 ops.example.com 或 203.0.113.10:8080")
	}
	if port != "" {
		return host + ":" + port, nil
	}
	return host, nil
}

// siteAddr 给带端口的地址显式加 http://，否则 Caddy 会按 HTTPS 处理并返回 400。
func siteAddr(addr string) string {
	if strings.Contains(addr, ":") {
		return "http://" + addr
	}
	return addr
}

func allowComment(allowed []string) string {
	if len(allowed) == 0 {
		return ""
	}
	return "# opsbox-allow: " + strings.Join(allowed, ",") + "\n"
}

func siteLogFile(domain string) string { return "/var/log/caddy/" + siteKey(domain) + ".log" }

// logBlock 为站点开启访问日志，按站点写入 /var/log/caddy/<key>.log。
func logBlock(domain string) string {
	return "\tlog {\n\t\toutput file " + siteLogFile(domain) + " {\n\t\t\troll_size 5MiB\n\t\t\troll_keep 3\n\t\t}\n\t}\n"
}

// siteOpts 是站点级的高级选项（压缩、请求体上限、SSE、附加指令）。
type siteOpts struct {
	Encode  bool
	MaxBody string
	Stream  bool
	Extra   string
}

func extraBlock(extra string) string {
	if strings.TrimSpace(extra) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\t# opsbox-extra-begin\n")
	for _, line := range strings.Split(strings.TrimRight(extra, "\n"), "\n") {
		b.WriteString("\t" + line + "\n")
	}
	b.WriteString("\t# opsbox-extra-end\n")
	return b.String()
}

func renderSite(domain, upstream string, allowed []string, o siteOpts) string {
	var b strings.Builder
	b.WriteString("# managed by OpsBox\n")
	b.WriteString(allowComment(allowed))
	b.WriteString(siteAddr(domain) + " {\n")
	if o.Stream {
		b.WriteString("\treverse_proxy " + upstream + " {\n")
		b.WriteString("\t\tflush_interval -1\n")
		b.WriteString("\t\ttransport http {\n\t\t\tread_timeout 1h\n\t\t\twrite_timeout 1h\n\t\t}\n")
		b.WriteString("\t}\n")
	} else {
		b.WriteString("\treverse_proxy " + upstream + "\n")
	}
	if o.Encode {
		b.WriteString("\tencode zstd gzip\n")
	}
	if o.MaxBody != "" {
		b.WriteString("\trequest_body {\n\t\tmax_size " + o.MaxBody + "\n\t}\n")
	}
	b.WriteString(extraBlock(o.Extra))
	b.WriteString(logBlock(domain))
	b.WriteString("}\n")
	return b.String()
}

// staticRoot 是静态站点的默认内容目录。
func staticRoot(domain string) string { return "/opt/opsbox/static/" + siteKey(domain) }

// renderStaticSite 生成由 Caddy file_server 直接托管静态文件的站点。
func renderStaticSite(domain, root string, allowed []string, browse bool, browseTpl string, o siteOpts) string {
	fs := "file_server"
	if browse {
		// 勾选「允许浏览目录」时：优先输出文件列表（索引名换成不会存在的文件），
		// 并使用按站点生成的模板让文件在新窗口打开、显示完整路径；HTML 以纯文本展示。
		fs = "file_server {\n\t\tbrowse " + browseTpl + "\n\t\tindex opsbox-no-index\n\t\thide .DS_Store\n\t}"
	}
	htmlType := "text/html; charset=utf-8"
	if browse {
		// 浏览目录模式下，HTML 以纯文本展示（方便查看/复制源码）。
		htmlType = "text/plain; charset=utf-8"
	}
	enc := "encode gzip\n"
	if o.Encode {
		enc = "encode zstd gzip\n"
	}
	maxBody := ""
	if o.MaxBody != "" {
		maxBody = "\trequest_body {\n\t\tmax_size " + o.MaxBody + "\n\t}\n"
	}
	return "# managed by OpsBox (static)\n" + allowComment(allowed) + siteAddr(domain) + " {\n\troot * " + root + "\n\t" + fs + "\n\t@html path *.html *.htm\n\theader @html Content-Type \"" + htmlType + "\"\n\t" + enc + maxBody + extraBlock(o.Extra) + logBlock(domain) + "}\n"
}

func parseSiteFiles(out string) []siteRule {
	sites := []siteRule{}
	var cur *siteRule
	var body strings.Builder
	flush := func() {
		if cur == nil {
			return
		}
		content := body.String()
		cur.Domain = ""
		for _, line := range strings.Split(content, "\n") {
			l := strings.TrimSpace(line)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			if i := strings.Index(l, "{"); i > 0 {
				d := strings.TrimSpace(l[:i])
				d = strings.TrimPrefix(d, "http://")
				d = strings.TrimPrefix(d, "https://")
				cur.Domain = d
				cur.Name = siteKey(d)
				break
			}
		}
		cur.Type = "proxy"
		if m := siteUpBody.FindStringSubmatch(content); len(m) == 2 {
			cur.Upstream = m[1]
		}
		if m := siteAllowRe.FindStringSubmatch(content); len(m) == 2 {
			for _, c := range strings.Split(m[1], ",") {
				if c = strings.TrimSpace(c); c != "" {
					cur.Allowed = append(cur.Allowed, c)
				}
			}
		}
		cur.Encode = strings.Contains(content, "encode zstd gzip")
		cur.Stream = strings.Contains(content, "flush_interval -1")
		if m := maxSizeRe.FindStringSubmatch(content); len(m) == 2 {
			cur.MaxBody = m[1]
		}
		if i := strings.Index(content, "# opsbox-extra-begin\n"); i >= 0 {
			rest := content[i+len("# opsbox-extra-begin\n"):]
			if j := strings.Index(rest, "# opsbox-extra-end"); j >= 0 {
				var lines []string
				for _, ln := range strings.Split(strings.TrimRight(rest[:j], "\n"), "\n") {
					lines = append(lines, strings.TrimPrefix(ln, "\t"))
				}
				cur.Extra = strings.TrimSpace(strings.Join(lines, "\n"))
			}
		}
		if strings.Contains(content, "file_server") {
			cur.Browse = strings.Contains(content, "file_server browse") ||
				strings.Contains(content, "browse /etc/caddy/edge/browse.html") ||
				strings.Contains(content, "browse /etc/caddy/")
			cur.Type = "static"
			cur.Upstream = ""
			if m := siteRootBody.FindStringSubmatch(content); len(m) == 2 {
				cur.Root = m[1]
			}
		}
		if cur.Domain != "" {
			sites = append(sites, *cur)
		}
		cur = nil
		body.Reset()
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "=== ") {
			flush()
			cur = &siteRule{File: strings.TrimSpace(strings.TrimPrefix(line, "=== "))}
			continue
		}
		if cur != nil {
			body.WriteString(line + "\n")
		}
	}
	flush()
	sort.Slice(sites, func(i, j int) bool { return sites[i].Domain < sites[j].Domain })
	return sites
}

// siteFile 把域名映射成受控文件名，拒绝任何路径穿越。
func siteFile(addr string) (string, bool) {
	n := siteKey(addr)
	if n == "" || n == "_" || !siteFileRe.MatchString(n) {
		return "", false
	}
	return siteDir + "/" + n + ".caddy", true
}

func caddyKind(cl *ssh.Client) string {
	out := sshx.RunSoft(cl, "docker ps --format '{{.Names}}' 2>/dev/null | grep -qx opsbox-caddy && echo container || (command -v caddy >/dev/null 2>&1 && echo host || echo none)")
	return strings.TrimSpace(out)
}

// validateCaddy 在重载前校验 Caddyfile 语法，坏配置直接回滚，避免拖垮整个网关。
func validateCaddy(cl *ssh.Client) (string, error) {
	cmd := `if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx opsbox-caddy; then ` +
		`docker exec opsbox-caddy caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1; ` +
		`elif command -v caddy >/dev/null 2>&1; then caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1; ` +
		`else echo "未找到 Caddy（容器或宿主机），无法校验"; exit 1; fi`
	return sshx.Run(cl, cmd)
}

func reloadCaddy(cl *ssh.Client) (string, error) {
	cmd := `if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx opsbox-caddy; then ` +
		`docker exec opsbox-caddy caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1; ` +
		`elif command -v caddy >/dev/null 2>&1; then caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1; ` +
		`else echo "未找到 Caddy（容器或宿主机），无法重载"; exit 1; fi`
	return sshx.Run(cl, cmd)
}

// hostSites 列出 Caddy 站点（/opt/opsbox/edge/apps/*.caddy）。
func (s *Server) hostSites(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	writeJSON(w, http.StatusOK, map[string]any{"caddy": caddyKind(cl), "sites": parseSiteFiles(sshx.RunSoft(cl, siteListCmd))})
}

// saveSite 新建或覆盖站点并重载 Caddy。
func (s *Server) saveSite(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Domain     string `json:"domain"`
		Type       string `json:"type"`
		Upstream   string `json:"upstream"`
		Root       string `json:"root"`
		Allowed    string `json:"allowed"`
		Browse     bool   `json:"browse"`
		Encode     bool   `json:"encode"`
		MaxBody    string `json:"maxBody"`
		Stream     bool   `json:"stream"`
		Extra      string `json:"extra"`
		OldDomain  string `json:"oldDomain"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	upstream := strings.TrimSpace(req.Upstream)
	opts := siteOpts{Encode: req.Encode, MaxBody: strings.TrimSpace(req.MaxBody), Stream: req.Stream, Extra: strings.TrimRight(req.Extra, "\n")}
	if opts.MaxBody != "" && !maxBodyRe.MatchString(opts.MaxBody) {
		writeErr(w, http.StatusBadRequest, "max_size 写法不合法，例如 100GB、512MB，留空表示不限制")
		return
	}
	if strings.Contains(opts.Extra, "=== ") || strings.Count(opts.Extra, "{") != strings.Count(opts.Extra, "}") {
		writeErr(w, http.StatusBadRequest, "附加指令里不能包含 === 标记，且花括号必须成对")
		return
	}
	typ := strings.TrimSpace(req.Type)
	if typ == "" {
		typ = "proxy"
	}
	domain, err := normalizeSiteAddr(req.Domain)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var content, mkdirCmd, contentRoot, browseTpl string
	kindText := upstream
	var allowed []string
	if port := sitePortOf(domain); port > 0 {
		for _, c := range strings.Split(req.Allowed, ",") {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			n, err := normalizeCIDR(c)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			allowed = append(allowed, n)
		}
	}
	if typ == "static" {
		browseTpl = "/etc/caddy/edge/browse-" + siteKey(domain) + ".html"
		root := strings.TrimSpace(req.Root)
		if root == "" {
			root = staticRoot(domain)
		}
		if !siteRootRe.MatchString(root) || strings.Contains(root, "..") || root == "/" {
			writeErr(w, http.StatusBadRequest, "目录不合法，必须是绝对路径且不含 ..，例如 /opt/opsbox/static/site")
			return
		}
		contentRoot = root
		content = renderStaticSite(domain, root, allowed, req.Browse, browseTpl, opts)
		mkdirCmd = "mkdir -p " + siteDir + " " + root + " && "
		kindText = "静态 " + root
	} else {
		if !siteUpRe.MatchString(upstream) || !strings.Contains(upstream, ":") {
			writeErr(w, http.StatusBadRequest, "上游不合法，格式 host:port，例如 127.0.0.1:3000")
			return
		}
		content = renderSite(domain, upstream, allowed, opts)
		mkdirCmd = "mkdir -p " + siteDir + " && "
	}
	file, _ := siteFile(domain)
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if caddyKind(cl) == "none" {
		writeErr(w, http.StatusBadRequest, "目标未安装 Caddy，请先在主机上执行「部署基础环境」并勾选 Caddy")
		return
	}
	// 保存前留一份旧内容，校验失败时回滚。
	oldContent := sshx.RunSoft(cl, "cat "+file+" 2>/dev/null")
	// 静态站点需要把 /opt/opsbox/static 挂进 Caddy 容器；非 80/443 端口还需要发布端口。
	needPort := 0
	if i := strings.LastIndex(domain, ":"); i >= 0 {
		needPort, _ = strconv.Atoi(domain[i+1:])
	}
	var siteRoots []string
	if contentRoot != "" {
		siteRoots = append(siteRoots, contentRoot)
	}
	if typ == "static" && req.Browse {
		if err := writeBrowseTemplate(cl, contentRoot, siteKey(domain)); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "写入浏览模板失败", "output": err.Error()})
			return
		}
	}
	for _, st := range parseSiteFiles(sshx.RunSoft(cl, siteListCmd)) {
		if st.Type == "static" && st.Root != "" {
			siteRoots = append(siteRoots, st.Root)
		}
	}
	if out, e := ensureCaddyPorts(cl, needPort, siteRoots); e != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "准备 Caddy 容器失败（挂载静态目录或发布端口）", "output": out})
		return
	}
	// 编辑改名：先清理旧站点文件与旧端口的来源限制。
	if strings.TrimSpace(req.OldDomain) != "" {
		if oldDomain, e := normalizeSiteAddr(req.OldDomain); e == nil && oldDomain != domain {
			if of, ok := siteFile(oldDomain); ok {
				sshx.RunSoft(cl, privPrefix(cl)+"rm -f "+of)
			}
			if p := sitePortOf(oldDomain); p > 0 {
				if out, e := applySiteACL(cl, p, nil); e != nil {
					writeJSON(w, http.StatusBadGateway, map[string]string{"error": "清理旧端口来源限制失败", "output": out})
					return
				}
			}
		}
	}
	if port := sitePortOf(domain); port > 0 {
		// 未手填白名单时，让端口跟随 UFW：UFW 未放行 → 关闭；放行 Anywhere → 公网；
		// 只对特定来源放行 → 同步为白名单。
		block := false
		if len(allowed) == 0 {
			if has, any, cidrs := ufwPortAllow(cl, port); has {
				if !any {
					allowed = cidrs
				}
			} else if ufwActive(cl) {
				block = true
			}
		}
		if block {
			out, e := blockPort(cl, port)
			if e != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "按 UFW 关闭端口失败", "output": out})
				return
			}
			kindText += "（UFW 未放行，已关闭端口 " + strconv.Itoa(port) + "）"
		} else if out, e := applySiteACL(cl, port, allowed); e != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "设置端口来源限制失败", "output": out})
			return
		}
	}
	enc := base64.StdEncoding.EncodeToString([]byte(content))
	writeCmd := privPrefix(cl) + mkdirCmd + "printf '%s' " + enc + " | base64 -d > " + file +
		" && chmod 644 " + file
	if out, err := sshx.Run(cl, writeCmd); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "写入站点文件失败", "output": out})
		return
	}
	if out, err := validateCaddy(cl); err != nil {
		if strings.TrimSpace(oldContent) != "" {
			encOld := base64.StdEncoding.EncodeToString([]byte(oldContent))
			sshx.RunSoft(cl, "printf '%s' "+encOld+" | base64 -d > "+file)
		} else {
			sshx.RunSoft(cl, privPrefix(cl)+"rm -f "+file)
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "站点配置校验失败，已回滚", "output": strings.TrimSpace(out)})
		return
	}
	if out, err := reloadCaddy(cl); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "站点已写入但 Caddy 重载失败", "output": out})
		return
	}
	s.log(r.Context(), "host.site.save", "host", h.ID, domain+" → "+kindText, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"output": "已保存并重载 Caddy", "sites": parseSiteFiles(sshx.RunSoft(cl, siteListCmd))})
}

// deleteSite 删除站点文件并重载 Caddy。
func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Name       string `json:"name"`
		Domain     string `json:"domain"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	file, ok := siteFile(req.Name)
	if !ok {
		writeErr(w, http.StatusBadRequest, "站点名不合法")
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if port := sitePortOf(req.Domain); port > 0 {
		if out, e := applySiteACL(cl, port, nil); e != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "清理端口来源限制失败", "output": out})
			return
		}
	}
	if out, err := sshx.Run(cl, privPrefix(cl)+"rm -f "+file); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "删除站点文件失败", "output": out})
		return
	}
	if out, err := reloadCaddy(cl); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "已删除但 Caddy 重载失败", "output": out})
		return
	}
	s.log(r.Context(), "host.site.delete", "host", h.ID, req.Name, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"output": "已删除并重载 Caddy", "sites": parseSiteFiles(sshx.RunSoft(cl, siteListCmd))})
}

// checkSite 从 VPS 本机回环验证 HTTPS 是否通，返回状态码。
func (s *Server) checkSite(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Domain     string `json:"domain"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	domain, err := normalizeSiteAddr(req.Domain)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	var cmd string
	if i := strings.LastIndex(domain, ":"); i >= 0 {
		// 带端口 → 走明文 HTTP，直接连本机端口
		host, port := domain[:i], domain[i+1:]
		if host == "" {
			host = "127.0.0.1"
		}
		cmd = fmt.Sprintf("curl -s -o /dev/null -m 8 -w '%%{http_code}' http://%s:%s/ 2>/dev/null", host, port)
	} else {
		cmd = fmt.Sprintf("curl -sk -o /dev/null -m 8 -w '%%{http_code}' --resolve %s:443:127.0.0.1 https://%s 2>/dev/null", domain, domain)
	}
	code := strings.TrimSpace(sshx.RunSoft(cl, cmd))
	respOK := len(code) == 3 && code[0] == '2' || len(code) == 3 && code[0] == '3'
	writeJSON(w, http.StatusOK, map[string]any{"statusCode": code, "ok": respOK})
}

// allSites 聚合所有主机的 Caddy 站点，供一级「站点」页面使用。
type hostSites struct {
	HostID string     `json:"hostId"`
	Alias  string     `json:"alias"`
	IP     string     `json:"ip"`
	Caddy  string     `json:"caddy"`
	Sites  []siteRule `json:"sites"`
	Error  string     `json:"error,omitempty"`
}

func (s *Server) allSites(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.Store.ListHosts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]hostSites, len(hosts))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, h := range hosts {
		wg.Add(1)
		go func(i int, h store.Host) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			row := hostSites{HostID: h.ID, Alias: h.Alias, IP: h.IP}
			target, err := s.target(r.Context(), &h, "")
			if err != nil {
				row.Error = err.Error()
				out[i] = row
				return
			}
			cl, _, err := sshx.Dial(target)
			if err != nil {
				row.Error = friendlySSHErr(err)
				out[i] = row
				return
			}
			defer cl.Close()
			row.Caddy = caddyKind(cl)
			row.Sites = parseSiteFiles(sshx.RunSoft(cl, siteListCmd))
			out[i] = row
		}(i, h)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"hosts": out})
}

// syncSitePorts 把「带端口的站点」按当前 UFW 状态重新同步到 DOCKER-USER：
// UFW 未启用 → 全部开放；放行 Anywhere → 公网；指定来源 → 白名单；无规则 → 关闭。
// 站点自身带手动白名单（来源）的保持不变。
func syncSitePorts(cl *ssh.Client) ([]string, error) {
	sites := parseSiteFiles(sshx.RunSoft(cl, siteListCmd))
	active := ufwActive(cl)
	var notes []string
	for _, st := range sites {
		port := sitePortOf(st.Domain)
		if port <= 0 || port == 80 || port == 443 {
			continue
		}
		if len(st.Allowed) > 0 {
			notes = append(notes, fmt.Sprintf("%d：保留手动白名单", port))
			continue
		}
		if !active {
			if out, e := applySiteACL(cl, port, nil); e != nil {
				return notes, fmt.Errorf("端口 %d：%s", port, strings.TrimSpace(out))
			}
			notes = append(notes, fmt.Sprintf("%d：已开放（UFW 未启用）", port))
			continue
		}
		has, any, cidrs := ufwPortAllow(cl, port)
		switch {
		case has && any:
			if out, e := applySiteACL(cl, port, nil); e != nil {
				return notes, fmt.Errorf("端口 %d：%s", port, strings.TrimSpace(out))
			}
			notes = append(notes, fmt.Sprintf("%d：公网开放（UFW Anywhere）", port))
		case has:
			if out, e := applySiteACL(cl, port, cidrs); e != nil {
				return notes, fmt.Errorf("端口 %d：%s", port, strings.TrimSpace(out))
			}
			notes = append(notes, fmt.Sprintf("%d：仅放行 %s", port, strings.Join(cidrs, ", ")))
		default:
			if out, e := blockPort(cl, port); e != nil {
				return notes, fmt.Errorf("端口 %d：%s", port, strings.TrimSpace(out))
			}
			notes = append(notes, fmt.Sprintf("%d：已关闭（UFW 未放行）", port))
		}
	}
	return notes, nil
}

// sitesSync 手动触发：把带端口站点按当前 UFW 规则同步一次。
func (s *Server) sitesSync(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	notes, err := syncSitePorts(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "同步失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"output": strings.Join(notes, "；"), "notes": notes})
}
