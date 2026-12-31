package deploy

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// SVNUser 是 SVN 仓库的用户名与密码（返回给前端时密码不展示）。
type SVNUser struct {
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
}

var (
	svnRepoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	svnUserRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	svnPassRe = regexp.MustCompile(`^[A-Za-z0-9._-]{6,64}$`)
)

func (d *Deployer) svnClient(ctx context.Context, depID, passphrase string) (*store.Deployment, *store.Host, *ssh.Client, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, nil, nil, errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "svn") {
		return nil, nil, nil, errors.New("该应用不是 SVN 服务器")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return nil, nil, nil, errors.New("主机不存在")
	}
	target, err := sshx.TargetFromHost(ctx, d.Store, host, passphrase)
	if err != nil {
		return nil, nil, nil, err
	}
	target.OnHostKey = func(fp string) error {
		host.HostKeyFP = fp
		return d.Store.SaveHost(context.Background(), host)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("SSH 连接失败：%s", friendly(err))
	}
	return dep, host, client, nil
}

// SVNRepos 列出所有仓库。
func (d *Deployer) SVNRepos(ctx context.Context, depID, passphrase string) ([]string, error) {
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return d.svnReposOn(client)
}

func (d *Deployer) svnReposOn(client *ssh.Client) ([]string, error) {
	out, err := sshx.Run(client, `docker exec opsbox-svn sh -c 'for d in /var/svn/repos/*/; do [ -f "$d/format" ] && basename "$d"; done'`)
	if err != nil {
		return nil, fmt.Errorf("读取仓库列表失败：%s", friendly(err))
	}
	repos := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || name == "conf" || !svnRepoRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		repos = append(repos, name)
	}
	sort.Strings(repos)
	return repos, nil
}

// SVNUsers 读取全局 .htpasswd 里的用户列表（密码仅以哈希保存，不返回）。
func (d *Deployer) SVNUsers(ctx context.Context, depID, repo, passphrase string) ([]SVNUser, error) {
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	out, err := sshx.Run(client, `docker exec opsbox-svn cat /var/svn/repos/conf/.htpasswd`)
	if err != nil {
		return nil, fmt.Errorf("读取 SVN 用户失败：%s", friendly(err))
	}
	return parseSVNHtpasswd(out), nil
}

func parseSVNHtpasswd(content string) []SVNUser {
	users := []SVNUser{}
	seen := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || !svnUserRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		users = append(users, SVNUser{Username: name})
	}
	return users
}

// svnHash 生成 Apache mod_authn_file 支持的 {SHA} 密码哈希。
func svnHash(pw string) string {
	sum := sha1.Sum([]byte(pw))
	return "{SHA}" + base64.StdEncoding.EncodeToString(sum[:])
}

// SaveSVNUsers 覆盖写入全局 htpasswd；密码留空的已有用户保持原密码。
func (d *Deployer) SaveSVNUsers(ctx context.Context, depID, repo string, users []SVNUser, passphrase string) error {
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	old := map[string]string{}
	if out, err := sshx.Run(client, `docker exec opsbox-svn cat /var/svn/repos/conf/.htpasswd`); err == nil {
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if name, hash, ok := strings.Cut(line, ":"); ok {
				old[strings.TrimSpace(name)] = strings.TrimSpace(hash)
			}
		}
	}
	seen := map[string]bool{}
	clean := make([]SVNUser, 0, len(users))
	for _, u := range users {
		name := strings.TrimSpace(u.Username)
		if name == "" {
			continue
		}
		if !svnUserRe.MatchString(name) {
			return fmt.Errorf("用户名 %q 不合法（字母/数字/下划线/点/短横线，最长 32 位）", name)
		}
		if seen[name] {
			return fmt.Errorf("用户名 %q 重复", name)
		}
		seen[name] = true
		pw := strings.TrimSpace(u.Password)
		if pw == "" {
			if old[name] == "" {
				return fmt.Errorf("用户 %q 需要设置密码", name)
			}
			clean = append(clean, SVNUser{Username: name, Password: "KEEP"})
			continue
		}
		if !svnPassRe.MatchString(pw) {
			return fmt.Errorf("用户 %q 的密码需为 6-64 位字母/数字/._-", name)
		}
		clean = append(clean, SVNUser{Username: name, Password: svnHash(pw)})
	}
	if len(clean) == 0 {
		return errors.New("至少保留一个 SVN 用户（禁止匿名访问）")
	}
	var b strings.Builder
	for _, u := range clean {
		hash := u.Password
		if hash == "KEEP" {
			hash = old[u.Username]
		}
		b.WriteString(u.Username + ":" + hash + "\n")
	}
	cmd := `docker exec -i opsbox-svn sh -c 'cat > /var/svn/repos/conf/.htpasswd && chmod 644 /var/svn/repos/conf/.htpasswd && chown 33:33 /var/svn/repos/conf/.htpasswd' <<'OPSBOX_SVN_EOF'
` + b.String() + `OPSBOX_SVN_EOF`
	if _, err := sshx.Run(client, cmd); err != nil {
		return fmt.Errorf("写入 SVN 用户失败：%s", friendly(err))
	}
	return nil
}

// CreateSVNRepo 新建仓库（所有仓库共享全局用户，无需复制用户配置）。
func (d *Deployer) CreateSVNRepo(ctx context.Context, depID, name, from, passphrase string) error {
	if name == "conf" {
		return errors.New("conf 是保留名称，请换一个仓库名")
	}
	if !svnRepoRe.MatchString(name) {
		return errors.New("仓库名不合法（字母/数字开头，可含 . _ -，最长 64 位）")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	exists, err := sshx.Run(client, `docker exec opsbox-svn test -f /var/svn/repos/`+name+`/format && echo yes || echo no`)
	if err != nil {
		return fmt.Errorf("检查仓库失败：%s", friendly(err))
	}
	if strings.TrimSpace(exists) == "yes" {
		return fmt.Errorf("仓库 %q 已存在", name)
	}
	cmd := `docker exec opsbox-svn sh -c '/usr/local/subversion/bin/svnadmin create /var/svn/repos/` + name + ` && chown -R 33:33 /var/svn/repos'`
	if _, err := sshx.Run(client, cmd); err != nil {
		return fmt.Errorf("创建仓库失败：%s", friendly(err))
	}
	return nil
}

// DeleteSVNRepo 删除仓库（不可恢复），默认仓库 repo 也允许删除；用户为全局账号不受影响。
func (d *Deployer) DeleteSVNRepo(ctx context.Context, depID, name, passphrase string) error {
	if name == "conf" {
		return errors.New("不能删除 conf 保留目录")
	}
	if !svnRepoRe.MatchString(name) {
		return errors.New("仓库名不合法")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	if _, err := sshx.Run(client, `docker exec opsbox-svn rm -rf /var/svn/repos/`+name); err != nil {
		return fmt.Errorf("删除仓库失败：%s", friendly(err))
	}
	return nil
}
