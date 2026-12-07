package api

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

// transferCaps 描述主机是否支持 rsync 通道：本机有 rsync、目标有 rsync、认证方式可用。
type transferCaps struct {
	LocalRsync   bool   `json:"localRsync"`
	RemoteRsync  bool   `json:"remoteRsync"`
	CanRsync     bool   `json:"canRsync"`
	LocalVersion string `json:"localVersion,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

func (s *Server) transferCaps(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	caps := transferCaps{}
	if h.Protocol == "ftp" {
		caps.Reason = "FTP 主机不支持 rsync"
		writeJSON(w, http.StatusOK, caps)
		return
	}
	if p, err := exec.LookPath("rsync"); err == nil {
		caps.LocalRsync = true
		if out, err := exec.Command(p, "--version").Output(); err == nil {
			line, _, _ := strings.Cut(string(out), "\n")
			caps.LocalVersion = strings.TrimSpace(line)
		}
	}
	target, err := s.target(ctx, h, r.URL.Query().Get("passphrase"))
	if err != nil {
		caps.Reason = err.Error()
		writeJSON(w, http.StatusOK, caps)
		return
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(ctx, h)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		caps.Reason = "SSH 连接失败: " + err.Error()
		writeJSON(w, http.StatusOK, caps)
		return
	}
	if out := strings.TrimSpace(sshx.RunSoft(client, "command -v rsync")); out != "" {
		caps.RemoteRsync = true
	}
	client.Close()
	if !caps.LocalRsync {
		caps.Reason = "本机未安装 rsync（macOS 可执行 brew install rsync）"
	} else if !caps.RemoteRsync {
		caps.Reason = "目标服务器未安装 rsync"
	} else {
		caps.CanRsync = true
	}
	writeJSON(w, http.StatusOK, caps)
}

// rsyncUpload 接收原始文件体，落到本机临时文件后用 rsync 推到远端目录，返回任务 id。
func (s *Server) rsyncUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h, err := s.Store.GetHost(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Protocol == "ftp" {
		writeErr(w, http.StatusBadRequest, "FTP 主机不支持 rsync")
		return
	}
	dir := r.URL.Query().Get("dir")
	if !validRemoteDir(dir) {
		writeErr(w, http.StatusBadRequest, "目录不合法")
		return
	}
	name := ""
	if v := r.Header.Get("X-File-Name"); v != "" {
		if b, err := base64.StdEncoding.DecodeString(v); err == nil {
			name = string(b)
		}
	}
	if name == "" || strings.ContainsAny(name, "/\\\x00") {
		writeErr(w, http.StatusBadRequest, "文件名不合法")
		return
	}
	rsyncBin, err := exec.LookPath("rsync")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "本机未安装 rsync")
		return
	}
	if strings.Contains(dir, " ") {
		writeErr(w, http.StatusBadRequest, "目录含空格时暂不支持 rsync，请用普通上传")
		return
	}
	passphrase := r.URL.Query().Get("passphrase")
	target, err := s.target(ctx, h, passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(ctx, h)
	}

	tmpDir, err := os.MkdirTemp("", "opsbox-rsync-")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建临时目录失败")
		return
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmpDir)
		}
	}()
	localPath := path.Join(tmpDir, name)
	f, err := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "写入临时文件失败")
		return
	}
	n, err := io.Copy(f, r.Body)
	f.Close()
	if err != nil || n == 0 {
		writeErr(w, http.StatusBadRequest, "上传内容为空或接收失败")
		return
	}

	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(ctx, h)
	}
	client, khLine, err := sshx.DialKeyLine(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败: "+err.Error())
		return
	}
	if strings.TrimSpace(sshx.RunSoft(client, "command -v rsync")) == "" {
		client.Close()
		writeErr(w, http.StatusBadRequest, "目标服务器未安装 rsync")
		return
	}
	client.Close()

	khPath := path.Join(tmpDir, "known_hosts")
	if err := os.WriteFile(khPath, []byte(khLine+"\n"), 0o600); err != nil {
		writeErr(w, http.StatusInternalServerError, "写入 known_hosts 失败")
		return
	}

	secret := passphrase
	if h.AuthType == "password" {
		secret = target.Password
	}
	askpass := ""
	if secret != "" {
		askpass = path.Join(tmpDir, "askpass.sh")
		script := "#!/bin/sh\nprintf '%s\\n' " + shQuote(secret) + "\n"
		if err := os.WriteFile(askpass, []byte(script), 0o700); err != nil {
			writeErr(w, http.StatusInternalServerError, "写入 askpass 失败")
			return
		}
	}

	t := s.Deploy.Tasks.Start("rsync", "rsync 上传 "+name+" → "+h.Alias, h.ID)
	ok = true
	go func() {
		defer os.RemoveAll(tmpDir)
		err := runRsyncUpload(t, rsyncBin, target, h, localPath, dir, khPath, askpass, secret)
		t.Finish(err)
	}()
	writeJSON(w, http.StatusOK, map[string]any{"taskId": t.ID, "name": name})
}

func validRemoteDir(dir string) bool {
	if !strings.HasPrefix(dir, "/") || strings.Contains(dir, "\x00") {
		return false
	}
	for _, seg := range strings.Split(dir, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func runRsyncUpload(t *task.Task, rsyncBin string, target sshx.Target, h *store.Host, localPath, dir, khPath, askpass, secret string) error {
	port := h.Port
	if port <= 0 {
		port = 22
	}
	sshParts := []string{"ssh"}
	if target.AuthType == "key" && target.KeyPath != "" {
		sshParts = append(sshParts, "-i", target.KeyPath)
	}
	sshParts = append(sshParts, "-p", strconv.Itoa(port),
		"-o", "IdentitiesOnly=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile="+khPath,
		"-o", "ConnectTimeout=15")
	if askpass == "" {
		sshParts = append(sshParts, "-o", "BatchMode=yes")
	}
	quoted := make([]string, len(sshParts))
	for i, p := range sshParts {
		quoted[i] = shQuote(p)
	}
	dest := fmt.Sprintf("%s@%s:%s/", target.Username, target.IP, strings.TrimRight(dir, "/"))
	if target.Username == "" {
		dest = fmt.Sprintf("%s:%s/", target.IP, strings.TrimRight(dir, "/"))
	}
	args := rsyncFlags(rsyncBin)
	args = append(args, "-e", strings.Join(quoted, " "), localPath, dest)
	cmd := exec.Command(rsyncBin, args...)
	cmd.Env = append(os.Environ(), "DISPLAY=:0")
	if askpass != "" {
		cmd.Env = append(cmd.Env, "SSH_ASKPASS="+askpass, "SSH_ASKPASS_REQUIRE=force")
	}
	pw := &progressWriter{t: t, lastPct: -1}
	cmd.Stdout = pw
	cmd.Stderr = pw
	t.Logf("rsync %s → %s@%s:%s/", localPath, target.Username, target.IP, dir)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rsync 失败: %w", err)
	}
	t.Logf("上传完成")
	return nil
}

// rsyncFlags 按本机 rsync 实现选择参数：macOS 自带 openrsync 不支持 -s / --info=progress2。
func rsyncFlags(bin string) []string {
	out, _ := exec.Command(bin, "--version").Output()
	if strings.Contains(strings.ToLower(string(out)), "openrsync") {
		return []string{"-a", "--partial", "--progress"}
	}
	return []string{"-a", "-s", "--partial", "--info=progress2"}
}

var pctRe = regexp.MustCompile(`(\d{1,3})%`)

type progressWriter struct {
	t       *task.Task
	buf     []byte
	lastPct int
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.buf = append(p.buf, b...)
	for {
		i := strings.IndexAny(string(p.buf), "\r\n")
		if i < 0 {
			if len(p.buf) > 4096 {
				p.flush(string(p.buf))
				p.buf = p.buf[:0]
			}
			break
		}
		line := string(p.buf[:i])
		p.buf = p.buf[i+1:]
		p.flush(line)
	}
	return len(b), nil
}

func (p *progressWriter) flush(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if m := pctRe.FindStringSubmatch(line); m != nil {
		pct, _ := strconv.Atoi(m[1])
		if pct == p.lastPct || (pct < 100 && pct-p.lastPct < 5) {
			return
		}
		p.lastPct = pct
		p.t.Logf("%s", line)
		return
	}
	p.t.Logf("%s", line)
}
