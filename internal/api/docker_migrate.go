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
	targetCtd := target + "/containerd"
	targetCtdArg := shq(targetCtd)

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
	// containerd 自己的数据目录（Docker 29 默认使用 containerd 镜像/快照存储，镜像层落在 /var/lib/containerd）。
	ctdRoot := strings.TrimSpace(sshx.RunSoft(cl, "readlink -f /var/lib/containerd 2>/dev/null"))
	ctdExists := ctdRoot != "" && strings.TrimSpace(sshx.RunSoft(cl, "test -d "+shq(ctdRoot)+" && echo yes || echo no")) == "yes"
	if !ctdExists {
		ctdRoot = "/var/lib/containerd"
	}
	t.Logf("当前 Docker 数据目录：%s", root)
	if ctdExists {
		t.Logf("当前 containerd 数据目录：%s", ctdRoot)
	}
	needDocker := root != target
	needCtd := ctdExists && ctdRoot != targetCtd
	if !needDocker && !needCtd {
		return fmt.Errorf("目标路径与当前数据目录相同，无需迁移")
	}

	must("创建目标目录", "mkdir -p "+targetArg)
	if needCtd {
		must("创建 containerd 目标目录", "mkdir -p "+targetCtdArg)
	}

	var total int64
	sizeOf := func(dir string) int64 {
		var n int64
		raw := strings.TrimSpace(sshx.RunSoft(cl, "du -sb "+shq(dir)+" 2>/dev/null | cut -f1"))
		fmt.Sscan(raw, &n)
		return n
	}
	if needDocker {
		n := sizeOf(root)
		total += n
		t.Logf("Docker 现有数据 %s", humanBytes(n))
	}
	if needCtd {
		n := sizeOf(ctdRoot)
		total += n
		t.Logf("containerd 现有数据 %s", humanBytes(n))
	}
	availRaw := strings.TrimSpace(sshx.RunSoft(cl, "df -B1 -P "+targetArg+" 2>/dev/null | tail -1 | awk '{print $4}'"))
	var avail int64
	fmt.Sscan(availRaw, &avail)
	if avail > 0 && total > 0 {
		t.Logf("目标磁盘可用 %s", humanBytes(avail))
		if avail < total {
			return fmt.Errorf("目标磁盘空间不足：需要 %s，可用 %s", humanBytes(total), humanBytes(avail))
		}
	}

	running := []string{}
	for _, n := range strings.Split(sshx.RunSoft(cl, "docker ps --format '{{.Names}}' 2>/dev/null"), "\n") {
		if n = strings.TrimSpace(n); n != "" {
			running = append(running, n)
		}
	}
	if len(running) > 0 {
		t.Logf("迁移前会停止 Docker 与 containerd，运行中的 %d 个容器将在完成后自动启动", len(running))
	}

	// 备份 daemon.json。
	backup := ""
	if needDocker {
		if out := strings.TrimSpace(sshx.RunSoft(cl, "test -f /etc/docker/daemon.json && echo yes || echo no")); out == "yes" {
			backup = "/etc/docker/daemon.json.opsbox-bak-" + time.Now().Format("20060102150405")
			if _, err := sshx.Run(cl, "cp -a /etc/docker/daemon.json "+backup); err != nil {
				return fmt.Errorf("备份 daemon.json 失败：%s", friendlySSHErr(err))
			}
			t.Logf("已备份 daemon.json → %s", backup)
		}
	}
	ctdBackup := ctdRoot + ".opsbox-bak-" + time.Now().Format("20060102150405")

	restore := func() {
		if backup != "" {
			_, _ = sshx.Run(cl, "cp -a "+backup+" /etc/docker/daemon.json")
			t.Log("已回滚 /etc/docker/daemon.json")
		}
		if needCtd {
			// 把 containerd 软链还原为原来的数据目录。
			_, _ = sshx.Run(cl, "if [ -L "+shq(ctdRoot)+" ] && [ -e "+shq(ctdBackup)+" ]; then rm -f "+shq(ctdRoot)+" && mv "+shq(ctdBackup)+" "+shq(ctdRoot)+"; fi")
			t.Log("已回滚 containerd 数据目录")
		}
		_, _ = sshx.Run(cl, "systemctl start containerd 2>&1")
		_, _ = sshx.Run(cl, "systemctl start docker 2>&1")
	}

	must("停止 Docker 与 containerd", "systemctl stop docker.socket 2>/dev/null; systemctl stop docker 2>&1; systemctl stop containerd 2>&1")
	copyTree := func(src, dst string) error {
		cmd := "command -v rsync >/dev/null 2>&1 && rsync -aHAX --numeric-ids " + shq(src) + "/ " + shq(dst) + "/ 2>&1 || cp -a " + shq(src) + "/. " + shq(dst) + "/ 2>&1"
		_, err := sshx.Run(cl, cmd)
		return err
	}
	t.Log("开始复制数据（数据量越大耗时越长，请勿关闭窗口）…")
	if needDocker {
		if err := copyTree(root, target); err != nil {
			restore()
			return fmt.Errorf("复制 Docker 数据失败：%s", friendlySSHErr(err))
		}
		t.Logf("✓ Docker 数据已复制到 %s", target)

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
	}
	if needCtd {
		if err := copyTree(ctdRoot, targetCtd); err != nil {
			restore()
			return fmt.Errorf("复制 containerd 数据失败：%s", friendlySSHErr(err))
		}
		t.Logf("✓ containerd 数据已复制到 %s", targetCtd)
		if _, err := sshx.Run(cl, "mv "+shq(ctdRoot)+" "+shq(ctdBackup)+" && ln -s "+targetCtdArg+" "+shq(ctdRoot)); err != nil {
			restore()
			return fmt.Errorf("切换 containerd 数据目录失败：%s", friendlySSHErr(err))
		}
		t.Logf("✓ 已把 %s 指向 %s（旧目录保留在 %s）", ctdRoot, targetCtd, ctdBackup)
	}

	if _, err := sshx.Run(cl, "systemctl start containerd 2>&1"); err != nil {
		restore()
		return fmt.Errorf("启动 containerd 失败：%s", friendlySSHErr(err))
	}
	if _, err := sshx.Run(cl, "systemctl start docker 2>&1"); err != nil {
		restore()
		return fmt.Errorf("启动 Docker 失败：%s", friendlySSHErr(err))
	}
	ok := true
	if needDocker {
		got := false
		for i := 0; i < 30; i++ {
			now := strings.TrimSpace(sshx.RunSoft(cl, "docker info --format '{{.DockerRootDir}}' 2>/dev/null"))
			if now == target {
				got = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !got {
			ok = false
			t.Logf("✗ 校验失败：Docker 数据目录未指向 %s", target)
		} else {
			t.Logf("✓ 校验通过：Docker 数据目录现在是 %s", target)
		}
	}
	if needCtd {
		got := false
		for i := 0; i < 20; i++ {
			now := strings.TrimSpace(sshx.RunSoft(cl, "readlink -f "+shq(ctdRoot)+" 2>/dev/null"))
			active := strings.TrimSpace(sshx.RunSoft(cl, "systemctl is-active containerd 2>/dev/null"))
			if now == targetCtd && active == "active" {
				got = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !got {
			ok = false
			t.Logf("✗ 校验失败：containerd 数据目录未指向 %s 或服务未启动", targetCtd)
		} else {
			t.Logf("✓ 校验通过：containerd 数据目录现在是 %s", targetCtd)
		}
	}
	if !ok {
		restore()
		return fmt.Errorf("迁移后校验失败")
	}

	for _, n := range running {
		if _, err := sshx.Run(cl, "docker start "+shq(n)+" 2>&1"); err != nil {
			t.Logf("⚠ 容器 %s 启动失败，请手动检查", n)
		}
	}
	olds := []string{}
	if needDocker {
		olds = append(olds, root)
	}
	if needCtd {
		olds = append(olds, ctdBackup)
	}
	t.Logf("完成。旧数据仍保留在 %s，确认无误后可手动删除以释放空间。", strings.Join(olds, "、"))
	desc := root + " -> " + target
	if needCtd {
		desc += "；containerd " + ctdRoot + " -> " + targetCtd
	}
	s.log(ctx, "host.docker.migrate", "host", h.ID, desc, "ok", 0)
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
