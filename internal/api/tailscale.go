package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
)

var tsPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)

// tsExec 在 Tailscale 部署所在主机上执行命令（命令里已带 docker exec）。
func (s *Server) tsExec(ctx context.Context, depID, passphrase, cmd string) (string, error) {
	dep, err := s.Store.GetDeployment(ctx, depID)
	if err != nil {
		return "", errors.New("部署不存在")
	}
	if dep.Pkg != "tailscale" {
		return "", errors.New("该应用不是 Tailscale")
	}
	h, err := s.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return "", errors.New("主机不存在")
	}
	target, err := s.target(ctx, h, passphrase)
	if err != nil {
		return "", err
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		return "", fmt.Errorf("SSH 连接失败：%v", err)
	}
	defer client.Close()
	out, err := sshx.Run(client, cmd)
	if err != nil {
		return out, fmt.Errorf("%s", strings.TrimSpace(out))
	}
	return out, nil
}

func (s *Server) tailscaleStatus(w http.ResponseWriter, r *http.Request) {
	depID := chi.URLParam(r, "id")
	out, err := s.tsExec(r.Context(), depID, r.URL.Query().Get("passphrase"), "docker exec opsbox-tailscale tailscale status --json 2>/dev/null")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var st struct {
		BackendState string `json:"BackendState"`
		Self         struct {
			DNSName      string   `json:"DNSName"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Self"`
	}
	_ = json.Unmarshal([]byte(out), &st)
	serve, _ := s.tsExec(context.Background(), depID, r.URL.Query().Get("passphrase"), "docker exec opsbox-tailscale tailscale serve status 2>&1")
	writeJSON(w, http.StatusOK, map[string]any{
		"connected": st.BackendState == "Running",
		"backend":   st.BackendState,
		"dnsName":   strings.TrimSuffix(st.Self.DNSName, "."),
		"ips":       st.Self.TailscaleIPs,
		"serve":     strings.TrimSpace(serve),
	})
}

func (s *Server) tailscaleServe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path       string `json:"path"`
		Port       int    `json:"port"`
		HTTPSPort  int    `json:"httpsPort"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	path := strings.TrimSpace(req.Path)
	if path == "" {
		path = "/"
	}
	if !tsPathRe.MatchString(path) {
		writeErr(w, http.StatusBadRequest, "路径只能包含字母、数字、._~/-，且以 / 开头")
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		writeErr(w, http.StatusBadRequest, "端口不合法")
		return
	}
	if req.HTTPSPort == 0 {
		req.HTTPSPort = 443
	}
	if req.HTTPSPort < 1 || req.HTTPSPort > 65535 {
		writeErr(w, http.StatusBadRequest, "HTTPS 端口不合法")
		return
	}
	cmd := fmt.Sprintf("docker exec opsbox-tailscale tailscale serve --bg --https=%d --set-path=%s http://127.0.0.1:%d 2>&1", req.HTTPSPort, shellQuoteTS(path), req.Port)
	out, err := s.tsExec(r.Context(), chi.URLParam(r, "id"), req.Passphrase, cmd)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out)})
}

func (s *Server) tailscaleServeReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	out, err := s.tsExec(r.Context(), chi.URLParam(r, "id"), req.Passphrase, "docker exec opsbox-tailscale tailscale serve reset 2>&1")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out)})
}

// shellQuoteTS 单引号转义（路径已限制字符集，这里只是兜底）。
func shellQuoteTS(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var _ = strconv.Itoa
