package secretshape

import (
	"math/rand/v2"
	"strings"
	"testing"
)

const (
	allowHex    = "0123456789abcdef"
	allowBase62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// mintedIDs is n ids of each form the program mints, their hex random.
func mintedIDs(r *rand.Rand, n int) []string {
	hex := func(n int) string { return randomString(r, allowHex, n) }
	pick := func(of ...string) string { return of[r.IntN(len(of))] }
	slug := func() string {
		return pick("purge-sessions", "billing_totals", "retry-budget2", "index", "session-expiry-override", "v2-rollout", "no-sql-injection", "http-grpc-client")
	}
	var ids []string
	for range n {
		ids = append(ids,
			"fence-"+hex(12)+"-"+hex(8),
			"fence-"+hex(12)+"-"+hex(8)+"-"+randomString(r, "0123456789", 1+r.IntN(6)),
			"immune-"+pick("mig", "hot", "pol", "base")+"-"+hex(8),
			"diagnose-"+hex(12),
			"altrace-"+slug()+"-"+hex(8),
			"no-"+slug()+"-"+hex(8),
			"spotlight."+pick("internal.billing.totals", "graph-index", slug())+".l"+randomString(r, "123456789", 1+r.IntN(9))+"."+hex(10))
	}
	return ids
}

// TestAllow_AMintedIDIsKept: an id the program mints is no secret, bare or as
// JSON, a file name and a sentence write it. Break: ask only for the bare id,
// and the quotes and the comma around one make it a token.
func TestAllow_AMintedIDIsKept(t *testing.T) {
	for _, id := range mintedIDs(rand.New(rand.NewPCG(71, 73)), 250) {
		if !isSchemaID(id) {
			t.Fatalf("isSchemaID(%q) = false", id)
		}
		if HighEntropy(id) || SymbolHighEntropy(id) {
			t.Errorf("%q is high-entropy", id)
		}
		for _, line := range []string{
			id, `{"id":"` + id + `","kind":"lesson"}`, `  "id": "` + id + `",`, "[" + id + "]", "les:" + id,
			".rashomon/knowledge/" + id + ".json", "see " + id + ".", `{\"id\":\"` + id + `\"}`,
		} {
			if out, n := Redact(line); out != line || n != 0 {
				t.Errorf("Redact(%q) = (%q, %d), want it kept", line, out, n)
			}
		}
	}
}

// TestAllow_TheIDGrammarIsExact: hex of another case or length, a slug that
// is no words, and a vendor's prefix in one are no minted id.
func TestAllow_TheIDGrammarIsExact(t *testing.T) {
	for _, s := range []string{
		"", "fence", "fence-", "no-", "spotlight.", "spotlight.x",
		"fence-1A2B3C4D5E6F-7a8b9c0d", "fence-1a2b3c4d5e6g-7a8b9c0d", "fence-1a2b3c4d5e6-7a8b9c0d", "fence-1a2b3c4d5e6f-7a8b9c0",
		"fence-1a2b3c4d5e6f-7a8b9c0d-", "fence-1a2b3c4d5e6f-7a8b9c0d-1234567", "fence-1a2b3c4d5e6f-7a8b9c0d-x", "fence-1a2b3c4d5e6f-7a8b9c0d0",
		"immune-cat-7a8b9c0d", "immune-mig-7a8b9c0", "immune-mig-7a8b9c0d-1", "diagnose-1a2b3c4d5e6", "diagnose-1a2b3c4d5e6f0",
		"altrace-7a8b9c0d", "altrace--7a8b9c0d", "altrace-a--b-7a8b9c0d", "altrace-ab--7a8b9c0d", "altrace-q7x9k2m4v8z1w5-0a1b2c3d",
		"altrace-sk-live-0a1b2c3d", "no-ghp_word-0a1b2c3d", "no-xoxb-word-0a1b2c3d", "no-Purge-0a1b2c3d", "no-bcdfgh-0a1b2c3d",
		"spotlight.index.12.0a1b2c3d4e", "spotlight.index.l.0a1b2c3d4e", "spotlight.index.l12.0a1b2c3d", "spotlight..l12.0a1b2c3d4e",
		"altrace-" + strings.Repeat("purge-", 60) + "all-0a1b2c3d",
	} {
		if isSchemaID(s) {
			t.Errorf("isSchemaID(%q) = true", s)
		}
	}
}

// sourceNames are real file names and identifiers, of Spark, Git and PyTorch,
// that the entropy test alone refused.
var sourceNames = []string{
	"UnsafeMemoryAllocator.java",
	"common/unsafe/src/main/java/org/apache/spark/unsafe/memory/UnsafeMemoryAllocator.java",
	"test-revision-walking.c", "t/helper/test-revision-walking.c",
	"@skipIfRocmVersionLessThan", "skipIfRocmVersionLessThan",
	"SQLIntegrityConstraintViolationException", "MarkFlagsRequiredTogether",
}

// TestAllow_ASourceNameIsKept: a name written in words is kept bare and
// quoted, and by each exported check.
func TestAllow_ASourceNameIsKept(t *testing.T) {
	for _, s := range sourceNames {
		for _, line := range []string{s, `"` + s + `",`, "in " + s + " today", "(" + s + ")"} {
			if out, n := Redact(line); out != line || n != 0 || Secretish(line) {
				t.Errorf("Redact(%q) = (%q, %d), want it kept", line, out, n)
			}
		}
		for seg := range strings.SplitSeq(s, "/") {
			if HighEntropy(seg) || SymbolHighEntropy(seg) {
				t.Errorf("%q is high-entropy", seg)
			}
		}
	}
}

// TestAllow_WordsAreWords: what reads as a camelCase or a kebab-case name and
// what does not, and how seldom a random base62 token does.
func TestAllow_WordsAreWords(t *testing.T) {
	for _, s := range []string{"UnsafeMemoryAllocator", "skipIfRocmVersionLessThan", "SQLIntegrityConstraintViolationException", "ValidateRequiredFlagsC"} {
		if !camelIdentifierShaped(s) {
			t.Errorf("camelIdentifierShaped(%q) = false", s)
		}
	}
	for _, s := range []string{
		"MemoryAllocator", "OAuth2Client3Refresh4", "AbCdEfGhIjKlMnOpQrSt", "unsafememoryallocator", "UNSAFEMEMORYALLOCATOR",
		"AkiaMemoryAllocatorFactory", "AizaMemoryAllocatorFactory", "HTTPSERVERPushTestsRunner", "aMemoryAllocatorFactory",
		"UnsafeMemoryAllocatrbcdfgh", "Unsafe_MemoryAllocator", "InToOfOnMemoryAllocator",
	} {
		if camelIdentifierShaped(s) {
			t.Errorf("camelIdentifierShaped(%q) = true", s)
		}
	}
	for _, s := range []string{"test-revision-walking", "subscription-renewal-date", "navigation-bar2-dropdown"} {
		if !kebabIdentifierShaped(s) {
			t.Errorf("kebabIdentifierShaped(%q) = false", s)
		}
	}
	for _, s := range []string{
		"test-revision", "testrevisionwalkingsuite", "test--revision-walking", "-test-revision-walking", "test-revision-walking-",
		"Test-revision-walking", "test-a-revision-walking", "test-rev123-walking-suite", "deadbeef-facade-decade-beef",
		"key-revision-walking-suite", "test-sk-revision-walking", "3f2504e0-4f89-11d3-9a0c-0305e82c3301",
	} {
		if kebabIdentifierShaped(s) {
			t.Errorf("kebabIdentifierShaped(%q) = true", s)
		}
	}
	r := rand.New(rand.NewPCG(79, 83))
	const n = 100000
	words := 0
	for range n {
		if allowedIdentifierRun(randomString(r, allowBase62, entropyMinRun)) {
			words++
		}
	}
	t.Logf("%d of %d random base62 runs of %d read as names", words, n, entropyMinRun)
	if rate := float64(words) / n; rate >= 0.001 {
		t.Errorf("%.5f of random base62 runs of %d read as names; want under 0.001", rate, entropyMinRun)
	}
}

// TestAllow_ADisguisedSecretIsCaught: a token in a minted id's clothes, one
// beside a real id or name, and every plain one is still redacted, and
// nothing of it is left.
func TestAllow_ADisguisedSecretIsCaught(t *testing.T) {
	const ghp, token = "ghp_abcdefghijklmnopqrstuvwxyz0123456789", "q8Zr4LmP0xT7vK2nW9yB3cHd"
	for line, secret := range map[string]string{
		"fence-ghp_1234567890abcdef1234567890abcdef":                     "1234567890abcdef",
		"fence-1A2B3C4D5E6F-7a8b9c0d":                                    "1A2B3C4D5E6F",
		"altrace-sk-ant-api03-abcdefghijklmnopqrstuvwxyz-0a1b2c3d":       "sk-ant",
		"no-xoxb-1234567890-abcdefghij-0a1b2c3d":                         "xoxb",
		"altrace-q7x9k2m4v8z1w5-0a1b2c3d":                                "q7x9k2m4v8z1w5",
		"AKIAIOSFODNN7EXAMPLE":                                           "AKIA",
		"sk-proj-abcdefghijklmnopqrstuvwxyz":                             "sk-proj",
		"-----BEGIN RSA PRIVATE" + " KEY-----":                           "BEGIN",
		`{"id":"fence-1a2b3c4d5e6f-7a8b9c0d","secret":"` + ghp + `"}`:    "ghp_",
		`{"id":"fence-1a2b3c4d5e6f-7a8b9c0d","note":"` + ghp + `"}`:      "ghp_",
		`{"id":"fence-0123456789ab-cdef0123","tok":"` + token + `"}`:     token,
		`{"file":"UnsafeMemoryAllocator.java","tok":"` + token + `"}`:    token,
		"spotlight.index.l12.0a1b2c3d4e." + token:                        token,
		"UnsafeMemoryAllocator." + token:                                 token,
		"test-revision-walking.da39a3ee5e6b4b0d3255bfef95601890afd80709": "da39a3ee",
		"UnsafeMemoryAllocator@AKIAIOSFODNN7EXAMPLE":                     "AKIA",
		"fence-1a2b3c4d5e6f-7a8b9c0d/" + token:                           token,
	} {
		out, n := Redact(line)
		if n == 0 || strings.Contains(out, secret) || !Secretish(line) {
			t.Errorf("Redact(%q) = (%q, %d): %q is kept", line, out, n, secret)
		}
	}
	r := rand.New(rand.NewPCG(89, 97))
	const n = 2000
	bare, beside := 0, 0
	for range n {
		s := randomString(r, allowBase62, 32)
		if Secretish(s) {
			bare++
		}
		if Secretish(`{"id":"diagnose-` + randomString(r, allowHex, 12) + `","v":"` + s + `"}`) {
			beside++
		}
	}
	if b, w := float64(bare)/n, float64(beside)/n; b < 0.99 || w < 0.99 {
		t.Errorf("random 32-character tokens: %.4f redacted bare, %.4f beside an id; want at least 0.99", b, w)
	}
}
