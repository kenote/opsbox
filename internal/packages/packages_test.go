package packages

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestAllBuiltin(t *testing.T) {
	list, err := All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	names := map[string]bool{}
	for _, p := range list {
		names[p.Name] = true
		if p.Container == "" {
			t.Errorf("%s 缺少 container", p.Name)
		}
	}
	for _, want := range []string{"gitea"} {
		if !names[want] {
			t.Errorf("缺少内置包 %s", want)
		}
	}
}

func TestGiteaRenderAndDefaults(t *testing.T) {
	p, err := Get("gitea")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{"admin_password": "s3cret-pw"})
	if err != nil {
		t.Fatal(err)
	}
	if params["secret_key"] == "" {
		t.Error("secret_key 应自动生成")
	}
	if params["ssh_port"] != "2222" {
		t.Errorf("ssh_port 默认值错误: %q", params["ssh_port"])
	}
	out, err := p.Render(RenderCtx{Domain: "git.example.com", Port: 3000, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`GITEA__server__DOMAIN: 'git.example.com'`,
		`ROOT_URL: 'https://git.example.com/'`,
		`127.0.0.1:3000:3000`,
		`0.0.0.0:2222:22`,
		`GITEA__security__SECRET_KEY: '` + params["secret_key"] + `'`,
		`GITEA__service__DISABLE_REGISTRATION: 'true'`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
}

func TestRenderMissingParam(t *testing.T) {
	p := &Package{Compose: `domain: {{ .Foo }}`}
	_, err := p.Render(RenderCtx{Params: map[string]string{}})
	if err == nil {
		t.Fatal("引用不存在的字段应报错")
	}
}

func TestWireGuardRender(t *testing.T) {
	p, err := Get("wireguard")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{"wg_host": "1.2.3.4", "admin_password": "pw"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Render(RenderCtx{Port: 51821, Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ghcr.io/wg-easy/wg-easy:13`,
		`'51820:51820/udp'`,
		`127.0.0.1:51821:51821/tcp`,
		`NET_ADMIN`,
		`wireguard-data:/etc/wireguard`,
		`PASSWORD: 'pw'`,
		`WG_DEFAULT_ADDRESS: '10.8.0.x'`,
		`WG_ALLOWED_IPS: '0.0.0.0/0,::/0'`,
		`WG_PERSISTENT_KEEPALIVE: '25'`,
		`WG_DEVICE: 'eth0'`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "WG_MTU:") || strings.Contains(out, "WG_POST_UP:") {
		t.Errorf("未填高级选项时不应出现对应环境变量\n%s", out)
	}
	params2 := map[string]string{
		"wg_host": "1.2.3.4", "admin_password": "pw",
		"wg_mtu": "1420", "wg_allowed_ips": "10.8.0.0/24",
		"wg_post_up": "iptables -t nat -A POSTROUTING -s 10.8.0.0/24 -o eth0 -j MASQUERADE",
	}
	params2, err = p.ResolveParams(params2)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := p.Render(RenderCtx{Port: 51821, Image: p.Image, Container: p.Container, Params: params2})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`WG_MTU: '1420'`,
		`WG_ALLOWED_IPS: '10.8.0.0/24'`,
		`WG_POST_UP: 'iptables -t nat -A POSTROUTING -s 10.8.0.0/24 -o eth0 -j MASQUERADE'`,
	} {
		if !strings.Contains(out2, want) {
			t.Errorf("高级选项渲染缺少 %q\n%s", want, out2)
		}
	}
}

func TestHermesAgentRender(t *testing.T) {
	p, err := Get("hermes-agent")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{"dashboard_password": "s3cret-pw"})
	if err != nil {
		t.Fatal(err)
	}
	if params["dashboard_secret"] == "" {
		t.Error("dashboard_secret 应自动生成")
	}
	out, err := p.Render(RenderCtx{Domain: "hermes.example.com", Port: 9119, Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`nousresearch/hermes-agent:latest`,
		`network_mode: host`,
		`HERMES_DASHBOARD_HOST: '127.0.0.1'`,
		`HERMES_DASHBOARD_PORT: '9119'`,
		`HERMES_DASHBOARD: '1'`,
		`HERMES_DASHBOARD_BASIC_AUTH_USERNAME: 'admin'`,
		`hermes-data:/opt/data`,
		`command: gateway run`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
}

func TestHermesAgentNoDomain(t *testing.T) {
	p, err := Get("hermes-agent")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{"dashboard_password": "s3cret-pw"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Render(RenderCtx{Port: 9119, Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `network_mode: host`) || strings.Contains(out, "ports:") {
		t.Errorf("应使用 host 网络且不再声明 ports 映射（避免 9120 丢失）\n%s", out)
	}
	if !strings.Contains(out, `HERMES_DASHBOARD_HOST: '127.0.0.1'`) {
		t.Errorf("Dashboard 应只监听 127.0.0.1\n%s", out)
	}
	if !strings.Contains(out, `HERMES_DASHBOARD: '1'`) {
		t.Errorf("dashboard 未启用\n%s", out)
	}
}

func TestGiteaIPPortRender(t *testing.T) {
	pkg, err := Get("gitea")
	if err != nil {
		t.Fatal(err)
	}
	params, err := pkg.ResolveParams(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := pkg.Render(RenderCtx{Domain: "", Host: "203.0.113.7", Port: 3000, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"0.0.0.0:3000:3000", "http://203.0.113.7:3000/", "0.0.0.0:2222:22"} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少 %q:\n%s", want, out)
		}
	}
	out, err = pkg.Render(RenderCtx{Domain: "git.example.com", Host: "203.0.113.7", Port: 3000, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"127.0.0.1:3000:3000", "https://git.example.com/"} {
		if !strings.Contains(out, want) {
			t.Fatalf("域名模式缺少 %q:\n%s", want, out)
		}
	}
}

func TestShiquRender(t *testing.T) {
	pkg, err := Get("shiqu")
	if err != nil {
		t.Fatal(err)
	}
	params, err := pkg.ResolveParams(map[string]string{"admin_password": "pw-123456", "admin_email": "a@b.c"})
	if err != nil {
		t.Fatal(err)
	}
	if params["postgres_password"] == "" || params["app_secret"] == "" {
		t.Fatal("应自动生成密钥参数")
	}
	out, err := pkg.Render(RenderCtx{Domain: "", Host: "203.0.113.10", Port: 8080, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"0.0.0.0:8080:8080", "postgres:17", "COOKIE_SECURE: 'false'", "opsbox-shiqu-backend"} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少 %q:\n%s", want, out)
		}
	}
	out, err = pkg.Render(RenderCtx{Domain: "pan.example.com", Host: "203.0.113.10", Port: 8080, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"127.0.0.1:8080:8080", "COOKIE_SECURE: 'true'"} {
		if !strings.Contains(out, want) {
			t.Fatalf("域名模式缺少 %q:\n%s", want, out)
		}
	}
}

func TestFTPRender(t *testing.T) {
	p, err := Get("ftp")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{"password": "S3cret-pw"})
	if err != nil {
		t.Fatal(err)
	}
	if params["username"] != "opsbox" || params["pasv_min"] != "30000" || params["pasv_max"] != "30009" {
		t.Errorf("默认值错误: %#v", params)
	}
	params["ftp_users"] = "opsbox|S3cret-pw|/ftp/opsbox"
	out, err := p.Render(RenderCtx{Host: "203.0.113.10", Port: 21, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"USERS: 'opsbox|S3cret-pw|/ftp/opsbox'",
		"ADDRESS: '203.0.113.10'",
		"MIN_PORT: '30000'",
		"'21:21'",
		"'30000-30009:30000-30009'",
		"./data:/ftp",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
	if _, err := p.ResolveParams(map[string]string{}); err == nil {
		t.Error("缺少密码时应报错")
	}
}

func TestJoplinRender(t *testing.T) {
	p, err := Get("joplin")
	if err != nil {
		t.Fatal(err)
	}
	params, err := p.ResolveParams(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if params["pg_password"] == "" {
		t.Error("pg_password 应自动生成")
	}
	out, err := p.Render(RenderCtx{Domain: "notes.example.com", Port: 22300, Host: "203.0.113.10", Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`APP_BASE_URL: "https://notes.example.com"`,
		`POSTGRES_HOST: "joplin-db"`,
		`image: postgres:16`,
		`joplin-db:/var/lib/postgresql/data`,
		`"127.0.0.1:22300:22300"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
	outNoDomain, err := p.Render(RenderCtx{Port: 22300, Host: "203.0.113.10", Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outNoDomain, `APP_BASE_URL: "http://203.0.113.10:22300"`) {
		t.Errorf("无域名时 APP_BASE_URL 应使用主机 IP\n%s", outNoDomain)
	}
}

func TestDataDirVolumeBind(t *testing.T) {
	cases := []struct {
		pkg, dst string
	}{
		{"joplin", "/var/lib/postgresql/data"},
		{"hermes-agent", "/opt/data"},
		{"wireguard", "/etc/wireguard"},
		{"gitea", "/data"},
		{"ftp", "/ftp"},
	}
	for _, c := range cases {
		p, err := Get(c.pkg)
		if err != nil {
			t.Fatalf("%s: %v", c.pkg, err)
		}
		extra := map[string]string{"data_dir": "/mnt/data/" + c.pkg}
		switch c.pkg {
		case "ftp":
			extra["password"] = "test123"
		case "wireguard":
			extra["wg_host"] = "vpn.example.com"
			extra["admin_password"] = "test123"
		case "hermes-agent":
			extra["dashboard_password"] = "test1234"
		}
		params, err := p.ResolveParams(extra)
		if err != nil {
			t.Fatalf("%s: %v", c.pkg, err)
		}
		out, err := p.Render(RenderCtx{Domain: "x.example.com", Port: 22300, Host: "203.0.113.10", Image: p.Image, Container: p.Container, Params: params})
		if err != nil {
			t.Fatalf("%s: %v", c.pkg, err)
		}
		sub := ""
		if c.pkg == "joplin" {
			sub = "/postgres"
		}
		want := "/mnt/data/" + c.pkg + sub + ":" + c.dst
		if !strings.Contains(out, want) {
			t.Errorf("%s 应为 bind 挂载 %q\n%s", c.pkg, want, out)
		}
		if _, err := p.ResolveParams(map[string]string{"data_dir": "relative/path"}); err == nil {
			t.Errorf("%s: 相对路径应被 pattern 拒绝", c.pkg)
		}
	}
}

func TestDataOwnerManifests(t *testing.T) {
	for pkg, want := range map[string]string{"gitea": "1000:1000"} {
		p, err := Get(pkg)
		if err != nil {
			t.Fatalf("%s: %v", pkg, err)
		}
		if p.DataOwner != want {
			t.Errorf("%s data_owner = %q，期望 %q", pkg, p.DataOwner, want)
		}
	}
}

func TestShiquNoRegistryParams(t *testing.T) {
	p, err := Get("shiqu")
	if err != nil {
		t.Fatal(err)
	}
	for _, prm := range p.Params {
		if prm.Key == "registry_username" || prm.Key == "registry_token" {
			t.Fatalf("shiqu 不应再暴露 %s 参数", prm.Key)
		}
	}
}

func TestShiquPromotesAdmin(t *testing.T) {
	p, err := Get("shiqu")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Post) == 0 || !strings.Contains(p.Post[0], "is_owner=true") {
		t.Fatalf("post = %#v", p.Post)
	}
}

func TestOpenBotRender(t *testing.T) {
	p, err := Get("openbot")
	if err != nil {
		t.Fatal(err)
	}
	if p.Port != 0 || p.NeedsDomain {
		t.Errorf("openbot 不应占端口/域名: port=%d domain=%v", p.Port, p.NeedsDomain)
	}
	params, err := p.ResolveParams(nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Render(RenderCtx{Host: "10.0.0.1", Params: params})
	if err != nil {
		t.Fatalf("渲染失败: %v", err)
	}
	for _, want := range []string{"ghcr.io/nightly-labs/openbot:latest", "container_name: opsbox-openbot", "seccomp=./seccomp.json", "shm_size: 1g", "stop_grace_period: 60s", "- ./data:/data", "opsbox.managed"} {
		if !strings.Contains(out, want) {
			t.Errorf("模板缺少 %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "ports:") {
		t.Error("openbot 不应暴露端口")
	}
	if _, ok := p.Files["seccomp.json"]; !ok || len(p.Files["seccomp.json"]) < 1000 {
		t.Error("openbot 应随包携带 seccomp.json")
	}
	// data_dir 覆盖默认绑定目录
	params["data_dir"] = "/mnt/data/openbot"
	out2, err := p.Render(RenderCtx{Host: "10.0.0.1", Params: params})
	if err != nil {
		t.Fatalf("data_dir 渲染失败: %v", err)
	}
	if !strings.Contains(out2, "- /mnt/data/openbot:/data") {
		t.Errorf("data_dir 未生效:\n%s", out2)
	}
}

func TestWebtopRender(t *testing.T) {
	p, err := Get("webtop")
	if err != nil {
		t.Fatal(err)
	}
	if p.Container != "opsbox-webtop" || p.Port != 3000 || p.NeedsDomain {
		t.Fatalf("webtop 元数据错误: %+v", p)
	}
	params, err := p.ResolveParams(map[string]string{"username": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if params["password"] == "" {
		t.Error("password 应自动生成")
	}
	out, err := p.Render(RenderCtx{Domain: "desk.example.com", Port: 3000, Host: "203.0.113.10", Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"image: lscr.io/linuxserver/webtop:ubuntu-xfce",
		"container_name: opsbox-webtop",
		`shm_size: "1g"`,
		`"127.0.0.1:3000:3000"`,
		`CUSTOM_USER: "alice"`,
		`PASSWORD: "` + params["password"] + `"`,
		"webtop-config:/config",
		"opsbox.managed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果缺少 %q\n%s", want, out)
		}
	}
	params["data_dir"] = "/mnt/data/desktop"
	out, err = p.Render(RenderCtx{Domain: "desk.example.com", Port: 3000, Host: "203.0.113.10", Image: p.Image, Container: p.Container, Params: params})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"/mnt/data/desktop:/config"`) {
		t.Errorf("data_dir 未按 bind 渲染\n%s", out)
	}
}

func TestRustDeskRender(t *testing.T) {
	p, err := Get("rustdesk")
	if err != nil {
		t.Fatalf("找不到 rustdesk 包: %v", err)
	}
	if p.Port != 0 || p.NeedsDomain || p.Container != "opsbox-rustdesk-hbbs" {
		t.Fatalf("rustdesk 元数据错误: %+v", p)
	}
	params := map[string]string{
		"relay_host": "203.0.113.10",
		"relay_port": "21117",
		"data_dir":   "/mnt/data/rustdesk",
	}
	out, err := p.Render(RenderCtx{Host: "203.0.113.10", Params: params, Container: p.Container, Image: p.Image})
	if err != nil {
		t.Fatalf("渲染 rustdesk 失败: %v", err)
	}
	for _, want := range []string{
		"image: 'rustdesk/rustdesk-server:latest'",
		"container_name: 'opsbox-rustdesk-hbbs'",
		"container_name: 'opsbox-rustdesk-hbbr'",
		"hbbs -r 203.0.113.10:21117 -k_",
		"hbbr -k_",
		"21116:21116/udp",
		"21117:21117/tcp",
		"/mnt/data/rustdesk:/root",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rustdesk compose 缺少 %q\n%s", want, out)
		}
	}
	params["data_dir"] = ""
	out2, _ := p.Render(RenderCtx{Host: "203.0.113.10", Params: params, Container: p.Container, Image: p.Image})
	if !strings.Contains(out2, "rustdesk-data:/root") {
		t.Error("data_dir 为空时应使用命名卷 rustdesk-data")
	}
}

func TestBitwardenRender(t *testing.T) {
	p, err := Get("bitwarden")
	if err != nil {
		t.Fatalf("找不到 bitwarden 包: %v", err)
	}
	if p.Port != 80 || !p.NeedsDomain || p.Container != "opsbox-bitwarden" {
		t.Fatalf("bitwarden 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "vault.example.com", Port: 18080, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"signups_allowed": "true", "admin_token": "tok123", "data_dir": "/mnt/data/bitwarden",
	}})
	if err != nil {
		t.Fatalf("渲染 bitwarden 失败: %v", err)
	}
	for _, want := range []string{
		"image: 'vaultwarden/server:latest'",
		"container_name: 'opsbox-bitwarden'",
		"127.0.0.1:18080:80",
		"DOMAIN: 'https://vault.example.com'",
		"SIGNUPS_ALLOWED: 'true'",
		"ADMIN_TOKEN: 'tok123'",
		"/mnt/data/bitwarden:/data",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("bitwarden compose 缺少 %q\n%s", want, out)
		}
	}
	out2, _ := p.Render(RenderCtx{Domain: "vault.example.com", Port: 18080, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"signups_allowed": "false", "admin_token": "",
	}})
	if !strings.Contains(out2, "bitwarden-data:/data") {
		t.Error("data_dir 为空时应使用命名卷 bitwarden-data")
	}
}

func TestL2TPRender(t *testing.T) {
	p, err := Get("l2tp")
	if err != nil {
		t.Fatalf("找不到 l2tp 包: %v", err)
	}
	if p.NeedsDomain || p.Port != 0 || p.Container != "opsbox-l2tp" || p.OpenApp == nil || *p.OpenApp {
		t.Fatalf("l2tp 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "", Port: 0, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"ipsec_psk": "psk123456", "vpn_user": "vpnuser", "vpn_password": "pass123456",
		"l2tp_net": "192.168.42.0/24",
	}})
	if err != nil {
		t.Fatalf("渲染 l2tp 失败: %v", err)
	}
	for _, want := range []string{
		"image: 'hwdsl2/ipsec-vpn-server:latest'",
		"container_name: 'opsbox-l2tp'",
		"network_mode: host",
		"privileged: true",
		"VPN_IPSEC_PSK: 'psk123456'",
		"VPN_USER: 'vpnuser'",
		"VPN_PASSWORD: 'pass123456'",
		"/lib/modules:/lib/modules:ro",
		"VPN_L2TP_NET: '192.168.42.0/24'",
		"VPN_L2TP_LOCAL: '192.168.42.1'",
		"VPN_L2TP_POOL: '192.168.42.10-192.168.42.250'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("l2tp compose 缺少 %q\n%s", want, out)
		}
	}
	out3, err := p.Render(RenderCtx{Domain: "", Port: 0, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"ipsec_psk": "psk", "vpn_user": "u1", "vpn_password": "p1",
		"l2tp_net": "10.20.0.0/16", "l2tp_local": "", "l2tp_pool": "",
		"add_users": "alice pa$1\nbob secret2\n",
	}})
	if err != nil {
		t.Fatalf("渲染 l2tp 自定义网段失败: %v", err)
	}
	for _, want := range []string{
		"VPN_L2TP_NET: '10.20.0.0/16'",
		"VPN_L2TP_LOCAL: '10.20.0.1'",
		"VPN_L2TP_POOL: '10.20.0.10-10.20.0.250'",
		"VPN_ADDL_USERS: 'alice bob'",
		"VPN_ADDL_PASSWORDS: 'pa$$1 secret2'",
	} {
		if !strings.Contains(out3, want) {
			t.Errorf("l2tp 自定义渲染缺少 %q\n%s", want, out3)
		}
	}
}

func TestVPNUsersRoundTrip(t *testing.T) {
	users := []VPNUser{{Username: "alice", Password: "pass1234"}, {Username: "bob", Password: "secret567"}}
	if err := ValidateVPNUsers(users); err != nil {
		t.Fatalf("合法用户不应报错: %v", err)
	}
	params := BuildVPNUsers(users)
	if params["vpn_user"] != "alice" || params["vpn_password"] != "pass1234" || params["add_users"] != "bob secret567" {
		t.Fatalf("BuildVPNUsers 结果错误: %v", params)
	}
	back := ParseVPNUsers(params)
	if len(back) != 2 || back[0].Username != "alice" || back[1].Username != "bob" || back[1].Password != "secret567" {
		t.Fatalf("ParseVPNUsers 结果错误: %+v", back)
	}
	for _, bad := range [][]VPNUser{
		{},
		{{Username: "bad user", Password: "pass1234"}},
		{{Username: "a", Password: "short"}},
		{{Username: "a", Password: "pass1234"}, {Username: "a", Password: "pass1234"}},
		{{Username: "a", Password: "pass'1234"}},
	} {
		if err := ValidateVPNUsers(bad); err == nil {
			t.Errorf("非法用户列表应报错: %+v", bad)
		}
	}
}

func TestFrpsRender(t *testing.T) {
	p, err := Get("frps")
	if err != nil {
		t.Fatalf("找不到 frps 包: %v", err)
	}
	if p.Port != 7500 || p.NeedsDomain || p.Container != "opsbox-frps" || p.Health.Type != "http" {
		t.Fatalf("frps 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "", Port: 7500, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"auth_token": "tok-abc_123", "bind_port": "7000", "dashboard_user": "admin", "dashboard_password": "Passw0rd_x",
	}})
	if err != nil {
		t.Fatalf("渲染 frps 失败: %v", err)
	}
	for _, want := range []string{
		"image: 'snowdreamtech/frps:0.72.0-alpine'",
		"container_name: 'opsbox-frps'",
		"bindPort = 7000",
		`auth.token = "tok-abc_123"`,
		"webServer.port = 7500",
		`webServer.addr = "127.0.0.1"`,
		`webServer.user = "admin"`,
		`webServer.password = "Passw0rd_x"`,
		"network_mode: host",
		"exec /usr/bin/frps -c /etc/frp/frps.toml",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("frps compose 缺少 %q\n%s", want, out)
		}
	}
}

func TestFRPCRender(t *testing.T) {
	p, err := Get("frpc")
	if err != nil {
		t.Fatalf("找不到 frpc 包: %v", err)
	}
	if p.Port != 0 || p.NeedsDomain || p.Container != "opsbox-frpc" {
		t.Fatalf("frpc 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Port: 0, Host: "10.0.0.5", Container: p.Container, Image: p.Image, Params: map[string]string{
		"server_addr": "203.0.113.10", "server_port": "7000", "auth_token": "tok-abc_123",
		"proxy_name": "web", "local_ip": "127.0.0.1", "local_port": "8080", "remote_port": "6001",
		"extra_proxies": "api 127.0.0.1 9090 6002; db 5432 6003",
	}})
	if err != nil {
		t.Fatalf("渲染 frpc 失败: %v", err)
	}
	for _, want := range []string{
		"image: 'snowdreamtech/frpc:0.72.0-alpine'",
		"container_name: 'opsbox-frpc'",
		"network_mode: host",
		`serverAddr = "203.0.113.10"`,
		"serverPort = 7000",
		`auth.token = "tok-abc_123"`,
		"[[proxies]]",
		`name = "web"`,
		"localPort = 8080",
		"remotePort = 6001",
		`name = "api"`,
		"localPort = 9090",
		"remotePort = 6002",
		`name = "db"`,
		`localIP = "127.0.0.1"`,
		"localPort = 5432",
		"remotePort = 6003",
		"exec /usr/bin/frpc -c /etc/frp/frpc.toml",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("frpc compose 缺少 %q\n%s", want, out)
		}
	}
	if strings.Count(out, "[[proxies]]") != 3 {
		t.Errorf("应生成 3 个代理块\n%s", out)
	}
	outUDP, err := p.Render(RenderCtx{Port: 0, Host: "10.0.0.5", Container: p.Container, Image: p.Image, Params: map[string]string{
		"server_addr": "203.0.113.10", "server_port": "7000", "auth_token": "tok-abc_123",
		"proxy_name": "WireGuard", "local_ip": "127.0.0.1", "local_port": "51820", "remote_port": "51820",
		"proxy_type": "udp", "extra_proxies": "dns 127.0.0.1 53 5353 udp",
	}})
	if err != nil {
		t.Fatalf("渲染 frpc(udp) 失败: %v", err)
	}
	if strings.Count(outUDP, `type = "udp"`) != 2 {
		t.Errorf("主代理与 extra 代理都应输出 udp 类型\n%s", outUDP)
	}
	if strings.Count(outUDP, `type = "tcp"`) != 0 {
		t.Errorf("不应出现 tcp 类型\n%s", outUDP)
	}
}

func TestMailRender(t *testing.T) {
	p, err := Get("mail")
	if err != nil {
		t.Fatalf("找不到 mail 包: %v", err)
	}
	if !p.NeedsDomain || !p.CaddyCert || p.Container != "opsbox-mail-front" || p.Port != 8080 || p.Health.TimeoutSeconds != 300 {
		t.Fatalf("mail 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "mail.example.com", Port: 8080, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"mail_domain": "example.com", "admin_password": "Adm1nPassw0rd", "secret_key": "sec-key-123",
		"relay_host": "smtp.relay.example", "relay_port": "587", "relay_user": "relayuser", "relay_password": "relay-pass",
		"subnet": "192.168.203.0/24",
	}})
	if err != nil {
		t.Fatalf("渲染 mail 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("mail compose 不是合法 YAML: %v\n%s", err, out)
	}
	if outPath := os.Getenv("MAIL_RENDER_OUT"); outPath != "" {
		_ = os.WriteFile(outPath, []byte(out), 0o644)
	}
	for _, want := range []string{
		"image: ghcr.io/mailu/nginx:2.0.38",
		"container_name: opsbox-mail-front",
		"HOSTNAMES: 'mail.example.com'",
		"DOMAIN: 'example.com'",
		"TLS_FLAVOR: 'mail'",
		"TLS_CERT_FILENAME: 'caddy/certificates/acme-v02.api.letsencrypt.org-directory/mail.example.com/mail.example.com.crt'",
		"RELAYHOST: '[smtp.relay.example]:587'",
		"RELAYPASSWORD: 'relay-pass'",
		"127.0.0.1:8080:80",
		"caddy-data:/certs:ro",
		"name: opsbox-caddy-data",
		"subnet: '192.168.203.0/24'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("mail compose 缺少 %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "data_dir") || strings.Contains(out, "/mnt/data") {
		t.Errorf("未填 data_dir 时不应出现宿主目录绑定\n%s", out)
	}
	// 带 data_dir 时改绑宿主目录
	out2, err := p.Render(RenderCtx{Domain: "mx.example.com", Port: 8081, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"mail_domain": "example.com", "admin_password": "Adm1nPassw0rd", "secret_key": "sec-key-123",
		"relay_host": "smtp.relay.example", "relay_port": "587", "relay_user": "relayuser", "relay_password": "relay-pass",
		"subnet": "192.168.203.0/24", "data_dir": "/mnt/data/mail",
	}})
	if err != nil {
		t.Fatalf("渲染 mail(data_dir) 失败: %v", err)
	}
	for _, want := range []string{"/mnt/data/mail/mail:/mail", "/mnt/data/mail/data:/data", "/mnt/data/mail/dkim:/dkim", "/mnt/data/mail/webmail:/data"} {
		if !strings.Contains(out2, want) {
			t.Errorf("mail data_dir 渲染缺少 %q\n%s", want, out2)
		}
	}
}

func TestMailRenderNoRelay(t *testing.T) {
	p, err := Get("mail")
	if err != nil {
		t.Fatalf("找不到 mail 包: %v", err)
	}
	out, err := p.Render(RenderCtx{Domain: "mx.example.com", Port: 8081, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{
		"mail_domain": "example.com", "admin_password": "Adm1nPassw0rd", "secret_key": "sec-key-123",
		"subnet": "192.168.203.0/24",
	}})
	if err != nil {
		t.Fatalf("渲染 mail(无中继) 失败: %v", err)
	}
	if strings.Contains(out, "RELAYHOST") || strings.Contains(out, "RELAYUSER") || strings.Contains(out, "RELAYPASSWORD") {
		t.Errorf("未填中继时不应渲染 RELAY* 变量\n%s", out)
	}
}

func TestHaloRender(t *testing.T) {
	p, err := Get("halo")
	if err != nil {
		t.Fatalf("找不到 halo 包: %v", err)
	}
	if p.Container != "opsbox-halo" || p.Port != 8090 || p.Health.Type != "http" || p.Health.Path != "/actuator/health/readiness" {
		t.Fatalf("halo 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "blog.example.com", Port: 8090, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{}})
	if err != nil {
		t.Fatalf("渲染 halo 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("halo compose 不是合法 YAML: %v\n%s", err, out)
	}
	for _, want := range []string{
		"image: halohub/halo:2.27.4",
		"container_name: opsbox-halo",
		"127.0.0.1:8090:8090",
		"--halo.external-url=https://blog.example.com/",
		"halo-data:/root/.halo2",
		"stop_grace_period: 120s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("halo compose 缺少 %q\n%s", want, out)
		}
	}
	out2, err := p.Render(RenderCtx{Domain: "", Port: 8091, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"data_dir": "/mnt/data/halo"}})
	if err != nil {
		t.Fatalf("渲染 halo(data_dir) 失败: %v", err)
	}
	if !strings.Contains(out2, "--halo.external-url=http://203.0.113.10:8091/") || !strings.Contains(out2, "'/mnt/data/halo:/root/.halo2'") && !strings.Contains(out2, "\"/mnt/data/halo:/root/.halo2\"") {
		t.Errorf("halo data_dir/无域名渲染错误:\n%s", out2)
	}
}

func TestHaloExternalDBRender(t *testing.T) {
	p, err := Get("halo")
	if err != nil {
		t.Fatalf("找不到 halo 包: %v", err)
	}
	defs := p.Defaults()
	if defs["db_type"] != "h2" || len(defs["db_password"]) < 8 {
		t.Fatalf("halo 默认参数错误: %+v", defs)
	}
	// H2：不应生成数据库服务
	out, err := p.Render(RenderCtx{Domain: "blog.example.com", Port: 8090, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{}})
	if err != nil {
		t.Fatalf("渲染 halo(h2) 失败: %v", err)
	}
	if strings.Contains(out, "halo-db") || strings.Contains(out, "spring.r2dbc") {
		t.Errorf("H2 模式不应出现数据库服务:\n%s", out)
	}
	for _, typ := range []struct{ db, image, platform, port string }{
		{"postgres", "postgres:16-alpine", "postgresql", "5432"},
		{"mysql", "mysql:8.0", "mysql", "3306"},
	} {
		params := map[string]string{"db_type": typ.db, "db_password": "s3cretPass"}
		resolved, err := p.ResolveParams(params)
		if err != nil {
			t.Fatalf("ResolveParams(%s) 失败: %v", typ.db, err)
		}
		out, err := p.Render(RenderCtx{Domain: "blog.example.com", Port: 8090, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: resolved})
		if err != nil {
			t.Fatalf("渲染 halo(%s) 失败: %v", typ.db, err)
		}
		var parsed map[string]any
		if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("halo(%s) compose 不是合法 YAML: %v\n%s", typ.db, err, out)
		}
		for _, want := range []string{
			"image: " + typ.image,
			"container_name: opsbox-halo-db",
			"r2dbc:pool:" + typ.platform + "://halo-db:" + typ.port + "/halo",
			"spring.sql.init.platform=" + typ.platform,
			"s3cretPass",
			"halo-db-data:",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("halo(%s) compose 缺少 %q\n%s", typ.db, want, out)
			}
		}
	}
	if _, err := p.ResolveParams(map[string]string{"db_type": "oracle"}); err == nil {
		t.Errorf("非法 db_type 应校验失败")
	}
}

func TestNavidromeRender(t *testing.T) {
	p, err := Get("navidrome")
	if err != nil {
		t.Fatalf("找不到 navidrome 包: %v", err)
	}
	if p.Container != "opsbox-navidrome" || p.Port != 4533 || p.Health.Path != "/ping" {
		t.Fatalf("navidrome 元数据错误: %+v", p)
	}
	out, err := p.Render(RenderCtx{Domain: "music.example.com", Port: 4533, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{}})
	if err != nil {
		t.Fatalf("渲染 navidrome 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("navidrome compose 不是合法 YAML: %v\n%s", err, out)
	}
	for _, want := range []string{"image: deluan/navidrome:latest", "127.0.0.1:4533:4533", "navidrome-data:/data", "navidrome-music:/music"} {
		if !strings.Contains(out, want) {
			t.Errorf("navidrome compose 缺少 %q\n%s", want, out)
		}
	}
	out2, err := p.Render(RenderCtx{Domain: "", Port: 4534, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"data_dir": "/mnt/data/nd"}})
	if err != nil {
		t.Fatalf("渲染 navidrome(data_dir) 失败: %v", err)
	}
	if !strings.Contains(out2, "\"/mnt/data/nd:/data\"") {
		t.Errorf("navidrome data_dir 未挂载:\n%s", out2)
	}
	out3, err := p.Render(RenderCtx{Domain: "", Port: 4534, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"data_dir": "/mnt/data/nd", "music_dir": "/mnt/data/music"}})
	if err != nil {
		t.Fatalf("渲染 navidrome(music_dir) 失败: %v", err)
	}
	if !strings.Contains(out3, "\"/mnt/data/music:/music\"") || strings.Contains(out3, "navidrome-music:/music") {
		t.Errorf("navidrome music_dir 未正确挂载:\n%s", out3)
	}
}

func TestWordPressRender(t *testing.T) {
	p, err := Get("wordpress")
	if err != nil {
		t.Fatalf("找不到 wordpress 包: %v", err)
	}
	if p.Container != "opsbox-wordpress" || p.Port != 8080 || p.Health.Type != "http" {
		t.Fatalf("wordpress 元数据错误: %+v", p)
	}
	params, err := p.ResolveParams(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if params["db_password"] == "" {
		t.Fatal("db_password 应自动生成")
	}
	out, err := p.Render(RenderCtx{Domain: "blog.example.com", Port: 8080, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: params})
	if err != nil {
		t.Fatalf("渲染 wordpress 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("wordpress compose 不是合法 YAML: %v\n%s", err, out)
	}
	for _, want := range []string{
		"image: wordpress:6",
		"image: mariadb:11",
		"container_name: opsbox-wordpress",
		"container_name: opsbox-wordpress-db",
		"127.0.0.1:8080:80",
		"WORDPRESS_DB_HOST: \"wp-db:3306\"",
		"wordpress-html:/var/www/html",
		"wordpress-db:/var/lib/mysql",
		"HTTP_X_FORWARDED_PROTO",
		"$$_SERVER['HTTPS'] = 'on'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("wordpress compose 缺少 %q\n%s", want, out)
		}
	}
}

func TestLskyProRender(t *testing.T) {
	p, err := Get("lskypro")
	if err != nil {
		t.Fatalf("找不到 lskypro 包: %v", err)
	}
	if p.Container != "opsbox-lskypro" || p.Port != 7791 || p.Health.Type != "http" {
		t.Fatalf("lskypro 元数据错误: %+v", p)
	}
	params, err := p.ResolveParams(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if params["db_password"] == "" || params["admin_password"] == "" {
		t.Fatal("db_password/admin_password 应自动生成")
	}
	if params["admin_email"] != "admin@example.com" {
		t.Errorf("admin_email 默认值错误: %q", params["admin_email"])
	}
	if _, err := p.ResolveParams(map[string]string{"admin_email": "not-an-email"}); err == nil {
		t.Error("非法 admin_email 应校验失败")
	}
	out, err := p.Render(RenderCtx{Domain: "img.example.com", Port: 7791, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: params})
	if err != nil {
		t.Fatalf("渲染 lskypro 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("lskypro compose 不是合法 YAML: %v\n%s", err, out)
	}
	for _, want := range []string{
		"image: dko0/lsky-pro:2.1",
		"image: mysql:8.0",
		"container_name: opsbox-lskypro",
		"container_name: opsbox-lskypro-db",
		"127.0.0.1:7791:80",
		"lsky-data:/var/www/html",
		"lsky-db:/var/lib/mysql",
		`MYSQL_ROOT_PASSWORD: "` + params["db_password"] + `"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lskypro compose 缺少 %q\n%s", want, out)
		}
	}
	joined := strings.Join(p.Post, "\n")
	for _, want := range []string{"lsky:install", "key:generate", "is_adminer", "configs->url"} {
		if !strings.Contains(joined, want) {
			t.Errorf("lskypro post 缺少 %q", want)
		}
	}
	out2, err := p.Render(RenderCtx{Domain: "", Port: 7792, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"db_password": "pw", "data_dir": "/mnt/data/lsky"}})
	if err != nil {
		t.Fatalf("渲染 lskypro(data_dir) 失败: %v", err)
	}
	if !strings.Contains(out2, "\"/mnt/data/lsky/html:/var/www/html\"") || !strings.Contains(out2, "\"/mnt/data/lsky/mysql:/var/lib/mysql\"") {
		t.Errorf("lskypro data_dir 未正确挂载:\n%s", out2)
	}
}

func TestSVNRender(t *testing.T) {
	p, err := Get("svn")
	if err != nil {
		t.Fatalf("找不到 svn 包: %v", err)
	}
	if p.NeedsDomain || p.Container != "opsbox-svn" || p.Port != 8080 || p.Health.Type != "http" || p.Health.Path != "/" {
		t.Fatalf("svn 元数据错误: %+v", p)
	}
	params, err := p.ResolveParams(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if params["svn_user"] != "svn" {
		t.Errorf("svn_user 默认值错误: %q", params["svn_user"])
	}
	if params["svn_password"] == "" {
		t.Error("svn_password 应自动生成")
	}
	if _, err := p.ResolveParams(map[string]string{"svn_user": "bad user!"}); err == nil {
		t.Error("非法 svn_user 应校验失败")
	}
	out, err := p.Render(RenderCtx{Domain: "", Port: 8080, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: params})
	if err != nil {
		t.Fatalf("渲染 svn 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("svn compose 不是合法 YAML: %v\n%s", err, out)
	}
	for _, want := range []string{
		"image: obslib/subversion:httpd_svn-1.14-1",
		"container_name: opsbox-svn",
		"\"8080:80\"",
		"svn-data:/var/svn",
		"SVNParentPath /var/svn/repos",
		"exec /usr/local/httpd/bin/httpd -DFOREGROUND",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("svn compose 缺少 %q\n%s", want, out)
		}
	}
	joined := strings.Join(p.Post, "\n")
	for _, want := range []string{"svnadmin create /var/svn/repos/repo", "htpasswd -b -c", "ufw allow"} {
		if !strings.Contains(joined, want) {
			t.Errorf("svn post 缺少 %q", want)
		}
	}
	if !strings.Contains(joined, `{{ .P "svn_password" }}`) {
		t.Error("svn post 缺少默认用户密码模板")
	}
	out2, err := p.Render(RenderCtx{Domain: "", Port: 8081, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"svn_password": "pw123456", "data_dir": "/mnt/data/svn"}})
	if err != nil {
		t.Fatalf("渲染 svn(data_dir) 失败: %v", err)
	}
	if !strings.Contains(out2, "\"/mnt/data/svn:/var/svn\"") || !strings.Contains(out2, "\"8081:80\"") {
		t.Errorf("svn data_dir/ports 未正确渲染:\n%s", out2)
	}
}

func Test3xUIRender(t *testing.T) {
	p, err := Get("3x-ui")
	if err != nil {
		t.Fatalf("找不到 3x-ui 包: %v", err)
	}
	if p.NeedsDomain || !p.OptionalDomain || !p.PublicPort || p.Port != 2053 || p.Container != "opsbox-3x-ui" || p.Health.Type != "http" || p.Health.Path != "/" || p.Health.TLSParam != "" {
		t.Fatalf("3x-ui 元数据错误: %+v", p)
	}
	for _, pr := range p.Params {
		if pr.Key == "panel_https" {
			t.Fatalf("3x-ui 不应再有 panel_https 参数")
		}
	}
	out, err := p.Render(RenderCtx{Port: 2053, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"panel_user": "admin", "panel_password": "pw12345678"}})
	if err != nil {
		t.Fatalf("渲染 3x-ui 失败: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("3x-ui compose 不是合法 YAML: %v\n%s", err, out)
	}
	if joined := strings.Join(p.Post, "\n"); !strings.Contains(joined, "ufw allow {{ .Port }}/tcp") {
		t.Errorf("3x-ui post 缺少防火墙放行命令: %s", joined)
	}
	for _, want := range []string{
		"image: 'ghcr.io/mhsanaei/3x-ui:v3.13.0'",
		"container_name: 'opsbox-3x-ui'",
		"network_mode: host",
		"NET_ADMIN",
		"-port 2053 -listenIP 0.0.0.0 -webBasePath /",
		"-username 'admin' -password 'pw12345678'",
		"exec /app/DockerEntrypoint.sh",
		"3xui-data:/etc/x-ui",
		"/app/x-ui cert -reset",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("3x-ui compose 缺少 %q\n%s", want, out)
		}
	}
	for _, bad := range []string{"openssl req", "-webCert", "panel_https", "3xui-cert"} {
		if strings.Contains(out, bad) {
			t.Errorf("3x-ui compose 不应包含 %q\n%s", bad, out)
		}
	}
	out2, err := p.Render(RenderCtx{Port: 2054, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"panel_user": "root", "panel_password": "pw12345678", "data_dir": "/mnt/data/3x-ui"}})
	if err != nil {
		t.Fatalf("渲染 3x-ui(data_dir) 失败: %v", err)
	}
	if !strings.Contains(out2, "\"/mnt/data/3x-ui:/etc/x-ui\"") || !strings.Contains(out2, "-port 2054") {
		t.Errorf("3x-ui data_dir/port 未正确渲染:\n%s", out2)
	}
	out3, err := p.Render(RenderCtx{Domain: "panel.example.com", Port: 2053, Host: "203.0.113.10", Container: p.Container, Image: p.Image, Params: map[string]string{"panel_user": "admin", "panel_password": "pw12345678"}})
	if err != nil {
		t.Fatalf("渲染 3x-ui(domain) 失败: %v", err)
	}
	if !strings.Contains(out3, "-port 2053 -listenIP 127.0.0.1 -webBasePath /") {
		t.Errorf("填域名时应只监听 127.0.0.1（由 Caddy 反代）:\n%s", out3)
	}
	if strings.Contains(out3, "listenIP 0.0.0.0") {
		t.Errorf("填域名时不应监听 0.0.0.0:\n%s", out3)
	}
}
