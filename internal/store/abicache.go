package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	abiCacheConfigKey  = "abi_cache"
	maxABICacheEntries = 1024
	maxABICachePersist = 128
	maxABICacheFileCap = 64 << 20
	maxABIFieldBytes   = 1024
)

// ErrABIFileTooLarge is returned when ABIFileIdentity exceeds the byte cap.
var ErrABIFileTooLarge = errors.New("store: binary artifact exceeds ABI hash cap")

// ABICacheKey identifies a binary artifact by its SHA-256 digest and mtime, plus an optional target tag and verifier version.
type ABICacheKey struct {
	SHA256          string `json:"sha256"`
	MtimeUnixNano   int64  `json:"mtime_unix_nano"`
	Target          string `json:"target,omitempty"`
	VerifierVersion string `json:"verifier_version,omitempty"`
}

// ABIResult is one cached binary compatibility outcome.
type ABIResult struct {
	Key        ABICacheKey `json:"key"`
	Compatible bool        `json:"compatible"`
	Kind       string      `json:"kind,omitempty"`
	Actual     string      `json:"actual,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	CheckedAt  int64       `json:"checked_at,omitempty"`
}

// ABICache is a bounded, concurrency-safe in-memory cache of ABI check results
// that optionally persists a compact snapshot through UpdateConfig.
type ABICache struct {
	mu      sync.RWMutex
	max     int
	entries map[ABICacheKey]ABIResult
	order   []ABICacheKey
}

// NewABICache creates a bounded in-memory ABI result cache.
func NewABICache(maxEntries int) *ABICache {
	if maxEntries <= 0 || maxEntries > maxABICacheEntries {
		maxEntries = maxABICacheEntries
	}
	return &ABICache{
		max:     maxEntries,
		entries: map[ABICacheKey]ABIResult{},
	}
}

// Get returns a cached ABIResult matching key.
func (c *ABICache) Get(key ABICacheKey) (ABIResult, bool) {
	if key.SHA256 == "" {
		return ABIResult{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	res, ok := c.entries[key]
	return res, ok
}

// Put stores res under res.Key, evicting the oldest entry if the cache is full.
func (c *ABICache) Put(res ABIResult) {
	if !validABIResult(res) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(res)
}

func validABIResult(res ABIResult) bool {
	return res.Key.SHA256 != "" &&
		len(res.Key.SHA256) <= maxABIFieldBytes &&
		len(res.Key.Target) <= maxABIFieldBytes &&
		len(res.Key.VerifierVersion) <= maxABIFieldBytes &&
		len(res.Kind) <= maxABIFieldBytes &&
		len(res.Actual) <= maxABIFieldBytes &&
		len(res.Reason) <= maxABIFieldBytes
}

func (c *ABICache) putLocked(res ABIResult) {
	if c.entries == nil {
		c.entries = map[ABICacheKey]ABIResult{}
	}
	if c.max <= 0 {
		c.max = maxABICacheEntries
	}
	if _, exists := c.entries[res.Key]; exists {
		c.entries[res.Key] = res
		return
	}
	for len(c.order) >= c.max && len(c.order) > 0 {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	c.entries[res.Key] = res
	c.order = append(c.order, res.Key)
}

// Delete removes any cached entry for key.
func (c *ABICache) Delete(key ABICacheKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; !ok {
		return
	}
	delete(c.entries, key)
	if idx := slices.Index(c.order, key); idx >= 0 {
		c.order = slices.Delete(c.order, idx, idx+1)
	}
}

// Len returns the number of entries currently cached.
func (c *ABICache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Clear empties the in-memory cache.
func (c *ABICache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
	c.order = nil
}

// Snapshot returns up to limit of the most recently inserted entries.
func (c *ABICache) Snapshot(limit int) []ABIResult {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if limit <= 0 || limit > len(c.order) {
		limit = len(c.order)
	}
	start := len(c.order) - limit
	out := make([]ABIResult, 0, limit)
	for _, k := range c.order[start:] {
		if r, ok := c.entries[k]; ok {
			out = append(out, r)
		}
	}
	return out
}

// LoadConfig populates c from the store config.json's abi_cache entry, if present.
func (c *ABICache) LoadConfig(root string) error {
	cfg, err := ReadConfig(root)
	if err != nil {
		return err
	}
	raw, ok := cfg.extra[abiCacheConfigKey]
	if !ok || len(raw) == 0 {
		return nil
	}
	var items []ABIResult
	if err := json.Unmarshal(raw, &items); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range items {
		if validABIResult(item) {
			c.putLocked(item)
		}
	}
	return nil
}

// SaveConfig persists a bounded snapshot of c through UpdateConfig without adding any new disk writer.
func (c *ABICache) SaveConfig(root string) error {
	items := c.Snapshot(maxABICachePersist)
	raw, err := encodeBoundedABICache(items, maxConfigBytes/2)
	if err != nil {
		return err
	}
	_, err = UpdateConfig(root, func(cfg *Config) {
		if cfg.extra == nil {
			cfg.extra = map[string]json.RawMessage{}
		}
		if len(items) == 0 || bytes.Equal(raw, []byte("[]")) {
			delete(cfg.extra, abiCacheConfigKey)
			return
		}
		cfg.extra[abiCacheConfigKey] = raw
	})
	return err
}

func encodeBoundedABICache(items []ABIResult, budget int) (json.RawMessage, error) {
	for len(items) > 0 {
		b, err := json.Marshal(items)
		if err != nil {
			return nil, err
		}
		if len(b) <= budget {
			return json.RawMessage(b), nil
		}
		if len(items) == 1 {
			break
		}
		items = items[len(items)/2:]
	}
	return json.RawMessage("[]"), nil
}

// ABIFileIdentity opens path safely via regfile.Open and returns its SHA-256 hex digest and mtime.
func ABIFileIdentity(path string, maxBytes int64) (sha256Hex string, mtimeUnixNano int64, err error) {
	if maxBytes <= 0 || maxBytes > maxABICacheFileCap {
		maxBytes = maxABICacheFileCap
	}
	f, err := regfile.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close() //nolint:errcheck // read-only
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if st.Size() > maxBytes {
		return "", 0, fmt.Errorf("%w: %d > %d", ErrABIFileTooLarge, st.Size(), maxBytes)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, fmt.Errorf("%w: %d > %d", ErrABIFileTooLarge, n, maxBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), st.ModTime().UnixNano(), nil
}
