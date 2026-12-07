package api

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/kenote/opsbox/internal/ftpx"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// ftpClient 根据主机记录创建 FTP/FTPS 连接。
func (s *Server) ftpClient(w http.ResponseWriter, h *store.Host, passphrase string) (*ftpx.Client, bool) {
	pw := ""
	if h.AuthType == "password" && len(h.PasswordEnc) > 0 {
		p, err := s.Store.Decrypt(h.PasswordEnc)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取主机密码失败："+err.Error())
			return nil, false
		}
		pw = p
	}
	cl, err := ftpx.Dial(h.IP, h.Port, h.Username, pw, h.Protocol == "ftps")
	if err != nil {
		writeErr(w, http.StatusBadGateway, ftpx.FriendlyErr(err))
		return nil, false
	}
	return cl, true
}

// testFTPHost 对 FTP/FTPS 主机做登录测试。
func (s *Server) testFTPHost(r *http.Request, h *store.Host, passphrase string) *sshx.TestResult {
	res := &sshx.TestResult{}
	start := time.Now()
	pw := ""
	if h.AuthType == "password" && len(h.PasswordEnc) > 0 {
		if p, err := s.Store.Decrypt(h.PasswordEnc); err == nil {
			pw = p
		}
	}
	cl, err := ftpx.Dial(h.IP, h.Port, h.Username, pw, h.Protocol == "ftps")
	ms := time.Since(start).Milliseconds()
	if err != nil {
		res.Error = ftpx.FriendlyErr(err)
		res.Stages = []sshx.Stage{{Name: "login", MS: ms, Err: err.Error()}}
		return res
	}
	_ = cl.Close()
	res.OK = true
	res.Stages = []sshx.Stage{{Name: "login", MS: ms}}
	return res
}

// ftpList 列出远端目录（FTP）。
func (s *Server) ftpList(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	home, _ := cl.Pwd()
	p := strings.TrimSpace(req.Path)
	if p == "" {
		p = home
	}
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	entries, err := cl.List(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取目录失败："+ftpx.FriendlyErr(err))
		return
	}
	out := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, fileEntry{
			Name: e.Name, Path: path.Join(p, e.Name), Type: e.Type,
			Size: e.Size, Mode: e.Mode, Perm: e.Perm, ModTime: e.ModTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Type == "dir") != (out[j].Type == "dir") {
			return out[i].Type == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "home": home, "entries": out})
}

// ftpUpload 上传文件（multipart，多文件）。
func (s *Server) ftpUpload(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传内容失败："+err.Error())
		return
	}
	dir := strings.TrimSpace(r.FormValue("dir"))
	if !strings.HasPrefix(dir, "/") {
		writeErr(w, http.StatusBadRequest, "目录必须是绝对路径")
		return
	}
	cl, ok := s.ftpClient(w, h, r.FormValue("passphrase"))
	if !ok {
		return
	}
	defer cl.Close()
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, http.StatusBadRequest, "没有收到文件")
		return
	}
	saved := []string{}
	for _, fh := range files {
		base := path.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		if base == "." || base == ".." || base == "/" || base == "" {
			writeErr(w, http.StatusBadRequest, "文件名不合法")
			return
		}
		src, err := fh.Open()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "打开上传文件失败")
			return
		}
		err = cl.Stor(path.Join(dir, base), src)
		src.Close()
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "上传失败：" + ftpx.FriendlyErr(err), "saved": saved})
			return
		}
		saved = append(saved, path.Join(dir, base))
	}
	s.log(r.Context(), "host.file.upload", "host", h.ID, strings.Join(saved, ", "), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved})
}

// ftpDownload 下载远端文件。
func (s *Server) ftpDownload(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	if !strings.HasPrefix(p, "/") {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok := s.ftpClient(w, h, r.URL.Query().Get("passphrase"))
	if !ok {
		return
	}
	defer cl.Close()
	size, _ := cl.Size(p)
	rc, err := cl.Retr(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "下载失败："+ftpx.FriendlyErr(err))
		return
	}
	defer rc.Close()
	if size > 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", size))
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(p)))
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, rc)
}

// ftpMkdir 新建目录。
func (s *Server) ftpMkdir(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !strings.HasPrefix(req.Path, "/") {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if err := cl.Mkdir(req.Path); err != nil {
		writeErr(w, http.StatusBadGateway, "创建目录失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.mkdir", "host", h.ID, req.Path, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path})
}

// ftpRm 删除文件或目录。
func (s *Server) ftpRm(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Type       string `json:"type"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Path == "" || req.Path == "/" {
		writeErr(w, http.StatusBadRequest, "不能删除根目录")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	var derr error
	if req.Type == "dir" {
		derr = cl.RemoveDir(req.Path)
	} else {
		derr = cl.Remove(req.Path)
	}
	if derr != nil {
		writeErr(w, http.StatusBadGateway, "删除失败："+ftpx.FriendlyErr(derr))
		return
	}
	s.log(r.Context(), "host.file.rm", "host", h.ID, req.Path, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"removed": req.Path})
}

// ftpRename 重命名/移动。
func (s *Server) ftpRename(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		From       string `json:"from"`
		To         string `json:"to"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !strings.HasPrefix(req.From, "/") || !strings.HasPrefix(req.To, "/") {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if err := cl.Rename(req.From, req.To); err != nil {
		writeErr(w, http.StatusBadGateway, "重命名失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.rename", "host", h.ID, req.From+" → "+req.To, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": req.To})
}

// ftpRead 读取文本文件内容，非 UTF-8 时按 GBK 解码并返回原编码。
func (s *Server) ftpRead(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "缺少文件路径")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if sz, err := cl.Size(req.Path); err == nil && sz > 5<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "文件超过 5MB，请下载后编辑")
		return
	}
	rc, err := cl.Retr(req.Path)
	if err != nil {
		writeErr(w, http.StatusBadGateway, ftpx.FriendlyErr(err))
		return
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, 5<<20+1))
	if err != nil {
		writeErr(w, http.StatusBadGateway, ftpx.FriendlyErr(err))
		return
	}
	if len(data) > 5<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "文件超过 5MB，请下载后编辑")
		return
	}
	enc := "utf8"
	if !utf8.Valid(data) {
		if out, derr := simplifiedchinese.GBK.NewDecoder().Bytes(data); derr == nil {
			data, enc = out, "gbk"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path, "content": string(data), "encoding": enc, "size": len(data)})
}

// ftpWrite 保存文本文件内容；encoding=gbk 时按 GBK 回写。
func (s *Server) ftpWrite(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		Encoding   string `json:"encoding"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "缺少文件路径")
		return
	}
	if len(req.Content) > 5<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "内容超过 5MB，请下载后编辑")
		return
	}
	data := []byte(req.Content)
	if req.Encoding == "gbk" {
		out, err := simplifiedchinese.GBK.NewEncoder().Bytes(data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "GBK 编码失败："+err.Error())
			return
		}
		data = out
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if err := cl.Stor(req.Path, strings.NewReader(string(data))); err != nil {
		writeErr(w, http.StatusBadGateway, ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.write", "host", h.ID, req.Path, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path, "encoding": req.Encoding})
}
