package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

// dockerMigrate 把 Docker 数据目录迁移到新位置（通常是从系统盘挪到数据盘）。
func (s *Server) dockerMigrate(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
		Target     string `json:"target"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target := strings.TrimRight(strings.TrimSpace(req.Target), "/")
	if !diskMntRe.MatchString(target) || target == "/" || target == "" {
		writeErr(w, http.StatusBadRequest, "目标路径必须是 / 开头的目录（如 /data/docker）")
		return
	}
	if s.Deploy == nil {
		writeErr(w, http.StatusInternalServerError, "部署模块未启用")
		return
	}
	t := s.Deploy.Tasks.Start("docker.migrate", "迁移容器数据目录 → "+h.Alias, h.ID)
	go func() {
		err := s.migrateDockerData(context.Background(), h, req.Passphrase, target, t)
		t.Finish(err)
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"taskId": t.ID})
}

func (s *Server) migrateDockerData(ctx context.Context, h *store.Host, passphrase, target string, t *task.Task) error {
	targetArg := shq(target)

	target2, err := s.target(ctx, h, passphrase)
	if err != nil {
		return err
	}
	cl, _, err := sshx.Dial(target2)
	if err != nil {
		return fmt.Errorf("连接失败：%s", friendlySSHErr(err))
	}
	defer cl.Close()

	must := func(desc, cmd string) string {
		out, err := sshx.Run(cl, cmd)
		if err != nil {
			t.Logf("✗ %s失败：%s", desc, strings.TrimSpace(out))
			return strings.TrimSpace(out)
		}
		t.Logf("✓ %s", desc)
		if v := strings.TrimSpace(out); v != "" {
			t.Log("  " + strings.ReplaceAll(v, "\n", "\n  "))
		}
		return strings.TrimSpace(out)
	}

	root := strings.TrimSpace(sshx.RunSoft(cl, "docker info --format '{{.DockerRootDir}}' 2>/dev/null"))
	if root == "" {
		return fmt.Errorf("无法读取 Docker 数据目录，请确认容器引擎已安装并运行")
	}
	t.Logf("当前数据目录：%s", root)
	if root == target {
		return fmt.Errorf("目标路径与当前数据目录相同，无需迁移")
	}

	must("创建目标目录", "mkdir -p "+targetArg)
	availRaw := strings.TrimSpace(sshx.RunSoft(cl, "df -B1 -P "+targetArg+" 2>/dev/null | tail -1 | awk '{print $4}'"))
	sizeRaw := strings.TrimSpace(sshx.RunSoft(cl, "du -sb "+shq(root)+" 2>/dev/null | cut -f1"))
	var avail, size int64
	fmt.Sscan(availRaw, &avail)
	fmt.Sscan(sizeRaw, &size)
	if avail > 0 && size > 0 {
		t.Logf("现有数据 %s，目标可用 %s", humanBytes(size), humanBytes(avail))
		if avail < size {
			return fmt.Errorf("目标磁盘空间不足：需要 %s，可用 %s", humanBytes(size), humanBytes(avail))
		}
	}

	running := []string{}
	for _, n := range strings.Split(sshx.RunSoft(cl, "docker ps --format '{{.Names}}' 2>/dev/null"), "\n") {
		if n = strings.TrimSpace(n); n != "" {
			running = append(running, n)
		}
	}
	if len(running) > 0 {
		t.Logf("迁移前会停止 Docker，运行中的 %d 个容器将在完成后自动启动", len(running))
	}

	// 备份 daemon.json。
	backup := ""
	if out := strings.TrimSpace(sshx.RunSoft(cl, "test -f /etc/docker/daemon.json && echo yes || echo no")); out == "yes" {
		backup = "/etc/docker/daemon.json.opsbox-bak-" + time.Now().Format("20060102150405")
		if _, err := sshx.Run(cl, "cp -a /etc/docker/daemon.json "+backup); err != nil {
			return fmt.Errorf("备份 daemon.json 失败：%s", friendlySSHErr(err))
		}
		t.Logf("已备份 daemon.json → %s", backup)
	}

	restore := func() {
		if backup != "" {
			_, _ = sshx.Run(cl, "cp -a "+backup+" /etc/docker/daemon.json")
			t.Log("已回滚 /etc/docker/daemon.json")
		}
		_, _ = sshx.Run(cl, "systemctl start docker 2>&1")
	}

	must("停止 Docker", "systemctl stop docker.socket 2>/dev/null; systemctl stop docker 2>&1")
	t.Log("开始复制数据（数据量越大耗时越长，请勿关闭窗口）…")
	if _, err := sshx.Run(cl, "command -v rsync >/dev/null 2>&1 && rsync -aHAX --numeric-ids "+shq(root)+"/ "+targetArg+"/ 2>&1 || cp -a "+shq(root)+"/. "+targetArg+"/ 2>&1"); err != nil {
		restore()
		return fmt.Errorf("复制数据失败：%s", friendlySSHErr(err))
	}
	t.Logf("✓ 数据已复制到 %s", target)

	// 写入 daemon.json 的 data-root（保留已有配置）。
	py := `python3 - <<'PY'
import json, os
p = '/etc/docker/daemon.json'
d = {}
if os.path.exists(p):
    try:
        d = json.load(open(p))
    except Exception:
        d = {}
if not isinstance(d, dict):
    d = {}
d['data-root'] = ` + targetArg + `
json.dump(d, open(p, 'w'), indent=2, sort_keys=True)
print('daemon.json updated')
PY`
	if _, err := sshx.Run(cl, py); err != nil {
		restore()
		return fmt.Errorf("写入 daemon.json 失败：%s", friendlySSHErr(err))
	}
	t.Log("✓ 已写入 /etc/docker/daemon.json 的 data-root")

	if _, err := sshx.Run(cl, "systemctl start docker 2>&1"); err != nil {
		restore()
		return fmt.Errorf("启动 Docker 失败：%s", friendlySSHErr(err))
	}
	ok := false
	for i := 0; i < 20; i++ {
		now := strings.TrimSpace(sshx.RunSoft(cl, "docker info --format '{{.DockerRootDir}}' 2>/dev/null"))
		if now == target {
			ok = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !ok {
		restore()
		return fmt.Errorf("迁移后校验失败：Docker 数据目录未指向 %s", target)
	}
	t.Logf("✓ 校验通过：Docker 数据目录现在是 %s", target)

	for _, n := range running {
		if _, err := sshx.Run(cl, "docker start "+shq(n)+" 2>&1"); err != nil {
			t.Logf("⚠ 容器 %s 启动失败，请手动检查", n)
		}
	}
	t.Logf("完成。旧数据仍保留在 %s，确认无误后可手动删除以释放空间。", root)
	s.log(ctx, "host.docker.migrate", "host", h.ID, root+" -> "+target, "ok", 0)
	return nil
}

func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
