package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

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
	if dep.Pkg != "rustdesk" {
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
	key := strings.TrimSpace(sshx.RunSoft(client, "docker exec 'opsbox-rustdesk-hbbs' cat /root/id_ed25519.pub 2>/dev/null"))
	if key == "" {
		if dd := strings.TrimSpace(params["data_dir"]); strings.HasPrefix(dd, "/") {
			key = strings.TrimSpace(sshx.RunSoft(client, "cat "+shellQuoteSimple(dd+"/id_ed25519.pub")+" 2>/dev/null"))
		}
	}
	if key == "" {
		key = strings.TrimSpace(sshx.RunSoft(client, "cat /opt/opsbox/apps/rustdesk/data/id_ed25519.pub 2>/dev/null"))
	}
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

func shellQuoteSimple(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
