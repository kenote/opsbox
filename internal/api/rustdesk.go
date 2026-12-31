package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/deploy"
	"github.com/kenote/opsbox/internal/sshx"
)

// rustDeskInfo 读取 RustDesk 中继的客户端连接信息（ID/中继服务器地址与公钥）。
func (s *Server) rustDeskInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	if !deploy.PkgMatches(dep.Pkg, "rustdesk") {
		writeErr(w, http.StatusBadRequest, "该应用不是 RustDesk 中继")
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &body)
	host, err := s.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	target, err := sshx.TargetFromHost(ctx, s.Store, host, body.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+friendlySSHErr(err))
		return
	}
	defer client.Close()

	params := deploy.DecryptParams(s.Store, dep)
	key := readRustDeskKey(client, params)
	relayHost := strings.TrimSpace(params["relay_host"])
	if relayHost == "" {
		relayHost = host.IP
	}
	relayPort := strings.TrimSpace(params["relay_port"])
	if relayPort == "" {
		relayPort = "21117"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":      relayHost,
		"relayPort": relayPort,
		"key":       key,
		"ready":     key != "",
	})
}

// readRustDeskKey 读取 RustDesk 公钥。容器镜像无 shell/工具，优先从宿主机挂载目录读，
// 其次从容器日志里的 "Key: ..." 兜底。
func readRustDeskKey(c *ssh.Client, params map[string]string) string {
	var dirs []string
	// 从 compose 容器挂载里找 /root 对应的宿主机目录或卷
	mounts := sshx.RunSoft(c, "docker inspect -f '{{range .Mounts}}{{.Source}}|{{.Destination}} {{end}}' opsbox-rustdesk-hbbs")
	for _, f := range strings.Fields(mounts) {
		parts := strings.SplitN(f, "|", 2)
		if len(parts) == 2 && parts[1] == "/root" {
			dirs = append(dirs, parts[0])
		}
	}
	if dd := strings.TrimSpace(params["data_dir"]); strings.HasPrefix(dd, "/") {
		dirs = append(dirs, dd)
	}
	dirs = append(dirs, "/opt/opsbox/apps/rustdesk/data")
	for _, d := range dirs {
		for _, name := range []string{"/id_ed25519/id_ed25519.pub", "/id_ed25519.pub"} {
			if k := strings.TrimSpace(sshx.RunSoft(c, "cat "+shellQuoteSimple(d+name)+" 2>/dev/null")); k != "" {
				return k
			}
		}
	}
	// 最后从日志里取 "Key: xxx"
	out := sshx.RunSoft(c, "docker logs opsbox-rustdesk-hbbs 2>&1 | grep -o 'Key: .*' | tail -1")
	if i := strings.Index(out, "Key:"); i >= 0 {
		return strings.TrimSpace(strings.TrimPrefix(out[i:], "Key:"))
	}
	return ""
}

func shellQuoteSimple(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
