package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/deploy"
	"github.com/kenote/opsbox/internal/gateway"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/projectconf"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// ---------- packages ----------

type packageView struct {
	packages.Manifest
	Defaults map[string]string `json:"defaults"`
	Source   string            `json:"source"`
}

func (s *Server) listPackages(w http.ResponseWriter, r *http.Request) {
	list, err := packages.All()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]packageView, 0, len(list))
	for _, p := range list {
		def := map[string]string{}
		for k, v := range p.Defaults() {
			param := findParam(p, k)
			if param != nil && param.Secret {
				continue // 不把自动生成的密钥发给前端
			}
			def[k] = v
		}
		out = append(out, packageView{Manifest: p.Manifest, Defaults: def, Source: p.Source})
	}
	writeJSON(w, http.StatusOK, out)
}

func findParam(p *packages.Package, key string) *packages.Param {
	for i := range p.Params {
		if p.Params[i].Key == key {
			return &p.Params[i]
		}
	}
	return nil
}

// ---------- bootstrap ----------

func (s *Server) bootstrapHost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
		Docker     *bool  `json:"docker"`
		Caddy      *bool  `json:"caddy"`
		Firewall   *bool  `json:"firewall"`
		Tools      *bool  `json:"tools"`
	}
	_ = decodeJSON(r, &req)
	opts := deploy.BootstrapOptions{Docker: true}
	if req.Docker != nil {
		opts.Docker = *req.Docker
	}
	if req.Caddy != nil {
		opts.Caddy = *req.Caddy
	}
	if req.Firewall != nil {
		opts.Firewall = *req.Firewall
	}
	opts.Tools = true
	if req.Tools != nil {
		opts.Tools = *req.Tools
	}
	t, err := s.Deploy.Bootstrap(r.Context(), chi.URLParam(r, "id"), req.Passphrase, opts)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"taskId": t.ID, "task": t.View(false)})
}

// ---------- deployments ----------

type deployReq struct {
	HostID     string            `json:"hostId"`
	Pkg        string            `json:"pkg"`
	Domain     string            `json:"domain"`
	Port       int               `json:"port"`
	Params     map[string]string `json:"params"`
	Passphrase string            `json:"passphrase"`
	SkipCaddy  bool              `json:"skipCaddy"`
	Dir        string            `json:"dir"`
}

func (s *Server) createDeployment(w http.ResponseWriter, r *http.Request) {
	var req deployReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Domain = strings.TrimSpace(strings.ToLower(req.Domain))
	pkg, err := packages.Get(req.Pkg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	host, err := s.Store.GetHost(r.Context(), req.HostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "主机不存在")
		return
	}
	if pkg.NeedsDomain && req.Domain == "" && !req.SkipCaddy {
		writeErr(w, http.StatusBadRequest, "该应用需要域名（或在部署时勾选跳过 Caddy）")
		return
	}
	if req.Dir != "" {
		if err := deploy.ValidateDir(req.Dir); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	dir := req.Dir
	if dir == "" {
		dir = path.Join("/opt/opsbox/apps", pkg.DefaultDirName())
	}
	if deps, derr := s.Store.ListDeployments(r.Context(), req.HostID); derr == nil {
		for _, d := range deps {
			if d.Dir == dir {
				writeErr(w, http.StatusBadRequest, "部署目录已被另一个部署记录占用（"+d.PkgTitle+"，记录 ID "+d.ID+"），请先删除旧记录或改用其他部署目录")
				return
			}
		}
	}
	params, err := pkg.ResolveParams(req.Params)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if pkg.Name == "ftp" {
		users := []packages.FTPUser{{Username: params["username"], Password: params["password"]}}
		packages.NormalizeFTPUsers(users)
		if err := packages.ValidateFTPUsers(users); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		params["ftp_users"] = packages.BuildFTPUsers(users)
	}
	raw, _ := json.Marshal(params)
	enc, err := s.Store.Encrypt(string(raw))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	dep := &store.Deployment{
		HostID: host.ID, Pkg: pkg.Name, PkgTitle: pkg.Title, Version: pkg.Version,
		Domain: req.Domain, Port: req.Port, Dir: dir, Status: "deploying", ParamsEnc: enc,
	}
	if err := s.Store.CreateDeployment(r.Context(), dep); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	t, err := s.Deploy.Start(r.Context(), deploy.Request{
		HostID: req.HostID, Pkg: req.Pkg, Domain: req.Domain, Port: req.Port,
		Params: params, Passphrase: req.Passphrase, SkipCaddy: req.SkipCaddy, Dir: dir,
	}, dep)
	if err != nil {
		_ = s.Store.SetDeploymentStatus(r.Context(), dep.ID, "failed", err.Error())
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log(r.Context(), "deployment.create", "deployment", dep.ID, pkg.Title+" → "+host.Alias, "ok", 0)
	writeJSON(w, http.StatusAccepted, map[string]any{"deployment": dep, "taskId": t.ID})
}

func (s *Server) listDeployments(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListDeployments(r.Context(), r.URL.Query().Get("hostId"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.Deployment{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getDeployment(w http.ResponseWriter, r *http.Request) {
	d, err := s.Store.GetDeployment(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	out := map[string]any{"deployment": d}
	if pkg, err := packages.Get(d.Pkg); err == nil {
		out["package"] = pkg.Manifest
	} else if name := strings.TrimPrefix(d.Pkg, "project:"); name != d.Pkg {
		// 由 project.json 同步来的同名内置应用记录：也返回应用包清单，
		// 让详情页的按钮（打开方式、用户管理、查看参数等）与原生部署一致。
		if pkg, err := packages.Get(name); err == nil {
			out["package"] = pkg.Manifest
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// deploymentParams 返回部署记录里保存的应用参数（含自动生成的密码/密钥，仅本机面板可见）。
func (s *Server) deploymentParams(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	d, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	params := map[string]string{}
	if len(d.ParamsEnc) > 0 {
		plain, err := s.Store.Decrypt(d.ParamsEnc)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "解密部署参数失败")
			return
		}
		if err := json.Unmarshal([]byte(plain), &params); err != nil {
			writeErr(w, http.StatusInternalServerError, "参数格式错误")
			return
		}
	} else {
		// 项目记录（project:*）没有保存 ParamsEnc，尝试从 compose 环境变量还原。
		params = deploy.DecryptParams(s.Store, d)
	}
	pkg, _ := packages.Get(d.Pkg)
	if pkg == nil && strings.HasPrefix(d.Pkg, "project:") {
		pkg, _ = packages.Get(strings.TrimPrefix(d.Pkg, "project:"))
	}
	type paramRow struct {
		Key    string `json:"key"`
		Label  string `json:"label"`
		Value  string `json:"value"`
		Secret bool   `json:"secret"`
	}
	rows := []paramRow{}
	seen := map[string]bool{}
	if pkg != nil {
		for _, p := range pkg.Manifest.Params {
			v, ok := params[p.Key]
			if !ok || v == "" {
				continue
			}
			label := p.Label
			if label == "" {
				label = p.Key
			}
			rows = append(rows, paramRow{p.Key, label, v, p.Secret})
			seen[p.Key] = true
		}
	}
	extra := []string{}
	for k, v := range params {
		if !seen[k] && v != "" {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra {
		rows = append(rows, paramRow{k, k, params[k], false})
	}
	writeJSON(w, http.StatusOK, map[string]any{"params": rows, "project": strings.HasPrefix(d.Pkg, "project:")})
}

// deleteDeployment 默认只删本地记录；purge=1 时同时停止并删除容器与应用目录（数据卷保留）。
var domainPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)

func (s *Server) updateDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		Port       *int    `json:"port"`
		Domain     *string `json:"domain"`
		Passphrase string  `json:"passphrase"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dep, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	changed := false
	if body.Port != nil {
		if *body.Port < 1 || *body.Port > 65535 {
			writeErr(w, http.StatusBadRequest, "端口需在 1–65535 之间")
			return
		}
		if err := s.Store.UpdateDeploymentPort(r.Context(), id, *body.Port); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		dep.Port = *body.Port
		changed = true
	}
	if body.Domain != nil {
		domain := strings.TrimSpace(*body.Domain)
		if domain != "" {
			if !domainPattern.MatchString(domain) {
				writeErr(w, http.StatusBadRequest, "域名格式不正确（如 app.example.com）")
				return
			}
			if dep.Port <= 0 {
				writeErr(w, http.StatusBadRequest, "先设置访问端口，再绑定域名")
				return
			}
			h, err := s.Store.GetHost(r.Context(), dep.HostID)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "部署记录的主机已删除")
				return
			}
			target, err := s.target(r.Context(), h, body.Passphrase)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			c, _, err := sshx.Dial(target)
			if err != nil {
				writeErr(w, http.StatusBadGateway, "SSH 连接失败："+err.Error())
				return
			}
			defer c.Close()
			info := gateway.Detect(c)
			if !info.Available() {
				writeErr(w, http.StatusBadGateway, "主机上没有可用的 Caddy 网关，无法自动配置 HTTPS")
				return
			}
			if err := gateway.EnsureSite(c, info, domain, fmt.Sprintf("127.0.0.1:%d", dep.Port)); err != nil {
				writeErr(w, http.StatusBadGateway, "站点写入失败："+err.Error())
				return
			}
		}
		var warn string
		if domain == "" && dep.Domain != "" && dep.HostID != "" {
			if h, err := s.Store.GetHost(r.Context(), dep.HostID); err == nil {
				if target, err := s.target(r.Context(), h, body.Passphrase); err == nil {
					if c, _, err := sshx.Dial(target); err == nil {
						info := gateway.Detect(c)
						if info.Available() {
							if err := gateway.RemoveSite(c, info, dep.Domain); err != nil {
								warn = "旧站点文件删除失败：" + err.Error()
							}
						}
						c.Close()
					}
				}
			}
		}
		if err := s.Store.UpdateDeploymentDomain(r.Context(), id, domain); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		dep.Domain = domain
		changed = true
		if warn != "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deployment": dep, "warning": warn})
			return
		}
	}
	if !changed {
		writeErr(w, http.StatusBadRequest, "没有需要更新的字段")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deployment": dep})
}
func (s *Server) deleteDeployment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	dep, err := s.Store.GetDeployment(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	// 卸载应用：停止并删除容器、清掉应用目录（数据卷保留）；项目只删记录
	if r.URL.Query().Get("purge") == "1" && dep.Kind != "project" && dep.HostID != "" && dep.Dir != "" &&
		strings.HasPrefix(dep.Dir, "/opt/opsbox/apps/") {
		if h, err := s.Store.GetHost(r.Context(), dep.HostID); err == nil {
			if target, err := s.target(r.Context(), h, r.URL.Query().Get("passphrase")); err == nil {
				if c, _, err := sshx.Dial(target); err == nil {
					defer c.Close()
					dir := shellQuoteAdopt(dep.Dir)
					sshx.RunSoft(c, fmt.Sprintf("cd %s && docker compose down --remove-orphans 2>&1", dir))
					sshx.RunSoft(c, "rm -rf "+dir)
					if dep.Pkg != "" && !strings.HasPrefix(dep.Pkg, "project:") {
						_ = projectconf.Remove(c, dep.Pkg)
					}
				}
			}
		}
	}
	if err := s.Store.DeleteDeployment(r.Context(), id); err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) restartDeployment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	t, err := s.Deploy.Restart(r.Context(), chi.URLParam(r, "id"), req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"taskId": t.ID})
}

func (s *Server) listDeploymentVersions(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListDeploymentVersions(r.Context(), chi.URLParam(r, "id"), 20)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) upgradeDeployment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Image      string `json:"image"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	t, err := s.Deploy.Upgrade(r.Context(), chi.URLParam(r, "id"), req.Image, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"taskId": t.ID})
}

func (s *Server) rollbackDeployment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VersionID  string `json:"versionId"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	t, err := s.Deploy.Rollback(r.Context(), chi.URLParam(r, "id"), req.VersionID, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"taskId": t.ID})
}

// ---------- tasks ----------

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Deploy.Tasks.List(50))
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	t := s.Deploy.Tasks.Get(chi.URLParam(r, "id"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJSON(w, http.StatusOK, t.View(true))
}

// streamTask 用 SSE 推送任务日志：先发 snapshot，再逐行推送，结束发 done。
func (s *Server) streamTask(w http.ResponseWriter, r *http.Request) {
	t := s.Deploy.Tasks.Get(chi.URLParam(r, "id"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "服务器不支持流式输出")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	initial, ch, cancel := t.Attach()
	defer cancel()
	send := func(event string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
	}
	send("snapshot", map[string]string{"output": string(initial)})

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case line, ok := <-ch:
			if !ok {
				send("done", map[string]string{"status": t.Status(), "error": t.Err()})
				return
			}
			send("line", map[string]string{"line": string(line)})
		case <-t.Done():
			send("done", map[string]string{"status": t.Status(), "error": t.Err()})
			return
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
