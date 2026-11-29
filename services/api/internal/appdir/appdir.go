// Package appdir centralises Laya's on-disk identity: the per-user
// config directory name and environment variable prefix.
package appdir

import (
	"os"
	"path/filepath"
)

// Name is the directory name under os.UserConfigDir.
const Name = "laya"

// DisplayName is the human-facing product name, also used as the
// default music folder name.
const DisplayName = "Laya"

// Dir returns <user-config-dir>/laya. It does not create it.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, Name), nil
}

// Path joins elems onto Dir().
func Path(elems ...string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{dir}, elems...)...), nil
}

// Getenv reads LAYA_<key>.
func Getenv(key string) string {
	return os.Getenv("LAYA_" + key)
}
