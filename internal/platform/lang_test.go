package platform_test

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
)

// TestLang_EqualsGopgLang holds platform.Lang equal to gopg.Lang: the fact
// log's packages are the ones the registry's reader for that language claims,
// and gopg's reader reports gopg.Lang. A rename on either side that left the
// two unequal would have a reader of the log match its packages to no file
// the registry routes. It sits in the external test package because gopg
// imports platform.
func TestLang_EqualsGopgLang(t *testing.T) {
	if platform.Lang != gopg.Lang {
		t.Fatalf("platform.Lang is %q and gopg.Lang is %q: the log's packages would match no reader",
			platform.Lang, gopg.Lang)
	}
}
