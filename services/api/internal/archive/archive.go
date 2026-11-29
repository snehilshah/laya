// Package archive remembers downloaded track IDs so reruns skip them.
package archive

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Archive struct {
	path string

	mu  sync.RWMutex
	ids map[string]struct{}
}

func Open(path string) (*Archive, error) {
	a := &Archive{path: path, ids: map[string]struct{}{}}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return a, nil
		}
		return nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.SplitN(scanner.Text(), "\t", 2)
		if id := strings.TrimSpace(fields[0]); id != "" {
			a.ids[id] = struct{}{}
		}
	}
	return a, scanner.Err()
}

func (a *Archive) Has(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	_, ok := a.ids[id]
	return ok
}

func (a *Archive) Add(id, artist, name, filename string) error {
	a.mu.Lock()
	a.ids[id] = struct{}{}
	a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\t%s\t%s\n",
		id, time.Now().UTC().Format(time.RFC3339), artist, name, filename)
	return err
}
