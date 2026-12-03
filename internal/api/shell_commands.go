package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

const quickCmdsKey = "shell.commands"

type quickCmd struct {
	Name  string `json:"name"`
	Group string `json:"group,omitempty"`
	Cmd   string `json:"cmd"`
}

// defaultShellCommands 是首次使用时的内置快捷命令，可在「设置」里修改或删除。
func defaultShellCommands() []quickCmd {
	return []quickCmd{
		{Name: "版本", Group: "系统", Cmd: "uname -a"},
		{Name: "负载", Group: "系统", Cmd: "uptime"},
		{Name: "内存", Group: "系统", Cmd: "free -h"},
		{Name: "磁盘", Group: "系统", Cmd: "df -h"},
		{Name: "块设备", Group: "系统", Cmd: "lsblk"},
		{Name: "端口", Group: "系统", Cmd: "ss -lntp"},
		{Name: "容器", Group: "Docker", Cmd: "docker ps -a"},
		{Name: "镜像", Group: "Docker", Cmd: "docker images"},
		{Name: "资源", Group: "Docker", Cmd: "docker stats --no-stream"},
		{Name: "日志", Group: "Docker", Cmd: "journalctl -u docker --no-pager -n 50"},
		{Name: "Caddy", Group: "服务", Cmd: "systemctl status caddy --no-pager"},
		{Name: "UFW", Group: "服务", Cmd: "ufw status verbose"},
		{Name: "网络", Group: "服务", Cmd: "ip -br addr"},
	}
}

func (s *Server) getShellCommands(w http.ResponseWriter, r *http.Request) {
	raw := s.Store.GetSetting(r.Context(), quickCmdsKey, "")
	cmds := []quickCmd{}
	if strings.TrimSpace(raw) == "" {
		cmds = defaultShellCommands()
		if b, err := json.Marshal(cmds); err == nil {
			_ = s.Store.SetSetting(r.Context(), quickCmdsKey, string(b))
		}
	} else {
		_ = json.Unmarshal([]byte(raw), &cmds)
	}
	if cmds == nil {
		cmds = []quickCmd{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
}

func (s *Server) putShellCommands(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Commands []quickCmd `json:"commands"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Commands) > 100 {
		writeErr(w, http.StatusBadRequest, "自定义命令最多 100 条")
		return
	}
	seen := map[string]bool{}
	out := make([]quickCmd, 0, len(req.Commands))
	for i, c := range req.Commands {
		name := strings.TrimSpace(c.Name)
		cmd := strings.TrimSpace(c.Cmd)
		if name == "" || cmd == "" {
			writeErr(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条：名称和命令都不能为空")
			return
		}
		if len([]rune(name)) > 40 {
			writeErr(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条：名称最多 40 个字符")
			return
		}
		cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
		if len(cmd) > 4000 {
			writeErr(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条：命令最多 4000 字符")
			return
		}
		group := strings.TrimSpace(c.Group)
		if len([]rune(group)) > 20 {
			writeErr(w, http.StatusBadRequest, "第 "+strconv.Itoa(i+1)+" 条：分组最多 20 个字符")
			return
		}
		key := strings.ToLower(name)
		if seen[key] {
			writeErr(w, http.StatusBadRequest, "名称重复："+name)
			return
		}
		seen[key] = true
		out = append(out, quickCmd{Name: name, Group: group, Cmd: cmd})
	}
	raw, _ := json.Marshal(out)
	if err := s.Store.SetSetting(r.Context(), quickCmdsKey, string(raw)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": out})
}
