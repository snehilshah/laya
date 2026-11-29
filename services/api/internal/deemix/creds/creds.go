// Package creds stores the user's Deezer ARL on disk.
//
// File path: <user-config-dir>/laya/arl.json. Schema:
//
//	{"arl": "<token>"}
//
// Same trust model as the original deemix-gui: the ARL is a long-
// lived session cookie. The user is responsible for guarding it (chmod
// 600 enforced on write).
package creds

import (
	"encoding/json"
	"errors"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"os"
	"path/filepath"
)

type Creds struct {
	ARL string `json:"arl"`
}

// DefaultPath returns <user-config-dir>/laya/arl.json.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, appdir.Name, "arl.json"), nil
}

// Load returns Creds{} (no error) when the file does not exist.
func Load(path string) (*Creds, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Creds{}, nil
		}
		return nil, err
	}
	var c Creds
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func Save(path, arl string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(Creds{ARL: arl})
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func Wipe(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
