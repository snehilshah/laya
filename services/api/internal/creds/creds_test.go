package creds

import (
	"path/filepath"
	"testing"
)

func TestSaveLoadWipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "creds.json")

	in := &Stored{
		Username: "alice",
		Data:     []byte{1, 2, 3, 4},
		DeviceID: "abcdef0123456789abcdef0123456789abcdef01",
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("save: %v", err)
	}

	out, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if out == nil {
		t.Fatal("load returned nil after save")
	}
	if out.Username != in.Username || string(out.Data) != string(in.Data) || out.DeviceID != in.DeviceID {
		t.Errorf("round-trip mismatch: got %+v want %+v", out, in)
	}

	if err := Wipe(path); err != nil {
		t.Fatalf("wipe: %v", err)
	}
	out2, err := Load(path)
	if err != nil {
		t.Fatalf("load after wipe: %v", err)
	}
	if out2 != nil {
		t.Errorf("expected nil after wipe, got %+v", out2)
	}
}

func TestLoadMissing(t *testing.T) {
	out, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("load missing: %v", err)
	}
	if out != nil {
		t.Errorf("expected nil for missing file, got %+v", out)
	}
}

func TestWipeMissingIsNoop(t *testing.T) {
	if err := Wipe(filepath.Join(t.TempDir(), "nope.json")); err != nil {
		t.Errorf("wipe of missing file should be noop, got %v", err)
	}
}
