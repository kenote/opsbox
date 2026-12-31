package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/kenote/opsbox/internal/packages"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
)

// FTPUsers 返回某个 FTP 服务部署的登录用户列表（密码不返回）。
func (d *Deployer) FTPUsers(ctx context.Context, depID string) ([]packages.FTPUser, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "ftp") {
		return nil, errors.New("该应用不是 FTP 服务")
	}
	params, err := d.decryptParams(dep)
	if err != nil {
		return nil, err
	}
	users := packages.FTPUsersFromParams(params)
	packages.NormalizeFTPUsers(users)
	return users, nil
}

// SyncFTPUsers 把用户列表写进 compose 的 USERS 并重建容器。
func (d *Deployer) SyncFTPUsers(ctx context.Context, depID string, users []packages.FTPUser, passphrase string) error {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "ftp") {
		return errors.New("该应用不是 FTP 服务")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return errors.New("主机不存在")
	}
	pkg, err := packages.Get("ftp")
	if err != nil {
		return err
	}
	packages.NormalizeFTPUsers(users)
	if err := packages.ValidateFTPUsers(users); err != nil {
		return err
	}
	params, err := d.decryptParams(dep)
	if err != nil {
		return err
	}
	params["ftp_users"] = packages.BuildFTPUsers(users)
	compose, err := pkg.Render(packages.RenderCtx{
		Domain: dep.Domain, Port: dep.Port, Host: host.IP,
		Image: pkg.Image, Container: pkg.Container, Params: params,
	})
	if err != nil {
		return err
	}

	target, err := sshx.TargetFromHost(ctx, d.Store, host, passphrase)
	if err != nil {
		return err
	}
	target.OnHostKey = func(fp string) error {
		host.HostKeyFP = fp
		return d.Store.SaveHost(context.Background(), host)
	}
	client, _, err := sshx.Dial(target)
	if err != nil {
		return fmt.Errorf("SSH 连接失败：%s", friendly(err))
	}
	defer client.Close()

	if err := writeRemote(client, path.Join(dep.Dir, "compose.yaml"), compose, "600"); err != nil {
		return err
	}
	out, err := sshx.Run(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans 2>&1", shellQuote(dep.Dir)))
	if err != nil {
		return fmt.Errorf("重建容器失败：%s", strings.TrimSpace(out))
	}
	container := pkg.Container
	if container == "" {
		container = "opsbox-" + pkg.Name
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		st := strings.TrimSpace(sshx.RunSoft(client, fmt.Sprintf("docker inspect -f '{{.State.Status}}' %q 2>/dev/null", container)))
		if st == "running" {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("容器未在 60 秒内恢复运行（当前状态：%s）", st)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}

	raw, _ := json.Marshal(params)
	enc, err := d.Store.Encrypt(string(raw))
	if err != nil {
		return err
	}
	dep.ParamsEnc = enc
	if err := d.Store.UpdateDeployment(ctx, dep); err != nil {
		return fmt.Errorf("保存用户失败：%w", err)
	}
	return nil
}

func (d *Deployer) decryptParams(dep *store.Deployment) (map[string]string, error) {
	if len(dep.ParamsEnc) == 0 {
		return recoverProjectParams(dep), nil
	}
	plain, err := d.Store.Decrypt(dep.ParamsEnc)
	if err != nil {
		return nil, errors.New("部署参数读取失败")
	}
	params := map[string]string{}
	if strings.TrimSpace(plain) != "" {
		if err := json.Unmarshal([]byte(plain), &params); err != nil {
			return nil, errors.New("部署参数解析失败")
		}
	}
	if len(params) == 0 {
		if r := recoverProjectParams(dep); len(r) > 0 {
			return r, nil
		}
	}
	return params, nil
}
