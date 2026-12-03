package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

var imageRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@:-]{0,220}$`)

// dockerPull 在目标主机上拉取镜像，输出走任务面板。
func (s *Server) dockerPull(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
		Image      string `json:"image"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	image := strings.TrimSpace(req.Image)
	if !imageRefRe.MatchString(image) || strings.Contains(image, "..") {
		writeErr(w, http.StatusBadRequest, "镜像名不合法，例如 nginx:latest 或 registry.example.com/app:1.0")
		return
	}
	if s.Deploy == nil {
		writeErr(w, http.StatusInternalServerError, "部署模块未启用")
		return
	}
	t := s.Deploy.Tasks.Start("docker.pull", "拉取镜像 "+image+" → "+h.Alias, h.ID)
	go func() {
		err := s.pullImage(context.Background(), h, req.Passphrase, image, t)
		t.Finish(err)
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"taskId": t.ID})
}

func (s *Server) pullImage(ctx context.Context, h *store.Host, passphrase, image string, t *task.Task) error {
	target, err := s.target(ctx, h, passphrase)
	if err != nil {
		return err
	}
	cl, _, err := sshx.Dial(target)
	if err != nil {
		return fmt.Errorf("连接失败：%s", friendlySSHErr(err))
	}
	defer cl.Close()
	t.Logf("开始拉取 %s …（受 registry-mirrors 影响）", image)
	out, err := sshx.Run(cl, "docker pull "+image+" 2>&1")
	if v := strings.TrimSpace(out); v != "" {
		t.Log(v)
	}
	if err != nil {
		return fmt.Errorf("拉取失败：%s", friendlySSHErr(err))
	}
	t.Logf("✓ 镜像 %s 拉取完成", image)
	s.log(ctx, "host.docker.pull", "host", h.ID, image, "ok", 0)
	return nil
}
