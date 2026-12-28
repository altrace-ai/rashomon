package diagnose

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

// draftSpec is the spec WritePack drafts of rep, for the tests that ask what a
// report drafts. A gate a test wrote with no kind, which Run never makes and
// no spec takes, is given one.
func draftSpec(rep Report) (spec.File, error) {
	cs := specCandidates(rep)
	for i, c := range cs {
		if c.Gate != nil && c.Gate.Kind == "" {
			g := *c.Gate
			g.Kind = "custom"
			cs[i].Gate = &g
		}
	}
	return compile.BuildSpec(cs)
}

// TestC3_ADraftSaysWhereItCameFrom: each rule of a written pack's spec names
// diagnose and the cluster it was drafted from, and the report's own rule is
// left as it was.
func TestC3_ADraftSaysWhereItCameFrom(t *testing.T) {
	w := newWorld(t)
	for range 2 {
		w.session(refused("deploy push shop"))
	}
	clean(w)
	rep := w.report()
	dir := filepath.Join(t.TempDir(), "pack")
	if err := WritePack(dir, rep); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(PackSpec)))
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := spec.Parse(b)
	if err != nil || len(f.Rules) != 1 {
		t.Fatalf("drafted %+v, %v; want one rule", f, err)
	}
	var id string
	for _, c := range rep.Clusters {
		if c.Rule != nil && c.Rule.ID == f.Rules[0].ID {
			id = c.ID
			if c.Rule.Origin != nil {
				t.Errorf("the report's rule was given an origin: %+v", c.Rule.Origin)
			}
		}
	}
	if o := f.Rules[0].Origin; o == nil || *o != (spec.RuleOrigin{SourceKind: spec.OriginDiagnose, SourceRef: id}) || id == "" {
		t.Errorf("origin %+v, want diagnose of cluster %q", o, id)
	}
}
