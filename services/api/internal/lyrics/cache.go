package lyrics

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Cache is an LRU disk cache for lyrics. Eviction by least-recent-use
// when entry count exceeds Max. One JSON file per entry plus an
// index.json tracking order + metadata.
type Cache struct {
	Dir string
	Max int

	mu    sync.Mutex
	index cacheIndex
}

type cacheIndex struct {
	Order   []string              `json:"order"` // MRU first
	Entries map[string]cacheEntry `json:"entries"`
}

type cacheEntry struct {
	File      string    `json:"file"`
	FetchedAt time.Time `json:"fetched_at"`
}

func NewCache(dir string, max int) (*Cache, error) {
	if max <= 0 {
		max = 1000
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	c := &Cache{Dir: dir, Max: max}
	if err := c.load(); err != nil {
		return nil, err
	}
	return c, nil
}

// Key returns a stable cache key for a Query. Uses metadata, not the
// service-specific Spotify ID, so the same track found via different
// services shares a cache entry.
func Key(q Query) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d",
		strings.ToLower(q.Title),
		strings.ToLower(q.Artist),
		strings.ToLower(q.Album),
		q.DurationSec,
	)
	return hex.EncodeToString(h.Sum(nil))
}

// Get returns the cached Lyrics for key or (nil, false). On hit, the
// key is moved to MRU position.
func (c *Cache) Get(key string) (*Lyrics, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.index.Entries[key]
	if !ok {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(c.Dir, e.File))
	if err != nil {
		// Stale index entry — drop it.
		c.removeLocked(key)
		c.persistLocked()
		return nil, false
	}
	var lyr Lyrics
	if err := json.Unmarshal(b, &lyr); err != nil {
		c.removeLocked(key)
		c.persistLocked()
		return nil, false
	}
	c.touchLocked(key)
	c.persistLocked()
	return &lyr, true
}

// Put writes lyr under key, evicting LRU entries to stay within Max.
func (c *Cache) Put(key string, lyr *Lyrics) error {
	if lyr == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.index.Entries[key]; exists {
		c.touchLocked(key)
	} else {
		c.index.Entries[key] = cacheEntry{
			File:      key + ".json",
			FetchedAt: time.Now().UTC(),
		}
		c.index.Order = append([]string{key}, c.index.Order...)
	}
	b, err := json.Marshal(lyr)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.Dir, key+".json"), b, 0o644); err != nil {
		return err
	}
	c.evictLocked()
	return c.persistLocked()
}

func (c *Cache) touchLocked(key string) {
	for i, k := range c.index.Order {
		if k == key {
			if i == 0 {
				return
			}
			copy(c.index.Order[1:i+1], c.index.Order[0:i])
			c.index.Order[0] = key
			return
		}
	}
	c.index.Order = append([]string{key}, c.index.Order...)
}

func (c *Cache) removeLocked(key string) {
	for i, k := range c.index.Order {
		if k == key {
			c.index.Order = append(c.index.Order[:i], c.index.Order[i+1:]...)
			break
		}
	}
	if e, ok := c.index.Entries[key]; ok {
		_ = os.Remove(filepath.Join(c.Dir, e.File))
	}
	delete(c.index.Entries, key)
}

func (c *Cache) evictLocked() {
	for len(c.index.Order) > c.Max {
		victim := c.index.Order[len(c.index.Order)-1]
		c.removeLocked(victim)
	}
}

func (c *Cache) load() error {
	c.index = cacheIndex{Entries: map[string]cacheEntry{}}
	b, err := os.ReadFile(filepath.Join(c.Dir, "index.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, &c.index)
}

func (c *Cache) persistLocked() error {
	b, err := json.Marshal(c.index)
	if err != nil {
		return err
	}
	tmp := filepath.Join(c.Dir, "index.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.Dir, "index.json"))
}

// CachedProvider wraps any Provider, storing successful hits.
type CachedProvider struct {
	Inner Provider
	Cache *Cache
}

func (c *CachedProvider) Get(ctx context.Context, q Query) (*Lyrics, error) {
	key := Key(q)
	if lyr, ok := c.Cache.Get(key); ok {
		return lyr, nil
	}
	lyr, err := c.Inner.Get(ctx, q)
	if err != nil {
		return nil, err
	}
	_ = c.Cache.Put(key, lyr)
	return lyr, nil
}
