package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kenote/opsbox/internal/api"
	"github.com/kenote/opsbox/internal/deploy"
	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/web"
)

var version = "0.10.10"

func main() {
	tunnelIdle := flag.Duration("tunnel-idle", 30*time.Minute, "SSH tunnel idle timeout")
	debug := flag.Bool("debug", false, "调试模式：打印每个 API 请求与 SSH 命令（也可用 OPSBOX_DEBUG=1）")
	addr := flag.String("addr", "127.0.0.1:0", "监听地址，默认随机端口")
	dataDir := flag.String("data", "", "数据目录，默认 ~/.opsbox")
	noOpen := flag.Bool("no-open", false, "启动后不自动打开浏览器")
	showVersion := flag.Bool("version", false, "打印版本号并退出")
	flag.Parse()
	if *showVersion {
		fmt.Printf("OpsBox %s\n", version)
		return
	}
	if os.Getenv("OPSBOX_DEBUG") == "1" || os.Getenv("OPSBOX_DEBUG") == "true" {
		*debug = true
	}
	sshx.Debug = *debug

	if *dataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("无法获取用户目录: %v", err)
		}
		*dataDir = filepath.Join(home, ".opsbox")
	}
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}

	st, err := store.Open(filepath.Join(*dataDir, "opsbox.db"))
	if err != nil {
		log.Fatalf("打开本地库失败: %v", err)
	}
	defer st.Close()

	dep := deploy.New(st)
	token, tokenPath := loadOrCreateToken(*dataDir)
	packagesDir := filepath.Join(*dataDir, "packages")
	packages.SetCustomDir(packagesDir)
	srv := &api.Server{Store: st, Deploy: dep, Debug: *debug, Token: token, TokenPath: tokenPath, TunnelIdle: *tunnelIdle, PackagesDir: packagesDir, Version: version, WebFS: web.FS}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("监听 %s 失败: %v", *addr, err)
	}
	baseURL := "http://" + ln.Addr().String()
	_ = os.WriteFile(filepath.Join(*dataDir, "endpoint"), []byte(baseURL), 0o600)
	url := fmt.Sprintf("%s/?token=%s", baseURL, srv.Token)

	fmt.Printf("\n  OpsBox %s\n", version)
	fmt.Printf("  管理地址: %s\n", url)
	fmt.Printf("  数据目录: %s\n\n", *dataDir)

	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP 服务异常: %v", err)
		}
	}()

	if !*noOpen {
		openBrowser(url)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	fmt.Println("已退出。")
}

// loadOrCreateToken 让 token 落盘复用，重启后旧地址仍然有效。
func loadOrCreateToken(dir string) (string, string) {
	path := filepath.Join(dir, "token")
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); t != "" {
			return t, path
		}
	}
	t := randomToken()
	_ = os.WriteFile(path, []byte(t), 0o600)
	return t, path
}

func randomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "devtoken"
	}
	return hex.EncodeToString(b)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
