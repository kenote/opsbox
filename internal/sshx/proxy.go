package sshx

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// ResolveProxy 把设置值解析成代理地址：
//   - "" / direct / none：直连
//   - env：读取 ALL_PROXY / HTTPS_PROXY / HTTP_PROXY 等环境变量
//   - system：macOS 读系统代理设置，其他平台退回 env
//   - 其他：视为代理 URL（支持 socks5:// 与 http://，无 scheme 时按 socks5 处理）
func ResolveProxy(setting string) string {
	s := strings.TrimSpace(setting)
	switch s {
	case "", "direct", "none", "off":
		return ""
	case "env":
		return proxyFromEnv()
	case "system":
		if runtime.GOOS == "darwin" {
			if p := systemProxyDarwin(); p != "" {
				return p
			}
		}
		return proxyFromEnv()
	}
	if !strings.Contains(s, "://") {
		s = "socks5://" + s
	}
	return s
}

func proxyFromEnv() string {
	for _, k := range []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// systemProxyDarwin 解析 `scutil --proxy`，优先 SOCKS5。
func systemProxyDarwin() string {
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	vals := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		vals[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	pick := func(enableKey, hostKey, portKey string) string {
		if vals[enableKey] != "1" {
			return ""
		}
		host, port := vals[hostKey], vals[portKey]
		if host == "" || port == "" {
			return ""
		}
		return fmt.Sprintf("socks5://%s", net.JoinHostPort(host, port))
	}
	if p := pick("SOCKSEnable", "SOCKSProxy", "SOCKSPort"); p != "" {
		return p
	}
	for _, scheme := range []string{"HTTPS", "HTTP"} {
		if vals[scheme+"Enable"] != "1" {
			continue
		}
		host, port := vals[scheme+"Proxy"], vals[scheme+"Port"]
		if host != "" && port != "" {
			return fmt.Sprintf("http://%s", net.JoinHostPort(host, port))
		}
	}
	return ""
}

func dialTarget(t Target, addr string) (net.Conn, error) {
	if t.ProxyURL == "" {
		return net.DialTimeout("tcp", addr, 10*time.Second)
	}
	c, err := dialThroughProxy(t.ProxyURL, addr, 15*time.Second)
	if err != nil {
		return nil, fmt.Errorf("经代理连接失败：%w", err)
	}
	return c, nil
}

// dialThroughProxy 经代理建立到 addr 的 TCP 连接。
func dialThroughProxy(proxyURL, addr string, timeout time.Duration) (net.Conn, error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("代理地址无效：%s", proxyURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("代理地址缺少主机：%s", proxyURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h":
		var auth *xproxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &xproxy.Auth{User: u.User.Username(), Password: pw}
		}
		d, err := xproxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: timeout})
		if err != nil {
			return nil, err
		}
		return d.Dial("tcp", addr)
	case "http", "https":
		return dialHTTPProxy(u, addr, timeout)
	default:
		return nil, fmt.Errorf("不支持的代理协议：%s（支持 socks5、http）", u.Scheme)
	}
}

func dialHTTPProxy(u *url.URL, addr string, timeout time.Duration) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", u.Host, timeout)
	if err != nil {
		return nil, err
	}
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", addr, addr)
	if u.User != nil {
		pw, _ := u.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + pw))
		req += "Proxy-Authorization: Basic " + token + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(c, req); err != nil {
		_ = c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("代理握手失败：%w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = c.Close()
		return nil, fmt.Errorf("代理拒绝连接：%s", resp.Status)
	}
	return &bufferedConn{Conn: c, r: br}, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
