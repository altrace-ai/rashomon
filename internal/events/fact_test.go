package events

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

var factIDForm = regexp.MustCompile(`^fact:(mut|gate|rule|conf|dir|obl):[0-9a-f]{24}$`)

// TestNewFactID_FormAndBinding: a FactID is "fact:<kind>:<24 hex>", equal
// inputs give equal IDs, and the key, the kind, each part and the parts'
// boundaries all bind it, a part past the buffer included (C1).
func TestNewFactID_FormAndBinding(t *testing.T) {
	key := []byte("install-key")
	id := NewFactID(key, FactMutation, "s1", "7", "a/b.go", "modify", "ff")
	if !factIDForm.MatchString(string(id)) || !strings.HasPrefix(string(id), "fact:mut:") {
		t.Fatalf("form: %q", id)
	}
	if id != NewFactID(key, FactMutation, "s1", "7", "a/b.go", "modify", "ff") {
		t.Fatal("not deterministic")
	}
	long := strings.Repeat("x", 9000)
	distinct := []FactID{
		id,
		NewFactID([]byte("other"), FactMutation, "s1", "7", "a/b.go", "modify", "ff"),
		NewFactID(key, FactGateRun, "s1", "7", "a/b.go", "modify", "ff"),
		NewFactID(key, FactMutation, "s1", "7a/b.go", "modify", "ff"),
		NewFactID(key, FactMutation, "s1", "7", "a/b.go", "modify", "fe"),
		NewFactID(key, FactMutation, long),
		NewFactID(key, FactMutation, long+"y"),
		NewFactID(key, FactMutation, long[:4000], long[:5000]),
		NewFactID(key, FactMutation, long[:5000], long[:4000]),
	}
	seen := map[FactID]bool{}
	for _, d := range distinct {
		if !factIDForm.MatchString(string(d)) {
			t.Fatalf("form: %q", d)
		}
		if seen[d] {
			t.Fatalf("collision: %q", d)
		}
		seen[d] = true
	}
	for _, k := range []FactKind{FactMutation, FactGateRun, FactRuleHit, FactConflict, FactDirective, FactObligation} {
		if got := NewFactID(key, k); !factIDForm.MatchString(string(got)) {
			t.Fatalf("kind %q: %q", k, got)
		}
	}
}

// TestNewFactID_IsTheHMACOfTheWholeMessage: the id is crypto/hmac's digest of
// the message, for a key on either side of a hash block's length and however
// the parts fall on the buffer's edge, so the buffer's size changes no id.
func TestNewFactID_IsTheHMACOfTheWholeMessage(t *testing.T) {
	for _, k := range []int{0, 1, 32, 63, 64, 65, 200} {
		key := []byte(strings.Repeat("k", k))
		for n := range 300 {
			parts := []string{strings.Repeat("a", n), "", "b", "c"}
			m := hmac.New(sha256.New, key)
			m.Write([]byte(factDomain + string(FactMutation) + "\x00" + strings.Join(parts, "\x00")))
			want := FactID("fact:mut:" + hex.EncodeToString(m.Sum(nil))[:factHexLen])
			if got := NewFactID(key, FactMutation, parts...); got != want {
				t.Fatalf("a key of %d bytes, a first part of %d: %q, want %q", k, n, got, want)
			}
		}
	}
}
