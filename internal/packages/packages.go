// Package packages 定义内置应用包：清单（manifest.yaml）+ Compose 模板（compose.yaml.tmpl）。
package packages

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"text/template"

	"gopkg.in/yaml.v3"
)

//go:embed builtin/*/manifest.yaml builtin/*/compose.yaml.tmpl builtin/*/files
var builtin embed.FS

type Param struct {
	Key      string        `yaml:"key" json:"key"`
	Label    string        `yaml:"label" json:"label"`
	Default  string        `yaml:"default" json:"default,omitempty"`
	Required bool          `yaml:"required" json:"required,omitempty"`
	Secret   bool          `yaml:"secret" json:"secret,omitempty"`
	Generate bool          `yaml:"generate" json:"generate,omitempty"`
	Hidden   bool          `yaml:"hidden" json:"hidden,omitempty"`
	Pattern  string        `yaml:"pattern" json:"pattern,omitempty"` // 校验用正则（可选）
	Help     string        `yaml:"help" json:"help,omitempty"`
	Options  []ParamOption `yaml:"options" json:"options,omitempty"` // 下拉选项（非空时前端渲染为 select）
}

type ParamOption struct {
	Value string `yaml:"value" json:"value"`
	Label string `yaml:"label" json:"label"`
}

type Health struct {
	Type           string `yaml:"type" json:"type"` // container | http
	Path           string `yaml:"path" json:"path,omitempty"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds,omitempty"` // 默认 150，范围 30-900
	DomainHost     bool   `yaml:"domain_host" json:"domain_host,omitempty"`         // 用部署域名作 Host 头做健康检查（应用校验 Origin/Host 时需要）
	TLSParam       string `yaml:"tls_param" json:"tls_param,omitempty"`             // 该部署参数为 true 时健康检查走 https（忽略自签证书）
}

type Manifest struct {
	Name           string   `yaml:"name" json:"name"`
	Dir            string   `yaml:"dir" json:"dir,omitempty"` // 默认部署目录名（缺省=name）
	Title          string   `yaml:"title" json:"title"`
	Version        string   `yaml:"version" json:"version"`
	Category       string   `yaml:"category" json:"category"`
	Description    string   `yaml:"description" json:"description"`
	Image          string   `yaml:"image" json:"image"`
	Container      string   `yaml:"container" json:"container"`
	Port           int      `yaml:"port" json:"port"`
	NeedsDomain    bool     `yaml:"needs_domain" json:"needsDomain"`
	OptionalDomain bool     `yaml:"optional_domain" json:"optionalDomain"`
	PublicPort     bool     `yaml:"public_port" json:"publicPort,omitempty"` // 不走域名，直接 IP:端口 访问
	MemoryMB       int      `yaml:"memory_mb" json:"memoryMb"`
	Params         []Param  `yaml:"params" json:"params"`
	Health         Health   `yaml:"health" json:"health"`
	ClientURL      string   `yaml:"client_url" json:"clientUrl"`
	OpenApp        *bool    `yaml:"open_app" json:"openApp,omitempty"`
	DataOwner      string   `yaml:"data_owner" json:"dataOwner,omitempty"`
	Registry       string   `yaml:"registry" json:"registry,omitempty"`
	Post           []string `yaml:"post" json:"-"`
	CaddyCert      bool     `yaml:"caddy_cert" json:"caddyCert,omitempty"` // 需要 Caddy 先签发证书，启动后等待证书并重启容器
}

type Package struct {
	Manifest
	Compose      string            `json:"-"`
	Files        map[string][]byte `json:"-"` // 随包附带的文件，部署时写入应用目录（如 seccomp.json）
	ManifestYAML string            `json:"manifestYaml"`
	Source       string            `json:"source"` // builtin | custom
}

// DefaultDirName 返回应用默认部署目录名（manifest.dir 或 name）。
func (p *Package) DefaultDirName() string {
	if p.Dir != "" {
		return p.Dir
	}
	return p.Name
}

var (
	once   sync.Once
	allPkg []*Package
	allErr error

	customDirMu sync.RWMutex
	customDir   string
)

// SetCustomDir 指定用户自定义应用包目录（可为空）。
func SetCustomDir(dir string) {
	customDirMu.Lock()
	customDir = dir
	customDirMu.Unlock()
}

func getCustomDir() string {
	customDirMu.RLock()
	defer customDirMu.RUnlock()
	return customDir
}

// All 返回内置包 + 自定义包（同名时自定义覆盖内置）。
func All() ([]*Package, error) {
	base, err := builtinAll()
	if err != nil {
		return nil, err
	}
	out := make([]*Package, len(base))
	copy(out, base)
	custom, _ := LoadDir(getCustomDir())
	idx := map[string]int{}
	for i, p := range out {
		idx[p.Name] = i
	}
	for _, p := range custom {
		if i, ok := idx[p.Name]; ok {
			out[i] = p
		} else {
			idx[p.Name] = len(out)
			out = append(out, p)
		}
	}
	return out, nil
}

// LoadDir 读取目录下的自定义应用包（每个子目录需含 manifest.yaml 与 compose.yaml.tmpl）。
func LoadDir(root string) ([]*Package, error) {
	if root == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*Package
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		mb, err := os.ReadFile(filepath.Join(dir, "manifest.yaml"))
		if err != nil {
			continue
		}
		cb, err := os.ReadFile(filepath.Join(dir, "compose.yaml.tmpl"))
		if err != nil {
			continue
		}
		p, err := ParsePackage(e.Name(), mb, cb)
		if err != nil {
			continue
		}
		p.Source = "custom"
		out = append(out, p)
	}
	return out, nil
}

// ParsePackage 校验并解析一份应用包。
func ParsePackage(dirName string, manifest, composeTmpl []byte) (*Package, error) {
	var m Manifest
	if err := yaml.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("解析 manifest: %w", err)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	if dirName != "" && m.Name != dirName {
		return nil, fmt.Errorf("manifest 的 name %q 与目录名 %q 不一致", m.Name, dirName)
	}
	if !strings.Contains(string(composeTmpl), "services") {
		return nil, fmt.Errorf("compose 模板缺少 services 段")
	}
	if _, err := template.New("x").Option("missingkey=error").Parse(string(composeTmpl)); err != nil {
		return nil, fmt.Errorf("compose 模板语法错误: %w", err)
	}
	return &Package{Manifest: m, Compose: string(composeTmpl), ManifestYAML: string(manifest), Source: "builtin"}, nil
}

// Raw 返回应用包的原始 manifest 与 compose 模板。
func Raw(name string) (manifest, composeTmpl []byte, source string, err error) {
	dir := filepath.Join(getCustomDir(), name)
	mb, e1 := os.ReadFile(filepath.Join(dir, "manifest.yaml"))
	cb, e2 := os.ReadFile(filepath.Join(dir, "compose.yaml.tmpl"))
	if e1 == nil && e2 == nil {
		return mb, cb, "custom", nil
	}
	mb, e1 = builtin.ReadFile(path.Join("builtin", name, "manifest.yaml"))
	cb, e2 = builtin.ReadFile(path.Join("builtin", name, "compose.yaml.tmpl"))
	if e1 != nil || e2 != nil {
		return nil, nil, "", fmt.Errorf("应用包 %q 不存在", name)
	}
	return mb, cb, "builtin", nil
}

// RemoveCustom 删除自定义应用包目录。
func RemoveCustom(name string) error {
	dir := filepath.Join(getCustomDir(), name)
	if _, err := os.Stat(dir); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// BuiltinAll 解析并缓存内置包。
func builtinAll() ([]*Package, error) {
	once.Do(func() {
		entries, err := fs.ReadDir(builtin, "builtin")
		if err != nil {
			allErr = err
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := path.Join("builtin", e.Name())
			mb, err := builtin.ReadFile(path.Join(dir, "manifest.yaml"))
			if err != nil {
				allErr = fmt.Errorf("读取 %s 清单: %w", e.Name(), err)
				return
			}
			var m Manifest
			if err := yaml.Unmarshal(mb, &m); err != nil {
				allErr = fmt.Errorf("解析 %s 清单: %w", e.Name(), err)
				return
			}
			if err := m.validate(); err != nil {
				allErr = fmt.Errorf("%s 清单无效: %w", e.Name(), err)
				return
			}
			cb, err := builtin.ReadFile(path.Join(dir, "compose.yaml.tmpl"))
			if err != nil {
				allErr = fmt.Errorf("读取 %s 模板: %w", e.Name(), err)
				return
			}
			files, ferr := readPkgFiles(dir)
			if ferr != nil {
				allErr = fmt.Errorf("读取 %s 附带文件: %w", e.Name(), ferr)
				return
			}
			allPkg = append(allPkg, &Package{Manifest: m, Compose: string(cb), Files: files, ManifestYAML: string(mb), Source: "builtin"})
		}
	})
	return allPkg, allErr
}

// readPkgFiles 读取 builtin/<name>/files/ 下的随包文件（相对路径 → 内容）。
func readPkgFiles(dir string) (map[string][]byte, error) {
	root := path.Join(dir, "files")
	if _, err := fs.Stat(builtin, root); err != nil {
		return nil, nil
	}
	out := map[string][]byte{}
	err := fs.WalkDir(builtin, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := builtin.ReadFile(p)
		if err != nil {
			return err
		}
		out[strings.TrimPrefix(p, root+"/")] = b
		return nil
	})
	return out, err
}

func (m Manifest) validate() error {
	if m.Name == "" || m.Title == "" || m.Version == "" {
		return fmt.Errorf("name/title/version 必填")
	}
	if m.Port < 0 || m.Port > 65535 {
		return fmt.Errorf("port 越界")
	}
	seen := map[string]bool{}
	for _, p := range m.Params {
		if p.Key == "" || p.Label == "" {
			return fmt.Errorf("参数 key/label 必填")
		}
		if seen[p.Key] {
			return fmt.Errorf("参数 key %q 重复", p.Key)
		}
		seen[p.Key] = true
	}
	if m.Health.Type == "http" && m.Health.Path == "" {
		return fmt.Errorf("http 健康检查需要 path")
	}
	return nil
}

func Get(name string) (*Package, error) {
	list, err := All()
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.Name == name {
			return p, nil
		}
	}
	return nil, fmt.Errorf("应用包 %q 不存在", name)
}

// Defaults 返回参数默认值；generate 的参数生成新值（secret 用随机密码）。
func (m Manifest) Defaults() map[string]string {
	out := map[string]string{}
	for _, p := range m.Params {
		if p.Default != "" {
			out[p.Key] = p.Default
		}
		if p.Generate {
			if p.Secret {
				out[p.Key] = RandomPassword(18)
			} else if out[p.Key] == "" {
				out[p.Key] = "opsbox-" + hex.EncodeToString(randBytes(3))
			}
		}
	}
	return out
}

func RandomPassword(n int) string {
	return base64.RawURLEncoding.EncodeToString(randBytes(n))[:n]
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// RenderCtx 是模板渲染上下文，模板中用 {{ .Domain }}、{{ .Port }}、{{ .P "key" }}。
type RenderCtx struct {
	Domain    string
	Port      int
	Host      string
	Image     string
	Container string
	Params    map[string]string
}

// P 返回参数值；$ 会被 compose 当成变量插值，这里转义成字面量。
func (c RenderCtx) P(key string) string {
	return strings.ReplaceAll(c.Params[key], "$", "$$")
}

// addIP 对 IPv4 做偏移（超出 255 时按 32 位加法进位）。
func addIP(ip net.IP, n int) net.IP {
	v4 := ip.To4()
	if v4 == nil {
		return ip
	}
	x := uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3])
	x += uint32(n)
	return net.IPv4(byte(x>>24), byte(x>>16), byte(x>>8), byte(x))
}

// L2TPLocal 返回 L2TP 服务端地址：优先用手动填写值，否则取网段的第一个可用地址。
func (c RenderCtx) L2TPLocal() string {
	if v := strings.TrimSpace(c.Params["l2tp_local"]); v != "" {
		return v
	}
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(c.Params["l2tp_net"]))
	if err != nil {
		return ""
	}
	return addIP(ipnet.IP, 1).String()
}

// L2TPPool 返回 L2TP 客户端地址池：优先用手动填写值，否则取网段内 .10-.250。
func (c RenderCtx) L2TPPool() string {
	if v := strings.TrimSpace(c.Params["l2tp_pool"]); v != "" {
		return v
	}
	_, ipnet, err := net.ParseCIDR(strings.TrimSpace(c.Params["l2tp_net"]))
	if err != nil {
		return ""
	}
	return addIP(ipnet.IP, 10).String() + "-" + addIP(ipnet.IP, 250).String()
}

// extraVPNUsers 解析 add_users 参数（每行「用户名 密码」）。
func (c RenderCtx) extraVPNUsers() [][2]string {
	var out [][2]string
	for _, line := range strings.Split(c.Params["add_users"], "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		user := strings.ReplaceAll(f[0], "$", "$$")
		pass := strings.ReplaceAll(strings.Join(f[1:], ""), "$", "$$")
		out = append(out, [2]string{user, pass})
	}
	return out
}

// AddUsers 返回 VPN_ADDL_USERS 的值（空格分隔）。
func (c RenderCtx) AddUsers() string {
	var users []string
	for _, u := range c.extraVPNUsers() {
		users = append(users, u[0])
	}
	return strings.Join(users, " ")
}

// AddPasswords 返回 VPN_ADDL_PASSWORDS 的值（空格分隔）。
func (c RenderCtx) AddPasswords() string {
	var passes []string
	for _, u := range c.extraVPNUsers() {
		passes = append(passes, u[1])
	}
	return strings.Join(passes, " ")
}

// Render 渲染 Compose 模板。
func (p *Package) Render(c RenderCtx) (string, error) {
	t, err := template.New(p.Name).Option("missingkey=error").Parse(p.Compose)
	if err != nil {
		return "", fmt.Errorf("解析模板失败: %w", err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, c); err != nil {
		return "", fmt.Errorf("渲染模板失败: %w", err)
	}
	return b.String(), nil
}

// ResolveParams 合并默认值与用户输入，并校验必填项。
func (p *Package) ResolveParams(in map[string]string) (map[string]string, error) {
	out := p.Defaults()
	for k, v := range in {
		if v != "" {
			out[k] = v
		}
	}
	for _, prm := range p.Params {
		if prm.Required && strings.TrimSpace(out[prm.Key]) == "" {
			return nil, fmt.Errorf("参数「%s」必填", prm.Label)
		}
	}
	for _, prm := range p.Params {
		if prm.Pattern == "" {
			continue
		}
		re, err := regexp.Compile(prm.Pattern)
		if err != nil {
			continue
		}
		if v := strings.TrimSpace(out[prm.Key]); v != "" && !re.MatchString(v) {
			return nil, fmt.Errorf("参数「%s」格式不正确", prm.Label)
		}
	}
	return out, nil
}
