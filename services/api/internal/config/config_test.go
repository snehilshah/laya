package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad_MissingReturnsZero(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yml"))
	if err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if c == nil || c.Output != "" || c.Format != "" {
		t.Errorf("expected zero Config, got %+v", c)
	}
}

func TestLoad_Parses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	body := []byte(`
output: /tmp/music
format: mp3
bitrate: 192
real_time: true
lyrics: false
skip_existing: true
skip_archive: false
client_id: abc
log_level: debug
`)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.Output != "/tmp/music" || c.Format != "mp3" || c.Bitrate != 192 {
		t.Errorf("scalars wrong: %+v", c)
	}
	if !Bool(c.RealTime, false) || Bool(c.Lyrics, true) {
		t.Errorf("bools wrong: %+v", c)
	}
	if c.ClientID != "abc" || c.LogLevel != "debug" {
		t.Errorf("strings wrong: %+v", c)
	}
}

func TestBool_Fallback(t *testing.T) {
	if Bool(nil, true) != true {
		t.Error("nil should return fallback")
	}
	v := false
	if Bool(&v, true) != false {
		t.Error("non-nil should return its value, not fallback")
	}
}

func TestWriteExample(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := WriteExample(path); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file not created: %v", err)
	}
	// Should refuse to overwrite.
	if err := WriteExample(path); err == nil {
		t.Error("expected error when overwriting existing file")
	}
}
