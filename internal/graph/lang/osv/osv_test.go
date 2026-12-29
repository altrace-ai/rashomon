package osv

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

type memTree map[string]string

var _ toolchain.Tree = memTree(nil)

func (m memTree) Read(rel string) ([]byte, bool) {
	s, ok := m[rel]
	return []byte(s), ok
}

func (m memTree) List(dir string) []string {
	var out []string
	prefix := ""
	if dir != "." && dir != "" {
		prefix = dir + "/"
	}
	for k := range m {
		if rest, ok := stringsCutPrefix(k, prefix); ok && rest != "" && !stringsContains(rest, "/") {
			out = append(out, rest)
		}
	}
	slices.Sort(out)
	return out
}

func (m memTree) Has(rel string) bool { _, ok := m[rel]; return ok }

func stringsCutPrefix(s, pre string) (string, bool) {
	if len(s) < len(pre) || s[:len(pre)] != pre {
		return s, false
	}
	return s[len(pre):], true
}

func stringsContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestParseAndReadFile(t *testing.T) {
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "advisories.json")
	payload := `{
	  "vulns": [
	    {
	      "id": "GHSA-1111-2222-3333",
	      "aliases": ["CVE-2026-1001"],
	      "summary": "Deserialization RCE in requests",
	      "affected": [{
	        "package": {"ecosystem": "PyPI", "name": "requests", "purl": "pkg:pypi/requests"},
	        "ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "2.0.0"}, {"fixed": "2.32.0"}]}],
	        "ecosystem_specific": {"symbols": ["Session.request"]}
	      }]
	    },
	    {
	      "id": "GO-2026-9999",
	      "withdrawn": "2026-02-01T00:00:00Z",
	      "affected": [{"package": {"ecosystem": "Go", "name": "github.com/example/old"}}]
	    }
	  ]
	}`
	if err := os.WriteFile(bundlePath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	advs, err := ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(advs) != 1 || advs[0].ID != "GHSA-1111-2222-3333" {
		t.Fatalf("got %+v", advs)
	}
	if got := advs[0].Affected[0].Symbols; !slices.Equal(got, []string{"Session.request"}) {
		t.Fatalf("symbols = %v", got)
	}

	// Verify directory path is refused via regfile.ReadCapped.
	if _, err := ReadFile(dir); err == nil || !isNotRegularErr(err) {
		t.Fatalf("ReadFile on dir = %v, want ErrNotRegular", err)
	}
}

func isNotRegularErr(err error) bool {
	return err != nil && (err == regfile.ErrNotRegular || errorsIs(err, regfile.ErrNotRegular))
}

func errorsIs(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestJoinDependenciesAndPkgNodeID(t *testing.T) {
	id, ok := PkgNodeID("npm", "lodash", "")
	if !ok || id != "pkg:ts:lodash" {
		t.Fatalf("PkgNodeID(npm, lodash) = %q, %v", id, ok)
	}
	idPy, ok := PkgNodeID("PyPI", "PyYAML", "")
	if !ok || idPy != "pkg:py:pyyaml" {
		t.Fatalf("PkgNodeID(PyPI, PyYAML) = %q, %v", idPy, ok)
	}

	tree := memTree{
		"package.json": `{"name":"app","dependencies":{"lodash":"^4.17.20"}}`,
		"package-lock.json": `{
		  "lockfileVersion": 3,
		  "packages": {
		    "node_modules/lodash": {"version": "4.17.20"}
		  }
		}`,
		"requirements.txt": "requests==2.32.2\n",
	}
	advs, err := Parse([]byte(`[
	  {
	    "id": "CVE-2021-23337",
	    "affected": [{
	      "package": {"ecosystem": "npm", "name": "lodash"},
	      "ranges": [{"type": "SEMVER", "events": [{"introduced": "0"}, {"fixed": "4.17.21"}]}]
	    }]
	  },
	  {
	    "id": "CVE-2024-35195",
	    "affected": [{
	      "package": {"ecosystem": "PyPI", "name": "requests"},
	      "ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "2.0.0"}, {"fixed": "2.32.0"}]}]
	    }]
	  }
	]`))
	if err != nil {
		t.Fatal(err)
	}
	matches := JoinDependencies(tree, ".", advs, []graph.ID{"pkg:ts:lodash", "pkg:py:requests"})
	if len(matches) != 2 {
		t.Fatalf("got %d matches: %+v", len(matches), matches)
	}
	if matches[0].AdvisoryID != "CVE-2021-23337" || !matches[0].Vulnerable || !matches[0].InGraph || matches[0].FixedIn != "4.17.21" {
		t.Fatalf("lodash match = %+v", matches[0])
	}
	if matches[1].AdvisoryID != "CVE-2024-35195" || matches[1].Vulnerable || !matches[1].HasResolved {
		t.Fatalf("requests match = %+v", matches[1])
	}
}

func TestMultiIntervalGITAndSuffixVersions(t *testing.T) {
	multiAff := Affected{
		Package: Package{Ecosystem: "PyPI", Name: "foo"},
		Ranges: []Range{{
			Type: "ECOSYSTEM",
			Events: []Event{
				{Introduced: "0"},
				{Fixed: "1.2.5"},
				{Introduced: "2.0.0"},
				{Fixed: "2.3.1"},
			},
		}},
	}
	if st, _ := MatchVersionState(multiAff, "1.1.0"); st != MatchVulnerable {
		t.Fatalf("1.1.0 in multi-interval = %v, want MatchVulnerable", st)
	}
	if st, _ := MatchVersionState(multiAff, "1.5.0"); st != MatchSafe {
		t.Fatalf("1.5.0 in multi-interval = %v, want MatchSafe", st)
	}
	if st, _ := MatchVersionState(multiAff, "2.1.0"); st != MatchVulnerable {
		t.Fatalf("2.1.0 in multi-interval = %v, want MatchVulnerable", st)
	}
	if st, _ := MatchVersionState(multiAff, "2.3.1"); st != MatchSafe {
		t.Fatalf("2.3.1 in multi-interval = %v, want MatchSafe", st)
	}

	// GIT-only range must fail closed as MatchUnknown (never MatchSafe)
	gitAff := Affected{
		Package: Package{Ecosystem: "PyPI", Name: "foo"},
		Ranges:  []Range{{Type: "GIT", Events: []Event{{Introduced: "abc"}, {Fixed: "def"}}}},
	}
	if st, _ := MatchVersionState(gitAff, "1.0.0"); st != MatchUnknown {
		t.Fatalf("GIT-only range = %v, want MatchUnknown", st)
	}

	// Pre-release and 4-part versions must not falsely compare equal to fixed
	preAff := Affected{
		Package: Package{Ecosystem: "PyPI", Name: "foo"},
		Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "2.0.0"}}}},
	}
	if st, _ := MatchVersionState(preAff, "2.0.0rc1"); st != MatchVulnerable {
		t.Fatalf("2.0.0rc1 vs fixed 2.0.0 = %v, want MatchVulnerable", st)
	}
	fourAff := Affected{
		Package: Package{Ecosystem: "PyPI", Name: "foo"},
		Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "1.2.3.4"}}}},
	}
	if st, _ := MatchVersionState(fourAff, "1.2.3.1"); st != MatchVulnerable {
		t.Fatalf("1.2.3.1 vs fixed 1.2.3.4 = %v, want MatchVulnerable", st)
	}
}

func TestMatchVersionState_PrereleaseAndGIT(t *testing.T) {
	aff := Affected{
		Package: Package{Ecosystem: "npm", Name: "x"},
		Ranges:  []Range{{Type: "SEMVER", Events: []Event{{Introduced: "0"}, {Fixed: "1.2.3"}}}},
	}
	if st, _ := MatchVersionState(aff, "1.2.3-rc1"); st != MatchVulnerable {
		t.Fatalf("1.2.3-rc1 vs 1.2.3 = %v, want MatchVulnerable", st)
	}
	gitAff := Affected{
		Package: Package{Ecosystem: "Go", Name: "example.com/x"},
		Ranges:  []Range{{Type: "GIT", Events: []Event{{Introduced: "0"}, {Fixed: "deadbeef"}}}},
	}
	if st, _ := MatchVersionState(gitAff, "1.0.0"); st != MatchUnknown {
		t.Fatalf("GIT range = %v, want MatchUnknown", st)
	}
}
