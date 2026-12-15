package packages

import (
	"fmt"
	"regexp"
	"strings"
)

// VPNUser 是 L2TP/IPsec 的一个拨号账号（username/password 会写入容器环境变量）。
type VPNUser struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

var vpnUsernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,31}$`)

const MaxVPNUsers = 20

// ParseVPNUsers 从部署参数还原账号列表：vpn_user/vpn_password 为主账号，add_users 每行「用户名 密码」为附加账号。
func ParseVPNUsers(params map[string]string) []VPNUser {
	var users []VPNUser
	if u := strings.TrimSpace(params["vpn_user"]); u != "" {
		users = append(users, VPNUser{Username: u, Password: params["vpn_password"]})
	}
	for _, line := range strings.Split(params["add_users"], "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		users = append(users, VPNUser{Username: f[0], Password: f[1]})
	}
	return users
}

// BuildVPNUsers 把账号列表写回参数：第一个作为主账号，其余写入 add_users。
func BuildVPNUsers(users []VPNUser) map[string]string {
	out := map[string]string{"vpn_user": "", "vpn_password": "", "add_users": ""}
	if len(users) == 0 {
		return out
	}
	out["vpn_user"] = users[0].Username
	out["vpn_password"] = users[0].Password
	var lines []string
	for _, u := range users[1:] {
		lines = append(lines, u.Username+" "+u.Password)
	}
	out["add_users"] = strings.Join(lines, "\n")
	return out
}

// ValidateVPNUsers 校验账号列表：至少 1 个、最多 20 个、用户名不重复、密码不含镜像禁止的字符。
func ValidateVPNUsers(users []VPNUser) error {
	if len(users) == 0 {
		return fmt.Errorf("至少需要保留一个 VPN 用户")
	}
	if len(users) > MaxVPNUsers {
		return fmt.Errorf("最多添加 %d 个 VPN 用户", MaxVPNUsers)
	}
	seen := map[string]bool{}
	for i := range users {
		u := &users[i]
		u.Username = strings.TrimSpace(u.Username)
		u.Password = strings.TrimSpace(u.Password)
		if !vpnUsernameRe.MatchString(u.Username) {
			return fmt.Errorf("用户名「%s」不合法：只能包含字母、数字、下划线、点和短横线", u.Username)
		}
		if seen[u.Username] {
			return fmt.Errorf("用户名「%s」重复", u.Username)
		}
		seen[u.Username] = true
		if len(u.Password) < 6 || len(u.Password) > 64 {
			return fmt.Errorf("用户「%s」的密码长度需为 6-64 位", u.Username)
		}
		for _, r := range u.Password {
			if r < 33 || r > 126 || r == '\'' || r == '"' || r == '\\' {
				return fmt.Errorf("用户「%s」的密码不能包含空格、引号或反斜杠", u.Username)
			}
		}
	}
	return nil
}

// NormalizeVPNUsers 合并 trim 后的用户名与密码。
func NormalizeVPNUsers(users []VPNUser) {
	for i := range users {
		users[i].Username = strings.TrimSpace(users[i].Username)
		users[i].Password = strings.TrimSpace(users[i].Password)
	}
}
