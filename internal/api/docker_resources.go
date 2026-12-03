package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
)

type dockerVolume struct {
	Name       string `json:"name"`
	Driver     string `json:"driver"`
	Mountpoint string `json:"mountpoint"`
}

type dockerNetwork struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
	Scope  string `json:"scope"`
}

var (
	volumeNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,120}$`)
	networkNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,120}$`)
	netDriverRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,20}$`)
)

func parseVolumes(out string) []dockerVolume {
	vs := []dockerVolume{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var v struct {
			Name       string `json:"Name"`
			Driver     string `json:"Driver"`
			Mountpoint string `json:"Mountpoint"`
		}
		if err := json.Unmarshal([]byte(line), &v); err == nil && v.Name != "" {
			vs = append(vs, dockerVolume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint})
		}
	}
	return vs
}

func parseNetworks(out string) []dockerNetwork {
	ns := []dockerNetwork{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var n struct {
			Name   string `json:"Name"`
			Driver string `json:"Driver"`
			Scope  string `json:"Scope"`
		}
		if err := json.Unmarshal([]byte(line), &n); err == nil && n.Name != "" {
			ns = append(ns, dockerNetwork{Name: n.Name, Driver: n.Driver, Scope: n.Scope})
		}
	}
	return ns
}

// dockerVolumeOp 新建/删除数据卷。
func (s *Server) dockerVolumeOp(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
		Op         string `json:"op"`
		Name       string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if req.Op != "create" && req.Op != "rm" {
		writeErr(w, http.StatusBadRequest, "未知操作")
		return
	}
	if !volumeNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "卷名不合法（字母数字开头，可含 _ . -）")
		return
	}
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	out, err := sshx.Run(cl, "docker volume "+req.Op+" "+shq(name)+" 2>&1")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "操作失败："+strings.TrimSpace(out))
		return
	}
	s.log(r.Context(), "host.docker.volume."+req.Op, "host", h.ID, name, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out)})
}

// dockerNetworkOp 新建/删除网络。
func (s *Server) dockerNetworkOp(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
		Op         string `json:"op"`
		Name       string `json:"name"`
		Driver     string `json:"driver"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if req.Op != "create" && req.Op != "rm" {
		writeErr(w, http.StatusBadRequest, "未知操作")
		return
	}
	if !networkNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "网络名不合法（字母数字开头，可含 _ . -）")
		return
	}
	if name == "bridge" || name == "host" || name == "none" {
		writeErr(w, http.StatusBadRequest, "内置网络 "+name+" 不允许删除或重建")
		return
	}
	driver := strings.TrimSpace(req.Driver)
	if driver == "" {
		driver = "bridge"
	}
	if !netDriverRe.MatchString(driver) {
		writeErr(w, http.StatusBadRequest, "网络驱动不合法")
		return
	}
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	cmd := "docker network " + req.Op + " " + shq(name) + " 2>&1"
	if req.Op == "create" {
		cmd = "docker network create --driver " + shq(driver) + " " + shq(name) + " 2>&1"
	}
	out, err := sshx.Run(cl, cmd)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "操作失败："+strings.TrimSpace(out))
		return
	}
	s.log(r.Context(), "host.docker.network."+req.Op, "host", h.ID, name, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out)})
}
