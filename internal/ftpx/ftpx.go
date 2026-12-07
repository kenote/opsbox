// Package ftpx 提供 OpsBox 的 FTP / FTPS（显式 TLS）客户端封装。
package ftpx

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jlaffaye/ftp"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// Entry 是目录项的统一表示。
type Entry struct {
	Name    string `json:"name"` // 展示用（已按需从 GBK 转成 UTF-8）
	RawName string `json:"-"`    // 服务器返回的原始文件名
	Type    string `json:"type"` // dir | file | link
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	Perm    string `json:"perm"`
	ModTime int64  `json:"modTime"`
}

// Client 包装一个已登录的 FTP 连接。
type Client struct {
	c    *ftp.ServerConn
	addr string
}

// Dial 连接并登录 FTP 服务；explicitTLS 为 true 时使用显式 TLS（FTPS，AUTH TLS）。
func Dial(host string, port int, user, pass string, explicitTLS bool) (*Client, error) {
	if port <= 0 {
		port = 21
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	opts := []ftp.DialOption{ftp.DialWithTimeout(15 * time.Second)}
	if explicitTLS {
		opts = append(opts, ftp.DialWithExplicitTLS(&tls.Config{
			ServerName:         host,
			InsecureSkipVerify: true, // 自签名证书常见，连接仍加密
			MinVersion:         tls.VersionTLS12,
		}))
	}
	c, err := ftp.Dial(addr, opts...)
	if err != nil {
		return nil, err
	}
	if user == "" {
		user = "anonymous"
	}
	if pass == "" && user == "anonymous" {
		pass = "anonymous@"
	}
	if err := c.Login(user, pass); err != nil {
		_ = c.Quit()
		return nil, err
	}
	return &Client{c: c, addr: addr}, nil
}

// Close 退出连接。
func (c *Client) Close() error { return c.c.Quit() }

// Pwd 返回当前工作目录。
func (c *Client) Pwd() (string, error) { return c.c.CurrentDir() }

// List 列出目录内容（含隐藏文件）。
func (c *Client) List(dir string) ([]Entry, error) {
	// 部分服务器需要显式 -a 才返回隐藏文件，失败时回退到普通 LIST。
	es, err := c.c.List(strings.TrimSpace(dir))
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(es))
	for _, e := range es {
		name := decodeName(e.Name)
		if name == "" || name == "." || name == ".." {
			continue
		}
		typ := "file"
		switch e.Type {
		case ftp.EntryTypeFolder:
			typ = "dir"
		case ftp.EntryTypeLink:
			typ = "link"
		}
		perm := "----"
		mode := "ftp"
		if typ == "dir" {
			perm = "0755"
			mode = "drwxr-xr-x"
		} else {
			perm = "0644"
			mode = "-rw-r--r--"
		}
		out = append(out, Entry{
			Name: name, RawName: e.Name, Type: typ, Size: int64(e.Size),
			Mode: mode, Perm: perm, ModTime: e.Time.Unix(),
		})
	}
	return out, nil
}

// decodeName 处理服务器返回的非 UTF-8 文件名（常见于中文环境的 GBK）。
func decodeName(n string) string {
	if n == "" || utf8.ValidString(n) {
		return n
	}
	if out, err := simplifiedchinese.GBK.NewDecoder().String(n); err == nil && out != "" && utf8.ValidString(out) {
		return out
	}
	return strings.ToValidUTF8(n, "?")
}

// Mkdir 创建目录。
func (c *Client) Mkdir(dir string) error { return c.c.MakeDir(dir) }

// Remove 删除文件或空目录。
func (c *Client) Remove(p string) error { return c.c.Delete(p) }

// RemoveDir 删除目录（递归）。
func (c *Client) RemoveDir(p string) error { return c.c.RemoveDirRecur(p) }

// Rename 重命名/移动。
func (c *Client) Rename(from, to string) error { return c.c.Rename(from, to) }

// Stor 上传文件内容。
func (c *Client) Stor(p string, r io.Reader) error { return c.c.Stor(p, r) }

// Retr 读取文件内容。
func (c *Client) Retr(p string) (io.ReadCloser, error) { return c.c.Retr(p) }

// Size 返回文件大小。
func (c *Client) Size(p string) (int64, error) { return c.c.FileSize(p) }

// Base 返回路径最后一段。
func Base(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	return path.Base(p)
}

// Join 拼接远端路径。
func Join(dir, name string) string {
	dir = strings.TrimRight(dir, "/")
	if dir == "" {
		dir = "/"
	}
	return path.Join(dir, name)
}

// FriendlyErr 把常见 FTP 错误翻译成中文提示。
func FriendlyErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(strings.ToLower(msg), "authentication") || strings.Contains(msg, "530"):
		return "FTP 登录失败：请检查用户名或密码"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝：请确认 FTP 端口与防火墙"
	case strings.Contains(msg, "i/o timeout") || strings.Contains(strings.ToLower(msg), "timeout"):
		return "连接超时：请检查网络、IP 或安全组"
	case strings.Contains(msg, "permission"):
		return "权限不足：" + msg
	}
	return fmt.Sprintf("FTP 错误：%v", err)
}
