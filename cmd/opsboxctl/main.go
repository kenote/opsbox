// opsboxctl 是 OpsBox 的命令行客户端，通过本地 HTTP API 操作。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
)

var (
	flagURL        = flag.String("url", "", "OpsBox 地址，如 http://127.0.0.1:7790；默认读 OPSBOX_URL 或数据目录的 endpoint 文件")
	flagToken      = flag.String("token", "", "访问令牌；默认读 OPSBOX_TOKEN 或数据目录的 token 文件")
	flagData       = flag.String("data", "", "数据目录，默认 ~/.opsbox")
	flagPassphrase = flag.String("passphrase", "", "私钥密码（主机使用加密私钥时需要）")
)

type client struct {
	base  string
	token string
	data  string
	hc    *http.Client
}

func main() {
	flag.Usage = usage
	flag.Parse()
	if flag.NArg() == 0 {
		usage()
		os.Exit(2)
	}
	c, err := newClient()
	if err != nil {
		fatal(err)
	}
	if err := run(c, flag.Arg(0), flag.Args()[1:]); err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			fmt.Fprintf(os.Stderr, "提示：%s 没有服务在监听，endpoint 可能来自旧的运行记录。\n", c.base)
			fmt.Fprintf(os.Stderr, "      数据目录：%s；用 -url http://127.0.0.1:端口 或 -data 服务启动时的数据目录 覆盖。\n", c.data)
		}
		fatal(err)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `opsboxctl — OpsBox 命令行工具

用法:
  opsboxctl [全局参数] <命令> [参数...]

命令:
  status                       健康检查
  hosts                        列出主机
  info <主机>                  采集系统信息
  exec <主机> <命令...>        在主机上执行命令
  deployments [主机]           列出部署（可按主机过滤）
  deploy <主机> <应用包>       部署应用（-domain、-param k=v，可重复）
  restart <部署ID>             重启部署并跟踪任务
  task <任务ID>                查看任务状态，-f 跟踪日志
  sites <主机>                 列出站点
  log <主机> <站点>            查看站点访问日志（最近 300 行）

主机可用别名、ID 或 ID 前缀。全局参数也可用环境变量 OPSBOX_URL / OPSBOX_TOKEN / OPSBOX_DATA。
`)
}

func run(c *client, cmd string, args []string) error {
	switch cmd {
	case "status":
		m, err := c.do("GET", "/api/healthz", nil)
		if err != nil {
			return err
		}
		fmt.Printf("OK  %v\n", m["status"])
		return nil
	case "hosts":
		return c.hosts()
	case "info":
		if len(args) < 1 {
			return errors.New("用法: opsboxctl info <主机>")
		}
		return c.info(args[0])
	case "exec":
		if len(args) < 2 {
			return errors.New("用法: opsboxctl exec <主机> <命令...>")
		}
		return c.exec(args[0], strings.Join(args[1:], " "))
	case "deployments":
		filter := ""
		if len(args) > 0 {
			filter = args[0]
		}
		return c.deployments(filter)
	case "deploy":
		return c.deploy(args)
	case "restart":
		if len(args) < 1 {
			return errors.New("用法: opsboxctl restart <部署ID>")
		}
		return c.restart(args[0])
	case "task":
		if len(args) < 1 {
			return errors.New("用法: opsboxctl task <任务ID> [-f]")
		}
		follow := false
		for _, a := range args[1:] {
			if a == "-f" || a == "--follow" {
				follow = true
			}
		}
		return c.task(args[0], follow)
	case "sites":
		if len(args) < 1 {
			return errors.New("用法: opsboxctl sites <主机>")
		}
		return c.sites(args[0])
	case "log":
		if len(args) < 2 {
			return errors.New("用法: opsboxctl log <主机> <站点>")
		}
		return c.siteLog(args[0], args[1])
	default:
		return fmt.Errorf("未知命令: %s", cmd)
	}
}

func newClient() (*client, error) {
	data := *flagData
	if data == "" {
		data = os.Getenv("OPSBOX_DATA")
	}
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		data = filepath.Join(home, ".opsbox")
	}
	base := *flagURL
	if base == "" {
		base = os.Getenv("OPSBOX_URL")
	}
	if base == "" {
		if b, err := os.ReadFile(filepath.Join(data, "endpoint")); err == nil {
			base = strings.TrimSpace(string(b))
		}
	}
	if base == "" {
		base = "http://127.0.0.1:7790"
	}
	token := *flagToken
	if token == "" {
		token = os.Getenv("OPSBOX_TOKEN")
	}
	if token == "" {
		if b, err := os.ReadFile(filepath.Join(data, "token")); err == nil {
			token = strings.TrimSpace(string(b))
		}
	}
	if token == "" {
		return nil, errors.New("缺少访问令牌：用 -token 或 OPSBOX_TOKEN 指定，或保证数据目录下有 token 文件")
	}
	return &client{base: strings.TrimRight(base, "/"), token: token, data: data, hc: &http.Client{Timeout: 0}}, nil
}

func (c *client) do(method, path string, body any) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-OpsBox-Token", c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 OpsBox 失败：%w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var m map[string]any
	if len(data) > 0 {
		_ = json.Unmarshal(data, &m)
	}
	if resp.StatusCode >= 400 {
		msg := ""
		if m != nil {
			msg, _ = m["error"].(string)
		}
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return m, nil
}

// doAny 与 do 类似，但把响应反序列化为任意 JSON（列表接口用）。
func (c *client) doAny(method, path string, body any) (any, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-OpsBox-Token", c.token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 OpsBox 失败：%w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var v any
	_ = json.Unmarshal(data, &v)
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(data))
		if m, ok := v.(map[string]any); ok {
			if e, _ := m["error"].(string); e != "" {
				msg = e
			}
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return v, nil
}

// follow 通过 SSE 跟踪任务输出。
func (c *client) follow(taskID string) error {
	u := fmt.Sprintf("%s/api/tasks/%s/stream?token=%s", c.base, url.PathEscape(taskID), url.QueryEscape(c.token))
	resp, err := c.hc.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("任务流打开失败：HTTP %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var event string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			var m map[string]string
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m)
			switch event {
			case "snapshot":
				if s := m["output"]; s != "" && !strings.HasSuffix(s, "\n") {
					fmt.Print(s + "\n")
				}
			case "line":
				fmt.Print(m["line"])
			case "done":
				st, er := m["status"], m["error"]
				fmt.Printf("\n任务结束：%s", st)
				if er != "" {
					fmt.Printf("，错误：%s", er)
				}
				fmt.Println()
				if st != "done" {
					return fmt.Errorf("任务失败：%s %s", st, er)
				}
				return nil
			}
		}
	}
	return sc.Err()
}

func (c *client) resolveHost(ref string) (string, string, error) {
	v, err := c.doAny("GET", "/api/hosts", nil)
	if err != nil {
		return "", "", err
	}
	list, _ := v.([]any)
	type h struct{ id, alias, ip string }
	hs := []h{}
	for _, it := range list {
		x, _ := it.(map[string]any)
		hs = append(hs, h{str(x["id"]), str(x["alias"]), str(x["ip"])})
	}
	for _, x := range hs {
		if x.id == ref || strings.EqualFold(x.alias, ref) {
			return x.id, x.alias, nil
		}
	}
	for _, x := range hs {
		if strings.HasPrefix(x.id, ref) {
			return x.id, x.alias, nil
		}
	}
	names := make([]string, 0, len(hs))
	for _, x := range hs {
		names = append(names, x.alias+"("+x.id[:8]+")")
	}
	return "", "", fmt.Errorf("找不到主机 %q，可用：%s", ref, strings.Join(names, ", "))
}

func (c *client) hosts() error {
	v, err := c.doAny("GET", "/api/hosts", nil)
	if err != nil {
		return err
	}
	list, _ := v.([]any)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\t别名\t地址\t状态\t系统")
	for _, it := range list {
		x, _ := it.(map[string]any)
		osName := ""
		if osj, ok := x["osJson"].(string); ok && osj != "" {
			var o map[string]any
			if json.Unmarshal([]byte(osj), &o) == nil {
				if osv, ok := o["os"].(map[string]any); ok {
					osName = str(osv["name"]) + " " + str(osv["version"])
				}
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s:%s\t%s\t%s\n", str(x["id"]), str(x["alias"]), str(x["ip"]), str(x["port"]), str(x["status"]), strings.TrimSpace(osName))
	}
	return tw.Flush()
}

func (c *client) info(ref string) error {
	id, alias, err := c.resolveHost(ref)
	if err != nil {
		return err
	}
	m, err := c.do("POST", "/api/hosts/"+id+"/info", map[string]any{"passphrase": *flagPassphrase})
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	fmt.Printf("%s\n%s\n", alias, b)
	return nil
}

func (c *client) exec(ref, command string) error {
	id, _, err := c.resolveHost(ref)
	if err != nil {
		return err
	}
	m, err := c.do("POST", "/api/hosts/"+id+"/exec", map[string]any{"command": command, "passphrase": *flagPassphrase})
	if err != nil {
		return err
	}
	fmt.Print(str(m["output"]))
	if !strings.HasSuffix(str(m["output"]), "\n") {
		fmt.Println()
	}
	return nil
}

type paramsFlag []string

func (p *paramsFlag) String() string { return strings.Join(*p, ",") }
func (p *paramsFlag) Set(v string) error {
	*p = append(*p, v)
	return nil
}

func (c *client) deploy(args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ExitOnError)
	domain := fs.String("domain", "", "站点域名（需要域名的应用）")
	port := fs.Int("port", 0, "服务端口")
	var params paramsFlag
	fs.Var(&params, "param", "应用参数 k=v，可重复")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("用法: opsboxctl deploy <主机> <应用包> [-domain ...] [-param k=v ...]")
	}
	id, alias, err := c.resolveHost(fs.Arg(0))
	if err != nil {
		return err
	}
	pm := map[string]string{}
	for _, kv := range params {
		if i := strings.Index(kv, "="); i > 0 {
			pm[kv[:i]] = kv[i+1:]
		}
	}
	m, err := c.do("POST", "/api/deployments", map[string]any{
		"hostId": id, "pkg": fs.Arg(1), "domain": *domain, "port": *port, "params": pm, "passphrase": *flagPassphrase,
	})
	if err != nil {
		return err
	}
	taskID := str(m["taskId"])
	dep, _ := m["deployment"].(map[string]any)
	fmt.Printf("已在 %s 部署 %s（部署 %s，任务 %s），日志：\n\n", alias, fs.Arg(1), str(dep["id"]), taskID)
	return c.follow(taskID)
}

func (c *client) deployments(filter string) error {
	v, err := c.doAny("GET", "/api/deployments", nil)
	if err != nil {
		return err
	}
	list, _ := v.([]any)
	hostFilter := ""
	if filter != "" {
		if id, _, err := c.resolveHost(filter); err == nil {
			hostFilter = id
		}
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\t主机\t应用\t状态\t域名\t更新时间")
	for _, it := range list {
		x, _ := it.(map[string]any)
		if hostFilter != "" && str(x["hostId"]) != hostFilter {
			continue
		}
		title := str(x["pkgTitle"])
		if title == "" {
			title = str(x["pkg"])
		}
		upd := ""
		if f, ok := x["updatedAt"].(float64); ok && f > 0 {
			upd = time.Unix(int64(f), 0).Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", str(x["id"]), str(x["hostId"]), title, str(x["status"]), str(x["domain"]), upd)
	}
	return tw.Flush()
}

func (c *client) restart(depID string) error {
	m, err := c.do("POST", "/api/deployments/"+depID+"/restart", map[string]any{"passphrase": *flagPassphrase})
	if err != nil {
		return err
	}
	taskID := str(m["taskId"])
	fmt.Printf("重启任务 %s，日志：\n\n", taskID)
	return c.follow(taskID)
}

func (c *client) task(taskID string, follow bool) error {
	m, err := c.do("GET", "/api/tasks/"+taskID, nil)
	if err != nil {
		return err
	}
	t := m
	fmt.Printf("任务 %s  %s  [%s]\n", str(t["id"]), str(t["title"]), str(t["status"]))
	if follow {
		return c.follow(taskID)
	}
	out := str(t["output"])
	if out != "" {
		fmt.Println("---- 输出 ----")
		fmt.Print(out)
		if !strings.HasSuffix(out, "\n") {
			fmt.Println()
		}
	}
	if er := str(t["error"]); er != "" {
		fmt.Println("错误：", er)
	}
	return nil
}

func (c *client) sites(ref string) error {
	id, _, err := c.resolveHost(ref)
	if err != nil {
		return err
	}
	m, err := c.do("POST", "/api/hosts/"+id+"/sites", map[string]any{"passphrase": *flagPassphrase})
	if err != nil {
		return err
	}
	list, _ := m["sites"].([]any)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "地址\t类型\t上游/目录\t白名单")
	for _, it := range list {
		x, _ := it.(map[string]any)
		target := str(x["upstream"])
		if str(x["type"]) == "static" {
			target = str(x["root"])
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%v\n", str(x["domain"]), str(x["type"]), target, x["allowed"])
	}
	return tw.Flush()
}

func (c *client) siteLog(ref, domain string) error {
	id, _, err := c.resolveHost(ref)
	if err != nil {
		return err
	}
	m, err := c.do("POST", "/api/hosts/"+id+"/sites/log", map[string]any{"domain": domain, "passphrase": *flagPassphrase})
	if err != nil {
		return err
	}
	fmt.Printf("# %s  %v 字节\n", str(m["path"]), m["size"])
	fmt.Print(str(m["content"]))
	return nil
}

func str(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	default:
		return fmt.Sprint(x)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
