package deploy

import (
	"context"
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
	if dep.Pkg != "svn" {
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
	out, err := sshx.Run(client, `docker exec opsbox-svn sh -c 'for d in /var/opt/svn/*/; do [ -f "$d/conf/svnserve.conf" ] && basename "$d"; done'`)
	if err != nil {
		return nil, fmt.Errorf("读取仓库列表失败：%s", friendly(err))
	}
	repos := []string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || !svnRepoRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		repos = append(repos, name)
	}
	sort.Strings(repos)
	return repos, nil
}

// SVNUsers 读取指定仓库配置里的用户列表（密码仅内部使用）。
func (d *Deployer) SVNUsers(ctx context.Context, depID, repo, passphrase string) ([]SVNUser, error) {
	if repo == "" {
		repo = "repo"
	}
	if !svnRepoRe.MatchString(repo) {
		return nil, errors.New("仓库名不合法")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	out, err := sshx.Run(client, `docker exec opsbox-svn cat /var/opt/svn/`+repo+`/conf/passwd`)
	if err != nil {
		return nil, fmt.Errorf("读取 SVN 用户失败：%s", friendly(err))
	}
	return parseSVNPasswd(out), nil
}

func parseSVNPasswd(passwd string) []SVNUser {
	users := []SVNUser{}
	seen := map[string]bool{}
	for _, line := range strings.Split(passwd, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		name := strings.TrimSpace(k)
		if name == "" || !svnUserRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		users = append(users, SVNUser{Username: name, Password: strings.TrimSpace(v)})
	}
	return users
}

func svnPasswdContent(users []SVNUser) string {
	var b strings.Builder
	b.WriteString("[users]\n")
	for _, u := range users {
		b.WriteString(u.Username + " = " + u.Password + "\n")
	}
	return b.String()
}

// SaveSVNUsers 覆盖写入仓库的 passwd 文件；密码留空的已有用户保持原密码。
func (d *Deployer) SaveSVNUsers(ctx context.Context, depID, repo string, users []SVNUser, passphrase string) error {
	if repo == "" {
		repo = "repo"
	}
	if !svnRepoRe.MatchString(repo) {
		return errors.New("仓库名不合法")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	out, err := sshx.Run(client, `docker exec opsbox-svn cat /var/opt/svn/`+repo+`/conf/passwd`)
	if err != nil {
		return fmt.Errorf("读取现有 SVN 用户失败：%s", friendly(err))
	}
	old := map[string]string{}
	for _, u := range parseSVNPasswd(out) {
		old[u.Username] = u.Password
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
			pw = old[name]
			if pw == "" {
				return fmt.Errorf("用户 %q 需要设置密码", name)
			}
		}
		if !svnPassRe.MatchString(pw) {
			return fmt.Errorf("用户 %q 的密码需为 6-64 位字母/数字/._-", name)
		}
		clean = append(clean, SVNUser{Username: name, Password: pw})
	}
	if len(clean) == 0 {
		return errors.New("至少保留一个 SVN 用户（禁止匿名访问）")
	}
	content := svnPasswdContent(clean)
	cmd := `docker exec -i opsbox-svn sh -c 'cat > /var/opt/svn/` + repo + `/conf/passwd' <<'OPSBOX_SVN_EOF'
` + content + `OPSBOX_SVN_EOF`
	if _, err := sshx.Run(client, cmd); err != nil {
		return fmt.Errorf("写入 SVN 用户失败：%s", friendly(err))
	}
	return nil
}

// CreateSVNRepo 新建仓库并套用标准配置（禁止匿名、密码认证），用户复制自 from 仓库（默认 repo）。
func (d *Deployer) CreateSVNRepo(ctx context.Context, depID, name, from, passphrase string) error {
	if !svnRepoRe.MatchString(name) {
		return errors.New("仓库名不合法（字母/数字开头，可含 . _ -，最长 64 位）")
	}
	if from == "" {
		from = "repo"
	}
	if !svnRepoRe.MatchString(from) {
		return errors.New("来源仓库不合法")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	exists, err := sshx.Run(client, `docker exec opsbox-svn test -d /var/opt/svn/`+name+` && echo yes || echo no`)
	if err != nil {
		return fmt.Errorf("检查仓库失败：%s", friendly(err))
	}
	if strings.TrimSpace(exists) == "yes" {
		return fmt.Errorf("仓库 %q 已存在", name)
	}
	cmd := `docker exec opsbox-svn sh -c 'svnadmin create /var/opt/svn/` + name + ` && cd /var/opt/svn/` + name + `/conf && sed -i -E "s/^#? ?anon-access = .*/anon-access = none/; s/^#? ?auth-access = .*/auth-access = write/; s/^#? ?password-db = .*/password-db = passwd/; s/^#? ?realm = .*/realm = OpsBox SVN/" svnserve.conf'`
	if _, err := sshx.Run(client, cmd); err != nil {
		return fmt.Errorf("创建仓库失败：%s", friendly(err))
	}
	passwd, err := sshx.Run(client, `docker exec opsbox-svn cat /var/opt/svn/`+from+`/conf/passwd`)
	if err == nil && strings.Contains(passwd, "[users]") {
		copyCmd := `docker exec -i opsbox-svn sh -c 'cat > /var/opt/svn/` + name + `/conf/passwd' <<'OPSBOX_SVN_EOF'
` + passwd + `OPSBOX_SVN_EOF`
		if _, err := sshx.Run(client, copyCmd); err != nil {
			return fmt.Errorf("复制用户配置失败：%s", friendly(err))
		}
	}
	return nil
}

// DeleteSVNRepo 删除仓库（不可恢复），默认仓库 repo 也允许删除。
func (d *Deployer) DeleteSVNRepo(ctx context.Context, depID, name, passphrase string) error {
	if !svnRepoRe.MatchString(name) {
		return errors.New("仓库名不合法")
	}
	if name == "." || name == ".." {
		return errors.New("仓库名不合法")
	}
	_, _, client, err := d.svnClient(ctx, depID, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	if _, err := sshx.Run(client, `docker exec opsbox-svn rm -rf /var/opt/svn/`+name); err != nil {
		return fmt.Errorf("删除仓库失败：%s", friendly(err))
	}
	return nil
}
