package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

func backupQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const backupDir = "/opt/opsbox/backups"
const backupBusybox = "busybox:stable"

var backupNameRe = regexp.MustCompile(`^opsbox-backup-\d{8}-\d{6}\.tar$`)

type backupOpts struct {
	Passphrase string `json:"passphrase"`
	StopApps   bool   `json:"stopApps"`
	Volumes    bool   `json:"volumes"`
}

func (s *Server) backupTask(ctx context.Context, h *store.Host, passphrase, title string, fn func(cl *ssh.Client, t *task.Task) error) (*task.Task, error) {
	var target sshx.Target
	target, err := s.target(ctx, h, passphrase)
	if err != nil {
		return nil, err
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(ctx, h)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		return nil, err
	}
	t := s.Deploy.Tasks.Start("backup", title, h.ID)
	go func() {
		defer client.Close()
		err := fn(client, t)
		t.Finish(err)
	}()
	return t, nil
}

func (s *Server) hostBackupRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req backupOpts
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := s.backupTask(ctx, h, req.Passphrase, "备份 "+h.Alias, func(cl *ssh.Client, t *task.Task) error {
		return runBackup(cl, req.StopApps, req.Volumes, func(f string, a ...any) { t.Logf(f, a...) })
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"taskId": t.ID, "message": "备份任务已开始，可在任务日志里查看进度"})
}

func runBackup(cl *ssh.Client, stopApps, volumes bool, logf func(string, ...any)) error {
	ts := time.Now().Format("20060102-150405")
	stage := backupDir + "/stage-" + ts
	logf("创建临时目录 %s", stage)
	if _, err := sshx.Run(cl, "mkdir -p "+stage); err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer sshx.RunSoft(cl, "rm -rf "+stage)

	stopped := []string{}
	if stopApps {
		out := sshx.RunSoft(cl, `docker ps --format '{{.Names}}' | grep -E '^opsbox-' | grep -vx 'opsbox-caddy' || true`)
		for _, name := range strings.Split(strings.TrimSpace(out), "\n") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			logf("暂停应用容器 %s", name)
			if _, err := sshx.Run(cl, "docker stop "+backupQuote(name)); err == nil {
				stopped = append(stopped, name)
			}
		}
		defer func() {
			for _, name := range stopped {
				logf("恢复容器 %s", name)
				sshx.RunSoft(cl, "docker start "+backupQuote(name))
			}
		}()
	}

	logf("收集系统信息（crontab、ufw、docker）")
	meta := strings.Join([]string{
		"crontab -l > " + stage + "/meta-crontab.txt 2>/dev/null || true",
		"ufw status numbered > " + stage + "/meta-ufw.txt 2>&1 || true",
		"docker ps -a --format '{{.Names}}\t{{.Image}}\t{{.Status}}' > " + stage + "/meta-containers.txt 2>&1 || true",
		"docker images --format '{{.Repository}}:{{.Tag}}\t{{.Size}}' > " + stage + "/meta-images.txt 2>&1 || true",
	}, "; ")
	if _, err := sshx.Run(cl, meta); err != nil {
		logf("警告：部分系统信息收集失败：%v", err)
	}

	dirs := []string{}
	for _, d := range []string{"apps", "edge", "static"} {
		if _, err := sshx.Run(cl, "test -d /opt/opsbox/"+d); err == nil {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return fmt.Errorf("服务器上没有可备份的 OpsBox 目录")
	}
	logf("打包文件：%s", strings.Join(dirs, " "))
	if _, err := sshx.Run(cl, "tar -cf "+stage+"/files.tar -C /opt/opsbox "+strings.Join(dirs, " ")); err != nil {
		return fmt.Errorf("打包文件失败: %w", err)
	}

	if volumes {
		out := sshx.RunSoft(cl, `docker ps -aq --filter name=opsbox- | xargs -r docker inspect --format '{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}}{{"\n"}}{{end}}{{end}}' 2>/dev/null | sort -u || true`)
		seen := map[string]bool{}
		vols := []string{}
		for _, v := range strings.Split(strings.TrimSpace(out), "\n") {
			v = strings.TrimSpace(v)
			if v != "" && !seen[v] {
				seen[v] = true
				vols = append(vols, v)
			}
		}
		if len(vols) > 0 {
			logf("检查备份工具镜像 %s", backupBusybox)
			if _, err := sshx.Run(cl, "docker image inspect "+backupBusybox+" >/dev/null 2>&1"); err != nil {
				if _, err := sshx.Run(cl, "docker pull "+backupBusybox); err != nil {
					logf("警告：无法拉取 %s，跳过数据卷备份", backupBusybox)
				}
			}
			for _, v := range vols {
				logf("备份数据卷 %s", v)
				fn := "vol-" + base64.RawURLEncoding.EncodeToString([]byte(v)) + ".tar.gz"
				cmd := fmt.Sprintf("docker run --rm -v %s:/v:ro -v %s:/b %s tar czf /b/%s -C /v .", backupQuote(v), stage, backupBusybox, fn)
				if _, err := sshx.Run(cl, cmd); err != nil {
					logf("警告：数据卷 %s 备份失败：%v", v, err)
				}
			}
		}
	}

	name := "opsbox-backup-" + ts + ".tar"
	logf("生成备份文件 %s", name)
	if _, err := sshx.Run(cl, "tar -cf "+backupDir+"/"+name+" -C "+stage+" ."); err != nil {
		return fmt.Errorf("生成备份文件失败: %w", err)
	}
	size := strings.TrimSpace(sshx.RunSoft(cl, "stat -c %s "+backupDir+"/"+name))
	logf("完成，大小 %s 字节", size)
	return nil
}

func (s *Server) hostBackupList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req backupOpts
	_ = decodeJSON(r, &req)
	target, err := s.target(ctx, h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer client.Close()
	out := sshx.RunSoft(client, "find "+backupDir+" -maxdepth 1 -name 'opsbox-backup-*.tar' -printf '%f|%s|%T@\\n' 2>/dev/null | sort -r || true")
	items := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "|")
		if len(parts) != 3 {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		sec, _ := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		items = append(items, map[string]any{
			"name": parts[0], "size": size,
			"createdAt": time.Unix(int64(sec), 0).Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": items})
}

// hostBackupUpload 接收浏览器上传的备份文件，落到服务器的备份目录。
func (s *Server) hostBackupUpload(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<30)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "解析上传内容失败（单个备份最多 8GB）")
		return
	}
	pass := r.FormValue("passphrase")
	name := filepath.Base(strings.TrimSpace(r.FormValue("name")))
	if name == "." || name == "/" || name == "" {
		writeErr(w, http.StatusBadRequest, "缺少备份文件名")
		return
	}
	if !backupNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "备份文件名不合法，应为 opsbox-backup-YYYYMMDD-HHMMSS.tar")
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "缺少文件内容")
		return
	}
	defer f.Close()

	tg, err := s.target(r.Context(), h, pass)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, _, err := sshx.Dial(tg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "无法打开 SFTP："+err.Error())
		return
	}
	defer sc.Close()
	sshx.RunSoft(cl, "mkdir -p "+backupDir)
	tmp := backupDir + "/.upload-" + name
	dst := backupDir + "/" + name
	out, err := sc.Create(tmp)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "写入失败："+err.Error())
		return
	}
	n, cerr := io.Copy(out, f)
	out.Close()
	if cerr != nil {
		sshx.RunSoft(cl, "rm -f "+tmp)
		writeErr(w, http.StatusBadGateway, "上传中断："+cerr.Error())
		return
	}
	if err := sc.Rename(tmp, dst); err != nil {
		// 部分 SFTP 服务不支持覆盖，先删旧文件再重命名。
		sc.Remove(dst)
		if err2 := sc.Rename(tmp, dst); err2 != nil {
			sshx.RunSoft(cl, "rm -f "+tmp)
			writeErr(w, http.StatusBadGateway, "保存失败："+err2.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "size": n})
}

func (s *Server) hostBackupDownload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	name := r.URL.Query().Get("name")
	if !backupNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	target, err := s.target(ctx, h, r.URL.Query().Get("passphrase"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer sess.Close()
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	sess.Stdout = w
	sess.Stderr = w
	if err := sess.Run("cat " + backupDir + "/" + name); err != nil {
		return
	}
}

func (s *Server) hostBackupDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Name       string `json:"name"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !backupNameRe.MatchString(req.Name) {
		writeErr(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	target, err := s.target(ctx, h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer client.Close()
	if out, err := sshx.Run(client, "rm -f "+backupDir+"/"+req.Name); err != nil {
		writeErr(w, http.StatusBadGateway, "删除失败: "+out+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) hostBackupRestore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Name       string `json:"name"`
		Passphrase string `json:"passphrase"`
		Volumes    bool   `json:"volumes"`
		Restart    bool   `json:"restart"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !backupNameRe.MatchString(req.Name) {
		writeErr(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	t, err := s.backupTask(ctx, h, req.Passphrase, "恢复 "+h.Alias, func(cl *ssh.Client, t *task.Task) error {
		return runRestore(cl, req.Name, req.Volumes, req.Restart, func(f string, a ...any) { t.Logf(f, a...) })
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"taskId": t.ID, "message": "恢复任务已开始"})
}

func runRestore(cl *ssh.Client, name string, volumes, restart bool, logf func(string, ...any)) error {
	ts := time.Now().Format("20060102-150405")
	tmp := "/tmp/opsbox-restore-" + ts
	logf("解包备份 %s", name)
	if _, err := sshx.Run(cl, "mkdir -p "+tmp+" && tar -xf "+backupDir+"/"+name+" -C "+tmp); err != nil {
		return fmt.Errorf("解包失败: %w", err)
	}
	defer sshx.RunSoft(cl, "rm -rf "+tmp)

	if _, err := sshx.Run(cl, "test -f "+tmp+"/files.tar"); err != nil {
		return fmt.Errorf("备份内容不完整：缺少 files.tar")
	}
	logf("恢复应用与站点文件到 /opt/opsbox")
	if _, err := sshx.Run(cl, "mkdir -p /opt/opsbox && tar -xf "+tmp+"/files.tar -C /opt/opsbox"); err != nil {
		return fmt.Errorf("恢复文件失败: %w", err)
	}

	if volumes {
		out := sshx.RunSoft(cl, "find "+tmp+" -maxdepth 1 -name 'vol-*.tar.gz' -printf '%f\\n' 2>/dev/null || true")
		needBusybox := false
		files := []string{}
		for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
			if strings.HasSuffix(strings.TrimSpace(f), ".tar.gz") {
				files = append(files, strings.TrimSpace(f))
			}
		}
		if len(files) > 0 {
			if _, err := sshx.Run(cl, "docker image inspect "+backupBusybox+" >/dev/null 2>&1"); err != nil {
				needBusybox = true
			}
			if needBusybox {
				if _, err := sshx.Run(cl, "docker pull "+backupBusybox); err != nil {
					logf("警告：无法拉取 %s，跳过数据卷恢复", backupBusybox)
					files = nil
				}
			}
		}
		for _, f := range files {
			enc := strings.TrimSuffix(strings.TrimPrefix(f, "vol-"), ".tar.gz")
			raw, derr := base64.RawURLEncoding.DecodeString(enc)
			if derr != nil {
				continue
			}
			vol := string(raw)
			logf("恢复数据卷 %s", vol)
			sshx.RunSoft(cl, "docker volume create "+backupQuote(vol))
			cmd := fmt.Sprintf("docker run --rm -v %s:/v -v %s:/r:ro %s tar xzf /r/%s -C /v", backupQuote(vol), tmp, backupBusybox, f)
			if _, err := sshx.Run(cl, cmd); err != nil {
				logf("警告：数据卷 %s 恢复失败", vol)
			}
		}
	}

	if restart {
		logf("重启已部署的应用容器")
		sshx.RunSoft(cl, `for f in /opt/opsbox/apps/*/compose.yaml; do [ -f "$f" ] || continue; docker compose -f "$f" --project-directory "$(dirname "$f")" up -d 2>&1 | tail -n 5; done`)
		logf("重载 Caddy")
		sshx.RunSoft(cl, "docker exec opsbox-caddy caddy reload --config /etc/caddy/Caddyfile 2>&1 || docker restart opsbox-caddy 2>&1 || true")
	}
	logf("恢复完成（crontab/UFW 规则未自动恢复，参考 meta-*.txt）")
	return nil
}
