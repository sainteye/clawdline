package cuadriver

import "testing"

func TestDarwinPermissionsPreflight(t *testing.T) {
	status := PlatformStatus()
	if status.Platform != "darwin" || status.SessionKind != "macos" || !status.Supported ||
		!status.Permissions.CheckedOnly || status.Permissions.Prompted {
		t.Fatalf("unexpected permission status: %+v", status)
	}
	t.Logf("non-prompting current-process preflight: %+v", status.Permissions)
}
