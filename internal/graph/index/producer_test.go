package index

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/gopg"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/scip"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/treesit"
)

// TestBuild_PyProducerIsTheReadersOwn: the producer string Build writes
// for py is the one pylite's resolver states (Producer), which a hook
// compares with the header's (lang.Registry, Unindexed), and it is the
// provenance of every symbol pylite wrote. Break: write another string in
// the header, and every .py edit under an index this build wrote says the
// unindexed line; or state one the records do not carry, and a new version
// of the records reads as the old.
func TestBuild_PyProducerIsTheReadersOwn(t *testing.T) {
	root := filepath.Join(t.TempDir(), "r")
	put(t, filepath.Join(root, "py", "app.py"), "def run():\n    return 1\n")
	r, err := Build(root, "c1", pyUnit)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := r.Header.Producers[pylite.Lang]
	if !ok {
		t.Fatalf("the header's producers %v name no %s producer; want the one its records carry", r.Header.Producers, pylite.Lang)
	}
	v, ok := any(pylite.Resolver{}).(interface{ Producer() string })
	if !ok {
		t.Fatal("pylite.Resolver states no producer string (no Producer method)")
	}
	if want := v.Producer(); got != want {
		t.Errorf("Build wrote py producer %q; the reader states %q", got, want)
	}
	syms := 0
	for _, n := range r.Store.Nodes(graph.RevCommit("c1")) {
		if n.Kind != "sym" {
			continue
		}
		syms++
		if p := n.Prov.Extractor + "/" + n.Prov.Version; p != v.Producer() {
			t.Errorf("%s is by %q; the reader states %q", n.ID, p, v.Producer())
		}
	}
	if syms == 0 {
		t.Error("premise: Build wrote no symbol")
	}
}

// TestProducerOf_AReaderOverAnotherIsNamedByItsOwnString: package scip's
// records carry two extractors, its own and treesit's, and with no SCIP
// index beside the source they carry treesit's alone. The header names the
// string the reader states, since that is the one a hook compares
// (lang.Registry, Unindexed), and no producer where nothing was written.
// Break: name the first record's extractor, and every edit under an index
// this build wrote says the unindexed line, which indexing again never ends.
func TestProducerOf_AReaderOverAnotherIsNamedByItsOwnString(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "u", "a.ts"), "export function total(n: number) {\n  return n\n}\n")
	r := scip.Resolver{Resolver: treesit.Resolver{Of: "ts", Units: []string{"u"}}}
	recs, err := r.Extract(root, []string{"u/a.ts"}, graph.RevCommit("c1"))
	if err != nil || len(recs) == 0 {
		t.Fatalf("premise: Extract = %d records, %v", len(recs), err)
	}
	if got, ok := producerOf(r, recs); !ok || got != r.Producer() {
		t.Errorf("producerOf = %q, %v; the reader states %q", got, ok, r.Producer())
	}
	if got, ok := producerOf(r, nil); ok {
		t.Errorf("producerOf of no record = %q; want none", got)
	}
}

// TestProducerOf_GoIsNamedByWhatWasRead: gopg states the string of the sync it
// reads, and an index read from the source, for want of one, still names the
// source's reader. Break: ask Versioned first, and an index with no proven
// call says pgraph wrote it.
func TestProducerOf_GoIsNamedByWhatWasRead(t *testing.T) {
	r := gopg.Resolver{}
	for _, want := range []string{r.Producer(), r.SourceProducer()} {
		name, version, _ := strings.Cut(want, "/")
		recs := []graph.Record{{Node: &graph.Node{ID: "f", Kind: "file", Prov: graph.Prov{Extractor: name, Version: version}}}}
		if got, ok := producerOf(r, recs); !ok || got != want {
			t.Errorf("producerOf = %q, %v; want %q", got, ok, want)
		}
	}
}

// TestCurrentProducer_IsWhatEachReaderStates: package lang writes out what
// each reader of this build names itself, since the readers import it, and an
// index by any other is not read as whole. Break: move a reader's version and
// leave lang.CurrentProducer, and no index this build writes is current.
func TestCurrentProducer_IsWhatEachReaderStates(t *testing.T) {
	langs := Wire().Langs()
	for _, l := range langs {
		r, err := resolverFor(l, Config{})
		if err != nil {
			t.Fatal(err)
		}
		v, ok := r.(lang.Versioned)
		if !ok {
			t.Errorf("the %s reader states no producer", l)
			continue
		}
		if !lang.CurrentProducer(l, v.Producer()) {
			t.Errorf("%s: this build writes %q, which reads as another build's", l, v.Producer())
		}
		if p, ok := r.(lang.InProcess); ok && !lang.CurrentProducer(l, p.SourceProducer()) {
			t.Errorf("%s: this build writes %q from the source, which reads as another build's", l, p.SourceProducer())
		}
		for _, old := range []string{"", "pgraph/v0", "gosource/v1", "pylite/16", "scip/1+treesit/5", "scip/1+treesit/6", "treesit/5"} {
			if lang.CurrentProducer(l, old) {
				t.Errorf("%s: %q reads as this build's", l, old)
			}
		}
	}
	if lang.CurrentProducer("cobol", "pylite/17") {
		t.Error("a language no reader is registered for has a current producer")
	}
	if len(langs) == 0 || lang.ProducersCurrent(nil) {
		t.Errorf("%d languages; a header naming no producer reads as current: %v", len(langs), lang.ProducersCurrent(nil))
	}
}

// TestFromSource_AtAnyVersion: an index an older build read from the source is
// still one from the source, so it is built again the same way. Break: compare
// the whole string, and the hook asks for a sync nobody made.
func TestFromSource_AtAnyVersion(t *testing.T) {
	for producer, want := range map[string]bool{"gosource/v1": true, gopg.Resolver{}.SourceProducer(): true,
		"pgraph/v0": false, gopg.Resolver{}.Producer(): false, "gosourcery/v1": false, "": false} {
		if got := FromSource(graph.Header{Producers: map[string]string{gopg.Lang: producer}}); got != want {
			t.Errorf("FromSource of %q = %v, want %v", producer, got, want)
		}
	}
}
