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

	"github.com/kenote/opsbox/internal/gateway"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// projectRegistryPath 是 VPS 上唯一的项目配置文件：
// 所有 Compose 项目的来源、compose 内容、同步信息都集中在 /opt/opsbox/apps/project.json。
const projectRegistryPath = "/opt/opsbox/apps/project.json"

// projectEntry 是 project.json 里的一个项目。
type projectEntry struct {
	Project    string `json:"project"`
	Port       int    `json:"port,omitempty"`
	Version    string `json:"version,omitempty"`
	Domain     string `json:"domain,omitempty"`
	ConfigFile string `json:"configFile"`
	SourceDir  string `json:"sourceDir"`
	Compose    string `json:"compose"`
	SHA256     string `json:"sha256"`
	SyncedAt   int64  `json:"syncedAt"`
}

type projectRegistry struct {
	Version   int                     `json:"version"`
	UpdatedAt int64                   `json:"updatedAt"`
	Projects  map[string]projectEntry `json:"projects"`
}

// projectMeta 是 deployment.meta 里保存的同步信息（ArchiveDir 固定指向 project.json）。
type projectMeta struct {
	Project    string `json:"project"`
	Port       int    `json:"port,omitempty"`
	Version    string `json:"version,omitempty"`
	Domain     string `json:"domain,omitempty"`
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
	if m.ArchiveDir == "" {
		m.ArchiveDir = projectRegistryPath
	}
	return m
}

func encodeProjectMeta(m projectMeta) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func projectMetaFromEntry(e projectEntry) projectMeta {
	return projectMeta{
		Project: e.Project, ConfigFile: e.ConfigFile, SourceDir: e.SourceDir,
		ArchiveDir: projectRegistryPath, SHA256: e.SHA256, SyncedAt: e.SyncedAt, Compose: e.Compose,
	}
}

// loadProjectRegistry 读取 /opt/opsbox/apps/project.json；文件不存在时返回空注册表。
func loadProjectRegistry(c *ssh.Client) (*projectRegistry, error) {
	out := sshx.RunSoft(c, "cat "+projectRegistryPath+" 2>/dev/null")
	reg := &projectRegistry{Version: 1, Projects: map[string]projectEntry{}}
	if strings.TrimSpace(out) == "" {
		return reg, nil
	}
	if err := json.Unmarshal([]byte(out), reg); err != nil {
		return nil, fmt.Errorf("解析 %s 失败：%v", projectRegistryPath, err)
	}
	if reg.Projects == nil {
		reg.Projects = map[string]projectEntry{}
	}
	return reg, nil
}

func saveProjectRegistry(c *ssh.Client, reg *projectRegistry) error {
	reg.Version = 1
	reg.UpdatedAt = time.Now().Unix()
	b, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	enc := base64.StdEncoding.EncodeToString(b)
	cmd := fmt.Sprintf("mkdir -p /opt/opsbox/apps && printf %%s %s | base64 -d > %s && chmod 600 %s",
		shellQuoteAdopt(enc), projectRegistryPath, projectRegistryPath)
	if _, err := sshx.Run(c, cmd); err != nil {
		return fmt.Errorf("写入 %s 失败：%v", projectRegistryPath, err)
	}
	return nil
}

// upsertProjectEntry 从原 compose 读取内容，写入/更新全局 project.json 中对应项目。
func upsertProjectEntry(c *ssh.Client, project, configFile string) (projectEntry, error) {
	out, err := sshx.Run(c, "cat "+shellQuoteAdopt(configFile))
	if err != nil {
		return projectEntry{}, fmt.Errorf("读取原 compose 失败：%v", err)
	}
	if strings.TrimSpace(out) == "" {
		return projectEntry{}, fmt.Errorf("原 compose 文件为空")
	}
	sum := sha256.Sum256([]byte(out))
	e := projectEntry{
		Project: project, Port: composePort(out), Version: composeVersion(out), ConfigFile: configFile, SourceDir: path.Dir(configFile),
		Compose: out, SHA256: hex.EncodeToString(sum[:]), SyncedAt: time.Now().Unix(),
	}
	reg, err := loadProjectRegistry(c)
	if err != nil {
		return e, err
	}
	reg.Projects[project] = e
	if err := saveProjectRegistry(c, reg); err != nil {
		return e, err
	}
	return e, nil
}

// syncProjectConfig 从 VPS 的 project.json 读取该项目的配置并同步到本地记录（不扫描容器）。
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
	reg, err := loadProjectRegistry(client)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	entry, ok := reg.Projects[m.Project]
	if !ok {
		// 首次同步：用本地缓存或原 compose 补一条记录到 project.json
		if m.ConfigFile == "" {
			writeErr(w, http.StatusBadRequest, "记录里缺少原 compose 路径，无法首次同步")
			return
		}
		entry, err = upsertProjectEntry(client, m.Project, m.ConfigFile)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	dep.Meta = encodeProjectMeta(projectMetaFromEntry(entry))
	if dep.Dir == "" {
		dep.Dir = entry.SourceDir
	}
	if err := s.Store.UpdateDeployment(r.Context(), dep); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "deploy.project.config.sync", "deployment", dep.ID, "同步项目配置 "+entry.Project, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": dep.Meta, "entry": entry})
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

// syncHostProjects 只读取 /opt/opsbox/apps/project.json，把其中的项目登记/更新到本地，不扫描容器。
func (s *Server) syncHostProjects(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	h, err := s.Store.GetHost(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &body)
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
	reg, err := loadProjectRegistry(client)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	generated := false
	if len(reg.Projects) == 0 {
		if reg = discoverProjectRegistry(client); reg == nil {
			writeErr(w, http.StatusBadRequest, "VPS 的 /opt/opsbox/apps 下没有可登记的项目（缺少 compose.yaml），也没有 "+projectRegistryPath)
			return
		}
		if err := saveProjectRegistry(client, reg); err != nil {
			writeErr(w, http.StatusBadGateway, "写入 project.json 失败："+err.Error())
			return
		}
		generated = true
	}
	existing, _ := s.Store.ListDeployments(r.Context(), hostID)
	byPkg := map[string]store.Deployment{}
	for _, d := range existing {
		byPkg[d.Pkg] = d
	}
	gw := gateway.Detect(client)
	sites := readSiteInfo(client, gw.SiteDir)
	added, updated := 0, 0
	changed := false
	var warnings []string
	// bindProjectDomain 把 project.json 里的 domain 落到 Caddy（并同步记录里的域名）。
	bindProjectDomain := func(d *store.Deployment, e projectEntry) {
		if strings.TrimSpace(e.Domain) == "" || e.Port <= 0 || d.Domain == e.Domain {
			return
		}
		if !gw.Available() {
			warnings = append(warnings, "主机上没有可用的 Caddy 网关，域名 "+e.Domain+" 未绑定")
			return
		}
		hp := composePublishedPort(e.Compose)
		if hp <= 0 {
			hp = e.Port
		}
		old := d.Domain
		if err := gateway.EnsureSite(client, gw, e.Domain, fmt.Sprintf("127.0.0.1:%d", hp)); err != nil {
			warnings = append(warnings, "域名 "+e.Domain+" 绑定失败："+err.Error())
			return
		}
		if old != "" && old != e.Domain {
			_ = gateway.RemoveSite(client, gw, old)
		}
		d.Domain = e.Domain
	}
	for name, e := range reg.Projects {
		pkg := "project:" + name
		title := strings.TrimSpace(e.Project)
		if title == "" {
			title = name
		}
		// 项目名与内置应用包同名时，标题以应用包名为准，并回写 project.json。
		if e.Port == 0 {
			if cp := composePort(e.Compose); cp > 0 {
				e.Port = cp
				reg.Projects[name] = e
				changed = true
			}
		}
		if e.Version == "" {
			if cv := composeVersion(e.Compose); cv != "" {
				e.Version = cv
				reg.Projects[name] = e
				changed = true
			}
		}
		if cp := composePort(e.Compose); cp > 0 && cp != e.Port {
			e.Port = cp
			reg.Projects[name] = e
			changed = true
		}
		if e.Domain == "" {
			hp := composePublishedPort(e.Compose)
			if hp == 0 {
				hp = e.Port
			}
			for _, si := range sites {
				if si.Port == hp {
					e.Domain = si.Domain
					reg.Projects[name] = e
					changed = true
					break
				}
			}
		}
		if p, perr := packages.Get(name); perr == nil && p != nil {
			if title != p.Title {
				title = p.Title
				e.Project = p.Title
				reg.Projects[name] = e
				changed = true
			}
		}
		meta := encodeProjectMeta(projectMetaFromEntry(e))
		if d, ok := byPkg[pkg]; ok {
			d.Meta = meta
			d.PkgTitle = title
			if e.Port > 0 && (d.Kind == "project" || d.Port == 0) {
				d.Port = e.Port
			}
			if d.Version == "" && e.Version != "" {
				d.Version = e.Version
			}
			bindProjectDomain(&d, e)
			if d.Dir == "" {
				d.Dir = e.SourceDir
			}
			if err := s.Store.UpdateDeployment(r.Context(), &d); err == nil {
				updated++
			}
			continue
		}
		// 同名内置应用（如 openbot/shiqu）已由 OpsBox 部署：直接补配置，不再创建 project: 记录。
		if d, ok := byPkg[name]; ok {
			d.Meta = meta
			if d.Dir == "" {
				d.Dir = e.SourceDir
			}
			bindProjectDomain(&d, e)
			if err := s.Store.UpdateDeployment(r.Context(), &d); err == nil {
				updated++
			}
			continue
		}
		dep := &store.Deployment{
			HostID: hostID, Pkg: pkg, PkgTitle: title, Port: e.Port, Version: e.Version, Dir: e.SourceDir,
			Status: "running", Kind: "project", Meta: meta, Domain: e.Domain,
		}
		if err := s.Store.CreateDeployment(r.Context(), dep); err == nil {
			_ = s.Store.UpdateDeploymentDomain(r.Context(), dep.ID, e.Domain)
			bindProjectDomain(dep, e)
			added++
		}
	}
	if changed {
		_ = saveProjectRegistry(client, reg)
	}
	s.log(r.Context(), "deploy.project.config.scan", "host", hostID, fmt.Sprintf("同步 project.json：新增 %d、更新 %d", added, updated), "ok", 0)
	resp := map[string]any{"ok": true, "added": added, "updated": updated, "projects": len(reg.Projects), "generated": generated}
	if len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	writeJSON(w, http.StatusOK, resp)
}

// discoverProjectRegistry 在没有 project.json 时，从 /opt/opsbox/apps/<name>/compose.yaml 生成注册表。
func discoverProjectRegistry(c *ssh.Client) *projectRegistry {
	out := sshx.RunSoft(c, "ls -1 /opt/opsbox/apps 2>/dev/null")
	reg := &projectRegistry{Version: 1, Projects: map[string]projectEntry{}}
	for _, name := range strings.Split(out, "\n") {
		name = strings.TrimSpace(name)
		if name == "" || name == "project.json" {
			continue
		}
		cf := "/opt/opsbox/apps/" + name + "/compose.yaml"
		compose := sshx.RunSoft(c, "cat "+shellQuoteAdopt(cf)+" 2>/dev/null")
		if strings.TrimSpace(compose) == "" {
			continue
		}
		title := name
		if p, err := packages.Get(name); err == nil && p != nil && strings.TrimSpace(p.Title) != "" {
			title = p.Title
		}
		reg.Projects[name] = projectEntry{
			Project: title, ConfigFile: cf, SourceDir: "/opt/opsbox/apps/" + name,
			Compose: compose, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(compose))), SyncedAt: time.Now().Unix(),
		}
	}
	if len(reg.Projects) == 0 {
		return nil
	}
	reg.UpdatedAt = time.Now().Unix()
	return reg
}
