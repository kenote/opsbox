package api

import (
	"encoding/base64"
	"fmt"
	"html"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

const browseTemplateHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Name}}</title>
<style>
body{font:14px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,"PingFang SC","Microsoft YaHei",sans-serif;color:#1f2937;background:#f6f8fb;margin:0;padding:28px}
h1{font-size:18px;margin:0 0 14px}
.box{background:#fff;border:1px solid #e5e9f0;border-radius:12px;overflow:hidden;box-shadow:0 2px 8px rgba(15,23,42,.05)}
table{width:100%;border-collapse:collapse}
th,td{text-align:left;padding:9px 16px;border-bottom:1px solid #eef1f6;font-size:13px}
th{background:#f9fbfd;color:#6b7280;font-weight:600}
tr:last-child td{border-bottom:0}
.top{font-size:13px;margin:0 0 12px}
h1.path{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:15px;color:#334155}
a{color:#2563eb;text-decoration:none}
a:hover{text-decoration:underline}
</style>
</head>
<body>
{{if ne .Path "/"}}<div class="top"><a href="..">← 上一级</a></div>{{end}}
<h1 class="path">{{if eq .Path "/"}}__ROOT__{{else}}__ROOT__{{.Path}}{{end}}</h1>
<div class="box"><table>
<thead><tr><th>名称</th></tr></thead>
<tbody>
{{range .Items}}
<tr><td>{{if .IsDir}}<a href="{{.URL}}">{{.Name}}</a>{{else}}<a href="{{.URL}}" target="_blank" rel="noopener">{{.Name}}</a>{{end}}</td></tr>
{{end}}
</tbody></table></div>
</body>
</html>
`

// writeBrowseTemplate 把自定义目录列表模板写到边缘网关目录，容器以只读方式挂载 /etc/caddy/edge。
func writeBrowseTemplate(cl *ssh.Client, root, key string) error {
	root = strings.TrimSuffix(strings.TrimSpace(root), "/")
	page := strings.ReplaceAll(browseTemplateHTML, "__ROOT__", html.EscapeString(root))
	enc := base64.StdEncoding.EncodeToString([]byte(page))
	cmd := fmt.Sprintf("mkdir -p /opt/opsbox/edge && echo %s | base64 -d > /opt/opsbox/edge/browse-%s.html && chmod 644 /opt/opsbox/edge/browse-%s.html", enc, key, key)
	_, err := sshx.Run(cl, cmd)
	return err
}
