package api

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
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

// b64str 把服务器原始路径编码给前端（避免 GBK 字节在 JSON 中被破坏）。
func b64str(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func b64dec(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return string(b)
}

// pathOrRaw 优先使用 base64 原始路径，其次展示路径。
func pathOrRaw(raw, fallback string) string {
	if v := b64dec(raw); v != "" {
		return v
	}
	return fallback
}

// displayName 把服务器原始文件名/路径转成可展示的 UTF-8。
func displayName(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	if out, err := simplifiedchinese.GBK.NewDecoder().String(s); err == nil {
		return out
	}
	return strings.ToValidUTF8(s, "?")
}

// encodeLike 按参考路径的编码方式编码新名称。
func encodeLike(likeRaw, name string) string {
	if utf8.ValidString(likeRaw) {
		return name
	}
	if out, err := simplifiedchinese.GBK.NewEncoder().String(name); err == nil {
		return out
	}
	return name
}

func (s *Server) ftpHost(w http.ResponseWriter, r *http.Request) (*store.Host, bool) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return nil, false
	}
	return h, true
}

// ftpList 列出目录：raw 为服务器原始目录（base64），path 为展示路径。
func (s *Server) ftpList(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path       string `json:"path"`
		Raw        string `json:"raw"`
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	home, _ := cl.Pwd()
	rawDir := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	if rawDir == "" {
		rawDir = home
	}
	if rawDir == "" {
		rawDir = "/"
	}
	if !strings.HasPrefix(rawDir, "/") {
		rawDir = "/" + rawDir
	}
	displayDir := req.Path
	if displayDir == "" || req.Raw == "" {
		displayDir = displayName(rawDir)
	}
	entries, err := cl.List(rawDir)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取目录失败："+ftpx.FriendlyErr(err))
		return
	}
	out := make([]fileEntry, 0, len(entries))
	for _, e := range entries {
		rawName := e.RawName
		if rawName == "" {
			rawName = e.Name
		}
		out = append(out, fileEntry{
			Name: e.Name, Path: path.Join(displayDir, e.Name), Raw: b64str(path.Join(rawDir, rawName)),
			Type: e.Type, Size: e.Size, Mode: e.Mode, Perm: e.Perm, ModTime: e.ModTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Type == "dir") != (out[j].Type == "dir") {
			return out[i].Type == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	parentRaw := path.Dir(rawDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"path": displayDir, "raw": b64str(rawDir), "home": displayName(home),
		"parentPath": displayName(parentRaw), "parentRaw": b64str(parentRaw), "entries": out,
	})
}

// ftpUpload 上传文件（multipart，多文件），dir/dirRaw 为目标目录。
func (s *Server) ftpUpload(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传内容失败："+err.Error())
		return
	}
	dir := pathOrRaw(r.FormValue("dirRaw"), strings.TrimSpace(r.FormValue("dir")))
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
		target := path.Join(dir, encodeLike(dir, base))
		src, err := fh.Open()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "打开上传文件失败")
			return
		}
		err = cl.Stor(target, src)
		src.Close()
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "上传失败：" + ftpx.FriendlyErr(err), "saved": saved})
			return
		}
		saved = append(saved, displayName(target))
	}
	s.log(r.Context(), "host.file.upload", "host", h.ID, strings.Join(saved, ", "), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved})
}

// ftpDownload 下载远端文件（raw 优先）。
func (s *Server) ftpDownload(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	p := pathOrRaw(r.URL.Query().Get("raw"), strings.TrimSpace(r.URL.Query().Get("path")))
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
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(displayName(p))))
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, rc)
}

// ftpMkdir 在指定目录下新建文件夹。
func (s *Server) ftpMkdir(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Name, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dir := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	name := strings.TrimSpace(req.Name)
	if dir == "" || name == "" || name == "." || name == ".." {
		writeErr(w, http.StatusBadRequest, "目录或名称为空")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	target := path.Join(dir, encodeLike(dir, name))
	if err := cl.Mkdir(target); err != nil {
		writeErr(w, http.StatusBadGateway, "创建目录失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.mkdir", "host", h.ID, displayName(target), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(target), "raw": b64str(target)})
}

// ftpTargetExists 判断目录下是否已存在同名条目（按原始文件名比较）。
func ftpTargetExists(cl *ftpx.Client, dir, rawName string) bool {
	entries, err := cl.List(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.RawName
		if name == "" {
			name = e.Name
		}
		if name == rawName {
			return true
		}
	}
	return false
}

// copyFTPPath 递归复制文件或目录。
// 注意：部分 FTP 服务对文件执行 LIST 会成功并返回该文件自身，用“列表只有自身”判断是文件。
func copyFTPPath(cl *ftpx.Client, from, to string) error {
	entries, err := cl.List(from)
	isFile := err != nil || (len(entries) == 1 && func() bool {
		name := entries[0].RawName
		if name == "" {
			name = entries[0].Name
		}
		return name == path.Base(from)
	}())
	if !isFile {
		if err := cl.Mkdir(to); err != nil {
			return err
		}
		for _, e := range entries {
			rawName := e.RawName
			if rawName == "" {
				rawName = e.Name
			}
			if err := copyFTPPath(cl, path.Join(from, rawName), path.Join(to, rawName)); err != nil {
				return err
			}
		}
		return nil
	}
	rc, err := cl.Retr(from)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "opsbox-ftp-copy-*")
	if err != nil {
		rc.Close()
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, rc); err != nil {
		rc.Close()
		tmp.Close()
		return err
	}
	rc.Close()
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		return err
	}
	err = cl.Stor(to, tmp)
	tmp.Close()
	return err
}

// ftpTransfer 处理复制/移动（dirRaw 优先，其次 dirPath）。
func (s *Server) ftpTransfer(w http.ResponseWriter, r *http.Request, move bool) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, DirPath, DirRaw, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	from := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	dir := pathOrRaw(req.DirRaw, strings.TrimSpace(req.DirPath))
	if !strings.HasPrefix(from, "/") || from == "/" || !strings.HasPrefix(dir, "/") {
		writeErr(w, http.StatusBadRequest, "源路径或目标目录不合法")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	rawName := path.Base(from)
	to := path.Join(dir, rawName)
	if path.Dir(path.Clean(from)) == path.Clean(dir) {
		writeErr(w, http.StatusBadRequest, "源和目标目录相同")
		return
	}
	if ftpTargetExists(cl, dir, rawName) {
		writeErr(w, http.StatusBadRequest, "目标位置已存在同名文件或目录")
		return
	}
	var err error
	if move {
		err = cl.Rename(from, to)
	} else {
		err = copyFTPPath(cl, from, to)
	}
	if err != nil {
		act := "复制"
		if move {
			act = "移动"
		}
		writeErr(w, http.StatusBadGateway, act+"失败："+ftpx.FriendlyErr(err))
		return
	}
	action := "host.file.copy"
	if move {
		action = "host.file.move"
	}
	s.log(r.Context(), action, "host", h.ID, displayName(from)+" → "+displayName(to), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(to), "raw": b64str(to)})
}

// ftpCopy 复制文件/文件夹到目标目录。
func (s *Server) ftpCopy(w http.ResponseWriter, r *http.Request) { s.ftpTransfer(w, r, false) }

// ftpMove 移动文件/文件夹到目标目录。
func (s *Server) ftpMove(w http.ResponseWriter, r *http.Request) { s.ftpTransfer(w, r, true) }

// ftpPassword 取主机密码（明文）。
func (s *Server) ftpPassword(w http.ResponseWriter, h *store.Host) (string, bool) {
	pw := ""
	if h.AuthType == "password" && len(h.PasswordEnc) > 0 {
		p, err := s.Store.Decrypt(h.PasswordEnc)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取主机密码失败："+err.Error())
			return "", false
		}
		pw = p
	}
	return pw, true
}

func chmodRawName(e ftpx.Entry) string {
	if e.RawName != "" {
		return e.RawName
	}
	return e.Name
}

// chmodTree 递归修改文件/目录权限（目录先改自身再改子项）。
func (s *Server) chmodTree(cl *ftpx.Client, rc *ftpx.RawConn, p, mode string) error {
	entries, err := cl.List(p)
	isFile := err != nil || (len(entries) == 1 && chmodRawName(entries[0]) == path.Base(p))
	if isFile {
		return rc.Chmod(p, mode)
	}
	if err := rc.Chmod(p, mode); err != nil {
		return err
	}
	for _, e := range entries {
		if err := s.chmodTree(cl, rc, path.Join(p, chmodRawName(e)), mode); err != nil {
			return err
		}
	}
	return nil
}

// ftpChmod 修改文件/目录权限（SITE CHMOD，可选递归）。
func (s *Server) ftpChmod(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Mode, Passphrase string
		Recursive                   bool
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	mode := strings.TrimSpace(req.Mode)
	valid := regexp.MustCompile(`^[0-7]{3,4}$`).MatchString(mode)
	if !strings.HasPrefix(p, "/") || !valid {
		writeErr(w, http.StatusBadRequest, "路径或权限不合法（权限示例：644、755）")
		return
	}
	pw, ok := s.ftpPassword(w, h)
	if !ok {
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	rc, err := ftpx.DialRaw(h.IP, h.Port, h.Username, pw, h.Protocol == "ftps")
	if err != nil {
		writeErr(w, http.StatusBadGateway, "修改权限失败："+ftpx.FriendlyErr(err))
		return
	}
	defer rc.Close()
	if req.Recursive {
		err = s.chmodTree(cl, rc, p, mode)
	} else {
		err = rc.Chmod(p, mode)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, "修改权限失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.chmod", "host", h.ID, displayName(p)+" "+mode, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(p), "mode": mode, "recursive": req.Recursive})
}

// ftpCreate 在指定目录下新建空文件（已存在则报错）。
func (s *Server) ftpCreate(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Name, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dir := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	name := strings.TrimSpace(req.Name)
	if dir == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		writeErr(w, http.StatusBadRequest, "目录或名称为空")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	target := path.Join(dir, encodeLike(dir, name))
	if _, err := cl.Size(target); err == nil {
		writeErr(w, http.StatusBadRequest, "已存在同名文件")
		return
	}
	if err := cl.Stor(target, strings.NewReader("")); err != nil {
		writeErr(w, http.StatusBadGateway, "创建文件失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.create", "host", h.ID, displayName(target), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(target), "raw": b64str(target)})
}

// ftpRm 删除文件或目录（raw 优先）。
func (s *Server) ftpRm(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Type, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	if p == "" || p == "/" {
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
		derr = cl.RemoveDir(p)
	} else {
		derr = cl.Remove(p)
	}
	if derr != nil {
		writeErr(w, http.StatusBadGateway, "删除失败："+ftpx.FriendlyErr(derr))
		return
	}
	s.log(r.Context(), "host.file.rm", "host", h.ID, displayName(p), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"removed": displayName(p)})
}

// ftpRename 重命名（raw/path 指向原文件，name 为新名称）。
func (s *Server) ftpRename(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Name, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	from := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	name := strings.TrimSpace(req.Name)
	if !strings.HasPrefix(from, "/") || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		writeErr(w, http.StatusBadRequest, "路径或名称不合法")
		return
	}
	dir := path.Dir(from)
	to := path.Join(dir, encodeLike(dir, name))
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if err := cl.Rename(from, to); err != nil {
		writeErr(w, http.StatusBadGateway, "重命名失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.rename", "host", h.ID, displayName(from)+" → "+displayName(to), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(to), "raw": b64str(to)})
}

// ftpRead 读取文本文件内容，非 UTF-8 时按 GBK 解码并返回原编码。
func (s *Server) ftpRead(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	if !strings.HasPrefix(p, "/") {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	rc, err := cl.Retr(p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取失败："+ftpx.FriendlyErr(err))
		return
	}
	data, err := io.ReadAll(io.LimitReader(rc, 5<<20+1))
	rc.Close()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "读取失败："+err.Error())
		return
	}
	if len(data) > 5<<20 {
		writeErr(w, http.StatusBadRequest, "文件超过 5 MB，无法在线编辑")
		return
	}
	enc := "utf8"
	if !utf8.Valid(data) {
		enc = "gbk"
	}
	out := string(data)
	if enc == "gbk" {
		if dec, err := simplifiedchinese.GBK.NewDecoder().Bytes(data); err == nil {
			out = string(dec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(p), "content": out, "encoding": enc, "size": len(data)})
}

// ftpWrite 保存文本文件（按 encoding 原编码回写）。
func (s *Server) ftpWrite(w http.ResponseWriter, r *http.Request) {
	h, ok := s.ftpHost(w, r)
	if !ok {
		return
	}
	var req struct {
		Path, Raw, Content, Encoding, Passphrase string
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p := pathOrRaw(req.Raw, strings.TrimSpace(req.Path))
	if !strings.HasPrefix(p, "/") {
		writeErr(w, http.StatusBadRequest, "路径必须是绝对路径")
		return
	}
	data := []byte(req.Content)
	if req.Encoding == "gbk" {
		var err error
		data, err = simplifiedchinese.GBK.NewEncoder().Bytes([]byte(req.Content))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "GBK 编码失败："+err.Error())
			return
		}
	}
	cl, ok := s.ftpClient(w, h, req.Passphrase)
	if !ok {
		return
	}
	defer cl.Close()
	if err := cl.Stor(p, strings.NewReader(string(data))); err != nil {
		writeErr(w, http.StatusBadGateway, "保存失败："+ftpx.FriendlyErr(err))
		return
	}
	s.log(r.Context(), "host.file.write", "host", h.ID, displayName(p), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"path": displayName(p), "raw": b64str(p)})
}
