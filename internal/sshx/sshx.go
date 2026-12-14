// Package sshx 负责连接 VPS：TCP 拨号、密钥/密码认证、主机指纹校验（TOFU）与命令执行。
package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/store"
)

var (
	// ErrPassphraseRequired 表示私钥带口令，需要用户提供 passphrase。
	ErrPassphraseRequired = errors.New("私钥已加密，需要 passphrase")
	// ErrKeyNotFound 表示私钥文件不存在。
	ErrKeyNotFound = errors.New("私钥文件不存在")
)

// Target 描述一次连接目标。
type Target struct {
	ProxyURL   string
	IP         string
	Port       int
	Username   string
	AuthType   string // key | password
	KeyPath    string
	Passphrase string
	Password   string
	HostKeyFP  string
	// OnHostKey 在首次连接（或指纹为空）时回调，用于 TOFU 落库。
	OnHostKey func(fp string) error
}

// Stage 是一步耗时。
type Stage struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
	Err  string `json:"err,omitempty"`
}

// TestResult 是连接测试结果。
type TestResult struct {
	OK        bool    `json:"ok"`
	Error     string  `json:"error,omitempty"`
	Stages    []Stage `json:"stages"`
	HostKeyFP string  `json:"hostKeyFp,omitempty"`
}

func portOf(t Target) int {
	if t.Port <= 0 {
		return 22
	}
	return t.Port
}

func buildConfig(t Target, fpSink *string, keySink *ssh.PublicKey) (*ssh.ClientConfig, error) {
	var auths []ssh.AuthMethod
	if t.AuthType == "password" {
		if t.Password == "" {
			return nil, errors.New("密码认证但密码为空")
		}
		auths = append(auths, ssh.Password(t.Password))
	} else {
		signer, err := loadSigner(t.KeyPath, t.Passphrase)
		if err != nil {
			return nil, err
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	cfg := &ssh.ClientConfig{
		User:            t.Username,
		Auth:            auths,
		HostKeyCallback: hostKeyCallback(t, fpSink, keySink),
		Timeout:         10 * time.Second,
	}
	if cfg.User == "" {
		cfg.User = "root"
	}
	return cfg, nil
}

func hostKeyCallback(t Target, fpSink *string, keySink *ssh.PublicKey) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if fpSink != nil {
			*fpSink = fp
		}
		if keySink != nil {
			*keySink = key
		}
		if t.HostKeyFP != "" && t.HostKeyFP != fp {
			return fmt.Errorf("主机密钥指纹不匹配：记录为 %s，实际为 %s（可能是重装了系统，也可能是中间人劫持；确认无误后可在主机详情点「重新识别指纹」）", t.HostKeyFP, fp)
		}
		if t.HostKeyFP == "" && t.OnHostKey != nil {
			return t.OnHostKey(fp)
		}
		return nil
	}
}

func loadSigner(keyPath, passphrase string) (ssh.Signer, error) {
	if keyPath == "" {
		return nil, errors.New("未选择私钥")
	}
	b, err := os.ReadFile(keyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrKeyNotFound
		}
		return nil, err
	}
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase(b, []byte(passphrase))
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		var pm *ssh.PassphraseMissingError
		if errors.As(err, &pm) {
			return nil, ErrPassphraseRequired
		}
		return nil, err
	}
	return signer, nil
}

// Dial 建立到目标的 SSH 连接，调用方负责 Close。
func Dial(t Target) (*ssh.Client, string, error) {
	var fp string
	cfg, err := buildConfig(t, &fp, nil)
	if err != nil {
		return nil, fp, err
	}
	addr := net.JoinHostPort(t.IP, strconv.Itoa(portOf(t)))
	conn, err := dialTarget(t, addr)
	if err != nil {
		return nil, fp, err
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		return nil, fp, err
	}
	return ssh.NewClient(cc, chans, reqs), fp, nil
}

// DialKeyLine 连接目标并返回 known_hosts 行，供 rsync 等外部 ssh 复用同一指纹。
func DialKeyLine(t Target) (*ssh.Client, string, error) {
	var fp string
	var key ssh.PublicKey
	cfg, err := buildConfig(t, &fp, &key)
	if err != nil {
		return nil, "", err
	}
	addr := net.JoinHostPort(t.IP, strconv.Itoa(portOf(t)))
	conn, err := dialTarget(t, addr)
	if err != nil {
		return nil, "", err
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		return nil, "", err
	}
	h := t.IP
	if portOf(t) != 22 {
		h = "[" + t.IP + "]:" + strconv.Itoa(portOf(t))
	}
	line := h + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	return ssh.NewClient(cc, chans, reqs), line, nil
}

// Test 逐段连接并执行 echo，返回分段耗时，便于定位是网络、认证还是命令层的问题。
func Test(t Target) *TestResult {
	res := &TestResult{}
	addr := net.JoinHostPort(t.IP, strconv.Itoa(portOf(t)))

	start := time.Now()
	conn, err := dialTarget(t, addr)
	res.Stages = append(res.Stages, Stage{Name: "tcp", MS: time.Since(start).Milliseconds(), Err: errText(err)})
	if err != nil {
		res.Error = fmt.Sprintf("无法连接 %s: %v", addr, err)
		return res
	}
	defer conn.Close()

	var fp string
	cfg, err := buildConfig(t, &fp, nil)
	res.HostKeyFP = fp
	if err != nil {
		res.Error = err.Error()
		res.Stages = append(res.Stages, Stage{Name: "auth", MS: 0, Err: errText(err)})
		return res
	}

	start = time.Now()
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	res.HostKeyFP = fp
	res.Stages = append(res.Stages, Stage{Name: "auth", MS: time.Since(start).Milliseconds(), Err: errText(err)})
	if err != nil {
		res.Error = fmt.Sprintf("SSH 认证失败: %v", err)
		return res
	}
	client := ssh.NewClient(cc, chans, reqs)
	defer client.Close()

	start = time.Now()
	sess, err := client.NewSession()
	if err == nil {
		out, err2 := sess.CombinedOutput("echo opsbox-ok")
		sess.Close()
		if err2 == nil && !strings.Contains(string(out), "opsbox-ok") {
			err = errors.New("远端未返回预期输出")
		} else {
			err = err2
		}
	}
	res.Stages = append(res.Stages, Stage{Name: "exec", MS: time.Since(start).Milliseconds(), Err: errText(err)})
	if err != nil {
		res.Error = fmt.Sprintf("命令执行失败: %v", err)
		return res
	}
	res.OK = true
	return res
}

// Debug 开启后把每条 SSH 命令与耗时写到 stderr。
var Debug bool

// Run 在已建立的连接上执行命令，返回合并后的输出。
func Run(c *ssh.Client, cmd string) (string, error) {
	start := time.Now()
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	if Debug {
		cmdShow := cmd
		if len(cmdShow) > 160 {
			cmdShow = cmdShow[:160] + "…"
		}
		fmt.Fprintf(os.Stderr, "[ssh] %s err=%v out=%dB cmd=%s\n", time.Since(start).Round(time.Millisecond), err, len(out), strings.ReplaceAll(cmdShow, "\n", " "))
	}
	return strings.TrimSpace(string(out)), err
}

// RunSoft 执行可选命令，失败时返回空字符串。
func RunSoft(c *ssh.Client, cmd string) string {
	out, err := Run(c, cmd)
	if err != nil {
		return ""
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ExecStream 执行命令，把远端 stdout/stderr 实时写入 w；退出码非 0 时返回错误。
func ExecStream(c *ssh.Client, cmd string, w io.Writer) error {
	sess, err := c.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdout = w
	sess.Stderr = w
	return sess.Run(cmd)
}

// TargetFromHost 根据主机记录与本地密钥构造连接参数；passphrase 仅用于本次连接。
func TargetFromHost(ctx context.Context, st *store.Store, h *store.Host, passphrase string) (Target, error) {
	t := Target{IP: h.IP, Port: h.Port, Username: h.Username, AuthType: h.AuthType, HostKeyFP: h.HostKeyFP, Passphrase: passphrase}
	t.ProxyURL = ResolveProxy(st.GetSetting(ctx, "ssh_proxy", ""))
	if h.AuthType == "key" {
		k, err := st.GetKey(ctx, h.KeyID)
		if err != nil {
			return t, errors.New("关联的私钥已不存在，请重新扫描私钥目录")
		}
		t.KeyPath = k.Path
	} else {
		pw, err := st.Decrypt(h.PasswordEnc)
		if err != nil {
			return t, err
		}
		t.Password = pw
	}
	return t, nil
}
