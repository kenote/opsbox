package deploy

import (
	"strings"
	"testing"
)

func TestValidateDir(t *testing.T) {
	ok := []string{"/opt/apps/gitea", "/home/ops/app", "/opt/opsbox/apps/custom"}
	for _, d := range ok {
		if err := ValidateDir(d); err != nil {
			t.Fatalf("expected ok for %q, got %v", d, err)
		}
	}
	bad := []string{"", "relative/path", "/", "/etc/app", "/usr/local/app", "/root/x", "/opt/opsbox/edge/x", "/opt/opsbox/backups/a"}
	for _, d := range bad {
		if err := ValidateDir(d); err == nil {
			t.Fatalf("expected error for %q", d)
		}
	}
}

func TestDockerHubMirrorRefs(t *testing.T) {
	refs := dockerHubMirrorRefs("caddy:2.8")
	if len(refs) != len(dockerHubMirrors) {
		t.Fatalf("expected %d refs, got %v", len(dockerHubMirrors), refs)
	}
	for _, r := range refs {
		if !strings.HasSuffix(r, "/library/caddy:2.8") {
			t.Errorf("unexpected mirror ref %q", r)
		}
	}
	if got := dockerHubMirrorRefs("gitea/gitea:1.22.3"); got != nil {
		t.Errorf("namespaced image should not be rewritten, got %v", got)
	}
	if got := dockerHubMirrorRefs("caddy"); len(got) == 0 || !strings.HasSuffix(got[0], "/library/caddy:latest") {
		t.Errorf("latest tag not handled: %v", got)
	}
}
