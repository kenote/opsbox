// Package api 提供本地 HTTP 接口，只监听 127.0.0.1，所有请求需带启动 token。
package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kenote/opsbox/internal/deploy"
	"github.com/kenote/opsbox/internal/keyscan"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

type Server struct {
	Store       *store.Store
	Deploy      *deploy.Deployer
	Token       string
	TokenPath   string
	PackagesDir string
	Version     string
	WebFS       fs.FS
	Debug       bool

	TunnelIdle time.Duration

	mu      sync.RWMutex
	tunnels map[string]*sshTunnel
}

func (s *Server) currentToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Token
}

// rotateToken 生成新令牌、落盘并立即生效；旧令牌随后失效。
func (s *Server) rotateToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	if s.TokenPath != "" {
		if err := os.WriteFile(s.TokenPath, []byte(tok), 0o600); err != nil {
			return "", err
		}
	}
	s.mu.Lock()
	s.Token = tok
	s.mu.Unlock()
	return tok, nil
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.logRequests)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !strings.HasPrefix(req.URL.Path, "/api/") {
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			}
			next.ServeHTTP(w, req)
		})
	})

	r.Route("/api", func(r chi.Router) {
		r.Use(s.auth)
		r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.Version, "time": time.Now().Unix()})
		})

		r.Get("/hosts", s.listHosts)
		r.Get("/hosts/export", s.exportHosts)
		r.Post("/hosts/import", s.importHosts)
		r.Post("/hosts", s.createHost)
		r.Get("/hosts/{id}", s.getHost)
		r.Patch("/hosts/{id}", s.updateHost)
		r.Delete("/hosts/{id}", s.deleteHost)
		r.Post("/hosts/{id}/test", s.testHost)
		r.Get("/hosts/{id}/adopt/scan", s.adoptScan)
		r.Get("/hosts/{id}/adopt/preview", s.adoptPreview)
		r.Post("/hosts/{id}/adopt", s.adoptContainer)
		r.Post("/hosts/{id}/adopt/project", s.adoptProject)
		r.Post("/hosts/{id}/projects/sync", s.syncHostProjects)
		r.Post("/hosts/{id}/reboot", s.hostReboot)
		r.Post("/hosts/{id}/backup/run", s.hostBackupRun)
		r.Post("/hosts/{id}/backup/list", s.hostBackupList)
		r.Get("/hosts/{id}/backup/download", s.hostBackupDownload)
		r.Post("/hosts/{id}/backup/upload", s.hostBackupUpload)
		r.Post("/hosts/{id}/backup/delete", s.hostBackupDelete)
		r.Post("/hosts/{id}/backup/restore", s.hostBackupRestore)
		r.Post("/hosts/{id}/reset-hostkey", s.resetHostKey)
		r.Post("/hosts/{id}/retrust", s.retrustHostKey)
		r.Post("/hosts/{id}/info", s.hostInfo)
		r.Get("/hosts/{id}/pty", s.hostPTY)
		r.Post("/hosts/{id}/doctor", s.hostDoctor)
		r.Post("/hosts/{id}/doctor/fix", s.hostDoctorFix)
		r.Post("/hosts/{id}/region", s.resolveHostRegion)
		r.Post("/hosts/{id}/exec", s.hostExec)
		r.Get("/hosts/{id}/transfer-caps", s.transferCaps)
		r.Post("/hosts/{id}/rsync-upload", s.rsyncUpload)

		r.Post("/hosts/{id}/cron", s.hostCron)
		r.Post("/hosts/{id}/cron/add", s.cronAdd)
		r.Post("/hosts/{id}/cron/delete", s.cronDelete)
		r.Post("/hosts/{id}/cron/toggle", s.cronToggle)

		r.Get("/sites", s.allSites)
		r.Get("/keys", s.listKeys)
		r.Post("/keys/scan", s.scanKeys)
		r.Delete("/keys", s.clearKeys)
		r.Patch("/keys/{id}", s.updateKey)

		r.Get("/settings", s.getSettings)
		r.Get("/shell/commands", s.getShellCommands)
		r.Put("/shell/commands", s.putShellCommands)
		r.Put("/settings", s.putSettings)
		r.Get("/operation-logs", s.listLogs)

		r.Post("/hosts/{id}/firewall", s.hostFirewall)
		r.Post("/hosts/{id}/firewall/apply", s.applyFirewall)
		r.Post("/hosts/{id}/docker", s.hostDocker)
		r.Post("/hosts/{id}/docker/action", s.dockerAction)
		r.Post("/hosts/{id}/docker/migrate", s.dockerMigrate)
		r.Post("/hosts/{id}/docker/restart", s.dockerRestart)
		r.Post("/hosts/{id}/docker/mirror", s.dockerMirror)
		r.Post("/hosts/{id}/docker/pull", s.dockerPull)
		r.Post("/hosts/{id}/docker/volumes", s.dockerVolumeOp)
		r.Post("/hosts/{id}/docker/networks", s.dockerNetworkOp)
		r.Post("/hosts/{id}/ftp/read", s.ftpRead)
		r.Post("/hosts/{id}/ftp/write", s.ftpWrite)
		r.Post("/hosts/{id}/ftp/list", s.ftpList)
		r.Post("/hosts/{id}/ftp/upload", s.ftpUpload)
		r.Get("/hosts/{id}/ftp/download", s.ftpDownload)
		r.Post("/hosts/{id}/ftp/mkdir", s.ftpMkdir)
		r.Post("/hosts/{id}/ftp/chmod", s.ftpChmod)
		r.Post("/hosts/{id}/ftp/copy", s.ftpCopy)
		r.Post("/hosts/{id}/ftp/move", s.ftpMove)
		r.Post("/hosts/{id}/ftp/rm", s.ftpRm)
		r.Post("/hosts/{id}/ftp/rename", s.ftpRename)
		r.Get("/hosts/{id}/files/download", s.downloadFile)
		r.Get("/hosts/{id}/files/stat", s.statFile)
		r.Post("/hosts/{id}/files/list", s.hostFiles)
		r.Post("/hosts/{id}/files/upload", s.uploadFiles)
		r.Post("/hosts/{id}/files/upload-chunk", s.uploadChunk)
		r.Post("/hosts/{id}/files/mkdir", s.mkdirFile)
		r.Post("/hosts/{id}/files/symlink", s.symlinkFile)
		r.Post("/hosts/{id}/files/rm", s.rmFile)
		r.Post("/hosts/{id}/files/rename", s.renameFile)
		r.Get("/hosts/{id}/files/read", s.readText)
		r.Post("/hosts/{id}/files/write", s.writeText)
		r.Post("/hosts/{id}/files/transfer", s.transferFile)
		r.Get("/hosts/{id}/files/archive", s.downloadArchive)
		r.Post("/hosts/{id}/files/chmod", s.chmodFile)
		r.Post("/hosts/{id}/files/extract", s.extractFile)
		r.Get("/hosts/{id}/files/default", s.fileDefault)
		r.Post("/hosts/{id}/files/default", s.setFileDefault)
		r.Post("/hosts/{id}/sites", s.hostSites)
		r.Post("/hosts/{id}/sites/save", s.saveSite)
		r.Post("/hosts/{id}/sites/delete", s.deleteSite)
		r.Post("/hosts/{id}/sites/log", s.siteLog)
		r.Post("/hosts/{id}/sites/check", s.checkSite)
		r.Post("/hosts/{id}/sites/sync", s.sitesSync)
		r.Post("/hosts/{id}/sites/static/upload", s.uploadStaticSite)
		r.Post("/hosts/{id}/time", s.hostTime)
		r.Post("/hosts/{id}/time/set", s.setTimezone)
		r.Post("/hosts/{id}/hostname", s.setHostname)
		r.Post("/hosts/{id}/disks", s.hostDisks)
		r.Post("/hosts/{id}/swap/apply", s.swapApply)
		r.Post("/hosts/{id}/disks/mount", s.mountDisk)
		r.Post("/hosts/{id}/disks/remount", s.remountDisk)
		r.Post("/hosts/{id}/disks/unmount", s.unmountDisk)
		r.Post("/hosts/{id}/disks/expand", s.expandDisk)

		r.Get("/token", s.getToken)
		r.Post("/token/rotate", s.rotateTokenAPI)

		r.Get("/packages", s.listPackages)
		r.Post("/packages/import", s.importPackage)
		r.Get("/packages/{name}/raw", s.pkgRaw)
		r.Put("/packages/{name}", s.savePackage)
		r.Delete("/packages/{name}", s.deletePackage)
		r.Get("/packages/{name}/export", s.exportPackage)
		r.Post("/hosts/{id}/bootstrap", s.bootstrapHost)

		r.Get("/deployments/export", s.exportDeployments)
		r.Post("/deployments/import", s.importDeployments)
		r.Get("/deployments", s.listDeployments)
		r.Post("/deployments", s.createDeployment)
		r.Get("/deployments/{id}", s.getDeployment)
		r.Get("/deployments/{id}/params", s.deploymentParams)
		r.Delete("/deployments/{id}", s.deleteDeployment)
		r.Post("/deployments/{id}/restart", s.restartDeployment)
		r.Get("/deployments/{id}/versions", s.listDeploymentVersions)
		r.Post("/deployments/{id}/upgrade", s.upgradeDeployment)
		r.Post("/deployments/{id}/rustdesk/info", s.rustDeskInfo)
		r.Get("/deployments/{id}/vpn/users", s.vpnUsers)
		r.Get("/deployments/{id}/svn", s.svnInfo)
		r.Put("/deployments/{id}/svn/users", s.saveSVNUsers)
		r.Post("/deployments/{id}/svn/repos", s.createSVNRepo)
		r.Delete("/deployments/{id}/svn/repos", s.deleteSVNRepo)
		r.Put("/deployments/{id}/vpn/users", s.saveVPNUsers)
		r.Post("/deployments/{id}/vpn/config", s.vpnConfig)
		r.Post("/deployments/{id}/rollback", s.rollbackDeployment)
		r.Patch("/deployments/{id}", s.updateDeployment)
		r.Get("/deployments/{id}/config", s.deploymentConfig)
		r.Post("/deployments/{id}/config/sync", s.syncProjectConfig)
		r.Post("/deployments/{id}/tunnel", s.openTunnel)
		r.Post("/deployments/{id}/tunnel/close", s.closeTunnel)
		r.Get("/deployments/{id}/ftp/users", s.ftpUsers)
		r.Put("/deployments/{id}/ftp/users", s.saveFTPUsers)

		r.Get("/tasks", s.listTasks)
		r.Get("/tasks/{id}", s.getTask)
		r.Get("/tasks/{id}/stream", s.streamTask)
	})

	fileServer := http.FileServer(http.FS(s.WebFS))
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "接口不存在")
			return
		}
		// 静态资源不缓存，避免前端更新后浏览器仍用旧 JS/CSS
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		fileServer.ServeHTTP(w, r)
	})
	return r
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-OpsBox-Token")
		if tok == "" {
			tok = r.URL.Query().Get("token")
		}
		if tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.currentToken())) != 1 {
			writeErr(w, http.StatusUnauthorized, "token 无效，请从启动日志中的地址重新打开")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// Hijack 让 WebSocket 升级（终端/SSH 隧道）能拿到底层连接。
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("底层 ResponseWriter 不支持 Hijack")
	}
	return h.Hijack()
}

// Flush 透传以便 SSE（任务日志流）及时刷出。
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 支持 http.ResponseController 等按接口逐层查找。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.Debug {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		fmt.Fprintf(os.Stderr, "[api] %d %s %s %dB %s\n", status, r.Method, r.URL.RequestURI(), sw.bytes, time.Since(start).Round(time.Millisecond))
	})
}

// ---------- hosts ----------

type hostReq struct {
	Alias       string  `json:"alias"`
	IP          string  `json:"ip"`
	Port        int     `json:"port"`
	Protocol    string  `json:"protocol"`
	Username    string  `json:"username"`
	AuthType    string  `json:"authType"`
	KeyID       string  `json:"keyId"`
	Password    string  `json:"password"`
	Passphrase  string  `json:"passphrase"`
	Region      string  `json:"region"`
	CountryCode string  `json:"countryCode"`
	Group       *string `json:"group"`
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.Store.ListHosts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if hosts == nil {
		hosts = []store.Host{}
	}
	writeJSON(w, http.StatusOK, hosts)
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) {
	var req hostReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.IP = strings.TrimSpace(req.IP)
	req.Alias = strings.TrimSpace(req.Alias)
	if req.IP == "" {
		writeErr(w, http.StatusBadRequest, "IP 或主机名不能为空")
		return
	}
	if req.Alias == "" {
		req.Alias = req.IP
	}
	if req.Protocol != "ftp" && req.Protocol != "ftps" {
		req.Protocol = "ssh"
	}
	if req.Port <= 0 || req.Port > 65535 {
		if req.Protocol == "ssh" {
			req.Port = 22
		} else {
			req.Port = 21
		}
	}
	if req.Username == "" {
		if req.Protocol == "ssh" {
			req.Username = "root"
		} else {
			req.Username = "anonymous"
		}
	}
	if req.Protocol != "ssh" {
		if req.Password == "" && req.Username != "anonymous" {
			writeErr(w, http.StatusBadRequest, "FTP 主机需要填写密码")
			return
		}
		req.AuthType = "password"
	} else if req.AuthType != "password" {
		req.AuthType = "key"
	}
	if req.AuthType == "key" {
		if req.KeyID == "" {
			writeErr(w, http.StatusBadRequest, "请选择用于连接的私钥")
			return
		}
		if _, err := s.Store.GetKey(r.Context(), req.KeyID); err != nil {
			writeErr(w, http.StatusBadRequest, "所选私钥不存在，请先扫描私钥目录")
			return
		}
	} else if req.Password == "" {
		writeErr(w, http.StatusBadRequest, "密码认证需要填写密码")
		return
	}
	group := ""
	if req.Group != nil {
		group = strings.TrimSpace(*req.Group)
	}
	h := &store.Host{Alias: req.Alias, IP: req.IP, Port: req.Port, Protocol: req.Protocol, Username: req.Username, AuthType: req.AuthType, KeyID: req.KeyID, Group: group}
	if req.AuthType == "password" {
		enc, err := s.Store.Encrypt(req.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "保存密码失败: "+err.Error())
			return
		}
		h.PasswordEnc = enc
	}
	if err := s.Store.CreateHost(r.Context(), h); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeErr(w, http.StatusConflict, "该 IP 和端口已存在（同一 IP 可用不同端口添加多台主机）")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "host.create", "host", h.ID, h.IP, "ok", 0)
	s.resolveRegionAsync(h)
	writeJSON(w, http.StatusCreated, h)
}

func (s *Server) getHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) updateHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req hostReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Alias != "" {
		h.Alias = req.Alias
	}
	if req.Username != "" {
		h.Username = req.Username
	}
	if req.Protocol == "ftp" || req.Protocol == "ftps" || req.Protocol == "ssh" {
		h.Protocol = req.Protocol
	}
	if req.Port > 0 {
		h.Port = req.Port
	} else if req.Protocol != "" && h.Port == 0 {
		if h.Protocol == "ssh" {
			h.Port = 22
		} else {
			h.Port = 21
		}
	}
	if req.KeyID != "" {
		h.KeyID = req.KeyID
	}
	if req.AuthType != "" && (req.AuthType == "key" || req.AuthType == "password") {
		h.AuthType = req.AuthType
	}
	if strings.TrimSpace(req.Region) != "" {
		h.Region = strings.TrimSpace(req.Region)
		h.CountryCode = strings.ToUpper(strings.TrimSpace(req.CountryCode))
	}
	if req.Group != nil {
		h.Group = strings.TrimSpace(*req.Group)
	}
	if req.Password != "" {
		enc, err := s.Store.Encrypt(req.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "保存密码失败: "+err.Error())
			return
		}
		h.PasswordEnc = enc
	}
	if err := s.Store.SaveHost(r.Context(), h); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "host.update", "host", h.ID, h.Alias, "ok", 0)
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.DeleteHost(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "host.delete", "host", id, "", "ok", 0)
	w.WriteHeader(http.StatusNoContent)
}

// retrustHostKey 在服务器重装系统后，确认并记录新的主机指纹。
func (s *Server) retrustHostKey(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	if h.Protocol != "" && h.Protocol != "ssh" {
		writeErr(w, http.StatusBadRequest, "FTP 主机不需要主机指纹")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &req)
	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target.HostKeyFP = ""
	seen := ""
	target.OnHostKey = func(fp string) error {
		seen = fp
		return nil
	}
	res := sshx.Test(target)
	if !res.OK {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "无法确认新指纹：" + res.Error, "stages": res.Stages})
		return
	}
	if seen == "" {
		seen = res.HostKeyFP
	}
	h.HostKeyFP = seen
	h.Status = "ok"
	h.LastSeenAt = time.Now().Unix()
	if err := s.Store.SaveHost(r.Context(), h); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "host.retrust", "host", h.ID, seen, "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hostKeyFp": seen, "host": h})
}

func (s *Server) resetHostKey(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	h.HostKeyFP = ""
	if err := s.Store.SaveHost(r.Context(), h); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "host.reset_hostkey", "host", h.ID, "", "ok", 0)
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) testHost(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req hostReq
	_ = decodeJSON(r, &req)

	if h.Protocol != "" && h.Protocol != "ssh" {
		res := s.testFTPHost(r, h, req.Passphrase)
		h.Status = "failed"
		if res.OK {
			h.Status = "ok"
			h.LastSeenAt = time.Now().Unix()
		}
		_ = s.Store.SaveHost(r.Context(), h)
		s.log(r.Context(), "host.test", "host", h.ID, res.Error, statusText(res.OK), time.Since(start).Milliseconds())
		writeJSON(w, http.StatusOK, res)
		return
	}

	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		h.Status = "ok"
		h.LastSeenAt = time.Now().Unix()
		return s.Store.SaveHost(r.Context(), h)
	}
	res := sshx.Test(target)
	h.Status = "failed"
	if res.OK {
		h.Status = "ok"
		h.LastSeenAt = time.Now().Unix()
	}
	_ = s.Store.SaveHost(r.Context(), h)
	s.log(r.Context(), "host.test", "host", h.ID, res.Error, statusText(res.OK), time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, res)
}

// hostExec 在目标主机执行一条命令并返回合并输出，用于排障与后续终端能力（仅本机 token 可调用）。
func (s *Server) getToken(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"token": s.currentToken()})
}

// rotateTokenAPI 轮换访问令牌，旧令牌立即失效。
func (s *Server) rotateTokenAPI(w http.ResponseWriter, r *http.Request) {
	tok, err := s.rotateToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "写入 token 文件失败: "+err.Error())
		return
	}
	s.log(r.Context(), "token.rotate", "system", "", "access token rotated", "ok", 0)
	writeJSON(w, http.StatusOK, map[string]string{"token": tok})
}

func (s *Server) hostExec(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req struct {
		Command    string `json:"command"`
		Passphrase string `json:"passphrase"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Command) == "" {
		writeErr(w, http.StatusBadRequest, "command 不能为空")
		return
	}
	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer c.Close()
	out := sshx.RunSoft(c, req.Command)
	s.log(r.Context(), "host.exec", "host", h.ID, req.Command, "ok", time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, map[string]string{"output": out})
}

func (s *Server) hostInfo(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	var req hostReq
	_ = decodeJSON(r, &req)

	target, err := s.target(r.Context(), h, req.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	target.OnHostKey = func(fp string) error {
		h.HostKeyFP = fp
		return s.Store.SaveHost(r.Context(), h)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		h.Status = "failed"
		_ = s.Store.SaveHost(r.Context(), h)
		s.log(r.Context(), "host.info", "host", h.ID, err.Error(), "failed", time.Since(start).Milliseconds())
		writeErr(w, http.StatusBadGateway, friendlySSHErr(err))
		return
	}
	defer client.Close()

	info, err := sshx.Collect(client)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "采集失败: "+err.Error())
		return
	}
	if b, err := json.Marshal(info); err == nil {
		h.OSJSON = string(b)
	}
	h.Status = "ok"
	h.LastSeenAt = time.Now().Unix()
	_ = s.Store.SaveHost(r.Context(), h)
	s.resolveRegionAsync(h)
	s.log(r.Context(), "host.info", "host", h.ID, "", "ok", time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, info)
}

// target 把主机记录转换成 SSH 连接参数。
func (s *Server) target(ctx context.Context, h *store.Host, passphrase string) (sshx.Target, error) {
	if h.Protocol != "" && h.Protocol != "ssh" {
		return sshx.Target{}, errors.New("FTP 主机仅支持文件管理，不支持 SSH 相关操作")
	}
	t := sshx.Target{
		IP: h.IP, Port: h.Port, Username: h.Username, AuthType: h.AuthType,
		HostKeyFP: h.HostKeyFP, Passphrase: passphrase,
	}
	t.ProxyURL = sshx.ResolveProxy(s.Store.GetSetting(ctx, "ssh_proxy", ""))
	if h.AuthType == "key" {
		k, err := s.Store.GetKey(ctx, h.KeyID)
		if err != nil {
			return t, errors.New("关联的私钥已不存在，请重新扫描私钥目录")
		}
		t.KeyPath = k.Path
	} else {
		pw, err := s.Store.Decrypt(h.PasswordEnc)
		if err != nil {
			return t, err
		}
		t.Password = pw
	}
	return t, nil
}

func friendlySSHErr(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, sshx.ErrPassphraseRequired):
		return "该私钥已加密，需要输入 passphrase"
	case strings.Contains(msg, "unable to authenticate"):
		return "认证失败：请确认私钥已加入对方的 authorized_keys，或用户名是否正确"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝：请确认 SSH 端口与防火墙"
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "Timeout"):
		return "连接超时：请检查网络、IP 或安全组"
	}
	return msg
}

// ---------- keys ----------

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.ListKeys(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if keys == nil {
		keys = []store.SSHKey{}
	}
	writeJSON(w, http.StatusOK, keys)
}

type scanReq struct {
	Dirs flexStrings `json:"dirs"`
}

// flexStrings 兼容 ["a","b"] 与 "a,b" 两种写法。
type flexStrings []string

func (f *flexStrings) UnmarshalJSON(b []byte) error {
	var arr []string
	if err := json.Unmarshal(b, &arr); err == nil {
		*f = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = splitDirs(s)
		return nil
	}
	return fmt.Errorf("dirs 必须是字符串或字符串数组")
}

func (s *Server) clearKeys(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.DeleteAllKeys(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log(r.Context(), "keys.clear", "key", "", fmt.Sprintf("清除 %d 条私钥记录", n), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

func (s *Server) scanKeys(w http.ResponseWriter, r *http.Request) {
	var req scanReq
	_ = decodeJSON(r, &req)
	dirs := req.Dirs
	if len(dirs) == 0 {
		dirs = splitDirs(s.Store.GetSetting(r.Context(), "scan_dirs", defaultScanDirs))
	}
	var expanded []string
	for _, d := range dirs {
		expanded = append(expanded, expandDir(d))
	}
	found, scanErrs := keyscan.Scan(expanded)
	var seen []string
	for _, f := range found {
		k := &store.SSHKey{Path: f.Path, Name: f.Name, Type: f.Type, Bits: f.Bits, Fingerprint: f.Fingerprint, HasPassphrase: f.HasPassphrase}
		if err := s.Store.UpsertKey(r.Context(), k); err != nil {
			scanErrs = append(scanErrs, err)
		}
		seen = append(seen, f.Path)
	}
	if err := s.Store.MarkMissing(r.Context(), seen); err != nil {
		scanErrs = append(scanErrs, err)
	}
	_ = s.Store.SetSetting(r.Context(), "scan_dirs", strings.Join(dirs, ","))
	keys, _ := s.Store.ListKeys(r.Context())
	if keys == nil {
		keys = []store.SSHKey{}
	}
	errStrs := make([]string, 0, len(scanErrs))
	for _, e := range scanErrs {
		errStrs = append(errStrs, e.Error())
	}
	s.log(r.Context(), "keys.scan", "key", "", strings.Join(expanded, ","), "ok", 0)
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys, "errors": errStrs})
}

func (s *Server) updateKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Remark string `json:"remark"`
		Group  string `json:"group"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := s.Store.GetKey(r.Context(), id); err != nil {
		writeErr(w, http.StatusNotFound, "私钥不存在")
		return
	}
	if err := s.Store.UpdateKeyMeta(r.Context(), id, req.Remark, req.Group); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	k, _ := s.Store.GetKey(r.Context(), id)
	writeJSON(w, http.StatusOK, k)
}

// ---------- settings & logs ----------

const defaultScanDirs = "~/.ssh"

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.AllSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, ok := all["scan_dirs"]; !ok {
		all["scan_dirs"] = defaultScanDirs
	}
	writeJSON(w, http.StatusOK, all)
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for k, v := range req {
		if err := s.Store.SetSetting(r.Context(), k, v); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	all, _ := s.Store.AllSettings(r.Context())
	writeJSON(w, http.StatusOK, all)
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	logs, err := s.Store.ListLogs(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []store.OpLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

// ---------- helpers ----------

func (s *Server) log(ctx context.Context, action, targetType, targetID, detail, result string, durMS int64) {
	s.Store.AddLog(ctx, store.OpLog{Action: action, TargetType: targetType, TargetID: targetID, Detail: detail, Result: result, DurationMS: durMS})
}

func splitDirs(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func expandDir(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func decodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func statusText(ok bool) string {
	if ok {
		return "ok"
	}
	return "failed"
}
