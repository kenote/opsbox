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
)

// VPNUsers 返回某个 L2TP 部署的拨号用户列表（含密码，供 API 合并旧密码后使用）。
func (d *Deployer) VPNUsers(ctx context.Context, depID string) ([]packages.VPNUser, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "l2tp") {
		return nil, errors.New("该应用不是 L2TP/IPsec VPN")
	}
	params, err := d.decryptParams(dep)
	if err != nil {
		return nil, err
	}
	users := packages.ParseVPNUsers(params)
	packages.NormalizeVPNUsers(users)
	return users, nil
}

// VPNConfig 返回 L2TP 客户端的连接配置（含 PSK 与全部用户密码，配合访问令牌鉴权使用）。
type VPNConfig struct {
	PSK   string             `json:"psk"`
	Users []packages.VPNUser `json:"users"`
	Net   string             `json:"net"`
	Pool  string             `json:"pool"`
	Local string             `json:"local"`
}

// VPNConfig 读取连接配置。
func (d *Deployer) VPNConfig(ctx context.Context, depID string) (*VPNConfig, error) {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return nil, errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "l2tp") {
		return nil, errors.New("该应用不是 L2TP/IPsec VPN")
	}
	params, err := d.decryptParams(dep)
	if err != nil {
		return nil, err
	}
	users := packages.ParseVPNUsers(params)
	packages.NormalizeVPNUsers(users)
	ctx2 := packages.RenderCtx{Params: params}
	return &VPNConfig{
		PSK:   params["ipsec_psk"],
		Users: users,
		Net:   params["l2tp_net"],
		Pool:  ctx2.L2TPPool(),
		Local: ctx2.L2TPLocal(),
	}, nil
}

// SyncVPNUsers 把用户列表写回部署参数，重新渲染 compose 并重建容器使其生效。
func (d *Deployer) SyncVPNUsers(ctx context.Context, depID string, users []packages.VPNUser, passphrase string) error {
	dep, err := d.Store.GetDeployment(ctx, depID)
	if err != nil {
		return errors.New("部署不存在")
	}
	if !PkgMatches(dep.Pkg, "l2tp") {
		return errors.New("该应用不是 L2TP/IPsec VPN")
	}
	host, err := d.Store.GetHost(ctx, dep.HostID)
	if err != nil {
		return errors.New("主机不存在")
	}
	pkg, err := packages.Get("l2tp")
	if err != nil {
		return err
	}
	packages.NormalizeVPNUsers(users)
	if err := packages.ValidateVPNUsers(users); err != nil {
		return err
	}
	params, err := d.decryptParams(dep)
	if err != nil {
		return err
	}
	for k, v := range packages.BuildVPNUsers(users) {
		params[k] = v
	}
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
