package api

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

var (
	tzRe       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

func (s *Server) hostDial(w http.ResponseWriter, r *http.Request, h *store.Host, passphrase string) (*ssh.Client, bool) {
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

// privPrefix 非 root 时用 sudo -n，避免交互式卡住。
func privPrefix(cl *ssh.Client) string {
	if strings.TrimSpace(sshx.RunSoft(cl, "id -u")) == "0" {
		return ""
	}
	return "sudo -n "
}

// hostTime 读取服务器时间/时区/NTP 状态。
func (s *Server) hostTime(w http.ResponseWriter, r *http.Request) {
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
	hn := strings.TrimSpace(sshx.RunSoft(cl, "hostname"))
	writeJSON(w, http.StatusOK, map[string]any{"time": sshx.ReadClock(cl), "hostname": hn})
}

// setTimezone 修改时区（timedatectl set-timezone）。
func (s *Server) setTimezone(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		TimeZone   string `json:"timezone"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	tz := strings.TrimSpace(req.TimeZone)
	if !tzRe.MatchString(tz) || len(tz) > 64 || strings.Contains(tz, "..") {
		writeErr(w, http.StatusBadRequest, "时区格式不合法，例如 Asia/Shanghai")
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	out, err := sshx.Run(cl, privPrefix(cl)+"timedatectl set-timezone "+tz)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "设置时区失败：" + out, "output": out})
		return
	}
	s.log(r.Context(), "host.timezone", "host", h.ID, tz, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"time": sshx.ReadClock(cl), "output": out})
}

// setHostname 修改主机名（hostnamectl set-hostname）。
func (s *Server) setHostname(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Hostname   string `json:"hostname"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hn := strings.TrimSpace(req.Hostname)
	if !hostnameRe.MatchString(hn) || len(hn) > 63 {
		writeErr(w, http.StatusBadRequest, "主机名不合法：仅限字母、数字、连字符，不能以连字符开头或结尾")
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	out, err := sshx.Run(cl, privPrefix(cl)+"hostnamectl set-hostname "+hn)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "设置主机名失败：" + out, "output": out})
		return
	}
	s.log(r.Context(), "host.hostname", "host", h.ID, hn, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"hostname": hn, "output": out})
}
