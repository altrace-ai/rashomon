package treestate

import (
	"crypto/hmac"
	"crypto/sha256"
	"strings"
	"testing"
)

// TestOnce_IsTheKeyedDigest: each digest of one string is the one the HMAC
// states give, for a key and a string on either side of every size the two
// are read by, so a file written under one name or key is found under the
// other; and one of a usual path allocates nothing.
func TestOnce_IsTheKeyedDigest(t *testing.T) {
	for _, k := range []int{0, 1, 32, 63, 64, 65, 200} {
		key := []byte(strings.Repeat("k", k))
		for _, n := range []int{0, 1, 55, 56, 64, 119, 384, 447, 448, 449, 4096} {
			s := strings.Repeat("p/", n)[:n]
			m := hmac.New(sha256.New, key)
			m.Write([]byte(s))
			if got := hmacOnce(key, s); !hmac.Equal(got[:], m.Sum(nil)) {
				t.Fatalf("key of %d bytes, message of %d: not crypto/hmac's", k, n)
			}
			if PreFileName(key, s) != FileName(key, RolePre, s) || PreRootKey(key, s) != RootKey(key, s) || PathKey(key, s) != keyed(domainMAC(key, pathDomain), s) {
				t.Fatalf("key of %d bytes, string of %d: not the state's digest", k, n)
			}
		}
	}
	key := []byte(strings.Repeat("k", 32))
	if n := testing.AllocsPerRun(10, func() { PathKey(key, "internal/hook/landedmutation.go") }); n != 0 {
		t.Errorf("%v allocations, want 0", n)
	}
}
