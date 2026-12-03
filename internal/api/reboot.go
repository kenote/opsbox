package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// hostReboot 发送重启指令。命令延迟 2 秒执行并 setsid 脱离会话，SSH 立即返回，
// 避免连接被重启过程截断导致前端误判失败。
func (s *Server) hostReboot(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req hostReq
	_ = decodeJSON(r, &req)

	target, err := s.target(ctx, h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(ctx, h)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "连接失败："+err.Error())
		return
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建 SSH 会话失败："+err.Error())
		return
	}
	defer sess.Close()

	start := time.Now()
	cmd := `setsid sh -c 'sleep 2; if [ "$(id -u)" = "0" ]; then reboot; else sudo -n reboot; fi' >/dev/null 2>&1 &`
	if err := sess.Run(cmd); err != nil {
		writeErr(w, http.StatusBadGateway, "发送重启指令失败："+err.Error())
		return
	}

	h.Status = "offline"
	_ = s.Store.SaveHost(ctx, h)
	s.Store.AddLog(ctx, store.OpLog{
		Action: "host.reboot", TargetType: "host", TargetID: h.ID,
		Detail: "重启主机 " + h.Alias, Result: "ok", DurationMS: time.Since(start).Milliseconds(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "已发送重启指令，主机会在约 2 秒后重启，通常 30–60 秒后恢复",
	})
}
