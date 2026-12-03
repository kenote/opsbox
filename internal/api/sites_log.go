package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
)

var siteLogKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,120}$`)

// siteLog 读取或清空某个站点的访问日志。
func (s *Server) siteLog(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Domain     string `json:"domain"`
		Passphrase string `json:"passphrase"`
		Clear      bool   `json:"clear"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	key := siteKey(req.Domain)
	if !siteLogKeyRe.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "站点地址不合法")
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	path := "/opt/opsbox/logs/" + key + ".log"
	if req.Clear {
		if _, err := runRemote(cl, ": > "+path+" 2>/dev/null"); err != nil {
			writeErr(w, http.StatusBadGateway, "清空日志失败："+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": path, "content": "", "size": 0, "cleared": true})
		return
	}
	content := sshx.RunSoft(cl, "tail -n 300 "+path+" 2>/dev/null")
	sizeStr := strings.TrimSpace(sshx.RunSoft(cl, "stat -c %s "+path+" 2>/dev/null || echo 0"))
	size, _ := strconv.ParseInt(sizeStr, 10, 64)
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "content": content, "size": size})
}
