package archive

import (
	"path/filepath"
	"testing"
)

func TestArchive_AddHasReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.tsv")

	a, err := Open(path)
	if err != nil {
		t.Fatalf("open empty: %v", err)
	}
	if a.Has("abc") {
		t.Fatal("empty archive should not have entries")
	}

	if err := a.Add("abc", "Artist", "Song", "/tmp/song.ogg"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if !a.Has("abc") {
		t.Fatal("archive missing entry after Add")
	}

	// Reload from disk
	b, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if !b.Has("abc") {
		t.Fatal("entry not persisted to disk")
	}
	if b.Has("xyz") {
		t.Fatal("unknown entry shouldn't match")
	}
}

func TestArchive_OpenMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.tsv")
	a, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if a.Has("anything") {
		t.Fatal("missing file should yield empty archive, not match")
	}
}
