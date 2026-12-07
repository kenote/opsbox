package packages

import "testing"

func TestParseBuildFTPUsers(t *testing.T) {
	line := "alice|pass1|/ftp/alice bob|pass2"
	users := ParseFTPUsers(line)
	if len(users) != 2 || users[0].Username != "alice" || users[0].Folder != "/ftp/alice" {
		t.Fatalf("解析错误: %#v", users)
	}
	if users[1].Folder != "/ftp/bob" {
		t.Fatalf("默认目录错误: %#v", users[1])
	}
	if got := BuildFTPUsers(users); got != "alice|pass1|/ftp/alice bob|pass2|/ftp/bob" {
		t.Fatalf("序列化错误: %s", got)
	}
}

func TestValidateFTPUsers(t *testing.T) {
	ok := []FTPUser{{Username: "alice", Password: "secret1", Folder: "/ftp/alice"}}
	if err := ValidateFTPUsers(ok); err != nil {
		t.Fatalf("合法用户被拒: %v", err)
	}
	bad := []FTPUser{
		{Username: "root", Password: "secret1", Folder: "/ftp/root"},
		{Username: "a b", Password: "secret1", Folder: "/ftp/a"},
		{Username: "alice", Password: "123", Folder: "/ftp/alice"},
		{Username: "alice", Password: "secret1", Folder: "/data/alice"},
		{Username: "alice", Password: "sec ret", Folder: "/ftp/alice"},
		{Username: "alice", Password: "secret1", Folder: "/ftp/../etc"},
	}
	for _, u := range bad {
		if err := ValidateFTPUsers([]FTPUser{u}); err == nil {
			t.Errorf("应拒绝非法用户: %#v", u)
		}
	}
	if err := ValidateFTPUsers(nil); err == nil {
		t.Error("空用户列表应报错")
	}
}

func TestFTPUsersFromParams(t *testing.T) {
	u := FTPUsersFromParams(map[string]string{"username": "opsbox", "password": "pw123456"})
	if len(u) != 1 || u[0].Folder != "/ftp/opsbox" {
		t.Fatalf("旧部署回退失败: %#v", u)
	}
	u = FTPUsersFromParams(map[string]string{"ftp_users": "a|p1|/ftp/a b|p2|/ftp/shared"})
	if len(u) != 2 || u[1].Folder != "/ftp/shared" {
		t.Fatalf("解析参数失败: %#v", u)
	}
}
