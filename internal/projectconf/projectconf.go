// Package projectconf 维护 VPS 上唯一的 Compose 项目登记表
// /opt/opsbox/apps/project.json（部署、接管、同步共用一个文件）。
package projectconf

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
)

// Path 是 project.json 在 VPS 上的固定位置。
const Path = "/opt/opsbox/apps/project.json"

// Entry 是 project.json 里的一个项目。
type Entry struct {
	Project    string `json:"project"`
	Port       int    `json:"port,omitempty"`
	Version    string `json:"version,omitempty"`
	Domain     string `json:"domain,omitempty"`
	ConfigFile string `json:"configFile"`
	SourceDir  string `json:"sourceDir"`
	Compose    string `json:"compose"`
	SHA256     string `json:"sha256"`
	SyncedAt   int64  `json:"syncedAt"`
}

// Registry 是 project.json 的根结构。
type Registry struct {
	Version   int              `json:"version"`
	UpdatedAt int64            `json:"updatedAt"`
	Projects  map[string]Entry `json:"projects"`
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Load 读取 project.json；文件不存在时返回空注册表。
func Load(c *ssh.Client) (*Registry, error) {
	out := sshx.RunSoft(c, "cat "+Path+" 2>/dev/null")
	reg := &Registry{Version: 1, Projects: map[string]Entry{}}
	if strings.TrimSpace(out) == "" {
		return reg, nil
	}
	if err := json.Unmarshal([]byte(out), reg); err != nil {
		return nil, fmt.Errorf("解析 %s 失败：%v", Path, err)
	}
	if reg.Projects == nil {
		reg.Projects = map[string]Entry{}
	}
	return reg, nil
}

// Save 写回 project.json（0600）。
func Save(c *ssh.Client, reg *Registry) error {
	reg.Version = 1
	reg.UpdatedAt = time.Now().Unix()
	b, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	enc := base64.StdEncoding.EncodeToString(b)
	cmd := fmt.Sprintf("mkdir -p /opt/opsbox/apps && printf %%s %s | base64 -d > %s && chmod 600 %s",
		quote(enc), Path, Path)
	if _, err := sshx.Run(c, cmd); err != nil {
		return fmt.Errorf("写入 %s 失败：%v", Path, err)
	}
	return nil
}

// Upsert 写入/更新一个项目条目；name 是项目键（内置应用用包名）。
func Upsert(c *ssh.Client, name string, e Entry) error {
	if name == "" || strings.TrimSpace(e.ConfigFile) == "" {
		return fmt.Errorf("项目名和 compose 路径不能为空")
	}
	if strings.TrimSpace(e.Compose) == "" {
		return fmt.Errorf("compose 内容为空")
	}
	if e.SourceDir == "" {
		e.SourceDir = path.Dir(e.ConfigFile)
	}
	if e.Project == "" {
		e.Project = name
	}
	sum := sha256.Sum256([]byte(e.Compose))
	e.SHA256 = hex.EncodeToString(sum[:])
	e.SyncedAt = time.Now().Unix()
	reg, err := Load(c)
	if err != nil {
		return err
	}
	reg.Projects[name] = e
	return Save(c, reg)
}

// Remove 从登记表删除一个项目（卸载时调用）。
func Remove(c *ssh.Client, name string) error {
	reg, err := Load(c)
	if err != nil {
		return err
	}
	if _, ok := reg.Projects[name]; !ok {
		return nil
	}
	delete(reg.Projects, name)
	return Save(c, reg)
}
