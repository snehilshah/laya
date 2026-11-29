package appdir

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestDirUsesUserConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME override is Linux-only")
	}
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	got, err := Path("arl.json")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "laya", "arl.json"); got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}

func TestGetenvPrefix(t *testing.T) {
	t.Setenv("LAYA_ARL", "abc")
	if got := Getenv("ARL"); got != "abc" {
		t.Fatalf("Getenv = %q, want %q", got, "abc")
	}
}
