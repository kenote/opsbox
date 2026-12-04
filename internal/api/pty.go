package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"github.com/kenote/opsbox/internal/sshx"
)

var ptyUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	// 本地单用户工具：页面与 API 同源，浏览器 WebSocket 无法携带自定义头，靠 ?token= 鉴权。
	CheckOrigin: func(r *http.Request) bool { return true },
}

// hostPTY 把浏览器里的 xterm 通过 WebSocket 接到远端 SSH PTY。
func (s *Server) hostPTY(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.GetHost(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "主机不存在")
		return
	}
	q := r.URL.Query()
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	t, err := s.target(r.Context(), h, q.Get("passphrase"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, _, err := sshx.Dial(t)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer cl.Close()
	sess, in, out, err := sshx.StartPTY(cl, cols, rows)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "启动终端失败："+err.Error())
		return
	}
	defer sess.Close()
	ws, err := ptyUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 32*1024)
		for {
			n, err := out.Read(buf)
			if n > 0 {
				if werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		mt, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		if mt == websocket.TextMessage {
			var m struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &m) == nil && m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
				_ = sess.WindowChange(m.Rows, m.Cols)
				continue
			}
		}
		if _, err := in.Write(data); err != nil {
			break
		}
	}
	sess.Close()
	<-done
}
