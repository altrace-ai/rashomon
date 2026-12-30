package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestABICache_InMemoryBoundsAndKeying(t *testing.T) {
	c := NewABICache(3)
	k1 := ABICacheKey{SHA256: "aaa", MtimeUnixNano: 100, Target: "t1"}
	k2 := ABICacheKey{SHA256: "bbb", MtimeUnixNano: 200, Target: "t1"}
	k3 := ABICacheKey{SHA256: "ccc", MtimeUnixNano: 300, Target: "t1"}
	k4 := ABICacheKey{SHA256: "ddd", MtimeUnixNano: 400, Target: "t1"}

	c.Put(ABIResult{Key: k1, Compatible: true, Actual: "17"})
	c.Put(ABIResult{Key: k2, Compatible: false, Actual: "21", Reason: "floor 17"})
	c.Put(ABIResult{Key: k3, Compatible: true, Actual: "11"})

	// Mtime or target mismatch must miss
	if _, ok := c.Get(ABICacheKey{SHA256: "aaa", MtimeUnixNano: 101, Target: "t1"}); ok {
		t.Error("expected cache miss on different mtime")
	}
	if _, ok := c.Get(ABICacheKey{SHA256: "aaa", MtimeUnixNano: 100, Target: "t2"}); ok {
		t.Error("expected cache miss on different target")
	}
	if got, ok := c.Get(k2); !ok || got.Compatible || got.Actual != "21" {
		t.Errorf("unexpected Get(k2): (%+v, %v)", got, ok)
	}

	// Inserting 4th entry evicts oldest (k1)
	c.Put(ABIResult{Key: k4, Compatible: true})
	if c.Len() != 3 {
		t.Errorf("Len() = %d, want 3", c.Len())
	}
	if _, ok := c.Get(k1); ok {
		t.Error("expected oldest key k1 to be evicted")
	}

	c.Delete(k3)
	if _, ok := c.Get(k3); ok || c.Len() != 2 {
		t.Errorf("expected k3 deleted, Len()=%d", c.Len())
	}
	c.Clear()
	if c.Len() != 0 {
		t.Errorf("expected empty cache after Clear, Len()=%d", c.Len())
	}
}

func TestABICache_ConcurrentAccess(t *testing.T) {
	c := NewABICache(64)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				k := ABICacheKey{SHA256: string(rune('a' + (i % 26))), MtimeUnixNano: int64(id*100 + i)}
				c.Put(ABIResult{Key: k, Compatible: i%2 == 0})
				_, _ = c.Get(k)
				_ = c.Snapshot(10)
			}
		}(g)
	}
	wg.Wait()
	if c.Len() == 0 || c.Len() > 64 {
		t.Errorf("unexpected Len()=%d", c.Len())
	}
}

func TestABICache_InMemoryOnlyNoConfigPersistence(t *testing.T) {
	root := t.TempDir()
	if _, err := UpdateConfig(root, func(cfg *Config) {
		cfg.SteerUser = SwitchOff
	}); err != nil {
		t.Fatal(err)
	}
	c := NewABICache(16)
	k := ABICacheKey{SHA256: "deadbeef", MtimeUnixNano: 123456789, Target: "2.28"}
	c.Put(ABIResult{Key: k, Compatible: false, Kind: "elf", Actual: "2.34", Reason: "exceeds floor"})
	cfg, err := ReadConfig(root)
	if err != nil || !cfg.SteerOffUser() {
		t.Fatalf("ReadConfig: %+v, %v", cfg, err)
	}
	if _, has := cfg.extra["abi_cache"]; has {
		t.Fatal("unexpected undisclosed abi_cache persistence in config.json")
	}
}

func TestABICache_FileIdentityAndFIFORefusal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "artifact.bin")
	if err := os.WriteFile(p, []byte("hello-abi"), 0o600); err != nil {
		t.Fatal(err)
	}
	h1, m1, err := ABIFileIdentity(p, 1024)
	if err != nil || len(h1) != 64 || m1 == 0 {
		t.Fatalf("ABIFileIdentity: (%q, %d, %v)", h1, m1, err)
	}

	// Touch mtime without changing content
	later := time.Unix(0, m1).Add(5 * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	h2, m2, err := ABIFileIdentity(p, 1024)
	if err != nil || h2 != h1 || m2 == m1 {
		t.Fatalf("after Chtimes: (%q, %d, %v), want same hash and new mtime", h2, m2, err)
	}

	// Exceed byte cap
	if _, _, err := ABIFileIdentity(p, 4); !errors.Is(err, ErrABIFileTooLarge) {
		t.Errorf("over cap got %v, want ErrABIFileTooLarge", err)
	}
}

func TestABICache_OversizedFieldsAndFileIdentity(t *testing.T) {
	c := NewABICache(16)
	huge := string(make([]byte, 40000))
	c.Put(ABIResult{Key: ABICacheKey{SHA256: "x"}, Reason: huge})
	if got, ok := c.Get(ABICacheKey{SHA256: "x"}); !ok || len(got.Reason) > maxABIReasonLen {
		t.Fatalf("expected capped Reason <= %d, got len=%d ok=%v", maxABIReasonLen, len(got.Reason), ok)
	}

	// ReadABIFile returns bytes and matching hash in one open
	p := filepath.Join(t.TempDir(), "art.so")
	if err := os.WriteFile(p, []byte("elf-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, h, mt, err := ReadABIFile(p, 1024)
	if err != nil || string(b) != "elf-bytes" || h != ABIBytesIdentity(b) || mt == 0 {
		t.Fatalf("ReadABIFile = (%q, %q, %d, %v)", string(b), h, mt, err)
	}
}

func TestABICache_ReasonCapAndVerifierVersionKeying(t *testing.T) {
	c := NewABICache(4)
	c.Put(ABIResult{Key: ABICacheKey{SHA256: "abc"}, Reason: strings.Repeat("x", maxABIReasonLen+100)})
	if got, ok := c.Get(ABICacheKey{SHA256: "abc"}); !ok || len(got.Reason) > maxABIReasonLen {
		t.Errorf("oversized Reason not bounded in cache: got len=%d ok=%v", len(got.Reason), ok)
	}

	// VerifierVersion separates cache entries for the same artifact.
	k1 := ABICacheKey{SHA256: "abc", MtimeUnixNano: 1, Target: "t1", VerifierVersion: "v1"}
	k2 := ABICacheKey{SHA256: "abc", MtimeUnixNano: 1, Target: "t1", VerifierVersion: "v2"}
	c.Put(ABIResult{Key: k1, Compatible: true})
	if _, ok := c.Get(k2); ok {
		t.Error("expected cache miss on different VerifierVersion")
	}
}
