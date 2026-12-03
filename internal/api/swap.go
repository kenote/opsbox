package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
)

var swapPathRe = regexp.MustCompile(`^/[A-Za-z0-9][A-Za-z0-9._-]{0,120}$`)

// swapAddPath 是「添加交换区」固定创建的文件，避免误删系统自带 swap 文件。
const swapAddPath = "/swapfile-opsbox"

// swapApply 处理交换区的添加与删除。
func (s *Server) swapApply(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Action     string `json:"action"`
		SizeMB     int    `json:"sizeMb"`
		Name       string `json:"name"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, ok := s.diskDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	switch req.Action {
	case "add":
		if req.SizeMB < 64 || req.SizeMB > 65536 {
			writeErr(w, http.StatusBadRequest, "大小需在 64–65536 MB 之间")
			return
		}
		cmd := fmt.Sprintf(`if [ -e %[1]s ]; then echo EXIST; exit 1; fi
set -e
fallocate -l %[2]dM %[1]s 2>/dev/null || dd if=/dev/zero of=%[1]s bs=1M count=%[2]d status=none
chmod 600 %[1]s
mkswap %[1]s >/dev/null
swapon %[1]s
grep -qF '%[1]s' /etc/fstab || echo '%[1]s none swap sw 0 0' >> /etc/fstab
swapon --show`, swapAddPath, req.SizeMB)
		out, err := sshx.Run(cl, cmd)
		if strings.Contains(out, "EXIST") {
			writeErr(w, http.StatusBadRequest, swapAddPath+" 已存在，请先删除后再添加")
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadGateway, "添加交换区失败："+strings.TrimSpace(out))
			return
		}
		s.log(r.Context(), "host.swap.add", "host", h.ID, swapAddPath, "ok", 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"output": strings.TrimSpace(out),
			"swap":   parseSwap(sshx.RunSoft(cl, "swapon --show --bytes --noheadings --raw 2>/dev/null")),
		})
	case "remove":
		if !swapPathRe.MatchString(req.Name) {
			writeErr(w, http.StatusBadRequest, "交换区路径不合法")
			return
		}
		list := parseSwap(sshx.RunSoft(cl, "swapon --show --bytes --noheadings --raw 2>/dev/null"))
		var found *swapDev
		for i := range list {
			if list[i].Name == req.Name {
				found = &list[i]
				break
			}
		}
		if found == nil {
			writeErr(w, http.StatusNotFound, "交换区不存在，请刷新后重试")
			return
		}
		if found.Type != "file" {
			writeErr(w, http.StatusBadRequest, "仅支持删除文件形式的交换区（分区交换区请通过分区管理移除）")
			return
		}
		cmd := fmt.Sprintf("swapoff %[1]s 2>&1; rm -f %[1]s; sed -i '\\|^%[1]s |d' /etc/fstab; swapon --show --noheadings 2>/dev/null", req.Name)
		out, err := sshx.Run(cl, cmd)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "删除交换区失败："+strings.TrimSpace(out))
			return
		}
		s.log(r.Context(), "host.swap.remove", "host", h.ID, req.Name, "ok", 0)
		writeJSON(w, http.StatusOK, map[string]any{
			"output": strings.TrimSpace(out),
			"swap":   parseSwap(sshx.RunSoft(cl, "swapon --show --bytes --noheadings --raw 2>/dev/null")),
		})
	default:
		writeErr(w, http.StatusBadRequest, "未知操作")
	}
}
