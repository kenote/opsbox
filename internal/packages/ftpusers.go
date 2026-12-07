package packages

import (
	"fmt"
	"regexp"
	"strings"
)

// FTPUser 是 FTP 服务里的一个登录用户；Folder 是容器内目录（必须位于 /ftp 下才能持久化）。
type FTPUser struct {
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Folder   string `json:"folder"`
}

var ftpUserRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

// DefaultFTPFolder 返回用户的默认目录。
func DefaultFTPFolder(name string) string { return "/ftp/" + name }

// ParseFTPUsers 解析 delfer 的 USERS 串：`user|pass[|folder][|uid][|gid]`，用户之间空格分隔。
func ParseFTPUsers(line string) []FTPUser {
	var out []FTPUser
	for _, item := range strings.Fields(line) {
		parts := strings.Split(item, "|")
		if len(parts) < 2 || parts[0] == "" {
			continue
		}
		u := FTPUser{Username: parts[0], Password: parts[1]}
		if len(parts) >= 3 {
			u.Folder = parts[2]
		}
		if u.Folder == "" {
			u.Folder = DefaultFTPFolder(u.Username)
		}
		out = append(out, u)
	}
	return out
}

// BuildFTPUsers 序列化为 delfer 的 USERS 串。
func BuildFTPUsers(users []FTPUser) string {
	parts := make([]string, 0, len(users))
	for _, u := range users {
		parts = append(parts, u.Username+"|"+u.Password+"|"+u.Folder)
	}
	return strings.Join(parts, " ")
}

// FTPUsersFromParams 从部署参数里还原用户列表（旧部署没有 ftp_users 时用用户名/密码兜底）。
func FTPUsersFromParams(params map[string]string) []FTPUser {
	if line := strings.TrimSpace(params["ftp_users"]); line != "" {
		return ParseFTPUsers(line)
	}
	name := strings.TrimSpace(params["username"])
	pass := params["password"]
	if name == "" || pass == "" {
		return nil
	}
	return []FTPUser{{Username: name, Password: pass, Folder: DefaultFTPFolder(name)}}
}

// NormalizeFTPUsers 补全默认目录。
func NormalizeFTPUsers(users []FTPUser) {
	for i := range users {
		users[i].Username = strings.TrimSpace(users[i].Username)
		users[i].Folder = strings.TrimSpace(users[i].Folder)
		if users[i].Folder == "" {
			users[i].Folder = DefaultFTPFolder(users[i].Username)
		}
	}
}

// ValidateFTPUsers 校验用户列表（用户名、密码、目录）。
func ValidateFTPUsers(users []FTPUser) error {
	if len(users) == 0 {
		return fmt.Errorf("至少保留一个 FTP 用户")
	}
	seen := map[string]bool{}
	for _, u := range users {
		if !ftpUserRe.MatchString(u.Username) {
			return fmt.Errorf("用户名「%s」不合法：字母/数字开头，可含 ._-，最长 32 位", u.Username)
		}
		if u.Username == "root" || u.Username == "alpineftp" {
			return fmt.Errorf("用户名「%s」是系统保留用户，请换一个", u.Username)
		}
		if seen[u.Username] {
			return fmt.Errorf("用户名「%s」重复", u.Username)
		}
		seen[u.Username] = true
		if len(u.Password) < 6 {
			return fmt.Errorf("用户「%s」的密码至少 6 位", u.Username)
		}
		if strings.ContainsAny(u.Password, " |\t\r\n") {
			return fmt.Errorf("用户「%s」的密码不能包含空格或 |", u.Username)
		}
		if !strings.HasPrefix(u.Folder, "/ftp/") || strings.Contains(u.Folder, "..") ||
			strings.ContainsAny(u.Folder, " |\t\r\n") {
			return fmt.Errorf("用户「%s」的目录必须位于 /ftp/ 下，且不能包含空格或 |", u.Username)
		}
	}
	return nil
}
