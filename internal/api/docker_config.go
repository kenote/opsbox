package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

var mirrorRe = regexp.MustCompile(`^https?://[A-Za-z0-9._:-]+(/[A-Za-z0-9._/-]*)?$`)

// dockerRestart 重启 Docker 守护进程（容器会随之重启）。
func (s *Server) dockerRestart(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	out, err := restartDocker(cl)
	if err != nil {
		s.log(r.Context(), "host.docker.restart", "host", h.ID, "重启 Docker", "failed", 0)
		writeErr(w, http.StatusBadGateway, "重启失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.docker.restart", "host", h.ID, "重启 Docker", "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": out})
}

func restartDocker(cl *ssh.Client) (string, error) {
	out, err := sshx.Run(cl, "systemctl restart docker 2>&1 || service docker restart 2>&1")
	if err != nil {
		return strings.TrimSpace(out), fmt.Errorf("%s", friendlySSHErr(err))
	}
	for i := 0; i < 20; i++ {
		if v := strings.TrimSpace(sshx.RunSoft(cl, "docker info --format '{{.ServerVersion}}' 2>/dev/null")); v != "" {
			return strings.TrimSpace(out) + "\nDocker " + v + " 已就绪", nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return strings.TrimSpace(out), fmt.Errorf("Docker 未在 10 秒内就绪，请检查 docker 服务日志")
}

// dockerMirror 设置/清除 registry-mirrors（写入 daemon.json 并重启 Docker）。
func (s *Server) dockerMirror(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string   `json:"passphrase"`
		Mirrors    []string `json:"mirrors"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	mirrors := []string{}
	for _, m := range req.Mirrors {
		m = strings.TrimRight(strings.TrimSpace(m), "/")
		if m == "" {
			continue
		}
		if !mirrorRe.MatchString(m) {
			writeErr(w, http.StatusBadRequest, "镜像地址不合法："+m+"（需以 http(s):// 开头）")
			return
		}
		mirrors = append(mirrors, m)
	}
	if len(mirrors) > 10 {
		writeErr(w, http.StatusBadRequest, "镜像源最多 10 个")
		return
	}
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	backup := "/etc/docker/daemon.json.opsbox-bak-" + time.Now().Format("20060102150405")
	hasDaemon := strings.TrimSpace(sshx.RunSoft(cl, "test -f /etc/docker/daemon.json && echo yes || echo no")) == "yes"
	if hasDaemon {
		if _, err := sshx.Run(cl, "cp -a /etc/docker/daemon.json "+backup); err != nil {
			writeErr(w, http.StatusBadGateway, "备份 daemon.json 失败："+friendlySSHErr(err))
			return
		}
	}
	raw, _ := json.Marshal(mirrors)
	b64 := base64.StdEncoding.EncodeToString(raw)
	py := `python3 - <<'PY'
import json, base64, os
p = '/etc/docker/daemon.json'
d = {}
if os.path.exists(p):
    try:
        d = json.load(open(p))
    except Exception:
        d = {}
if not isinstance(d, dict):
    d = {}
ms = json.loads(base64.b64decode('` + b64 + `').decode())
if ms:
    d['registry-mirrors'] = ms
else:
    d.pop('registry-mirrors', None)
json.dump(d, open(p, 'w'), indent=2, sort_keys=True)
print('daemon.json updated')
PY`
	if out, err := sshx.Run(cl, py); err != nil {
		writeErr(w, http.StatusBadGateway, "写入 daemon.json 失败："+strings.TrimSpace(out))
		return
	}
	out, err := restartDocker(cl)
	if err != nil {
		if hasDaemon {
			_, _ = sshx.Run(cl, "cp -a "+backup+" /etc/docker/daemon.json")
			_, _ = restartDocker(cl)
		}
		writeErr(w, http.StatusBadGateway, "应用镜像源后重启失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.docker.mirror", "host", h.ID, strings.Join(mirrors, ","), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"output": out, "mirrors": mirrors})
}
