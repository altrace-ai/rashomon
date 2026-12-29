package engine

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/graphtest"
)

// The brief on a large repository of several languages: a file the request
// names by its path, a request about code the index does not hold, and the
// files no reader claimed. Every name here is synthetic.

func sparkBuild(t *testing.T, g *graph.Store, prompt string, opt Options) Brief {
	t.Helper()
	opt.IDF = true
	b := Build(g, graph.RevCommit(graphtest.Commit), prompt, opt)
	t.Logf("\n%s\nbrief:\n%s", b.Explain(), b.Text())
	// Each decision that names a line names the line its node is on, or one
	// of the line's own members.
	for _, d := range b.Decisions {
		if d.Line > len(b.Lines) {
			t.Errorf("decision %+v is on a line the brief has not: %d lines", d, len(b.Lines))
		}
	}
	return b
}

func delivered(b Brief, p string) int {
	return slices.Index(keysOf(b.Lines[:b.Kept]), graph.FileID(p))
}

func pinsOf(g *graph.Store, req string) []graph.ID {
	return scan(g, graph.RevCommit(graphtest.Commit)).pinned(req, Parse(req))
}

// clientRepo is a client whose test stub declares the method the request
// names, beside files that repeat the request's words better than the file
// it names does.
func clientRepo(t *testing.T) *graph.Store {
	return synth(t, []synFile{
		{"pkg", "pkg/sub/client/core.lx", []synSym{fn("open_channel")}},
		{"pkg", "pkg/sub/client/reattach.lx", []synSym{fn("reattach_execute"), fn("retry_reattach")}},
		{"pkg", "pkg/sub/client/retries.lx", []synSym{fn("retry_policy"), fn("next_retry")}},
		{"pkg", "pkg/tests/client/test_client.lx", []synSym{fn("ExecutePlan"), fn("test_retry_policy")}},
		{"web", "web/page.lx", []synSym{fn("draw")}},
	}, nil, nil)
}

// TestSparkBrief_ANamedPathIsTheTargetBeforeATest: the request's first name
// resolves to a stub in a test, and its path to the file it wants changed.
// That file is the target and the test is not; the decision says who yielded.
// Break: leave the target to the first name that resolves.
func TestSparkBrief_ANamedPathIsTheTargetBeforeATest(t *testing.T) {
	b := sparkBuild(t, clientRepo(t), "Change the client so it retries ExecutePlan with a new reattach policy in pkg/sub/client/core.lx", Options{})
	core, test := graph.FileID("pkg/sub/client/core.lx"), graph.FileID("pkg/tests/client/test_client.lx")
	if b.Roles.File != core {
		t.Errorf("target %s, want %s", b.Roles.File, core)
	}
	at, testAt := delivered(b, "pkg/sub/client/core.lx"), delivered(b, "pkg/tests/client/test_client.lx")
	if at < 0 || testAt >= 0 && testAt < at {
		t.Errorf("the named file is line %d and the test line %d of %v", at, testAt, keysOf(b.Lines[:b.Kept]))
	}
	if !slices.Contains(b.Decisions, Decision{ID: test, Why: "yielded: target to the file the request names"}) {
		t.Errorf("no decision says the test yielded: %+v", b.Decisions)
	}
}

// TestSparkBrief_ANamedFileSurvivesTheBandsAndTheBudget: a bare file name one
// file bears pins that file, whatever its neighbours score. It keeps its line
// where its own role is withheld, where the unit is, and where other lines
// fill the budget. Break: let merge drop the related line of a file whose
// role line is then withheld.
func TestSparkBrief_ANamedFileSurvivesTheBandsAndTheBudget(t *testing.T) {
	files := []synFile{
		{"common", "common/unsafe/UnsafeAllocator.lx", []synSym{fn("take")}},
		{"common", "common/unsafe/MemoryAllocator.lx", []synSym{fn("memory_allocator_fill"), fn("freed_memory_page")}},
		{"common", "common/unsafe/test_unsafe.lx", []synSym{fn("unsafe_memory_fill")}},
		{"web", "web/page.lx", []synSym{fn("draw")}},
	}
	for i := 0; i < MaxLines+2; i++ {
		files = append(files, synFile{"pages", "pages/memory_page_" + strconv.Itoa(i) + ".lx", []synSym{fn("fill_freed_memory_page")}})
	}
	g := synth(t, files, nil, nil)
	withholdTarget := func(kind, _ string) string {
		if kind == RoleTarget {
			return BandWithheld
		}
		return BandStated
	}
	allWithheld := func(string, string) string { return BandWithheld }
	for name, opt := range map[string]Options{"shipped": {}, "stated": {bands: stateAll}, "target withheld": {bands: withholdTarget}, "all withheld": {bands: allWithheld}} {
		b := sparkBuild(t, g, "fill freed memory pages with a debug pattern in UnsafeAllocator.lx", opt)
		if at := delivered(b, "common/unsafe/UnsafeAllocator.lx"); at < 0 || at > 2 {
			t.Errorf("%s: the named file is at %d of %v", name, at, keysOf(b.Lines[:b.Kept]))
		}
		if len(b.Lines) > MaxLines {
			t.Errorf("%s: %d lines", name, len(b.Lines))
		}
		keys := keysOf(b.Lines)
		slices.Sort(keys)
		if len(slices.Compact(keys)) != len(b.Lines) {
			t.Errorf("%s: a line twice in %v", name, keys)
		}
	}
}

// TestSparkBrief_WhichPathsPin: the forms a request writes a path in, and
// what pins nothing: a name several files bear, a URL, a word that ends in
// no file, and a file the request leaves alone.
func TestSparkBrief_WhichPathsPin(t *testing.T) {
	g := synth(t, []synFile{
		{"a", "a/client/core.lx", nil},
		{"a", "a/client/util.lx", nil},
		{"b", "b/server/util.lx", nil},
		{"b", "b/server/only.lx", nil},
		{"b", "b/tests/only.lx", nil},
		{"b", "b/tests/test_core.lx", nil},
		{"b", "b/tests/x/test_two.lx", nil},
		{"b", "b/tests/y/test_two.lx", nil},
		{"c", "setup.lx", nil},
	}, nil, nil)
	core := "a/client/core.lx"
	for _, c := range []struct {
		req  string
		want []string
	}{
		{"fix a/client/core.lx", []string{core}},
		{"fix client/core.lx", []string{core}},
		{"fix ./a/client/core.lx.", []string{core}},
		{"fix `a/client/core.lx`, please", []string{core}},
		{"it fails (a/client/core.lx:42:7)", []string{core}},
		{"see a/client/core.lx#L10-L20", []string{core}},
		{`fix a\client\core.lx`, []string{core}},
		{"fix [the core](a/client/core.lx)", []string{core}},
		{"fix core.lx", []string{core}},
		{"fix setup.lx", []string{"setup.lx"}},
		{"fix a/client/core.lx, b/server/only.lx and setup.lx", []string{core, "b/server/only.lx", "setup.lx"}},
		// Two production files bear the name; with a directory it is one.
		{"fix util.lx", nil},
		{"fix server/util.lx", []string{"b/server/util.lx"}},
		// One production file bears it beside a test.
		{"fix only.lx", []string{"b/server/only.lx"}},
		{"fix b/tests/only.lx", []string{"b/tests/only.lx"}},
		{"fix test_two.lx", nil},
		// A test named by its path is honoured, after production.
		{"fix b/tests/test_core.lx", []string{"b/tests/test_core.lx"}},
		{"make b/tests/test_core.lx pass by fixing a/client/core.lx", []string{core, "b/tests/test_core.lx"}},
		{"see https://host.example/a/client/core.lx", nil},
		{"fix ore.lx and lient/core.lx", nil},
		{"fix the client core", nil},
		{"fix core.other", nil},
		{"do not touch a/client/core.lx", nil},
		{"fix setup.lx without changing a/client/core.lx", []string{"setup.lx"}},
		{"fix setup.lx, but do not touch a/client/core.lx", []string{"setup.lx"}},
		// A negation inside the clause.
		{"fix setup.lx but do not touch a/client/core.lx", []string{"setup.lx"}},
		{"fix setup.lx but don’t ever edit a/client/core.lx", []string{"setup.lx"}},
		{"fix setup.lx and avoid touching a/client/core.lx", []string{"setup.lx"}},
		{"fix setup.lx but leave a/client/core.lx alone", []string{"setup.lx"}},
		{"fix setup.lx, not a/client/core.lx", []string{"setup.lx"}},
		{"fix setup.lx instead of a/client/core.lx", []string{"setup.lx"}},
		{"please don't touch a/client/core.lx", nil},
		{"please don't touch a/client/core.lx, b/server/only.lx", nil},
		{"fix setup.lx but do not touch a/client/core.lx and then fix b/server/only.lx", []string{"setup.lx", "b/server/only.lx"}},
		{"fix setup.lx; it should not change a/client/core.lx", []string{"setup.lx"}},
		// The frame alone reads this one, and only what it spells.
		{"fix setup.lx; it should not in any way change a/client/core.lx", []string{"setup.lx"}},
		{"fix client/util.lx; it should not in any way change a/client/core.lx", []string{"a/client/util.lx"}},
		{"fix core.lx without changing setup.lx", []string{core}},
		{"fix a/client/core.lx; it should not in any way change the core.lx format", []string{core}},
		// What is wrong is no exclusion.
		{"the retry does not work in a/client/core.lx", []string{core}},
		{"the reader does not update a/client/core.lx", []string{core}},
		{"the reader never updates a/client/core.lx", []string{core}},
		{"make the walker skip packages in a/client/core.lx", []string{core}},
		{"use a list instead of a map in a/client/core.lx", []string{core}},
		// Several paths in one word, and a link whose text is the path.
		{"fix setup.lx,a/client/core.lx", []string{"setup.lx", core}},
		{"fix setup.lx:12,a/client/core.lx:30,setup.lx", []string{"setup.lx", core}},
		{"fix [a/client/core.lx](https://host.example/b/server/only.lx)", []string{core}},
	} {
		var want []graph.ID
		for _, p := range c.want {
			want = append(want, graph.FileID(p))
		}
		if got := pinsOf(g, c.req); !slices.Equal(got, want) {
			t.Errorf("%q pins %v, want %v", c.req, got, want)
		}
	}
}

// TestSparkBrief_AnAmbiguousNameDeliversNoGuess: two production files share
// a bare name, so neither is pinned and no decision says one was.
func TestSparkBrief_AnAmbiguousNameDeliversNoGuess(t *testing.T) {
	g := synth(t, []synFile{
		{"a", "a/util.lx", []synSym{fn("join_rows")}},
		{"b", "b/util.lx", []synSym{fn("split_rows")}},
	}, nil, nil)
	b := sparkBuild(t, g, "make the rows in util.lx sorted before they are written", Options{})
	for _, d := range b.Decisions {
		if d.Why == whyPinned {
			t.Errorf("pinned %s on an ambiguous name", d.ID)
		}
	}
}

// TestSparkBrief_ATestNamedByItsPathIsHonoured: a test the request names is
// its target, and stays so beside a production file it names after it.
func TestSparkBrief_ATestNamedByItsPathIsHonoured(t *testing.T) {
	test := "pkg/tests/client/test_client.lx"
	b := sparkBuild(t, clientRepo(t), "make the retry assertion in "+test+" stricter", Options{})
	if b.Roles.File != graph.FileID(test) || delivered(b, test) < 0 {
		t.Errorf("target %s, lines %v; want the named test", b.Roles.File, keysOf(b.Lines[:b.Kept]))
	}
	b = sparkBuild(t, clientRepo(t), "make "+test+" pass by fixing the retry in pkg/sub/client/core.lx", Options{})
	if delivered(b, test) < 0 || delivered(b, "pkg/sub/client/core.lx") < 0 {
		t.Errorf("lines %v; want both named files", keysOf(b.Lines[:b.Kept]))
	}
}

// TestSparkBrief_ATestNamedByItsNameKeepsTheTarget: a test the request names
// by its own name yields to no file, neither one the request leaves alone,
// which is not pinned, nor one it names beside the test, which is. Break:
// let a named test yield to any pinned file of its unit.
func TestSparkBrief_ATestNamedByItsNameKeepsTheTarget(t *testing.T) {
	core, test := graph.FileID("pkg/sub/client/core.lx"), graph.FileID("pkg/tests/client/test_client.lx")
	for req, pins := range map[string]bool{
		"Fix test_retry_policy but do not touch pkg/sub/client/core.lx":        false,
		"Fix test_retry_policy with a longer wait in pkg/sub/client/core.lx":   true,
		"Fix test_retry_policy; it should not change pkg/sub/client/core.lx":   false,
		"Fix test_retry_policy and please don't edit pkg/sub/client/core.lx":   false,
		"Fix test_retry_policy without a new wait in pkg/sub/client/core.lx":   false,
		"Fix test_retry_policy so it passes, see pkg/sub/client/core.lx:12:3.": true,
	} {
		b := sparkBuild(t, clientRepo(t), req, Options{})
		if b.Roles.File != test {
			t.Errorf("%q: target %s, want the named test", req, b.Roles.File)
		}
		pinned := slices.ContainsFunc(b.Decisions, func(d Decision) bool { return d.ID == core && d.Why == whyPinned })
		if pinned != pins {
			t.Errorf("%q: core pinned %v, want %v", req, pinned, pins)
		}
	}
}

// TestSparkBrief_APinnedFileEntersItsOwnUnitAlone: two units can share a
// directory, so a file enters the unit whose id it has, not one at its path.
// Break: compare the units' paths.
func TestSparkBrief_APinnedFileEntersItsOwnUnitAlone(t *testing.T) {
	g := clientRepo(t)
	c := scan(g, graph.RevCommit(graphtest.Commit))
	core := graph.FileID("pkg/sub/client/core.lx")
	for unit, want := range map[graph.ID]graph.ID{graph.UnitID(synLang, "pkg"): core, graph.UnitID("other", "pkg"): ""} {
		r := Roles{Unit: unit, Path: "pkg"}
		r.enterByPinned(g, c, nil, nil, []graph.ID{core}, func(graph.ID) bool { return false })
		if r.File != want {
			t.Errorf("unit %s: target %q, want %q", unit, r.File, want)
		}
	}
}

// graphRepo has no scheduler: a page that draws a dag, a page that counts
// failed tasks, a store of stage retries, and a unit beside them.
func graphRepo(t *testing.T) *graph.Store {
	return synth(t, []synFile{
		{"ui", "ui/viz-dag.lx", []synSym{fn("render_dag"), fn("draw_dag_stage")}},
		{"ui", "ui/executors.lx", []synSym{fn("failed_tasks_style")}},
		{"store", "store/attempts.lx", []synSym{fn("retry_failed_stage")}},
		{"misc", "misc/other.lx", []synSym{fn("unrelated")}},
	}, nil, nil)
}

const dagPrompt = "Change DAGScheduler stage retry so handleTaskCompletion resubmits failed stages"

// TestSparkBrief_TheFloorTakesOutIncidentalMatches: the request asks about
// identifiers the index lacks, so the unit is not known. A page that shares
// "dag" with one and a page that shares "failed" with the request are taken
// out with a decision each (what stays is TestSparkBrief_WhatTheFloorKeeps).
// Break: count a piece of the missing identifier as a match.
func TestSparkBrief_TheFloorTakesOutIncidentalMatches(t *testing.T) {
	b := sparkBuild(t, graphRepo(t), dagPrompt, Options{bands: func(string, string) string { return BandWithheld }})
	if len(b.Lines) == 0 || b.Lines[0].Role != RoleNotKnown {
		t.Fatalf("premise: the unit is known: %+v", b.Lines)
	}
	for _, p := range []string{"ui/viz-dag.lx", "ui/executors.lx"} {
		if delivered(b, p) >= 0 {
			t.Errorf("%s is delivered", p)
		}
		if d := (Decision{ID: graph.FileID(p), Why: whySuppressed}); !slices.Contains(b.Decisions, d) {
			t.Errorf("no decision %+v in %+v", d, b.Decisions)
		}
	}
}

// TestSparkBrief_WhereAThingIsSaidToBeIsNoEvidence: the path, the qualified
// name and the URL the request gives for a file the index lacks share words
// with files that are not it, and those words hold no line up. Break: count
// the words of a path, of a dotted name's prefix or of a URL.
func TestSparkBrief_WhereAThingIsSaidToBeIsNoEvidence(t *testing.T) {
	g := synth(t, []synFile{
		{"ui", "ui/viz-dag.lx", []synSym{fn("render_dag"), fn("draw_dag_stage")}},
		{"acme", "acme/platform/engine/colors.lx", []synSym{fn("paint")}},
		{"store", "store/attempts.lx", []synSym{fn("retry_failed_stage")}},
		{"misc", "misc/other.lx", []synSym{fn("unrelated")}},
	}, nil, nil)
	c := scan(g, graph.RevCommit(graphtest.Commit))
	c.idf = true
	viz, colors := graph.FileID("ui/viz-dag.lx"), graph.FileID("acme/platform/engine/colors.lx")
	drawn := graph.SymID(synLang, "ui", "func", "viz-dag.draw_dag_stage")
	for _, in := range []string{
		"", " in sched/core/DAGScheduler.lx", " in `acme/platform/engine/DAGScheduler.lx:42`", " in acme.platform.engine.DAGScheduler",
		" (acme.platform.engine.DAGScheduler.submit)", " see https://host.example/acme/platform/engine/dag", " when the dag is resubmitted",
	} {
		prompt := dagPrompt + in
		b := Brief{Lines: []Line{{Role: RoleNotKnown}, {Key: viz, Members: []graph.ID{viz, drawn}}, {Key: colors, Members: []graph.ID{colors}}}}
		b.Roles.Frame = Parse(prompt)
		_, b.Rows, b.Weights = c.scope(prompt, Options{IDF: true})
		b.floor(c, prompt, nil, nil)
		if got := keysOf(b.Lines); !slices.Equal(got, []graph.ID{""}) {
			t.Errorf("%q: %v stand", prompt, got)
		}
	}
	// End to end, over the repository the floor is told of.
	for _, in := range []string{" in sched/core/DAGScheduler.lx", " in store.sched.DAGScheduler"} {
		b := sparkBuild(t, graphRepo(t), dagPrompt+in, Options{bands: func(string, string) string { return BandWithheld }})
		if len(b.Lines) == 0 || b.Lines[0].Role != RoleNotKnown || delivered(b, "ui/viz-dag.lx") >= 0 {
			t.Errorf("%q: lines %v", in, keysOf(b.Lines))
		}
	}
}

// TestSparkBrief_WhatTheFloorKeeps reads the floor on its own: each line that
// has evidence stands, the not-known line too, and nothing is taken out where
// the unit is known or the request names nothing the index lacks.
func TestSparkBrief_WhatTheFloorKeeps(t *testing.T) {
	g := graphRepo(t)
	c := scan(g, graph.RevCommit(graphtest.Commit))
	c.idf = true
	viz, page, store, other := graph.FileID("ui/viz-dag.lx"), graph.FileID("ui/executors.lx"), graph.FileID("store/attempts.lx"), graph.FileID("misc/other.lx")
	retry := graph.SymID(synLang, "store", "func", "attempts.retry_failed_stage")
	drawn := graph.SymID(synLang, "ui", "func", "viz-dag.draw_dag_stage")
	byID := map[graph.ID]Candidate{other: {ID: other, Kind: "file", Knowledge: []graph.ID{"les:L1"}}, "les:L1": {ID: "les:L1", Kind: "lesson"}}
	run := func(prompt string, first Line, pinned ...graph.ID) []graph.ID {
		b := Brief{Lines: []Line{first, {Key: viz, Members: []graph.ID{viz, drawn}}, {Key: page, Members: []graph.ID{page}},
			{Key: store, Members: []graph.ID{store, retry}}, {Key: other, Members: []graph.ID{other}}, {Key: "les:L1", Members: []graph.ID{"les:L1"}}}}
		b.Roles.Frame = Parse(prompt)
		_, b.Rows, b.Weights = c.scope(prompt, Options{IDF: true})
		b.floor(c, prompt, pinned, byID)
		return keysOf(b.Lines)
	}
	notKnown, unit := Line{Role: RoleNotKnown}, Line{Key: "unit:x:ui", Role: RoleUnit}
	for _, e := range []struct {
		name   string
		got    []graph.ID
		wanted []graph.ID
	}{
		{"own words, a record", run(dagPrompt, notKnown), []graph.ID{"", store, other, "les:L1"}},
		{"a named file", run(dagPrompt, notKnown, viz), []graph.ID{"", viz, store, other, "les:L1"}},
		{"a known unit", run(dagPrompt, unit), []graph.ID{"unit:x:ui", viz, page, store, other, "les:L1"}},
		{"nothing missing", run("draw the dag of failed stages", notKnown), []graph.ID{"", viz, page, store, other, "les:L1"}},
		{"an identifier to add", run("add a StageBudget to the dag page", notKnown), []graph.ID{"", viz, page, store, other, "les:L1"}},
		{"the one ordinary word", run("fix DAGScheduler retry", notKnown), []graph.ID{"", store, other, "les:L1"}},
	} {
		if !slices.Equal(e.got, e.wanted) {
			t.Errorf("%s: %v, want %v", e.name, e.got, e.wanted)
		}
	}
}

// TestSparkBrief_TheUnclaimedNote: what no reader claimed is a line of both
// tables, sorted, once each and bounded; a caller's own note takes its place;
// and with neither the tables are what they were.
func TestSparkBrief_TheUnclaimedNote(t *testing.T) {
	g := graphRepo(t)
	untimed := func(s string) string {
		head, rest, _ := strings.Cut(s, "  elapsed: ")
		_, rest, _ = strings.Cut(rest, "\n")
		return head + "\n" + rest
	}
	plain := sparkBuild(t, g, dagPrompt, Options{})
	noted := sparkBuild(t, g, dagPrompt, Options{Unclaimed: []string{".zz (3 files)", ".qq (12 files)", ".zz (3 files)", " \n"}})
	line := "unclaimed: .qq (12 files), .zz (3 files)\n"
	if strings.Contains(plain.Explain()+plain.Evidence(), "unclaimed") || plain.UnclaimedNote != "" {
		t.Errorf("a note with nothing unclaimed:\n%s", plain.Explain())
	}
	for _, tables := range [][2]string{{noted.Explain(), plain.Explain()}, {noted.Evidence(), plain.Evidence()}} {
		if strings.Count(tables[0], line) != 1 || untimed(strings.Replace(tables[0], line, "", 1)) != untimed(tables[1]) {
			t.Errorf("the note is not one line added to the tables:\n%s", tables[0])
		}
	}
	if noted.Text() != plain.Text() {
		t.Errorf("the note changed the brief:\n%s", noted.Text())
	}
	var many []string
	for i := 0; i < maxUnclaimed+3; i++ {
		many = append(many, ".x"+strconv.Itoa(10+i))
	}
	if labels, note := unclaimedNote(Options{Unclaimed: many}); len(labels) != len(many) || !strings.HasSuffix(note, " and 3 more") {
		t.Errorf("%d labels, note %q", len(labels), note)
	}
	if _, note := unclaimedNote(Options{Unclaimed: []string{".a\nb" + strings.Repeat("x", 200)}}); strings.Contains(note, "\n") || len(note) > len("unclaimed: ")+maxUnclaimedLabel {
		t.Errorf("a label is not bounded: %q", note)
	}
	if _, note := unclaimedNote(Options{Unclaimed: many, UnclaimedNote: "12 files of 2 kinds"}); note != "unclaimed: 12 files of 2 kinds" {
		t.Errorf("the caller's note: %q", note)
	}
}
