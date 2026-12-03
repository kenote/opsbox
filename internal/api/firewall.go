package api

import (
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

var fwLineRe = regexp.MustCompile(`^\[\s*(\d+)\]\s+(\S+(?:\s+\(v6\))?)\s+(ALLOW|DENY|LIMIT|REJECT)\s+(IN|OUT)\s+(.*)$`)

var fwSafe = regexp.MustCompile(`^[0-9A-Za-z./:_-]+$`)

// normPort 把 "22/tcp (v6)"、"22/tcp"、"22" 之类归一成端口号字符串。
func normPort(to string) string {
	t := strings.TrimSpace(to)
	t = strings.TrimSuffix(t, " (v6)")
	if i := strings.Index(t, "/"); i > 0 {
		t = t[:i]
	}
	return t
}

// isSSH 判断规则目标是否指向受保护的 SSH 端口（支持 6000:6007 范围）。
func isSSH(to string, sshPort int) bool {
	n := normPort(to)
	if a, b, ok := strings.Cut(n, ":"); ok {
		lo, err1 := strconv.Atoi(a)
		hi, err2 := strconv.Atoi(b)
		if err1 == nil && err2 == nil && lo <= hi {
			return sshPort >= lo && sshPort <= hi
		}
	}
	return n == strconv.Itoa(sshPort)
}

type fwRule struct {
	Num    int    `json:"num"`
	To     string `json:"to"`
	Action string `json:"action"`
	From   string `json:"from"`
}

type fwState struct {
	Installed bool     `json:"installed"`
	Active    bool     `json:"active"`
	Raw       string   `json:"raw,omitempty"`
	Rules     []fwRule `json:"rules"`
}

func parseUFW(out string) fwState {
	st := fwState{Rules: []fwRule{}}
	if strings.Contains(out, "Status: active") {
		st.Installed = true
		st.Active = true
	} else if strings.Contains(out, "Status: inactive") {
		st.Installed = true
	}
	if !st.Installed {
		st.Raw = strings.TrimSpace(out)
		return st
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := fwLineRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			st.Rules = append(st.Rules, fwRule{Num: n, To: m[2], Action: m[3], From: strings.TrimSpace(m[5])})
		}
	}
	return st
}

func (s *Server) fwDial(w http.ResponseWriter, r *http.Request, h *store.Host, passphrase string) (*ssh.Client, bool) {
	target, err := s.target(r.Context(), h, passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	cl, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return nil, false
	}
	return cl, true
}

// hostFirewall 读取目标机 UFW 状态与规则。
func (s *Server) hostFirewall(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.fwDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	out := sshx.RunSoft(cl, "command -v ufw >/dev/null 2>&1 || { echo 'UFW_NOT_INSTALLED'; exit 0; }; ufw status numbered 2>&1 || true")
	st := parseUFW(out)
	writeJSON(w, http.StatusOK, st)
}

// applyFirewall 执行允许/删除/启用/停用。
func (s *Server) applyFirewall(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Action     string `json:"action"`
		Spec       string `json:"spec"`
		From       string `json:"from"`
		Num        int    `json:"num"`
		Nums       []int  `json:"nums"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, ok := s.fwDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	var cmd string
	switch req.Action {
	case "allow":
		spec := strings.TrimSpace(req.Spec)
		if spec == "" || !fwSafe.MatchString(spec) {
			writeErr(w, http.StatusBadRequest, "端口/服务格式不合法，例如 80/tcp、443、OpenSSH")
			return
		}
		if isSSH(spec, h.Port) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("SSH 端口 %d 受保护，禁止修改", h.Port))
			return
		}
		if from := strings.TrimSpace(req.From); from != "" {
			if !fwSafe.MatchString(from) {
				writeErr(w, http.StatusBadRequest, "来源地址格式不合法")
				return
			}
			// 指定来源访问指定端口：80/tcp -> 80 tcp
			port, proto := spec, ""
			if a, b, found := strings.Cut(spec, "/"); found {
				port, proto = a, b
			}
			cmd = fmt.Sprintf("ufw allow from %s to any port %s", from, port)
			if proto != "" {
				cmd += " proto " + proto
			}
		} else {
			cmd = "ufw allow " + spec
		}
	case "delete":
		if req.Num <= 0 {
			writeErr(w, http.StatusBadRequest, "规则编号不合法")
			return
		}
		// SSH 端口规则不允许删除，避免把自己锁在外面
		cur := parseUFW(sshx.RunSoft(cl, "ufw status numbered 2>&1 || true"))
		found := false
		for _, rule := range cur.Rules {
			if rule.Num == req.Num {
				found = true
				if isSSH(rule.To, h.Port) {
					writeErr(w, http.StatusBadRequest, fmt.Sprintf("SSH 端口 %d 的规则受保护，不能删除", h.Port))
					return
				}
			}
		}
		if !found {
			writeErr(w, http.StatusBadRequest, "规则编号不存在，请刷新后重试")
			return
		}
		cmd = fmt.Sprintf("ufw --force delete %d", req.Num)
	case "enable":
		// 先确保当前 SSH 端口放行，避免启用后把自己锁在外面
		cmd = fmt.Sprintf("ufw allow %d/tcp >/dev/null 2>&1; ufw --force enable", h.Port)
	case "disable":
		cmd = "ufw --force disable"
	case "reload":
		cmd = "ufw reload"
	case "restart":
		if !ufwActive(cl) {
			writeErr(w, http.StatusBadRequest, "UFW 未启用，无需重启")
			return
		}
		cmd = "systemctl restart ufw 2>&1 || ufw reload"
	case "delete-many":
		if len(req.Nums) == 0 {
			writeErr(w, http.StatusBadRequest, "未选择规则")
			return
		}
		cur := parseUFW(sshx.RunSoft(cl, "ufw status numbered 2>&1 || true"))
		byNum := map[int]fwRule{}
		for _, rule := range cur.Rules {
			byNum[rule.Num] = rule
		}
		nums := append([]int(nil), req.Nums...)
		sort.Sort(sort.Reverse(sort.IntSlice(nums)))
		var cmds []string
		for _, n := range nums {
			rule, ok := byNum[n]
			if !ok {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("规则 #%d 不存在，请刷新后重试", n))
				return
			}
			if isSSH(rule.To, h.Port) {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("SSH 端口 %d 的规则受保护，不能删除", h.Port))
				return
			}
			cmds = append(cmds, fmt.Sprintf("ufw --force delete %d", n))
		}
		cmd = strings.Join(cmds, "; ")
	default:
		writeErr(w, http.StatusBadRequest, "未知操作")
		return
	}

	out := sshx.RunSoft(cl, "command -v ufw >/dev/null 2>&1 || { echo 'UFW 未安装'; exit 1; }; "+cmd+" 2>&1")
	s.log(r.Context(), "host.firewall."+req.Action, "host", h.ID, strings.TrimSpace(cmd), "ok", 0)
	if notes, e := syncSitePorts(cl); e != nil {
		out += "\n[站点端口同步失败] " + e.Error()
	} else if len(notes) > 0 {
		out += "\n[站点端口已同步] " + strings.Join(notes, "；")
	}

	state := parseUFW(sshx.RunSoft(cl, "ufw status numbered 2>&1 || true"))
	state.Raw = strings.TrimSpace(out)
	writeJSON(w, http.StatusOK, state)
}

// ufwActive 判断 UFW 是否启用。
func ufwActive(cl *ssh.Client) bool {
	out := sshx.RunSoft(cl, "ufw status 2>/dev/null | head -1")
	return strings.Contains(out, "active")
}

// ufwPortAllow 读取 UFW 中某端口的 ALLOW 规则，用于让 Docker 发布端口跟随 UFW 管控。
// has=false 表示 UFW 里没有该端口的规则；any=true 表示 Anywhere（公网放行）。
func ufwPortAllow(cl *ssh.Client, port int) (has, any bool, cidrs []string) {
	out := sshx.RunSoft(cl, "ufw status 2>/dev/null")
	prefix := strconv.Itoa(port)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		spec := fields[0]
		if spec != prefix && !strings.HasPrefix(spec, prefix+"/") {
			continue
		}
		if fields[1] != "ALLOW" {
			continue
		}
		has = true
		src := fields[2]
		if strings.HasPrefix(src, "Anywhere") {
			any = true
			continue
		}
		if ip := net.ParseIP(src); ip != nil {
			if v4 := ip.To4(); v4 != nil {
				cidrs = append(cidrs, v4.String()+"/32")
			}
			continue
		}
		if _, n, err := net.ParseCIDR(src); err == nil && n.IP.To4() != nil {
			cidrs = append(cidrs, n.String())
		}
	}
	return
}
