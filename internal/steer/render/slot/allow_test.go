package slot

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// TestAllow_TheSlotsKeepAMintedID: each slot an id the program mints is bound
// in takes it: a rule's, a lesson's, a knowledge row's, the path of its file,
// and a sentence that names it.
func TestAllow_TheSlotsKeepAMintedID(t *testing.T) {
	r := rand.New(rand.NewPCG(101, 103))
	hex := func(n int) string { return randomString(r, "0123456789abcdef", n) }
	kept := func(what, id string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s(%q) = %v, want it kept", what, id, err)
		}
	}
	for range 200 {
		rules := []string{
			"fence-" + hex(12) + "-" + hex(8),
			"fence-" + hex(12) + "-" + hex(8) + "-" + randomString(r, "0123456789", 1+r.IntN(6)),
			"immune-" + []string{"mig", "hot", "pol", "base"}[r.IntN(4)] + "-" + hex(8),
			"diagnose-" + hex(12),
			"altrace-purge-sessions-" + hex(8),
			"no-retry-budget2-" + hex(8),
		}
		for _, id := range rules {
			kept("RuleID", id, RuleID(id).Validate())
		}
		// A rule's id holds no dot.
		for _, id := range append(rules, "spotlight.graph-index.l"+randomString(r, "123456789", 3)+"."+hex(10)) {
			kept("LessonID", id, LessonID(id).Validate())
			kept("KnowledgeID", id, KnowledgeID("les:"+id).Validate())
			kept("Path", id, Path(".rashomon/knowledge/"+id+".json").Validate())
			kept("Approved", id, Approved("see "+id+" for the reason").Validate())
			_, err := SafeClause("the row " + id + " holds here")
			kept("SafeClause", id, err)
		}
	}
}

// TestAllow_TheSlotsKeepASourceName: a real file name or identifier written in
// words is bound as a path, an identifier, a symbol and approved text.
func TestAllow_TheSlotsKeepASourceName(t *testing.T) {
	checkSlot(t, []Path{
		"UnsafeMemoryAllocator.java",
		"common/unsafe/src/main/java/org/apache/spark/unsafe/memory/UnsafeMemoryAllocator.java",
		"test-revision-walking.c", "t/helper/test-revision-walking.c", "@skipIfRocmVersionLessThan",
	}, nil)
	checkSlot(t, []Ident{"UnsafeMemoryAllocator", "skipIfRocmVersionLessThan", "memory.UnsafeMemoryAllocator"}, nil)
	checkSlot(t, []Approved{"use UnsafeMemoryAllocator.java", "see t/helper/test-revision-walking.c", "guard it with skipIfRocmVersionLessThan"}, nil)
}

// TestAllow_TheSlotsRefuseADisguisedSecret: a token in a minted id's clothes,
// or beside a real name, is secret-shaped in every slot its charset fits.
func TestAllow_TheSlotsRefuseADisguisedSecret(t *testing.T) {
	refused := func(what, s string, err error) {
		t.Helper()
		if !errors.Is(err, ErrSecretShaped) {
			t.Errorf("%s(%q) = %v, want ErrSecretShaped", what, s, err)
		}
	}
	for _, s := range []string{
		"altrace-sk-ant-api03-abcdefghijklmnopqrstuvwxyz-0a1b2c3d",
		"no-xoxb-1234567890-abcdefghij-0a1b2c3d",
		"altrace-q7x9k2m4v8z1w5-0a1b2c3d",
	} {
		refused("LessonID", s, LessonID(s).Validate())
	}
	refused("RuleID", "altrace-q7x9k2m4v8z1w5-0a1b2c3d", RuleID("altrace-q7x9k2m4v8z1w5-0a1b2c3d").Validate())
	for _, s := range []string{
		"fence-ghp_1234567890abcdef1234567890abcdef", "fence-1A2B3C4D5E6F-7a8b9c0d", "AKIAIOSFODNN7EXAMPLE",
		"sk-proj-abcdefghijklmnopqrstuvwxyz", "UnsafeMemoryAllocator.q8Zr4LmP0xT7vK2nW9yB3cHd",
	} {
		refused("Path", s, Path("src/"+s).Validate())
		refused("Approved", s, Approved("use "+s+" here").Validate())
	}
}
