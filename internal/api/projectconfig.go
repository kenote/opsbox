package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

const projectArchiveRoot = "/opt/opsbox/apps"

// projectMeta 是 project 部署在 deployment.meta 里保存的配置同步信息。
type projectMeta struct {
	Project    string `json:"project"`
	ConfigFile string `json:"configFile"`
	SourceDir  string `json:"sourceDir"`
	ArchiveDir string `json:"archiveDir"`
	SHA256     string `json:"sha256"`
	SyncedAt   int64  `json:"syncedAt"`
	Compose    string `json:"compose"`
}

func parseProjectMeta(dep *store.Deployment) projectMeta {
	var m projectMeta
	if dep != nil && dep.Meta != "" {
		_ = json.Unmarshal([]byte(dep.Meta), &m)
	}
	return m
}

func encodeProjectMeta(m projectMeta) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// ensureProjectArchive 在 VPS 的 /opt/opsbox/apps/<project>/ 下写入 compose.yaml 与 project.json，
// 返回同步后的 meta。不会改动正在运行的容器。
func ensureProjectArchive(client *ssh.Client, project, configFile string) (projectMeta, error) {
	m := projectMeta{Project: project, ConfigFile: configFile}
	if client == nil {
		return m, fmt.Errorf("SSH 客户端为空")
	}
	m.SourceDir = path.Dir(configFile)
	m.ArchiveDir = path.Join(projectArchiveRoot, project)
	out, err := sshx.Run(client, "cat "+shellQuoteAdopt(configFile))
	if err != nil {
		return m, fmt.Errorf("读取原 compose 失败：%v", err)
	}
	if strings.TrimSpace(out) == "" {
		return m, fmt.Errorf("原 compose 文件为空")
	}
	m.Compose = out
	sum := sha256.Sum256([]byte(out))
	m.SHA256 = hex.EncodeToString(sum[:])
	m.SyncedAt = time.Now().Unix()

	dir := shellQuoteAdopt(m.ArchiveDir)
	composePath := shellQuoteAdopt(m.ArchiveDir + "/compose.yaml")
	pjPath := shellQuoteAdopt(m.ArchiveDir + "/project.json")
	pj, _ := json.MarshalIndent(map[string]any{
		"project":    project,
		"configFile": configFile,
		"sourceDir":  m.SourceDir,
		"sha256":     m.SHA256,
		"syncedAt":   m.SyncedAt,
	}, "", "  ")

	cmd := fmt.Sprintf("mkdir -p %s && printf %%s %s | base64 -d > %s && chmod 600 %s && printf %%s %s | base64 -d > %s && chmod 600 %s",
		dir,
		shellQuoteAdopt(base64.StdEncoding.EncodeToString([]byte(out))), composePath, composePath,
		shellQuoteAdopt(base64.StdEncoding.EncodeToString(pj)), pjPath, pjPath)
	if _, err := sshx.Run(client, cmd); err != nil {
		return m, fmt.Errorf("写入归档配置失败：%v", err)
	}
	return m, nil
}

// syncProjectConfig 补写/刷新 VPS 归档配置，并把 compose 内容同步到本地记录（不动容器）。
func (s *Server) syncProjectConfig(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	if dep.Kind != "project" {
		writeErr(w, http.StatusBadRequest, "只有 Compose 项目支持配置同步")
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &body)
	h, err := s.Store.GetHost(r.Context(), dep.HostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "主机不存在")
		return
	}
	target, err := s.target(r.Context(), h, body.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
		return
	}
	defer client.Close()
	m := parseProjectMeta(dep)
	if m.ConfigFile == "" {
		writeErr(w, http.StatusBadRequest, "记录里缺少原 compose 路径")
		return
	}
	m, err = ensureProjectArchive(client, m.Project, m.ConfigFile)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	dep.Meta = encodeProjectMeta(m)
	if err := s.Store.UpdateDeployment(r.Context(), dep); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "deploy.project.config.sync", "deployment", dep.ID, "同步项目配置 "+m.Project, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": m})
}

// deploymentConfig 返回同步到本地的项目配置。
func (s *Server) deploymentConfig(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	if dep.Kind != "project" {
		writeErr(w, http.StatusBadRequest, "只有 Compose 项目有归档配置")
		return
	}
	writeJSON(w, http.StatusOK, parseProjectMeta(dep))
}
