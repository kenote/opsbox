package deploy

import (
	"github.com/kenote/opsbox/internal/store"
	"strings"
	"testing"
)

func TestValidateDir(t *testing.T) {
	ok := []string{"/opt/apps/gitea", "/home/ops/app", "/opt/opsbox/apps/custom"}
	for _, d := range ok {
		if err := ValidateDir(d); err != nil {
			t.Fatalf("expected ok for %q, got %v", d, err)
		}
	}
	bad := []string{"", "relative/path", "/", "/etc/app", "/usr/local/app", "/root/x", "/opt/opsbox/edge/x", "/opt/opsbox/backups/a"}
	for _, d := range bad {
		if err := ValidateDir(d); err == nil {
			t.Fatalf("expected error for %q", d)
		}
	}
}

func TestDockerHubMirrorRefs(t *testing.T) {
	refs := dockerHubMirrorRefs("caddy:2.8")
	if len(refs) != len(dockerHubMirrors) {
		t.Fatalf("expected %d refs, got %v", len(dockerHubMirrors), refs)
	}
	for _, r := range refs {
		if !strings.HasSuffix(r, "/library/caddy:2.8") {
			t.Errorf("unexpected mirror ref %q", r)
		}
	}
	if got := dockerHubMirrorRefs("gitea/gitea:1.22.3"); got != nil {
		t.Errorf("namespaced image should not be rewritten, got %v", got)
	}
	if got := dockerHubMirrorRefs("caddy"); len(got) == 0 || !strings.HasSuffix(got[0], "/library/caddy:latest") {
		t.Errorf("latest tag not handled: %v", got)
	}
}

func TestPkgMatches(t *testing.T) {
	if !PkgMatches("svn", "svn") || !PkgMatches("project:svn", "svn") {
		t.Fatal("native / project records should match the package name")
	}
	if PkgMatches("project:gitea", "svn") || PkgMatches("svn2", "svn") {
		t.Fatal("unrelated packages must not match")
	}
}

func TestRecoverProjectParams(t *testing.T) {
	dep := &store.Deployment{
		Pkg:  "project:l2tp",
		Meta: `{"project":"L2TP","compose":"services:\n  vpn:\n    image: hwdsl2/ipsec-vpn-server\n    environment:\n      VPN_IPSEC_PSK: psk-1\n      VPN_USER: vpnuser\n      VPN_PASSWORD: pass123\n      VPN_L2TP_NET: 10.9.0.0/24\n      VPN_ADDL_USERS: alice bob\n      VPN_ADDL_PASSWORDS: pw1 pw2\n"}`,
	}
	p := recoverProjectParams(dep)
	if p["ipsec_psk"] != "psk-1" || p["l2tp_net"] != "10.9.0.0/24" || p["add_users"] != "alice pw1\nbob pw2" {
		t.Fatalf("unexpected l2tp recovery: %#v", p)
	}
	ftp := &store.Deployment{
		Pkg:  "project:ftp",
		Meta: `{"compose":"services:\n  ftp:\n    image: delfer/alpine-ftp-server\n    environment:\n      USERS: u1|p1\n      MIN_PORT: '30000'\n      MAX_PORT: '30009'\n    volumes:\n      - /mnt/data/ftp:/ftp\n"}`,
	}
	q := recoverProjectParams(ftp)
	if q["ftp_users"] != "u1|p1" || q["data_dir"] != "/mnt/data/ftp" || q["pasv_min"] != "30000" {
		t.Fatalf("unexpected ftp recovery: %#v", q)
	}
	if r := recoverProjectParams(&store.Deployment{Pkg: "project:gitea"}); len(r) != 0 {
		t.Fatalf("unrelated project should recover nothing: %#v", r)
	}
}

func TestRecoverProjectParamsMore(t *testing.T) {
	cases := []struct {
		pkg  string
		meta string
		want map[string]string
	}{
		{"project:wireguard", `{"compose":"services:\n  wg:\n    image: ghcr.io/wg-easy/wg-easy:13\n    environment:\n      WG_HOST: '1.2.3.4'\n      PASSWORD: 'pw'\n      WG_PORT: '51820'\n    volumes:\n      - /mnt/data/wg:/etc/wireguard\n"}`, map[string]string{"wg_host": "1.2.3.4", "admin_password": "pw", "wg_port": "51820", "data_dir": "/mnt/data/wg"}},
		{"project:wordpress", `{"compose":"services:\n  wp:\n    image: wordpress:6\n    environment:\n      WORDPRESS_DB_PASSWORD: 'dbpw'\n    volumes:\n      - wp-html:/var/www/html\n"}`, map[string]string{"db_password": "dbpw"}},
		{"project:gitea", `{"compose":"services:\n  gitea:\n    image: gitea/gitea:1.22.3\n    environment:\n      GITEA__server__SSH_PORT: '2222'\n      GITEA__security__SECRET_KEY: 'sk'\n    volumes:\n      - /mnt/data/gitea:/data\n"}`, map[string]string{"ssh_port": "2222", "secret_key": "sk", "data_dir": "/mnt/data/gitea"}},
		{"project:mail", `{"compose":"services:\n  smtp:\n    image: ghcr.io/mailu/postfix:2.0.38\n    environment:\n      DOMAIN: mail.example.com\n      INITIAL_ADMIN_PW: admpw\n      RELAYHOST: '[smtp.example.com]:587'\n      RELAYUSER: ru\n      RELAYPASSWORD: rp\n    volumes:\n      - /mnt/data/mail/mail:/mail\n"}`, map[string]string{"mail_domain": "mail.example.com", "admin_password": "admpw", "relay_host": "smtp.example.com", "relay_port": "587", "relay_user": "ru", "relay_password": "rp", "data_dir": "/mnt/data/mail"}},
		{"project:shiqu", `{"compose":"services:\n  shiqu:\n    image: ghcr.io/kenote/shiqu-api:1\n    environment:\n      SHIQ_ADMIN_EMAIL: a@b.c\n      SHIQ_ADMIN_PASSWORD: pw\n      DATABASE_URL: 'postgres://shiqu:dbpass@postgres:5432/shiqu'\n"}`, map[string]string{"admin_email": "a@b.c", "admin_password": "pw", "postgres_password": "dbpass"}},
		{"project:lskypro", `{"compose":"services:\n  lskypro-db:\n    image: mysql:8.0\n    environment:\n      MYSQL_ROOT_PASSWORD: rootpw\n  lskypro:\n    image: dko0/lsky-pro:2.1\n    volumes:\n      - /mnt/data/lsky/html:/var/www/html\n"}`, map[string]string{"db_password": "rootpw", "data_dir": "/mnt/data/lsky"}},
	}
	for _, c := range cases {
		got := recoverProjectParams(&store.Deployment{Pkg: c.pkg, Meta: c.meta})
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: param %s = %q, want %q (all: %v)", c.pkg, k, got[k], v, got)
			}
		}
	}
}
