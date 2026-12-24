package deploy

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kenote/opsbox/internal/sshx"
	"github.com/kenote/opsbox/internal/task"
)

// dockerHubMirrors 是 Docker Hub 官方镜像不可达时的兜底镜像源（仅用于 library/ 下的官方镜像）。
var dockerHubMirrors = []string{
	"docker.1ms.run",
	"docker.m.daocloud.io",
	"docker.xuanyuan.me",
	"hub.rat.dev",
}

// dockerHubMirrorRefs 把 caddy:2.8 这类 Docker Hub 官方镜像改写为各镜像源地址。
// 非官方镜像（带命名空间/私有仓库）不做改写，返回 nil。
func dockerHubMirrorRefs(image string) []string {
	image = strings.TrimSpace(image)
	if image == "" || strings.Contains(image, "/") {
		return nil
	}
	name, tag := image, "latest"
	if i := strings.LastIndex(image, ":"); i > 0 {
		name, tag = image[:i], image[i+1:]
	}
	refs := make([]string, 0, len(dockerHubMirrors))
	for _, host := range dockerHubMirrors {
		refs = append(refs, host+"/library/"+name+":"+tag)
	}
	return refs
}

// pullImageWithFallback 拉取镜像：先直连 Docker Hub，失败后依次尝试镜像源，成功后 tag 回原镜像名。
// 已有本机镜像时直接返回，避免离线环境被网络问题阻断。
func pullImageWithFallback(c *ssh.Client, image string, t *task.Task) error {
	image = strings.TrimSpace(image)
	if image == "" {
		return fmt.Errorf("镜像名为空")
	}
	if imageExists(c, image) {
		return nil
	}
	var errs []string
	tryPull := func(ref string, timeout time.Duration, tagBack bool) bool {
		t.Logf("拉取镜像 %s …（超时 %d 秒）", ref, int(timeout.Seconds()))
		cmd := fmt.Sprintf("timeout %d docker pull %s 2>&1", int(timeout.Seconds()), shellQuote(ref))
		out, err := sshx.Run(c, cmd)
		if err != nil {
			last := lastNonEmptyLine(out)
			if last != "" {
				t.Logf("  失败：%s", last)
				errs = append(errs, ref+": "+last)
			} else {
				t.Logf("  失败：%v", err)
				errs = append(errs, ref+": "+err.Error())
			}
			return false
		}
		if tagBack && ref != image {
			if _, err := sshx.Run(c, fmt.Sprintf("docker tag %s %s", shellQuote(ref), shellQuote(image))); err != nil {
				t.Logf("  镜像源拉取成功但 tag 回 %s 失败：%v", image, err)
				errs = append(errs, ref+": docker tag 失败")
				return false
			}
		}
		return true
	}

	if tryPull(image, 180*time.Second, false) {
		return nil
	}
	for _, ref := range dockerHubMirrorRefs(image) {
		t.Logf("直连 Docker Hub 失败，尝试镜像源 %s …", ref)
		if tryPull(ref, 120*time.Second, true) {
			t.Logf("已通过镜像源拉取 %s，并标记为 %s", ref, image)
			return nil
		}
	}
	return fmt.Errorf("拉取镜像 %s 失败（Docker Hub 网络不可达，镜像源也均失败）：%s", image, strings.Join(errs, "；"))
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}
