package api

import (
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/sshx"
)

var (
	pairCodeRe = regexp.MustCompile(`(?m)^Pairing code\s+([A-Z0-9][A-Z0-9-]{4,})`)
	pairLinkRe = regexp.MustCompile(`(https?://\S+/pair#code=[A-Za-z0-9-]+)`)
	pairTTLRe  = regexp.MustCompile(`^[0-9]{1,3}(m|h)$`)
)

// deploymentPair 生成 OpenMausBot 的一次性配对码；二维码在服务端渲染成 data URL。
func (s *Server) deploymentPair(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	dep, err := s.Store.GetDeployment(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "应用不存在")
		return
	}
	if dep.Pkg != "openmausbot" {
		writeErr(w, http.StatusBadRequest, "只有 OpenMausBot 支持生成配对码")
		return
	}
	pkg, err := packages.Get(dep.Pkg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "应用包不存在")
		return
	}
	var body struct {
		TTL        string `json:"ttl"`
		Label      string `json:"label"`
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &body)
	ttl := strings.TrimSpace(body.TTL)
	if ttl == "" {
		ttl = "1h"
	}
	if !pairTTLRe.MatchString(ttl) {
		writeErr(w, http.StatusBadRequest, "有效期格式不正确")
		return
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "OpsBox"
	}
	if len([]rune(label)) > 40 {
		writeErr(w, http.StatusBadRequest, "设备标签过长")
		return
	}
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
	container := pkg.Container
	if container == "" {
		container = "opsbox-openmausbot"
	}
	cmd := "docker exec " + shQuote(container) + " openmausbot pair --ttl " + shQuote(ttl) + " --label " + shQuote(label) + " 2>&1"
	out, err := sshx.Run(client, cmd)
	if err != nil && strings.TrimSpace(out) == "" {
		writeErr(w, http.StatusBadGateway, "生成失败："+err.Error())
		return
	}
	code, link := "", ""
	if m := pairCodeRe.FindStringSubmatch(out); len(m) > 1 {
		code = strings.TrimSpace(m[1])
	}
	if m := pairLinkRe.FindStringSubmatch(out); len(m) > 1 {
		link = strings.TrimSpace(m[1])
	}
	if code == "" {
		writeErr(w, http.StatusBadGateway, "没有识别到配对码：\n"+strings.TrimSpace(out))
		return
	}
	qr := ""
	if link != "" {
		if png, e := qrcode.Encode(link, qrcode.Medium, 320); e == nil {
			qr = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code, "link": link, "qr": qr, "raw": out, "ttl": ttl,
	})
}
