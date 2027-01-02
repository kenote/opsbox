package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/kenote/opsbox/internal/deploy"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/store"
)

// deploymentExport 是已部署应用的导出结构；默认不带密钥，显式 secrets=1 才带明文参数与项目配置。
type deploymentExport struct {
	App         string                 `json:"app"`
	Version     int                    `json:"version"`
	ExportedAt  int64                  `json:"exportedAt"`
	Deployments []deploymentExportItem `json:"deployments"`
}

type deploymentExportItem struct {
	HostAlias   string            `json:"hostAlias"`
	HostIP      string            `json:"hostIp"`
	HostPort    int               `json:"hostPort"`
	Pkg         string            `json:"pkg"`
	PkgTitle    string            `json:"pkgTitle"`
	PkgVersion  string            `json:"pkgVersion,omitempty"`
	Kind        string            `json:"kind"`
	Domain      string            `json:"domain,omitempty"`
	Port        int               `json:"port"`
	Dir         string            `json:"dir"`
	Params      map[string]string `json:"params,omitempty"`
	Meta        string            `json:"meta,omitempty"`
	NeedsSecret bool              `json:"needsSecret,omitempty"`
}

func pkgForDeployment(d *store.Deployment) *packages.Package {
	pkg, _ := packages.Get(d.Pkg)
	if pkg == nil && strings.HasPrefix(d.Pkg, "project:") {
		pkg, _ = packages.Get(strings.TrimPrefix(d.Pkg, "project:"))
	}
	return pkg
}

func (s *Server) exportDeployments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	deps, err := s.Store.ListDeployments(ctx, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	hosts, _ := s.Store.ListHosts(ctx)
	hostByID := map[string]store.Host{}
	for _, h := range hosts {
		hostByID[h.ID] = h
	}
	want := map[string]bool{}
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			want[id] = true
		}
	}
	withSecrets := r.URL.Query().Get("secrets") == "1"
	out := deploymentExport{App: "opsbox", Version: 1, ExportedAt: nowUnix(), Deployments: []deploymentExportItem{}}
	for i := range deps {
		d := deps[i]
		if len(want) > 0 && !want[d.ID] {
			continue
		}
		kind := d.Kind
		if kind == "" {
			kind = "native"
		}
		h := hostByID[d.HostID]
		it := deploymentExportItem{
			HostAlias: h.Alias, HostIP: h.IP, HostPort: h.Port,
			Pkg: d.Pkg, PkgTitle: d.PkgTitle, PkgVersion: d.Version, Kind: kind,
			Domain: d.Domain, Port: d.Port, Dir: d.Dir,
		}
		params := deploy.DecryptParams(s.Store, &d)
		pkg := pkgForDeployment(&d)
		hasSecret := kind == "project" || kind == "adopted"
		if pkg != nil {
			for _, p := range pkg.Manifest.Params {
				if p.Secret {
					hasSecret = true
					break
				}
			}
		}
		if withSecrets {
			if len(params) > 0 {
				it.Params = params
			}
			if kind == "project" || kind == "adopted" {
				it.Meta = d.Meta
			}
		} else if hasSecret || len(params) > 0 {
			it.NeedsSecret = true
		}
		out.Deployments = append(out.Deployments, it)
	}
	name := "opsbox-apps-" + fmt.Sprintf("%d", out.ExportedAt) + ".json"
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	writeJSON(w, http.StatusOK, out)
}

type deploymentImportReq struct {
	Deployments []deploymentExportItem `json:"deployments"`
}

func (s *Server) importDeployments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var req deploymentImportReq
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "导入文件格式不正确: "+err.Error())
		return
	}
	if len(req.Deployments) == 0 {
		writeErr(w, http.StatusBadRequest, "文件里没有已部署应用")
		return
	}
	if len(req.Deployments) > 1000 {
		writeErr(w, http.StatusBadRequest, "一次最多导入 1000 条部署记录")
		return
	}
	hosts, _ := s.Store.ListHosts(ctx)
	hostByKey := map[string]store.Host{}
	for _, h := range hosts {
		hostByKey[hostKey(h.IP, h.Port)] = h
	}
	existing, _ := s.Store.ListDeployments(ctx, "")
	seen := map[string]bool{}
	for _, d := range existing {
		seen[d.HostID+"|"+d.Dir] = true
	}
	imported, skipped := 0, 0
	var warnings []string
	for i, it := range req.Deployments {
		it.Pkg = strings.TrimSpace(it.Pkg)
		it.HostIP = strings.TrimSpace(it.HostIP)
		if it.Pkg == "" || it.HostIP == "" {
			skipped++
			warnings = append(warnings, fmt.Sprintf("第 %d 项缺少应用包或主机 IP，已跳过", i+1))
			continue
		}
		h, ok := hostByKey[hostKey(it.HostIP, it.HostPort)]
		if !ok {
			skipped++
			warnings = append(warnings, fmt.Sprintf("未找到主机 %s:%d（%s），请先导入主机后再试", it.HostIP, it.HostPort, it.PkgTitle))
			continue
		}
		kind := it.Kind
		if kind != "project" && kind != "adopted" {
			kind = "native"
		}
		basePkg := strings.TrimPrefix(it.Pkg, "project:")
		pkg, perr := packages.Get(basePkg)
		if (kind == "native" && perr != nil) || (kind == "project" && perr != nil && !strings.HasPrefix(it.Pkg, "project:")) {
			skipped++
			if perr != nil {
				warnings = append(warnings, fmt.Sprintf("应用包 %s 不存在，已跳过", it.Pkg))
			} else {
				warnings = append(warnings, fmt.Sprintf("项目记录 %s 格式不正确，已跳过", it.Pkg))
			}
			continue
		}
		dir := strings.TrimSpace(it.Dir)
		if dir == "" {
			name := strings.TrimPrefix(it.Pkg, "project:")
			dir = path.Join("/opt/opsbox/apps", name)
		}
		if err := deploy.ValidateDir(dir); err != nil {
			skipped++
			warnings = append(warnings, fmt.Sprintf("%s 的部署目录 %s 不合法：%v，已跳过", it.PkgTitle, dir, err))
			continue
		}
		if seen[h.ID+"|"+dir] {
			skipped++
			warnings = append(warnings, fmt.Sprintf("%s 在 %s 上已存在（目录 %s），已跳过", it.PkgTitle, h.Alias, dir))
			continue
		}
		if (kind == "project" || kind == "adopted") && strings.TrimSpace(it.Meta) == "" {
			skipped++
			warnings = append(warnings, fmt.Sprintf("%s（%s）缺少项目配置或容器信息，请在导出时勾选包含敏感信息后重试", it.PkgTitle, h.Alias))
			continue
		}
		title := strings.TrimSpace(it.PkgTitle)
		version := strings.TrimSpace(it.PkgVersion)
		if pkg != nil {
			if title == "" {
				title = pkg.Title
			}
			if version == "" {
				version = pkg.Version
			}
		}
		if title == "" {
			title = it.Pkg
		}
		dep := &store.Deployment{
			HostID: h.ID, Pkg: it.Pkg, PkgTitle: title, Version: version, Domain: it.Domain,
			Port: it.Port, Dir: dir, Status: "imported", Kind: kind,
		}
		if kind == "native" {
			params := it.Params
			if params == nil {
				params = map[string]string{}
			}
			raw, _ := json.Marshal(params)
			enc, err := s.Store.Encrypt(string(raw))
			if err != nil {
				skipped++
				warnings = append(warnings, fmt.Sprintf("%s 参数加密失败，已跳过", title))
				continue
			}
			dep.ParamsEnc = enc
			if it.NeedsSecret || len(params) == 0 {
				warnings = append(warnings, fmt.Sprintf("%s（%s）未包含部署参数，重启前请确认 compose 配置完整", title, h.Alias))
			}
		} else {
			dep.Meta = it.Meta
		}
		if err := s.Store.CreateDeployment(ctx, dep); err != nil {
			skipped++
			warnings = append(warnings, fmt.Sprintf("%s 写入失败：%v", title, err))
			continue
		}
		seen[h.ID+"|"+dir] = true
		imported++
	}
	s.log(ctx, "deployment.import", "deployment", "", fmt.Sprintf("导入 %d 条，跳过 %d 条", imported, skipped), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "skipped": skipped, "warnings": warnings})
}
