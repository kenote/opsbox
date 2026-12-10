package api

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	"github.com/kenote/opsbox/internal/sshx"
)

type siteInfo struct {
	Domain string
	Port   int
}

var caddyProxyPortRe = regexp.MustCompile(`reverse_proxy\s+(?:https?://)?127\.0\.0\.1:(\d+)`)

// readSiteInfo 读取 Caddy 站点目录里的 *.caddy，解析「域名 → 反代端口」。
func readSiteInfo(c *ssh.Client, dir string) []siteInfo {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	out := sshx.RunSoft(c, `grep -HE '^[A-Za-z0-9*._-]+[[:space:]]*\{|reverse_proxy[[:space:]]+' `+shellQuoteAdopt(dir)+`/*.caddy 2>/dev/null`)
	byFile := map[string]*siteInfo{}
	var order []string
	for _, line := range strings.Split(out, "\n") {
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		file, rest := line[:i], strings.TrimSpace(line[i+1:])
		s := byFile[file]
		if s == nil {
			s = &siteInfo{}
			byFile[file] = s
			order = append(order, file)
		}
		if m := caddyProxyPortRe.FindStringSubmatch(rest); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				s.Port = n
			}
			continue
		}
		if strings.HasSuffix(rest, "{") && s.Domain == "" {
			fields := strings.Fields(strings.TrimSuffix(rest, "{"))
			if len(fields) > 0 {
				s.Domain = fields[0]
			}
		}
	}
	var out2 []siteInfo
	for _, f := range order {
		if byFile[f].Domain != "" && byFile[f].Port > 0 {
			out2 = append(out2, *byFile[f])
		}
	}
	return out2
}

// composePublishedPort 取 compose 里第一个端口映射的宿主机端口（Caddy 反代用的那个）。
func composePublishedPort(compose string) int {
	var doc struct {
		Services map[string]struct {
			Ports []any `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil {
		return 0
	}
	for _, svc := range doc.Services {
		for _, p := range svc.Ports {
			switch v := p.(type) {
			case int:
				return v
			case string:
				parts := strings.Split(v, ":")
				if len(parts) >= 2 {
					last := strings.TrimSuffix(parts[len(parts)-2], "/tcp")
					last = strings.TrimSuffix(last, "/udp")
					if n, err := strconv.Atoi(last); err == nil && n > 0 && n < 65536 {
						return n
					}
				}
			}
		}
	}
	return 0
}
