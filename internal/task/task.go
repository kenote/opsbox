// Package task 管理长任务（安装、部署）的内存日志与订阅，用于前端实时查看进度。
package task

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/kenote/opsbox/internal/store"
)

const (
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
	maxBuffer     = 256 << 10 // 每个任务最多保留 256 KB 输出
)

type Task struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	HostID    string    `json:"hostId"`
	CreatedAt time.Time `json:"createdAt"`

	mu     sync.Mutex
	buf    bytes.Buffer
	status string
	errMsg string
	done   chan struct{}
	subs   map[chan []byte]struct{}
}

func newTask(kind, title, hostID string) *Task {
	return &Task{
		ID: newID(), Kind: kind, Title: title, HostID: hostID,
		CreatedAt: time.Now(), status: StatusRunning, done: make(chan struct{}),
		subs: map[chan []byte]struct{}{},
	}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Logf 追加一行带时间戳的日志（自动补换行）。
func (t *Task) Logf(format string, args ...any) {
	t.Log(fmt.Sprintf(format, args...))
}

// Log 追加一行文本并广播给订阅者。
func (t *Task) Log(line string) {
	line = fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05"), line)
	t.mu.Lock()
	if t.buf.Len() < maxBuffer {
		t.buf.WriteString(line)
	}
	for ch := range t.subs {
		select {
		case ch <- []byte(line):
		default: // 慢消费者丢弃该行，不阻塞任务
		}
	}
	t.mu.Unlock()
}

// Finish 标记任务结束并关闭订阅通道。
func (t *Task) Finish(err error) {
	t.mu.Lock()
	if t.status != StatusRunning {
		t.mu.Unlock()
		return
	}
	if err != nil {
		t.status = StatusFailed
		t.errMsg = err.Error()
		t.buf.WriteString("[结束] 失败：" + err.Error() + "\n")
	} else {
		t.status = StatusDone
		t.buf.WriteString("[结束] 成功\n")
	}
	for ch := range t.subs {
		close(ch)
	}
	t.subs = map[chan []byte]struct{}{}
	close(t.done)
	t.mu.Unlock()
}

// Attach 返回当前已有输出快照、新的行通道和取消函数；避免快照与订阅之间的竞态。
func (t *Task) Attach() (initial []byte, ch <-chan []byte, cancel func()) {
	t.mu.Lock()
	initial = append([]byte(nil), t.buf.Bytes()...)
	c := make(chan []byte, 64)
	t.subs[c] = struct{}{}
	finished := t.status != StatusRunning
	t.mu.Unlock()
	if finished {
		close(c)
	}
	return initial, c, func() {
		t.mu.Lock()
		if _, ok := t.subs[c]; ok {
			delete(t.subs, c)
			close(c)
		}
		t.mu.Unlock()
	}
}

// Done 在任务结束后关闭。
func (t *Task) Done() <-chan struct{} { return t.done }

func (t *Task) Status() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

func (t *Task) Err() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.errMsg
}

func (t *Task) Output() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

// View 是可序列化的任务状态。
type View struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	HostID    string    `json:"hostId"`
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	Output    string    `json:"output,omitempty"`
}

func (t *Task) View(withOutput bool) View {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := View{ID: t.ID, Kind: t.Kind, Title: t.Title, HostID: t.HostID, Status: t.status, Error: t.errMsg, CreatedAt: t.CreatedAt}
	if withOutput {
		v.Output = t.buf.String()
	}
	return v
}

// Manager 保存全部任务，并在任务结束时写一条操作日志。
type Manager struct {
	mu    sync.Mutex
	tasks map[string]*Task
	order []string
	store *store.Store
}

func NewManager(st *store.Store) *Manager {
	return &Manager{tasks: map[string]*Task{}, store: st}
}

func (m *Manager) Start(kind, title, hostID string) *Task {
	t := newTask(kind, title, hostID)
	m.mu.Lock()
	m.tasks[t.ID] = t
	m.order = append(m.order, t.ID)
	for len(m.order) > 200 {
		delete(m.tasks, m.order[0])
		m.order = m.order[1:]
	}
	m.mu.Unlock()
	t.Logf("任务开始：%s", title)
	return t
}

func (m *Manager) Get(id string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tasks[id]
}

// List 返回最近任务，新的在前。
func (m *Manager) List(limit int) []View {
	m.mu.Lock()
	ids := append([]string(nil), m.order...)
	m.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]View, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		if limit > 0 && len(out) >= limit {
			break
		}
		if t := m.Get(ids[i]); t != nil {
			out = append(out, t.View(false))
		}
	}
	return out
}

// Record 在任务结束后落一条操作日志（由调用方在 goroutine 结束时调用）。
func (m *Manager) Record(t *Task, targetType, targetID string) {
	if m.store == nil {
		return
	}
	res := t.Status()
	if res != StatusDone {
		res = "failed"
	}
	detail := t.Title
	if t.Err() != "" {
		detail += "：" + t.Err()
	}
	m.store.AddLog(context.Background(), store.OpLog{
		Action: t.Kind + ".task", TargetType: targetType, TargetID: targetID,
		Detail: detail, Result: res, DurationMS: time.Since(t.CreatedAt).Milliseconds(),
	})
}
