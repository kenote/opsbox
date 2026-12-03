package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

// 计划任务：直接维护目标机器当前用户的 crontab（root 用户即系统级）。
// 只做最小安全校验：5 段 cron 表达式或 @reboot/@daily 等快捷词；命令不允许换行。

var cronScheduleRe = regexp.MustCompile(`^(@(reboot|yearly|annually|monthly|weekly|daily|midnight|hourly)|[0-9A-Za-z*/,?+\-]+(\s+[0-9A-Za-z*/,?+\-]+){4})$`)

func (s *Server) cronClient(ctx context.Context, id, passphrase string) (*ssh.Client, error) {
	h, err := s.Store.GetHost(ctx, id)
	if err != nil {
		return nil, errNoHost
	}
	target, err := s.target(ctx, h, passphrase)
	if err != nil {
		return nil, err
	}
	c, _, err := sshx.Dial(target)
	return c, err
}

var errNoHost = errString("主机不存在")

type errString string

func (e errString) Error() string { return string(e) }

func readCrontab(c *ssh.Client) []string {
	out := sshx.RunSoft(c, "crontab -l 2>/dev/null")
	lines := []string{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimRight(ln, "\r")
		if strings.Contains(ln, "no crontab for") {
			continue
		}
		if strings.TrimSpace(ln) == "" {
			continue
		}
		lines = append(lines, ln)
	}
	return lines
}

func writeCrontab(c *ssh.Client, lines []string) error {
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	return runWithInput(c, "crontab -", content)
}

// runWithInput 以 stdin 方式执行命令并返回合并输出。
func runWithInput(c *ssh.Client, cmd, input string) error {
	sess, err := c.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = strings.NewReader(input)
	out, err := sess.CombinedOutput(cmd)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errString(msg)
	}
	return nil
}

// hostCron 读取当前 crontab 原始行（含注释与环境变量行）。
func (s *Server) hostCron(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	c, err := s.cronClient(r.Context(), chi.URLParam(r, "id"), req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer c.Close()
	writeJSON(w, http.StatusOK, map[string]any{"lines": readCrontab(c)})
}

func (s *Server) cronAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Schedule   string `json:"schedule"`
		Command    string `json:"command"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Schedule = strings.TrimSpace(req.Schedule)
	req.Command = strings.TrimSpace(req.Command)
	if req.Schedule == "" || !cronScheduleRe.MatchString(req.Schedule) {
		writeErr(w, http.StatusBadRequest, "时间表达式不合法：需要 5 段 cron（如 0 3 * * *）或 @reboot/@daily 等")
		return
	}
	if req.Command == "" {
		writeErr(w, http.StatusBadRequest, "命令不能为空")
		return
	}
	if strings.ContainsAny(req.Command, "\n\r") {
		writeErr(w, http.StatusBadRequest, "命令不能包含换行")
		return
	}
	c, err := s.cronClient(r.Context(), chi.URLParam(r, "id"), req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer c.Close()
	lines := readCrontab(c)
	lines = append(lines, req.Schedule+" "+req.Command)
	if err := writeCrontab(c, lines); err != nil {
		writeErr(w, http.StatusBadGateway, "写入 crontab 失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lines": lines})
}

func (s *Server) cronDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Index      int    `json:"index"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := s.cronClient(r.Context(), chi.URLParam(r, "id"), req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer c.Close()
	lines := readCrontab(c)
	if req.Index < 0 || req.Index >= len(lines) {
		writeErr(w, http.StatusBadRequest, "任务不存在，请刷新后重试")
		return
	}
	if strings.HasPrefix(strings.TrimSpace(lines[req.Index]), "#") {
		writeErr(w, http.StatusBadRequest, "只能删除已启用的任务")
		return
	}
	lines = append(lines[:req.Index], lines[req.Index+1:]...)
	if err := writeCrontab(c, lines); err != nil {
		writeErr(w, http.StatusBadGateway, "写入 crontab 失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lines": lines})
}

// cronToggle 用 "#opsbox-off " 前缀注释/恢复一条任务。
func (s *Server) cronToggle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Index      int    `json:"index"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := s.cronClient(r.Context(), chi.URLParam(r, "id"), req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer c.Close()
	lines := readCrontab(c)
	if req.Index < 0 || req.Index >= len(lines) {
		writeErr(w, http.StatusBadRequest, "任务不存在，请刷新后重试")
		return
	}
	ln := lines[req.Index]
	const off = "#opsbox-off "
	switch {
	case strings.HasPrefix(ln, off):
		lines[req.Index] = strings.TrimPrefix(ln, off)
	case strings.HasPrefix(strings.TrimSpace(ln), "#"):
		writeErr(w, http.StatusBadRequest, "该行是普通注释，不能启用")
		return
	default:
		lines[req.Index] = off + ln
	}
	if err := writeCrontab(c, lines); err != nil {
		writeErr(w, http.StatusBadGateway, "写入 crontab 失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lines": lines})
}
