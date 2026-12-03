package api

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/packages"
)

var pkgNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func (s *Server) packageDir(name string) string {
	return filepath.Join(s.PackagesDir, name)
}

func (s *Server) writePackageFiles(name string, manifest, compose []byte) error {
	dir := s.packageDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), manifest, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "compose.yaml.tmpl"), compose, 0o644)
}

// pkgRaw 返回应用包的原始文件，供编辑器使用。
func (s *Server) pkgRaw(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !pkgNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "应用包名不合法")
		return
	}
	mb, cb, src, err := packages.Raw(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"name": name, "manifest": string(mb), "compose": string(cb), "source": src,
	})
}

// savePackage 校验后写入自定义应用包目录（内置包保存后即被覆盖）。
func (s *Server) savePackage(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !pkgNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "应用包名需为小写字母/数字/连字符，且不超过 40 字符")
		return
	}
	var req struct {
		Manifest string `json:"manifest"`
		Compose  string `json:"compose"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	p, err := packages.ParsePackage(name, []byte(req.Manifest), []byte(req.Compose))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.writePackageFiles(name, []byte(req.Manifest), []byte(req.Compose)); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": p.Name, "source": "custom"})
}

// deletePackage 只允许删除自定义包；删除内置包会移除覆盖文件。
func (s *Server) deletePackage(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !pkgNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "应用包名不合法")
		return
	}
	if err := packages.RemoveCustom(name); err != nil {
		writeErr(w, http.StatusNotFound, "没有自定义版本可删除（内置包不可删除）")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// importPackage 接收 zip，根目录（或任意一层目录）下需有 manifest.yaml 与 compose.yaml.tmpl。
func (s *Server) importPackage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "解析上传内容失败（最大 32MB）")
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "缺少文件")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传文件失败")
		return
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "不是有效的 zip 文件")
		return
	}
	var mb, cb []byte
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(zf.Name))
		if base != "manifest.yaml" && base != "compose.yaml.tmpl" {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if base == "manifest.yaml" {
			mb = b
		} else {
			cb = b
		}
	}
	if mb == nil || cb == nil {
		writeErr(w, http.StatusBadRequest, "zip 中需要包含 manifest.yaml 与 compose.yaml.tmpl")
		return
	}
	p, err := packages.ParsePackage("", mb, cb)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !pkgNameRe.MatchString(p.Name) {
		writeErr(w, http.StatusBadRequest, "manifest 的 name 不合法")
		return
	}
	if err := s.writePackageFiles(p.Name, mb, cb); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": p.Name, "source": "custom"})
}

// exportPackage 把应用包打成 zip 下载。
func (s *Server) exportPackage(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !pkgNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "应用包名不合法")
		return
	}
	mb, cb, _, err := packages.Raw(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for fn, body := range map[string][]byte{"manifest.yaml": mb, "compose.yaml.tmpl": cb} {
		fw, err := zw.Create(fn)
		if err != nil {
			continue
		}
		_, _ = fw.Write(body)
	}
	_ = zw.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.zip"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
