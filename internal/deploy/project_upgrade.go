package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/projectconf"
	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/store"
	"github.com/kenote/opsbox/internal/task"
)

var composeImageLineRe = regexp.MustCompile(`(?m)^\s*image:\s*(\S+)\s*$`)

func composeImageCount(compose string) int {
	return len(composeImageLineRe.FindAllStringSubmatch(compose, -1))
}

func imageExists(c *ssh.Client, image string) bool {
	out := sshx.RunSoft(c, fmt.Sprintf("docker image inspect %s >/dev/null 2>&1 && echo HAVE || echo MISSING", shellQuote(image)))
	return strings.Contains(out, "HAVE")
}

// verifyProjectRunning 重建后确认没有容器处于 restarting 状态。
func verifyProjectRunning(c *ssh.Client, dir string, t *task.Task) error {
	time.Sleep(3 * time.Second)
	out := sshx.RunSoft(c, fmt.Sprintf("cd %s && docker compose ps -a --format '{{.State}}'", shellQuote(dir)))
	if strings.Contains(out, "restarting") {
		return errors.New("容器反复重启，升级可能失败")
	}
	return nil
}

func (d *Deployer) upgradeProject(ctx context.Context, dep *store.Deployment, host *store.Host, image, passphrase string, t *task.Task) error {
	client, err := d.connect(host, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	composePath := path.Join(dep.Dir, "compose.yaml")
	cur, err := sshx.Run(client, "cat "+shellQuote(composePath))
	if err != nil {
		return fmt.Errorf("读取当前 compose 失败：%v", err)
	}
	curImage := composeImage(cur)
	image = strings.TrimSpace(image)
	if image != "" {
		if !imageRefRe.MatchString(image) {
			return errors.New("镜像地址不合法，例如 gitea/gitea:1.23.0")
		}
		if composeImageCount(cur) > 1 {
			return errors.New("该项目包含多个镜像，目标镜像请留空，按现有 compose 拉取最新")
		}
		if curImage == image {
			return fmt.Errorf("目标镜像与当前一致（%s），无需升级", image)
		}
	}
	if err := d.Store.AddDeploymentVersion(ctx, &store.DeploymentVersion{
		DeploymentID: dep.ID, Image: curImage, Version: dep.Version, Compose: cur, ParamsEnc: dep.ParamsEnc, Note: "升级前快照",
	}); err != nil {
		return fmt.Errorf("保存快照失败：%v", err)
	}
	t.Logf("已保存升级前快照（%s）", curImage)
	if image != "" {
		if !strings.Contains(replaceFirstImage(cur, image), "image: "+image) {
			return errors.New("升级失败：无法在 compose 中定位镜像行")
		}
		if err := writeRemote(client, composePath, replaceFirstImage(cur, image), "600"); err != nil {
			return err
		}
		t.Logf("升级镜像：%s → %s", curImage, image)
	} else {
		t.Log("按现有 compose 拉取最新镜像")
	}
	t.Log("拉取镜像…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose pull", shellQuote(dep.Dir)), t); err != nil {
		if image != "" && !imageExists(client, image) {
			_ = writeRemote(client, composePath, cur, "600")
			return fmt.Errorf("拉取镜像失败：%v", err)
		}
		t.Logf("拉取失败，使用本机已有镜像：%v", err)
	}
	t.Log("重建容器…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); err != nil {
		return fmt.Errorf("启动失败：%v", err)
	}
	if err := verifyProjectRunning(client, dep.Dir, t); err != nil {
		return err
	}
	nowImage := composeImage(cur)
	if image != "" {
		nowImage = image
	}
	newTag := imageTag(nowImage)
	_ = projectconf.Upsert(client, projectKey(dep), projectconf.Entry{
		Project: dep.PkgTitle, Port: dep.Port, Version: newTag, Domain: dep.Domain,
		ConfigFile: composePath, Compose: mustCompose(composePath, cur, image),
	})
	if err := d.Store.SetDeploymentVersion(ctx, dep.ID, newTag); err != nil {
		return err
	}
	if newTag != "" {
		dep.Version = newTag
	}
	dep.Status = "running"
	dep.LastError = ""
	_ = d.Store.UpdateDeployment(ctx, dep)
	_ = d.Store.PruneDeploymentVersions(ctx, dep.ID, 10)
	t.Log("升级完成")
	return nil
}

func projectKey(dep *store.Deployment) string {
	k := dep.Pkg
	k = strings.TrimPrefix(k, "project:")
	k = strings.TrimPrefix(k, "adopted:")
	return k
}

func mustCompose(composePath, cur, image string) string {
	if image == "" {
		return cur
	}
	return replaceFirstImage(cur, image)
}

func (d *Deployer) rollbackProject(ctx context.Context, dep *store.Deployment, host *store.Host, ver *store.DeploymentVersion, passphrase string, t *task.Task) error {
	client, err := d.connect(host, passphrase)
	if err != nil {
		return err
	}
	defer client.Close()
	composePath := path.Join(dep.Dir, "compose.yaml")
	cur, _ := sshx.Run(client, "cat "+shellQuote(composePath))
	t.Logf("回滚到 %s（%s）", ver.Image, time.Unix(ver.CreatedAt, 0).Format("2006-01-02 15:04"))
	if err := writeRemote(client, composePath, ver.Compose, "600"); err != nil {
		return err
	}
	t.Log("拉取镜像…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose pull", shellQuote(dep.Dir)), t); err != nil {
		t.Logf("拉取失败，继续尝试本机镜像：%v", err)
	}
	t.Log("重建容器…")
	if err := streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t); err != nil {
		return fmt.Errorf("启动失败：%v", err)
	}
	if err := verifyProjectRunning(client, dep.Dir, t); err != nil {
		if strings.TrimSpace(cur) != "" {
			t.Log("回滚失败，恢复回滚前的 compose…")
			if werr := writeRemote(client, composePath, cur, "600"); werr == nil {
				_ = streamCmd(client, fmt.Sprintf("cd %s && docker compose up -d --remove-orphans", shellQuote(dep.Dir)), t)
			}
		}
		return err
	}
	_ = projectconf.Upsert(client, projectKey(dep), projectconf.Entry{
		Project: dep.PkgTitle, Port: dep.Port, Version: ver.Version, Domain: dep.Domain,
		ConfigFile: composePath, Compose: ver.Compose,
	})
	if err := d.Store.SetDeploymentVersion(ctx, dep.ID, ver.Version); err != nil {
		return err
	}
	dep.Version = ver.Version
	dep.Status = "running"
	dep.LastError = ""
	_ = d.Store.UpdateDeployment(ctx, dep)
	t.Log("回滚完成")
	return nil
}
