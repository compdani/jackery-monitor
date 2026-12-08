package ota

import (
	"path/filepath"
	"testing"
)

func TestValidIDAndAssetPaths(t *testing.T) {
	for id, want := range map[string]bool{"0123456789abcdef": true, "0123456789ABCDEF": false, "../../etc": false, "": false} {
		if ValidID(id) != want {
			t.Fatalf("ValidID(%q) != %v", id, want)
		}
	}
	root := t.TempDir()
	for _, bad := range []string{"", "../x", "a/../../x", "/etc/passwd", `..\x`} {
		if _, err := resolveAsset(root, bad); err == nil {
			t.Fatalf("resolveAsset accepted %q", bad)
		}
	}
	got, err := resolveAsset(root, "assets/1f2e")
	if err != nil || got != filepath.Join(root, "assets", "1f2e") {
		t.Fatalf("resolveAsset good path: %q %v", got, err)
	}
}

func TestSanitizeRuntimeVersion(t *testing.T) {
	if got := sanitizeRuntimeVersion(" 0.3.0;rm -rf "); got != "0.3.0rm-rf" {
		t.Fatalf("sanitize %q", got)
	}
}

func TestManagerListEmptyDir(t *testing.T) {
	m := &Manager{Dir: filepath.Join(t.TempDir(), "missing")}
	items, err := m.List()
	if err != nil || len(items) != 0 {
		t.Fatalf("list %v %v", items, err)
	}
}
