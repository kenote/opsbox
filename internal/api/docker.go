package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

type dockerContainer struct {
	ID      string `json:"id"`
	Names   string `json:"names"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Ports   string `json:"ports"`
	Created string `json:"createdAt"`
}

type dockerImage struct {
	ID         string `json:"id"`
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Size       string `json:"size"`
	Created    string `json:"createdSince"`
}

type dockerState struct {
	Installed  bool              `json:"installed"`
	RootDir    string            `json:"rootDir"`
	Mirrors    []string          `json:"mirrors"`
	Version    string            `json:"version"`
	Running    int               `json:"running"`
	Containers []dockerContainer `json:"containers"`
	Images     []dockerImage     `json:"images"`
	Volumes    []dockerVolume    `json:"volumes"`
	Networks   []dockerNetwork   `json:"networks"`
}

var dockerIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,200}$`)

func parseDockerContainers(out string) []dockerContainer {
	cs := []dockerContainer{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var c dockerContainer
		if err := json.Unmarshal([]byte(line), &c); err == nil && c.ID != "" {
			cs = append(cs, c)
		}
	}
	return cs
}

func parseDockerImages(out string) []dockerImage {
	imgs := []dockerImage{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var im dockerImage
		if err := json.Unmarshal([]byte(line), &im); err == nil && im.ID != "" {
			imgs = append(imgs, im)
		}
	}
	return imgs
}

func (s *Server) dockerDial(w http.ResponseWriter, r *http.Request, h *store.Host, passphrase string) (*ssh.Client, bool) {
	target, err := s.target(r.Context(), h, passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	cl, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return nil, false
	}
	return cl, true
}

// hostDocker 读取目标机的容器、镜像与版本。
func (s *Server) hostDocker(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	st := dockerState{Containers: []dockerContainer{}, Images: []dockerImage{}, Volumes: []dockerVolume{}, Networks: []dockerNetwork{}}
	csOut := sshx.RunSoft(cl, "docker ps -a --format '{{json .}}' 2>&1")
	if strings.Contains(csOut, "command not found") || strings.Contains(csOut, "Cannot connect to the Docker daemon") {
		writeJSON(w, http.StatusOK, st)
		return
	}
	st.Installed = true
	st.Version = strings.TrimSpace(sshx.RunSoft(cl, "docker version --format '{{.Server.Version}}' 2>/dev/null"))
	st.RootDir = strings.TrimSpace(sshx.RunSoft(cl, "docker info --format '{{.DockerRootDir}}' 2>/dev/null"))
	st.Mirrors = []string{}
	if raw := sshx.RunSoft(cl, "cat /etc/docker/daemon.json 2>/dev/null"); raw != "" {
		var dj struct {
			Mirrors []string `json:"registry-mirrors"`
		}
		if json.Unmarshal([]byte(raw), &dj) == nil && dj.Mirrors != nil {
			st.Mirrors = dj.Mirrors
		}
	}
	st.Containers = parseDockerContainers(csOut)
	for _, c := range st.Containers {
		if c.State == "running" {
			st.Running++
		}
	}
	st.Images = parseDockerImages(sshx.RunSoft(cl, "docker images --format '{{json .}}' 2>&1"))
	st.Volumes = parseVolumes(sshx.RunSoft(cl, "docker volume ls --format '{{json .}}' 2>&1"))
	st.Networks = parseNetworks(sshx.RunSoft(cl, "docker network ls --format '{{json .}}' 2>&1"))
	writeJSON(w, http.StatusOK, st)
}

// dockerAction 执行容器/镜像操作。
func (s *Server) dockerAction(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Op         string `json:"op"`
		ID         string `json:"id"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, ok := s.dockerDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()

	if req.Op == "prune" {
		out := sshx.RunSoft(cl, "docker image prune -f 2>&1")
		writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(out)})
		return
	}
	if !dockerIDRe.MatchString(req.ID) {
		writeErr(w, http.StatusBadRequest, "目标 ID 不合法")
		return
	}
	var cmd string
	switch req.Op {
	case "start":
		cmd = "docker start " + req.ID
	case "stop":
		cmd = "docker stop " + req.ID
	case "restart":
		cmd = "docker restart " + req.ID
	case "rm":
		name := strings.TrimPrefix(strings.TrimSpace(sshx.RunSoft(cl, "docker inspect -f '{{.Name}}' "+req.ID+" 2>/dev/null")), "/")
		if strings.HasPrefix(name, "opsbox-") {
			writeErr(w, http.StatusBadRequest, "容器 "+name+" 由 OpsBox 管理，不能从容器面板删除")
			return
		}
		cmd = "docker rm -f " + req.ID
	case "rmi":
		cmd = "docker rmi " + req.ID
	case "logs":
		out := sshx.RunSoft(cl, "docker logs --tail 300 "+req.ID+" 2>&1")
		if len(out) > 20000 {
			out = out[len(out)-20000:]
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": out})
		return
	default:
		writeErr(w, http.StatusBadRequest, "未知操作")
		return
	}
	out := strings.TrimSpace(sshx.RunSoft(cl, cmd+" 2>&1"))
	s.log(r.Context(), "host.docker."+req.Op, "host", h.ID, strings.TrimSpace(cmd), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"output": out})
}
