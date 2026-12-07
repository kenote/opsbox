package api

import (
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/sshx"
)

// uploadStaticSite 把 zip 包解压到静态站点目录，供 Caddy file_server 直接托管。
// 上传走 SFTP 写到 /tmp，再在远端用 unzip 解压，最后删除临时文件。
func (s *Server) uploadStaticSite(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "解析上传内容失败："+err.Error())
		return
	}
	addr, err := normalizeSiteAddr(r.FormValue("domain"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	domain := addr
	pp := r.FormValue("passphrase")
	root := strings.TrimSpace(r.FormValue("root"))
	if root == "" {
		root = staticRoot(domain)
	}
	if !siteRootRe.MatchString(root) || strings.Contains(root, "..") || root == "/" {
		writeErr(w, http.StatusBadRequest, "目录不合法，必须是绝对路径且不含 ..")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请选择 zip 文件")
		return
	}
	defer file.Close()

	cl, ok := s.hostDial(w, r, h, pp)
	if !ok {
		return
	}
	defer cl.Close()
	sc, err := s.sftpFor(cl)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "打开 SFTP 失败："+err.Error())
		return
	}
	defer sc.Close()

	zipPath := "/tmp/opsbox-site-" + strings.ReplaceAll(siteName(domain), ".", "-") + ".zip"
	f, err := sc.Create(zipPath)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "写入临时文件失败："+err.Error())
		return
	}
	if _, err := io.Copy(f, file); err != nil {
		f.Close()
		writeErr(w, http.StatusBadGateway, "上传失败："+err.Error())
		return
	}
	f.Close()

	// 解压到临时目录：若 zip 只有一个顶层目录且含 index.html，就把该目录内容并入站点根目录，
	// 兼容「打包整个文件夹」的常见做法；否则整体解压到根目录。
	cmd := privPrefix(cl) +
		"command -v unzip >/dev/null 2>&1 || { echo '目标未安装 unzip，请在「部署基础环境」勾选基础工具，或手动安装 unzip'; exit 1; }; " +
		"tmp=$(mktemp -d) && mkdir -p " + root + " && unzip -o -q " + zipPath + " -d \"$tmp\" && rm -f " + zipPath + " && " +
		"src=\"$tmp\"; if [ \"$(ls -A \"$tmp\" | wc -l)\" -eq 1 ]; then d=$(ls -A \"$tmp\"); " +
		"if [ -d \"$tmp/$d\" ] && [ -f \"$tmp/$d/index.html\" ]; then src=\"$tmp/$d\"; fi; fi; " +
		"cp -a \"$src\"/. " + root + "/ && chmod -R a+rX " + root + " && rm -rf \"$tmp\" && find " + root + " -maxdepth 1 | head -20"
	out, err := sshx.Run(cl, cmd)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "解压失败", "output": out})
		return
	}
	s.log(r.Context(), "host.site.static.upload", "host", h.ID, domain+" → "+root, "ok", 0)
	env := detectSiteEnv(cl)
	writeJSON(w, http.StatusOK, map[string]any{"root": root, "output": out, "sites": parseSiteFiles(sshx.RunSoft(cl, siteListCmdFor(env.Dir)))})
}
