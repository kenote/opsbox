package api

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kenote/opsbox/internal/sshx"
	"golang.org/x/crypto/ssh"
)

// sshTunnel 把本地 127.0.0.1:port 经 SSH 通道转发到主机上的 127.0.0.1:remotePort，
// 用于没有公网域名的应用（例如只监听回环地址的 WireGuard Web 管理界面）。
type sshTunnel struct {
	ln     net.Listener
	client *ssh.Client
	port   int
	idle   time.Duration

	mu     sync.Mutex
	last   time.Time
	closed bool
}

func (t *sshTunnel) touch() {
	t.mu.Lock()
	t.last = time.Now()
	t.mu.Unlock()
}

func (t *sshTunnel) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	_ = t.ln.Close()
	_ = t.client.Close()
}

// watch 在空闲超过 idle 后自动关闭隧道；每 30 秒检查一次，有任何连接活动都会续期。
func (t *sshTunnel) watch(onIdle func()) {
	if t.idle <= 0 {
		return
	}
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	for range tk.C {
		t.mu.Lock()
		idleFor, closed := time.Since(t.last), t.closed
		t.mu.Unlock()
		if closed {
			return
		}
		if idleFor > t.idle {
			t.close()
			if onIdle != nil {
				onIdle()
			}
			return
		}
	}
}

func (t *sshTunnel) serve() {
	for {
		conn, err := t.ln.Accept()
		if err != nil {
			return
		}
		t.touch()
		go func(c net.Conn) {
			defer c.Close()
			defer t.touch()
			remote, err := t.client.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", t.port))
			if err != nil {
				return
			}
			defer remote.Close()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(remote, c); done <- struct{}{} }()
			go func() { _, _ = io.Copy(c, remote); done <- struct{}{} }()
			<-done
		}(conn)
	}
}

// openTunnel 建立（或复用）到部署应用的 SSH 隧道，返回本地访问地址。
func (s *Server) openTunnel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	dep, err := s.Store.GetDeployment(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "部署记录不存在")
		return
	}
	if dep.Port <= 0 {
		writeErr(w, http.StatusBadRequest, "该应用还没有设置访问端口，请先在应用详情里设置")
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
	}
	_ = decodeJSON(r, &body)

	s.mu.Lock()
	if s.tunnels == nil {
		s.tunnels = map[string]*sshTunnel{}
	}
	old := s.tunnels[id]
	s.mu.Unlock()
	if old != nil {
		old.close()
	}

	host, err := s.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	target, err := sshx.TargetFromHost(ctx, s.Store, host, body.Passphrase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "SSH 连接失败："+friendlySSHErr(err))
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = client.Close()
		writeErr(w, http.StatusInternalServerError, "本地端口分配失败："+err.Error())
		return
	}
	idle := s.TunnelIdle
	if idle <= 0 {
		idle = 30 * time.Minute
	}
	t := &sshTunnel{ln: ln, client: client, port: dep.Port, idle: idle, last: time.Now()}
	s.mu.Lock()
	s.tunnels[id] = t
	s.mu.Unlock()
	go t.serve()
	go t.watch(func() {
		s.mu.Lock()
		if s.tunnels[id] == t {
			delete(s.tunnels, id)
		}
		s.mu.Unlock()
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"url":         "http://" + ln.Addr().String(),
		"port":        dep.Port,
		"addr":        ln.Addr().String(),
		"idleSeconds": int(idle.Seconds()),
	})
}

// closeTunnel 关闭某部署的 SSH 隧道。
func (s *Server) closeTunnel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	s.mu.Lock()
	t := s.tunnels[id]
	delete(s.tunnels, id)
	s.mu.Unlock()
	if t != nil {
		t.close()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// closeTunnels 关闭全部隧道（进程退出时调用）。
func (s *Server) closeTunnels() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.tunnels {
		t.close()
		delete(s.tunnels, id)
	}
}
