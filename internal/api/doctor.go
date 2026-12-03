package api

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

// Issue 是一次系统体检发现的问题。
type Issue struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"` // critical | warning | info
	Detail   string `json:"detail"`
	Fixable  bool   `json:"fixable"`
	FixLabel string `json:"fixLabel,omitempty"`
}

var (
	whitelistUnit = regexp.MustCompile(`^[A-Za-z0-9_.@-]+\.(service|timer|socket)$`)
	vendorUnitRe  = regexp.MustCompile(`^(sys-init|cloud-init|cloud-final|aliyun|tencent|aws-|google-|azure-)`)
)

func (s *Server) hostDoctor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	tg, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, _, err := sshx.Dial(tg)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cl.Close()
	issues := runDoctor(cl)
	writeJSON(w, http.StatusOK, map[string]any{"issues": issues, "checkedAt": time.Now().Unix()})
}

func (s *Server) hostDoctorFix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string   `json:"passphrase"`
		IDs        []string `json:"ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	tg, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, _, err := sshx.Dial(tg)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cl.Close()
	var fixed, failed []string
	for _, id := range req.IDs {
		if err := applyFix(cl, id); err != nil {
			failed = append(failed, id+": "+err.Error())
			continue
		}
		fixed = append(fixed, id)
	}
	issues := runDoctor(cl)
	writeJSON(w, http.StatusOK, map[string]any{
		"fixed": fixed, "failed": failed, "issues": issues, "checkedAt": time.Now().Unix(),
	})
}

func runDoctor(cl *ssh.Client) []Issue {
	var out []Issue

	// 磁盘与 inode
	for _, flag := range []string{"-PT", "-PiT"} {
		raw := sshx.RunSoft(cl, "df "+flag+" -B1 2>/dev/null || df "+strings.Replace(flag, "T", "", 1)+" -B1 2>/dev/null")
		for _, line := range strings.Split(raw, "\n") {
			f := strings.Fields(line)
			if len(f) < 7 || !strings.HasPrefix(f[6], "/") {
				continue
			}
			dev, mnt, typ := f[0], f[6], f[1]
			if typ == "tmpfs" || typ == "devtmpfs" || typ == "squashfs" || strings.HasPrefix(mnt, "/run") || strings.HasPrefix(mnt, "/dev") {
				continue
			}
			used, e1 := strconv.ParseInt(f[3], 10, 64)
			avail, e2 := strconv.ParseInt(f[4], 10, 64)
			if e1 != nil || e2 != nil || used+avail <= 0 {
				continue
			}
			pct := int(used * 100 / (used + avail))
			if pct < 90 {
				continue
			}
			id := "disk:" + mnt
			if flag == "-PiT" {
				id = "inode:" + mnt
			}
			out = append(out, Issue{
				ID: id, Severity: "critical",
				Title:   map[bool]string{true: "inode 用量过高", false: "磁盘空间不足"}[flag == "-PiT"],
				Detail:  fmt.Sprintf("%s（%s）已用 %d%%，设备 %s", mnt, typ, pct, dev),
				Fixable: true, FixLabel: "清理日志与悬空镜像 / 构建缓存（不删运行中的容器与数据）",
			})
		}
	}

	// 负载
	loadRaw := sshx.RunSoft(cl, "cat /proc/loadavg; nproc 2>/dev/null || echo 1")
	lf := strings.Fields(loadRaw)
	if len(lf) >= 2 {
		if l1, err := strconv.ParseFloat(lf[0], 64); err == nil {
			if cores, err2 := strconv.ParseInt(lf[len(lf)-1], 10, 64); err2 == nil && cores > 0 && l1 > float64(cores)*2 {
				out = append(out, Issue{ID: "load", Severity: "warning", Title: "系统负载偏高",
					Detail: fmt.Sprintf("1 分钟负载 %.2f，CPU %d 核；可到「容器管理」看看是否有异常进程或抓取日志", l1, cores)})
			}
		}
	}

	// 内存
	memRaw := sshx.RunSoft(cl, "free -b 2>/dev/null | awk '/^Mem:/{print $7}'")
	if n, err := strconv.ParseInt(strings.TrimSpace(memRaw), 10, 64); err == nil && n > 0 && n < 128*1024*1024 {
		out = append(out, Issue{ID: "mem", Severity: "critical", Title: "可用内存不足",
			Detail: fmt.Sprintf("可用内存仅 %d MB；建议重启异常容器或升级内存", n/1024/1024)})
	}

	// Docker
	if _, err := sshx.Run(cl, "docker info --format '{{.ServerVersion}}'"); err != nil {
		out = append(out, Issue{ID: "docker", Severity: "critical", Title: "Docker 未运行",
			Detail: "无法连接 Docker daemon，容器与 Caddy 都会不可用", Fixable: true, FixLabel: "重启 Docker 服务"})
	}

	// Caddy 容器（只检查已安装过的）
	state := strings.TrimSpace(sshx.RunSoft(cl, "docker inspect -f '{{.State.Running}}' opsbox-caddy 2>/dev/null"))
	if state == "false" {
		out = append(out, Issue{ID: "caddy", Severity: "critical", Title: "Caddy 网关未运行",
			Detail: "opsbox-caddy 容器存在但已停止，站点与证书续期会中断", Fixable: true, FixLabel: "启动 Caddy 容器"})
	}

	// 时间同步
	sync := strings.TrimSpace(sshx.RunSoft(cl, "timedatectl show -p NTPSynchronized --value 2>/dev/null"))
	if sync == "no" {
		out = append(out, Issue{ID: "time", Severity: "warning", Title: "系统时间未同步",
			Detail: "NTP 未同步，可能影响 TLS 证书与日志时间", Fixable: true, FixLabel: "重启时间同步服务"})
	}

	// systemd failed units（仅白名单可自动重启）
	failed := sshx.RunSoft(cl, "systemctl list-units --state=failed --no-legend --plain 2>/dev/null | awk '{print $1}'")
	for _, u := range strings.Fields(failed) {
		if !whitelistUnit.MatchString(u) {
			continue
		}
		if vendorUnitRe.MatchString(u) {
			out = append(out, Issue{ID: "unit:" + u, Severity: "info", Title: "云厂商初始化服务失败",
				Detail: "systemd 单元 " + u + " 处于 failed 状态；通常是云厂商初始化脚本自身报错，重启服务无法修复，可忽略或用 journalctl -u " + u + " 查看原因"})
			continue
		}
		out = append(out, Issue{ID: "unit:" + u, Severity: "warning", Title: "服务启动失败",
			Detail: "systemd 单元 " + u + " 处于 failed 状态", Fixable: true, FixLabel: "重启该服务"})
	}

	sort.SliceStable(out, func(i, j int) bool {
		rank := map[string]int{"critical": 0, "warning": 1, "info": 2}
		return rank[out[i].Severity] < rank[out[j].Severity]
	})
	return out
}

func applyFix(cl *ssh.Client, id string) error {
	switch {
	case strings.HasPrefix(id, "disk:") || strings.HasPrefix(id, "inode:"):
		cmd := "journalctl --vacuum-size=200M >/dev/null 2>&1; docker system prune -f >/dev/null 2>&1; docker builder prune -f >/dev/null 2>&1; find /var/log -type f -name '*.gz' -mtime +7 -delete 2>/dev/null; true"
		_, err := sshx.Run(cl, cmd)
		return err
	case id == "docker":
		sshx.RunSoft(cl, "systemctl restart docker")
		for i := 0; i < 10; i++ {
			if _, err := sshx.Run(cl, "docker info >/dev/null 2>&1"); err == nil {
				return nil
			}
			sshx.RunSoft(cl, "sleep 2")
		}
		return fmt.Errorf("Docker 重启后仍不可用")
	case id == "caddy":
		_, err := sshx.Run(cl, "docker start opsbox-caddy")
		return err
	case id == "time":
		_, err := sshx.Run(cl, "systemctl restart systemd-timesyncd 2>/dev/null || systemctl restart chrony 2>/dev/null || true")
		return err
	case strings.HasPrefix(id, "unit:"):
		unit := strings.TrimPrefix(id, "unit:")
		if !whitelistUnit.MatchString(unit) {
			return fmt.Errorf("不支持的服务 %s", unit)
		}
		sshx.RunSoft(cl, "systemctl restart "+unit)
		for i := 0; i < 5; i++ {
			if strings.TrimSpace(sshx.RunSoft(cl, "systemctl is-active "+unit+" 2>/dev/null")) == "active" {
				return nil
			}
			sshx.RunSoft(cl, "sleep 1")
		}
		return fmt.Errorf("%s 重启后仍未运行（可能是服务配置或脚本本身出错，可用 journalctl -u %s 查看）", unit, unit)
	}
	return fmt.Errorf("未知修复项 %s", id)
}
