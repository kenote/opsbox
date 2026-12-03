package deploy

import "testing"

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
