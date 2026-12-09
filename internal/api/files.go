package api

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const maxTextRead = 1 << 20  // 1 MiB
const maxTextWrite = 2 << 20 // 2 MiB

type fileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Type      string `json:"type"`
	Size      int64  `json:"size"`
	Mode      string `json:"mode"`
	Perm      string `json:"perm"`
	ModTime   int64  `json:"modTime"`
	Protected bool   `json:"protected"`
	Raw       string `json:"raw,omitempty"` // FTP：服务器原始路径（base64，兼容 GBK 文件名）
}

// protectedPrefixes 系统保护目录：其中及其子路径的文件禁止改名/删除/写入/改权限等。
var protectedPrefixes = []string{
	"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32",
	"/proc", "/sbin", "/sys", "/usr", "/run", "/var/lib", "/opt/opsbox",
}

// isProtectedPath 判断路径是否位于系统保护目录内（根目录本身也受保护）。
func isProtectedPath(p string) bool {
	if p == "/" {
		return true
	}
	for _, pre := range protectedPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

func denyProtected(w http.ResponseWriter, p string) bool {
	if isProtectedPath(p) {
		writeErr(w, http.StatusForbidden, p+" 属于系统保护目录，禁止修改")
		return true
	}
	return false
}

// sftpFor 打开一个 SFTP 会话，调用方负责 Close。
func (s *Server) sftpFor(cl *ssh.Client) (*sftp.Client, error) {
	return sftp.NewClient(cl)
}

// cleanAbs 校验并规整远端绝对路径。
func cleanAbs(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || !strings.HasPrefix(p, "/") {
		return "", false
	}
	return path.Clean(p), true
}

// hostFiles 列出目录内容。
func (s *Server) hostFiles(w http.ResponseWriter, r *http.Request) {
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
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	home, _ := sc.Getwd()
	p := req.Path
	if strings.TrimSpace(p) == "" {
		p = home
	}
	p, ok = cleanAbs(p)
	if !ok {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	entries, err := sc.ReadDir(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取目录失败："+err.Error())
		return
	}
	out := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		typ := "file"
		if e.IsDir() {
			typ = "dir"
		} else if e.Mode()&os.ModeSymlink != 0 {
			typ = "link"
		}
		out = append(out, fileEntry{
			Name: e.Name(), Path: path.Join(p, e.Name()), Type: typ,
			Size: e.Size(), Mode: e.Mode().String(), Perm: fmt.Sprintf("%04o", e.Mode().Perm()), ModTime: e.ModTime().Unix(),
			Protected: isProtectedPath(path.Join(p, e.Name())),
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

// uploadFiles 上传一个或多个文件到目标目录（multipart）。
func (s *Server) uploadFiles(w http.ResponseWriter, r *http.Request) {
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
	dir, ok := cleanAbs(r.FormValue("dir"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "目录必须是绝对路径")
		return
	}
	if denyProtected(w, dir) {
		return
	}
	cl, ok2 := s.hostDial(w, r, h, r.FormValue("passphrase"))
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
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
		dst, err := sc.Create(path.Join(dir, base))
		if err != nil {
			src.Close()
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "创建远端文件失败：" + err.Error(), "saved": strings.Join(saved, ", ")})
			return
		}
		_, cerr := io.Copy(dst, src)
		dst.Close()
		src.Close()
		if cerr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "写入失败：" + cerr.Error(), "saved": strings.Join(saved, ", ")})
			return
		}
		saved = append(saved, path.Join(dir, base))
	}
	s.log(r.Context(), "host.file.upload", "host", h.ID, strings.Join(saved, ", "), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved})
}

// mkdirFile 新建目录。
func (s *Server) mkdirFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string   `json:"path"`
		Paths      []string `json:"paths"`
		Passphrase string   `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	paths := req.Paths
	if len(paths) == 0 && strings.TrimSpace(req.Path) != "" {
		paths = []string{req.Path}
	}
	if len(paths) == 0 {
		writeErr(w, http.StatusBadRequest, "请提供至少一个路径")
		return
	}
	if len(paths) > 20 {
		writeErr(w, http.StatusBadRequest, "一次最多创建 20 个文件夹")
		return
	}
	seen := map[string]bool{}
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, ok := cleanAbs(raw)
		if !ok || p == "/" {
			writeErr(w, http.StatusBadRequest, "路径不合法（需要绝对路径且不能是根目录）："+strings.TrimSpace(raw))
			return
		}
		if isProtectedPath(p) {
			writeErr(w, http.StatusForbidden, p+" 属于系统保护目录，禁止创建")
			return
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	created := make([]string, 0, len(cleaned))
	skipped := make([]string, 0)
	failed := make([]map[string]string, 0)
	for _, p := range cleaned {
		if st, err := sc.Stat(p); err == nil && st.IsDir() {
			skipped = append(skipped, p)
			continue
		}
		if err := sc.MkdirAll(p); err != nil {
			failed = append(failed, map[string]string{"path": p, "error": err.Error()})
			continue
		}
		created = append(created, p)
	}
	s.log(r.Context(), "host.file.mkdir", "host", h.ID, strings.Join(created, ", "), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"created": created, "skipped": skipped, "errors": failed})
}

// shQuote 单引号转义，用于远端 shell 命令。
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// chmodFile 修改文件/目录权限（八进制），目录可选递归。
func (s *Server) chmodFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Mode       string `json:"mode"`
		Recursive  bool   `json:"recursive"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := cleanAbs(req.Path)
	if !ok || p == "/" {
		writeErr(w, http.StatusBadRequest, "不允许修改根目录权限")
		return
	}
	if denyProtected(w, p) {
		return
	}
	perm, err := strconv.ParseUint(strings.TrimSpace(req.Mode), 8, 32)
	if err != nil || perm > 0o7777 {
		writeErr(w, http.StatusBadRequest, "权限值不合法，请输入八进制，例如 644、755")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	st, err := sc.Stat(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "路径不存在")
		return
	}
	if err := sc.Chmod(p, os.FileMode(perm)); err != nil {
		writeErr(w, http.StatusBadGateway, "修改权限失败："+err.Error())
		return
	}
	if req.Recursive && st.IsDir() {
		walker := sc.Walk(p)
		for walker.Step() {
			if walker.Err() != nil || walker.Path() == p {
				continue
			}
			if err := sc.Chmod(walker.Path(), os.FileMode(perm)); err != nil {
				writeErr(w, http.StatusBadGateway, "修改 "+walker.Path()+" 失败："+err.Error())
				return
			}
		}
	}
	s.log(r.Context(), "host.file.chmod", "host", h.ID, p+" "+fmt.Sprintf("%04o", perm), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"path": p, "mode": fmt.Sprintf("%04o", perm)})
}

// downloadArchive 把目录打成 tar.gz 流式下载（远端 tar，边压边传）。
func (s *Server) downloadArchive(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p, ok := cleanAbs(r.URL.Query().Get("path"))
	if !ok || p == "/" {
		writeErr(w, http.StatusBadRequest, "不允许下载根目录")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, r.URL.Query().Get("passphrase"))
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	st, err := sc.Stat(p)
	sc.Close()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "路径不存在")
		return
	}
	if !st.IsDir() {
		writeErr(w, http.StatusBadRequest, "只有目录支持打包下载")
		return
	}
	sess, err := cl.NewSession()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "创建会话失败："+err.Error())
		return
	}
	defer sess.Close()
	stdout, err := sess.StdoutPipe()
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	cmd := fmt.Sprintf("tar -C %s -czf - %s", shQuote(path.Dir(p)), shQuote(path.Base(p)))
	if err := sess.Start(cmd); err != nil {
		writeErr(w, http.StatusBadGateway, "打包失败（远端可能没有 tar）："+err.Error())
		return
	}
	name := path.Base(p) + ".tar.gz"
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, stdout); err != nil {
		_ = sess.Signal(ssh.SIGTERM)
	}
	_ = sess.Wait()
	s.log(r.Context(), "host.file.archive", "host", h.ID, p, "ok", 0)
}

// readText 读取文本文件内容（最多 1 MiB，二进制文件仅返回标记）。
func (s *Server) readText(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p, ok := cleanAbs(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	pp := r.URL.Query().Get("passphrase")
	cl, ok2 := s.hostDial(w, r, h, pp)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	f, err := sc.Open(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取失败："+err.Error())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取失败："+err.Error())
		return
	}
	if st.IsDir() {
		writeErr(w, http.StatusBadRequest, "这是目录，不能以文本方式打开")
		return
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxTextRead+1))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取失败："+err.Error())
		return
	}
	truncated := len(buf) > maxTextRead
	if truncated {
		buf = buf[:maxTextRead]
	}
	binary := bytes.IndexByte(buf, 0) >= 0
	data := ""
	if !binary {
		data = string(buf)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": p, "size": st.Size(), "content": data, "binary": binary, "truncated": truncated,
	})
}

// writeText 保存文本文件内容（最多 2 MiB）。
func (s *Server) writeText(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Content    string `json:"content"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := cleanAbs(req.Path)
	if !ok {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	if len(req.Content) > maxTextWrite {
		writeErr(w, http.StatusBadRequest, "内容超过 2 MB，不支持在线保存")
		return
	}
	if denyProtected(w, p) {
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	if st, err := sc.Stat(p); err == nil && st.IsDir() {
		writeErr(w, http.StatusBadRequest, "这是目录，不能写入文本")
		return
	}
	f, err := sc.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "打开失败："+err.Error())
		return
	}
	if _, err := f.Write([]byte(req.Content)); err != nil {
		f.Close()
		writeErr(w, http.StatusBadGateway, "写入失败："+err.Error())
		return
	}
	if err := f.Close(); err != nil {
		writeErr(w, http.StatusBadGateway, "写入失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.file.write", "host", h.ID, p, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"saved": p, "size": len(req.Content)})
}

// copyTree 递归复制文件或目录。
func copyTree(sc *sftp.Client, src, dst string) error {
	st, err := sc.Stat(src)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if err := sc.Mkdir(dst); err != nil {
			return err
		}
		entries, err := sc.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(sc, path.Join(src, e.Name()), path.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := sc.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := sc.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// transferFile 移动或复制文件/目录到目标目录。
func (s *Server) transferFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Src        string `json:"src"`
		DstDir     string `json:"dstDir"`
		Mode       string `json:"mode"` // move | copy
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode != "move" && req.Mode != "copy" {
		writeErr(w, http.StatusBadRequest, "未知操作")
		return
	}
	src, ok := cleanAbs(req.Src)
	if !ok || src == "/" {
		writeErr(w, http.StatusBadRequest, "不允许操作根目录")
		return
	}
	dstDir, ok := cleanAbs(req.DstDir)
	if !ok {
		writeErr(w, http.StatusBadRequest, "目标目录必须是绝对路径")
		return
	}
	dst := path.Join(dstDir, path.Base(src))
	if req.Mode == "move" && denyProtected(w, src) {
		return
	}
	if denyProtected(w, dst) {
		return
	}
	if dst == src {
		writeJSON(w, http.StatusOK, map[string]string{"path": src})
		return
	}
	if strings.HasPrefix(dst+"/", src+"/") {
		writeErr(w, http.StatusBadRequest, "不能把目录移动/复制到它自身内部")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	if _, err := sc.Stat(src); err != nil {
		writeErr(w, http.StatusBadGateway, "源路径不存在")
		return
	}
	if st, err := sc.Stat(dstDir); err != nil || !st.IsDir() {
		writeErr(w, http.StatusBadGateway, "目标目录不存在")
		return
	}
	if _, err := sc.Stat(dst); err == nil {
		writeErr(w, http.StatusBadRequest, "目标位置已存在同名文件或目录")
		return
	}
	if req.Mode == "move" {
		err = sc.Rename(src, dst)
	} else {
		err = copyTree(sc, src, dst)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, map[bool]string{true: "移动失败：", false: "复制失败："}[req.Mode == "move"]+err.Error())
		return
	}
	s.log(r.Context(), "host.file."+req.Mode, "host", h.ID, src+" -> "+dst, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"path": dst})
}

// renameFile 重命名文件或目录（同一目录内改 basename）。
func (s *Server) renameFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Name       string `json:"name"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := cleanAbs(req.Path)
	if !ok || p == "/" {
		writeErr(w, http.StatusBadRequest, "不允许重命名根目录")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		writeErr(w, http.StatusBadRequest, "新名称不合法")
		return
	}
	if denyProtected(w, p) {
		return
	}
	target := path.Join(path.Dir(p), name)
	if target == p {
		writeJSON(w, http.StatusOK, map[string]string{"renamed": target})
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	if _, err := sc.Stat(p); err != nil {
		writeErr(w, http.StatusBadGateway, "路径不存在")
		return
	}
	if _, err := sc.Stat(target); err == nil {
		writeErr(w, http.StatusBadRequest, "目标名称已存在")
		return
	}
	if err := sc.Rename(p, target); err != nil {
		writeErr(w, http.StatusBadGateway, "重命名失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.file.rename", "host", h.ID, p+" -> "+target, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"renamed": target})
}

// rmFile 删除文件或目录（目录需 recursive）。
func (s *Server) rmFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Recursive  bool   `json:"recursive"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := cleanAbs(req.Path)
	if !ok || p == "/" {
		writeErr(w, http.StatusBadRequest, "不允许删除根目录")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	st, err := sc.Stat(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "路径不存在")
		return
	}
	if denyProtected(w, p) {
		return
	}
	if st.IsDir() {
		if !req.Recursive {
			writeErr(w, http.StatusBadRequest, "这是目录，确认删除需要勾选递归删除")
			return
		}
		paths := []string{}
		walker := sc.Walk(p)
		for walker.Step() {
			if walker.Err() == nil {
				paths = append(paths, walker.Path())
			}
		}
		for i := len(paths) - 1; i >= 0; i-- {
			if err := sc.Remove(paths[i]); err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]string{"error": "删除 " + paths[i] + " 失败：" + err.Error()})
				return
			}
		}
	} else if err := sc.Remove(p); err != nil {
		writeErr(w, http.StatusBadGateway, "删除失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.file.rm", "host", h.ID, p, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"removed": p})
}

// statFile 查询远端文件是否存在及大小，供断点续传使用。
func (s *Server) statFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p, ok := cleanAbs(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, r.URL.Query().Get("passphrase"))
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	fi, err := sc.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"exists": false, "size": int64(0)})
			return
		}
		writeErr(w, http.StatusBadGateway, "读取文件信息失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"exists": true, "size": fi.Size(), "isDir": fi.IsDir(), "modTime": fi.ModTime().Unix()})
}

// uploadChunk 分块上传：浏览器把大文件切片，按 offset 顺序写入远端文件。
func (s *Server) uploadChunk(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	var req struct {
		Dir        string `json:"dir"`
		Name       string `json:"name"`
		Offset     int64  `json:"offset"`
		Passphrase string `json:"passphrase"`
	}
	// multipart 表单字段 + 文件块
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "读取分块失败："+err.Error())
		return
	}
	req.Dir, req.Name = r.FormValue("dir"), r.FormValue("name")
	req.Passphrase = r.FormValue("passphrase")
	if v := strings.TrimSpace(r.FormValue("offset")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "offset 不合法")
			return
		}
		req.Offset = n
	}
	dir, ok := cleanAbs(req.Dir)
	if !ok {
		writeErr(w, http.StatusBadRequest, "目录必须是绝对路径")
		return
	}
	if denyProtected(w, dir) {
		return
	}
	name := path.Base(strings.ReplaceAll(req.Name, "\\", "/"))
	if name == "" || name == "." || name == ".." || name == "/" {
		writeErr(w, http.StatusBadRequest, "文件名不合法")
		return
	}
	fh, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "没有收到分块")
		return
	}
	defer fh.Close()
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	target := path.Join(dir, name)
	flags := os.O_WRONLY | os.O_CREATE
	if req.Offset == 0 {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := sc.OpenFile(target, flags)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "打开远端文件失败："+err.Error())
		return
	}
	defer f.Close()
	if req.Offset > 0 {
		if _, err := f.Seek(req.Offset, io.SeekStart); err != nil {
			writeErr(w, http.StatusBadGateway, "定位写入位置失败："+err.Error())
			return
		}
	}
	n, err := io.Copy(f, fh)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "写入失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.file.upload", "host", h.ID, target+" @ "+strconv.FormatInt(req.Offset, 10), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"saved": target, "offset": req.Offset + n, "written": n})
}

// downloadFile 以流的方式下载远端文件。
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p, ok := cleanAbs(r.URL.Query().Get("path"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, r.URL.Query().Get("passphrase"))
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	f, err := sc.Open(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "打开文件失败："+err.Error())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		writeErr(w, http.StatusBadRequest, "不是可下载的文件")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+path.Base(p)+"\"")
	w.Header().Set("Content-Length", itoa(st.Size()))
	_, _ = io.Copy(w, f)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// sq 单引号包裹，供远端 shell 使用。
func sq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// archiveKind 依据扩展名识别压缩格式。
func archiveKind(name string) (string, bool) {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".zip"):
		return "zip", true
	case strings.HasSuffix(n, ".tar"):
		return "tar", true
	case strings.HasSuffix(n, ".tar.gz"), strings.HasSuffix(n, ".tgz"):
		return "tgz", true
	case strings.HasSuffix(n, ".tar.bz2"), strings.HasSuffix(n, ".tbz2"), strings.HasSuffix(n, ".tbz"):
		return "tbz", true
	case strings.HasSuffix(n, ".tar.xz"), strings.HasSuffix(n, ".txz"):
		return "txz", true
	case strings.HasSuffix(n, ".gz"):
		return "gz", true
	case strings.HasSuffix(n, ".bz2"):
		return "bz2", true
	case strings.HasSuffix(n, ".xz"):
		return "xz", true
	case strings.HasSuffix(n, ".7z"):
		return "7z", true
	case strings.HasSuffix(n, ".rar"):
		return "rar", true
	}
	return "", false
}

// extractBase 去掉压缩扩展名，用于单文件解压的目标文件名。
func extractBase(name string) string {
	for _, suf := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tgz", ".tbz2", ".tbz", ".txz", ".gz", ".bz2", ".xz", ".zip", ".tar", ".7z", ".rar"} {
		if strings.HasSuffix(strings.ToLower(name), suf) {
			return name[:len(name)-len(suf)]
		}
	}
	return name
}

// extractFile 解压压缩包到目标目录。
func (s *Server) extractFile(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path       string `json:"path"`
		Dest       string `json:"dest"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := cleanAbs(req.Path)
	if !ok || p == "/" {
		writeErr(w, http.StatusBadRequest, "源文件路径不合法")
		return
	}
	dest := strings.TrimSpace(req.Dest)
	if dest == "" {
		dest = path.Dir(p)
	}
	dest, ok = cleanAbs(dest)
	if !ok {
		writeErr(w, http.StatusBadRequest, "目标目录必须是绝对路径")
		return
	}
	if dest == "/" || isProtectedPath(dest) {
		writeErr(w, http.StatusForbidden, "目标目录「"+dest+"」属于系统保护目录，禁止写入")
		return
	}
	kind, okKind := archiveKind(path.Base(p))
	if !okKind {
		writeErr(w, http.StatusBadRequest, "不支持的压缩格式（支持 zip/tar/tar.gz/tgz/tar.bz2/tar.xz/gz/bz2/xz/7z/rar）")
		return
	}
	cl, ok2 := s.hostDial(w, r, h, req.Passphrase)
	if !ok2 {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	st, err := sc.Stat(p)
	if err != nil || st.IsDir() {
		writeErr(w, http.StatusBadRequest, "源文件不存在或不是文件")
		return
	}

	var pre, cmd string
	switch kind {
	case "zip":
		pre = `command -v unzip >/dev/null 2>&1 || { echo MISSING_UNZIP; exit 4; }`
		cmd = "unzip -o -q " + sq(p) + " -d " + sq(dest)
	case "tar":
		pre = `command -v tar >/dev/null 2>&1 || { echo MISSING_TAR; exit 4; }`
		cmd = "tar -xf " + sq(p) + " -C " + sq(dest) + " --no-same-owner"
	case "tgz":
		pre = `command -v tar >/dev/null 2>&1 || { echo MISSING_TAR; exit 4; }`
		cmd = "tar -xzf " + sq(p) + " -C " + sq(dest) + " --no-same-owner"
	case "tbz":
		pre = `command -v tar >/dev/null 2>&1 || { echo MISSING_TAR; exit 4; }`
		cmd = "tar -xjf " + sq(p) + " -C " + sq(dest) + " --no-same-owner"
	case "txz":
		pre = `command -v tar >/dev/null 2>&1 || { echo MISSING_TAR; exit 4; }`
		cmd = "tar -xJf " + sq(p) + " -C " + sq(dest) + " --no-same-owner"
	case "gz":
		pre = `command -v gzip >/dev/null 2>&1 || { echo MISSING_GZIP; exit 4; }`
		cmd = "gzip -dc " + sq(p) + " > " + sq(path.Join(dest, extractBase(path.Base(p))))
	case "bz2":
		pre = `command -v bzip2 >/dev/null 2>&1 || { echo MISSING_BZIP2; exit 4; }`
		cmd = "bzip2 -dc " + sq(p) + " > " + sq(path.Join(dest, extractBase(path.Base(p))))
	case "xz":
		pre = `command -v xz >/dev/null 2>&1 || { echo MISSING_XZ; exit 4; }`
		cmd = "xz -dc " + sq(p) + " > " + sq(path.Join(dest, extractBase(path.Base(p))))
	case "7z":
		pre = `command -v 7z >/dev/null 2>&1 || { echo MISSING_7Z; exit 4; }`
		cmd = "7z x -y -o" + sq(dest) + " " + sq(p)
	case "rar":
		pre = `command -v unrar >/dev/null 2>&1 || { echo MISSING_UNRAR; exit 4; }`
		cmd = "unrar x -o+ " + sq(p) + " " + sq(dest) + "/"
	}

	if kind == "zip" {
		names, err := runRemote(cl, "unzip -Z1 "+sq(p))
		if err == nil {
			for _, ln := range strings.Split(names, "\n") {
				ln = strings.TrimSpace(ln)
				if strings.HasPrefix(ln, "/") || strings.Contains(ln, "../") {
					writeErr(w, http.StatusBadRequest, "压缩包包含不安全路径「"+ln+"」，已拒绝解压")
					return
				}
			}
		}
	}

	full := pre + " && mkdir -p " + sq(dest) + " && " + cmd
	out, err := runRemote(cl, full+" 2>&1")
	if err != nil {
		msg := strings.TrimSpace(out)
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		if msg == "" {
			msg = err.Error()
		}
		msg = strings.ReplaceAll(msg, "MISSING_UNZIP", "服务器未安装 unzip，请执行 apt-get install -y unzip")
		msg = strings.ReplaceAll(msg, "MISSING_TAR", "服务器未安装 tar")
		msg = strings.ReplaceAll(msg, "MISSING_GZIP", "服务器未安装 gzip")
		msg = strings.ReplaceAll(msg, "MISSING_BZIP2", "服务器未安装 bzip2")
		msg = strings.ReplaceAll(msg, "MISSING_XZ", "服务器未安装 xz-utils")
		msg = strings.ReplaceAll(msg, "MISSING_7Z", "服务器未安装 7z（p7zip-full）")
		msg = strings.ReplaceAll(msg, "MISSING_UNRAR", "服务器未安装 unrar")
		s.log(r.Context(), "host.file.extract", "host", h.ID, p+" -> "+dest, "failed", time.Since(start).Milliseconds())
		writeErr(w, http.StatusBadGateway, "解压失败："+msg)
		return
	}
	s.log(r.Context(), "host.file.extract", "host", h.ID, p+" -> "+dest, "ok", time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, map[string]string{"extracted": dest})
}

// fileDefault 读取当前主机的文件管理默认路径。
func (s *Server) fileDefault(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	p := s.Store.GetSetting(r.Context(), "files.default."+h.ID, "")
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

// setFileDefault 保存文件管理默认路径，空串表示恢复主目录。
func (s *Server) setFileDefault(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p := strings.TrimSpace(req.Path)
	if p != "" {
		cp, ok := cleanAbs(p)
		if !ok {
			writeErr(w, http.StatusBadRequest, "默认路径必须是绝对路径")
			return
		}
		p = cp
	}
	if err := s.Store.SetSetting(r.Context(), "files.default."+h.ID, p); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

// symlinkFile 在指定目录下创建软链接。
func (s *Server) symlinkFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Dir        string `json:"dir"`
		Name       string `json:"name"`
		Target     string `json:"target"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, ok := cleanAbs(req.Dir)
	if !ok || dir == "/" {
		writeErr(w, http.StatusBadRequest, "目录不合法（需要绝对路径且不能是根目录）")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		writeErr(w, http.StatusBadRequest, "链接名称不合法（不能为空、不能包含 /）")
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" || strings.ContainsAny(target, "\x00\n") {
		writeErr(w, http.StatusBadRequest, "请填写指向的目标路径")
		return
	}
	link := path.Join(dir, name)
	if isProtectedPath(link) {
		writeErr(w, http.StatusForbidden, link+" 属于系统保护目录，禁止创建")
		return
	}
	cl, ok := s.hostDial(w, r, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SFTP 不可用："+err.Error())
		return
	}
	defer sc.Close()
	if st, err := sc.Stat(dir); err != nil || !st.IsDir() {
		writeErr(w, http.StatusBadRequest, "目录不存在："+dir)
		return
	}
	if _, err := sc.Lstat(link); err == nil {
		writeErr(w, http.StatusConflict, "已存在同名文件、目录或链接："+name)
		return
	}
	if _, err := sc.Lstat(target); err != nil {
		// 允许创建指向尚未存在路径的链接（dangling symlink），但要在日志里留痕。
		s.log(r.Context(), "host.file.symlink", "host", h.ID, link+" → "+target+"（目标当前不存在）", "warn", 0)
	}
	if err := sc.Symlink(target, link); err != nil {
		writeErr(w, http.StatusBadGateway, "创建软链接失败："+err.Error())
		return
	}
	s.log(r.Context(), "host.file.symlink", "host", h.ID, link+" → "+target, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"path": link, "target": target})
}
