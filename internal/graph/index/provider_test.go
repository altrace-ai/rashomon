package index

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/platform"
)

// chargeRepo is a cold Go checkout: a package with a function, a caller of it
// in the same package, and a caller in another package.
func chargeRepo(t *testing.T, top string) string {
	t.Helper()
	return gitRepo(t, top, "billing-go", map[string]string{
		".git/HEAD":                 "ref: refs/heads/main\n",
		"go.mod":                    "module example.com/billing\n\ngo 1.22\n",
		"internal/charge/charge.go": "package charge\n\n// Charge takes the amount.\nfunc Charge(amount int) error { return nil }\n",
		"internal/charge/batch.go":  "package charge\n\n// Batch charges each amount.\nfunc Batch(amounts []int) {\n\tfor _, a := range amounts {\n\t\t_ = Charge(a)\n\t}\n}\n",
		"internal/api/handler.go":   "package api\n\nimport \"example.com/billing/internal/charge\"\n\n// Handle charges one request.\nfunc Handle() error { return charge.Charge(1) }\n",
	})
}

// A Go service that serves a route and the Python client checked out beside
// it meet at the route, with neither indexed and no workspace file: the route
// is of the function that registers it and of its handler, and the client's
// request is an end of it from the other repository. Break: leave the route
// with the registering function alone, and a brief that starts at the handler
// does not reach it.
func TestProvider_AColdServiceMeetsTheClientBesideItAtTheirRoute(t *testing.T) {
	top := t.TempDir()
	root := gitRepo(t, top, "billing-go", map[string]string{
		".git/HEAD":                 "ref: refs/heads/main\n",
		"go.mod":                    "module example.com/billing\n\ngo 1.22\n",
		"internal/charge/charge.go": "package charge\n\n// Charge takes the amount.\nfunc Charge(amount int) int { return amount }\n",
		"internal/charge/batch.go":  "package charge\n\n// Batch charges each amount.\nfunc Batch(amounts []int) {\n\tfor _, a := range amounts {\n\t\t_ = Charge(a)\n\t}\n}\n",
		"internal/api/handler.go":   "package api\n\nimport (\n\t\"net/http\"\n\n\t\"example.com/billing/internal/charge\"\n)\n\n// Routes registers what the service serves.\nfunc Routes(mux *http.ServeMux) {\n\tmux.HandleFunc(\"POST /charge\", Handle)\n}\n\n// Handle charges one request.\nfunc Handle(w http.ResponseWriter, r *http.Request) {\n\tcharge.Charge(100)\n}\n",
	})
	gitRepo(t, top, "checkout-py", map[string]string{
		".git/HEAD":       "ref: refs/heads/main\n",
		"pyproject.toml":  "[project]\nname = \"checkout-py\"\n",
		"app/__init__.py": "",
		"app/client.py":   "import json\nimport urllib.request\n\nbase = \"http://billing.internal\"\nbody = json.dumps({\"amount\": 100}).encode()\nreq = urllib.request.Request(base + \"/charge\", data=body, method=\"POST\")\n",
	})
	ri, err := NewProvider().Open(OpenRequest{CWD: root, Mode: OpenTurnPreflight, Budget: time.Minute, HeadCommit: atCommit(headOne)})
	if err != nil {
		t.Fatal(err)
	}
	const route = graph.ID("contract:http:comp:billing-go:POST:/charge")
	var ends []string
	for _, e := range ri.Store.In(route, ri.Rev) {
		ends = append(ends, string(e.Src)+" "+string(e.Pred))
	}
	slices.Sort(ends)
	want := []string{
		string(graph.GlobalID("host.example/org/checkout-py", "file:app/client.py")) + " " + string(graph.Consumes),
		"sym:go:internal/api:func:Handle " + string(graph.Exposes),
		"sym:go:internal/api:func:Routes " + string(graph.Exposes),
	}
	slices.Sort(want)
	if !slices.Equal(ends, want) {
		var all []string
		for _, e := range ri.Store.Edges(ri.Rev) {
			if strings.HasPrefix(string(e.Dst), "contract:") {
				all = append(all, string(e.Src)+" "+string(e.Pred)+" "+string(e.Dst))
			}
		}
		t.Errorf("the ends of %s are %v, want %v\nevery contract edge: %v", route, ends, want, all)
	}
	// Both a request that names the handler's file and one that names the
	// exact target symbol Charge reach the route and the sibling Python client.
	for prompt, wants := range map[string][]string{
		"Change what Handle in internal/api/handler.go answers":          {"internal/api/handler.go", "app/client.py", "org/checkout-py"},
		"Add currency validation to Charge in internal/charge/charge.go": {"internal/charge/batch.go", "internal/api/handler.go", "app/client.py", "org/checkout-py"},
	} {
		res, ok := ri.TurnBrief(TurnBriefRequest{Prompt: prompt, Options: engine.Options{IDF: true}})
		for _, w := range wants {
			if text := res.Brief.Text(); !ok || !strings.Contains(text, w) {
				t.Errorf("%q: the brief (%v) does not name %s (seeds %+v, %d reached):\n%s", prompt, ok, w, res.Brief.Seeds, res.Brief.Neighborhood, text)
			}
		}
	}
}

// The question a build asks before it lists a store's edges for its ends
// (joinAutoWorkspace) is answered as the list would answer it: a store of
// calls alone has no end edge and no end, a route served or a table read has
// both, and a route taken back has neither again. Break: leave graph.Reads
// out of hasEndEdge's predicates, and the store whose one end is a table it
// reads is taken to have none, so nothing beside it is ever joined to it.
func TestHasEndEdge_IsWhetherEndsOfWouldFindAny(t *testing.T) {
	rev := graph.RevCommit(headOne)
	route := graph.ContractID("http", graph.UnknownScope, graph.HTTPCanonical("POST", "/charge"))
	call := graph.Edge{Src: "sym:go:api:func:Handle", Pred: graph.Calls, Dst: "sym:go:charge:func:Charge", Tier: graph.Proven, Conf: 1, Rev: rev}
	serves := graph.Edge{Src: "sym:go:api:func:Handle", Pred: graph.Exposes, Dst: route, Tier: graph.Inferred, Conf: 0.9, Rev: rev}
	reads := graph.Edge{Src: "file:app/store.py", Pred: graph.Reads, Dst: "tbl:charges", Tier: graph.Inferred, Conf: 0.9, Rev: rev}
	for _, c := range []struct {
		name  string
		edges []graph.Edge
		want  bool
	}{
		{"calls alone", []graph.Edge{call}, false},
		{"a route served", []graph.Edge{call, serves}, true},
		{"a table read", []graph.Edge{call, reads}, true},
	} {
		s := graph.NewStore()
		for _, e := range c.edges {
			s.AssertEdge(e)
		}
		if got, ends := hasEndEdge(s, rev), endsOf(s, rev, &Workspace{}, "host.example/org/billing"); got != c.want || got != (len(ends) > 0) {
			t.Errorf("%s: hasEndEdge = %v with %d ends, want %v", c.name, got, len(ends), c.want)
		}
	}
	s := graph.NewStore()
	s.AssertEdge(call)
	s.AssertEdge(serves)
	s.RetractEdge(serves.Src, serves.Pred, serves.Dst, rev)
	if ends := endsOf(s, rev, &Workspace{}, "host.example/org/billing"); hasEndEdge(s, rev) || len(ends) != 0 {
		t.Errorf("a route taken back: hasEndEdge = %v with %d ends, want neither", hasEndEdge(s, rev), len(ends))
	}
}

// headOne and headTwo are two commits, each a word a brief's revision may be.
const headOne, headTwo = "c0ffee000001", "c0ffee000002"

func atCommit(c string) func(string) (string, error) {
	return func(string) (string, error) { return c, nil }
}

// An index built for a root at a commit is one store, handed to every
// opening of the two while it is fresh: no opening is given a copy, and none
// writes in the checkout. Break: build per opening, and the two stores differ.
func TestProvider_OpenBuildsOnceAndSharesTheStore(t *testing.T) {
	top := t.TempDir()
	root := chargeRepo(t, top)
	before := pathsUnder(t, top)
	p := NewProvider()
	req := OpenRequest{CWD: filepath.Join(root, "internal", "charge"), Mode: OpenTurnPreflight, HeadCommit: atCommit(headOne)}
	one, err := p.Open(req)
	if err != nil {
		t.Fatal(err)
	}
	if !one.Auto || one.Header.Rev.Commit != headOne || one.Rev != graph.RevCommit(headOne) || one.Header.Repo != "host.example/org/billing-go" {
		t.Fatalf("opened %+v at %v, want billing-go built at its commit", one.Header, one.Rev)
	}
	if _, ok := one.Store.Edge("sym:go:internal/api:func:Handle", graph.Calls, "sym:go:internal/charge:func:Charge", one.Rev); !ok {
		t.Errorf("the call across packages is not in the index: %v", one.Store.In("sym:go:internal/charge:func:Charge", one.Rev))
	}
	req.Mode = OpenMidTurnFast
	two, err := p.Open(req)
	if err != nil {
		t.Fatal(err)
	}
	if two.Store != one.Store {
		t.Error("a second opening of the root at its commit was given a store of its own")
	}
	two.Header.Producers["go"] = "changed"
	if three, _ := p.Open(req); three == nil || three.Header.Producers["go"] == "changed" {
		t.Error("one opening's header is another's")
	}
	req.HeadCommit = atCommit(headTwo)
	if other, err := p.Open(req); err != nil || other.Store == one.Store || other.Header.Rev.Commit != headTwo {
		t.Errorf("an opening at another commit: %v, the first commit's store %v", err, other != nil && other.Store == one.Store)
	}
	if after := pathsUnder(t, top); !slices.Equal(after, before) {
		t.Errorf("opening wrote in the checkout:\nbefore %v\nafter  %v", before, after)
	}

	// A hook builds for a git checkout alone, and only where it is let.
	plain := t.TempDir()
	put(t, filepath.Join(plain, "go.mod"), "module m\n")
	if _, err := p.Open(OpenRequest{CWD: plain, Mode: OpenTurnPreflight}); !errors.Is(err, ErrNoRepoIndex) {
		t.Errorf("a directory in no repository: %v, want ErrNoRepoIndex", err)
	}
	if ri, err := p.Open(OpenRequest{CWD: plain, Mode: OpenCLIOrMCP}); err != nil || !ri.Auto {
		t.Errorf("a typed verb in a directory in no repository: %v", err)
	}
	asked := ""
	req.AllowAuto = func(_, r string) bool { asked = r; return false }
	if _, err := p.Open(req); !errors.Is(err, ErrNoRepoIndex) || asked == "" {
		t.Errorf("an index that may not be built: %v, asked for %q", err, asked)
	}
}

// The session's overlay groups are replayed over an index that is the
// caller's alone, read at the last of them. Break: replay over the shared
// store, and the next opening reads another session's edit.
func TestProvider_OverlaysAreReplayedOverAPrivateIndex(t *testing.T) {
	root := chargeRepo(t, t.TempDir())
	p := NewProvider()
	req := OpenRequest{CWD: root, SessionID: "s1", Mode: OpenMidTurnFast, Budget: time.Minute, HeadCommit: atCommit(headOne)}
	base, err := p.Open(req)
	if err != nil {
		t.Fatal(err)
	}
	og, ok := base.BuildMutationOverlay(events.LandedMutation{SessionID: "s1", ToolUseID: "t1", RelPath: "internal/charge/charge.go", LandedSeq: 7},
		[]byte("package charge\n\n// Charge takes the amount.\nfunc Charge(amount int) error { return nil }\n\n// Refund gives it back.\nfunc Refund() {}\n"))
	if !ok || og.Kind != graph.OverlayLanded || og.Session != "s1" || og.ToolUseID != "t1" || og.File != "file:internal/charge/charge.go" || og.Commit != headOne || og.Seq != 7 || len(og.Recs) == 0 || og.Digest == "" {
		t.Fatalf("the overlay of an edited Go file: %+v, %v", og, ok)
	}
	if _, ok := base.BuildMutationOverlay(events.LandedMutation{RelPath: "README.md", LandedSeq: 8}, []byte("x\n")); ok {
		t.Error("a file no reader claims has an overlay")
	}
	req.OverlayGroups = []graph.OverlayGroup{og}
	mine, err := p.Open(req)
	if err != nil {
		t.Fatal(err)
	}
	const refund = graph.ID("sym:go:internal/charge:func:Refund")
	if mine.Store == base.Store || mine.Rev != graph.RevOverlay(headOne, 7) {
		t.Fatalf("an opening with overlays: shared %v, at %v", mine.Store == base.Store, mine.Rev)
	}
	if _, ok := mine.Store.Node(refund, mine.Rev); !ok {
		t.Error("the edit's declaration is not read at the overlay")
	}
	if _, ok := base.Store.Node(refund, graph.RevOverlay(headOne, 7)); ok {
		t.Error("the shared store holds one session's edit")
	}
}

// The header a session reads is the saved index's first line, else the head
// its first prompt kept for the repository, under the root as the prompt
// spelled it. Break: read the head by a name of its own, and a cold
// repository has no header between two tool calls.
func TestProvider_HeaderOnlyReadsTheSavedIndexElseTheSessionsHead(t *testing.T) {
	root := chargeRepo(t, t.TempDir())
	st := t.TempDir()
	p := NewProvider()
	cwd := filepath.Join(root, "internal", "charge")
	if _, _, ok := p.HeaderOnly(st, "s1", cwd); ok {
		t.Fatal("a cold repository with no head has a header")
	}
	head := filepath.Join(graph.UnitBriefDir(st, "s1"), graph.IndexHeadFileName(root))
	put(t, head, `{"v":1,"repo":"host.example/org/billing-go","commit":"c1","auto":true,"producers":{"go":"gosource/v1","cobol":"x"}}`)
	h, at, ok := p.HeaderOnly(st, "s1", cwd)
	if !ok || at != root || h.Repo != "host.example/org/billing-go" || h.Rev.Commit != "c1" || h.Producers["go"] != "gosource/v1" || len(h.Producers) != 1 {
		t.Fatalf("the session's head read as %+v at %q, %v", h, at, ok)
	}
	if _, _, ok := p.HeaderOnly(st, "s2", cwd); ok {
		t.Error("another session reads this one's head")
	}
	if _, at, onDisk, ok := p.SessionHeader(st, "s1", cwd); !ok || onDisk || at != root {
		t.Errorf("the session's head read at %q, saved %v, %v: want the head, of no saved index", at, onDisk, ok)
	}
	for name, text := range map[string]string{
		"another version": `{"v":2,"repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"no commit":       `{"v":1,"repo":"r","commit":"","auto":true,"producers":{}}`,
		"no repository":   `{"v":1,"commit":"c1","auto":true,"producers":{}}`,
		"not an object":   `[1]`,
		"torn":            `{"v":1,"repo":"r","comm`,
	} {
		if _, _, ok := ScanIndexHead([]byte(text)); ok {
			t.Errorf("%s reads as a head: %s", name, text)
		}
	}
	if _, auto, ok := ScanIndexHead([]byte(`{"v":1,"repo":"r","commit":"c1","auto":false,"producers":null}`)); !ok || auto {
		t.Errorf("a head of a saved index: ok %v, auto %v", ok, auto)
	}

	// A saved index is read first, and by its own first line.
	saved(t, filepath.Dir(root), filepath.Base(root), "saved/rid", "c9", graph.NewStore())
	h, at, ok = p.HeaderOnly(st, "s1", cwd)
	if !ok || at != root || h.Repo != "saved/rid" || h.Rev.Commit != "c9" {
		t.Errorf("with an index saved: %+v at %q, %v", h, at, ok)
	}
	if h, at, onDisk, ok := p.SessionHeader(st, "s1", cwd); !ok || !onDisk || at != root || h.Rev.Commit != "c9" {
		t.Errorf("with an index saved, the session's header: %+v at %q, saved %v, %v", h, at, onDisk, ok)
	}
}

// The session's index head is a closed object: the five keys its writer
// leaves, each once, an auto that is a boolean and producers that are
// strings, in no more bytes than the cap. Break: read the keys that are named
// and pass over the rest (the reader before this one), and a head with a key
// of another format, or a producer that is a number, reads as this one.
func TestScanIndexHead_IsClosed(t *testing.T) {
	const good = `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":"gosource/v1","cobol":"x"}}`
	h, auto, ok := ScanIndexHead([]byte(good))
	if !ok || !auto || h.Repo != "r" || h.Rev.Commit != "c1" || h.Producers["go"] != "gosource/v1" || len(h.Producers) != 1 {
		t.Fatalf("the head as written: %+v, auto %v, %v", h, auto, ok)
	}
	if _, _, ok := ScanIndexHead([]byte(good + "\n")); !ok {
		t.Error("a head with a newline after it does not read")
	}
	if h, auto, ok := ScanIndexHead([]byte(`{"producers":{},"commit":"c1","repo":"r","v":1}`)); !ok || auto || h.Repo != "r" || len(h.Producers) != 0 {
		t.Errorf("the named keys in another order, with no auto: %+v, auto %v, %v", h, auto, ok)
	}
	long := `{"v":1,"repo":"` + strings.Repeat("r", MaxIndexHeadBytes) + `","commit":"c1","auto":true,"producers":{}}`
	for name, text := range map[string]string{
		"a key the shape does not name":   `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{},"extra":1}`,
		"an unnamed key first":            `{"extra":1,"v":1,"repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"a key named twice":               `{"v":1,"repo":"x","repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"the version named twice":         `{"v":2,"v":1,"repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"a key written with an escape":    `{"v":1,"\u0072epo":"r","commit":"c1","auto":true,"producers":{}}`,
		"an auto that is a string":        `{"v":1,"repo":"r","commit":"c1","auto":"true","producers":{}}`,
		"an auto that is a number":        `{"v":1,"repo":"r","commit":"c1","auto":1,"producers":{}}`,
		"an auto that is null":            `{"v":1,"repo":"r","commit":"c1","auto":null,"producers":{}}`,
		"a producer that is a number":     `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":1}}`,
		"an unwired producer, a number":   `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":"gosource/v1","cobol":1}}`,
		"a producer that is an object":    `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":{"v":"gosource/v1"}}}`,
		"a producer that is null":         `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":null}}`,
		"producers that are a list":       `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":["go"]}`,
		"producers that are a string":     `{"v":1,"repo":"r","commit":"c1","auto":true,"producers":"go"}`,
		"a version that is a string":      `{"v":"1","repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"a repository that is a number":   `{"v":1,"repo":7,"commit":"c1","auto":true,"producers":{}}`,
		"a commit that is a list":         `{"v":1,"repo":"r","commit":["c1"],"auto":true,"producers":{}}`,
		"space between two members":       `{"v":1, "repo":"r","commit":"c1","auto":true,"producers":{}}`,
		"two heads":                       good + good,
		"a head over the cap":             long,
		"nothing":                         ``,
		"null":                            `null`,
		"an object with no member at all": `{}`,
	} {
		if h, _, ok := ScanIndexHead([]byte(text)); ok {
			t.Errorf("%s reads as a head (%+v): %.120s", name, h, text)
		}
	}
	// What a producer's string holds is its own: a quote, a brace or a comma
	// inside one is no member of the object.
	if h, _, ok := ScanIndexHead([]byte(`{"v":1,"repo":"r","commit":"c1","auto":true,"producers":{"go":"a\"},{\\","cobol":"1,2"}}`)); !ok || h.Producers["go"] != `a"},{\` {
		t.Errorf("a producer whose string holds quotes and braces: %+v, %v", h, ok)
	}
}

// An index the budget between two tool calls cut short is not the one a
// prompt's opening is handed, and neither is one read with a focus: each
// builds for itself, to its own budget. Break: keep every index built
// (Open before this one), and the prompt after a post reads an index with
// files refused, whose callers it then reports as none.
func TestProvider_AnIndexCutShortOrFocusedIsNotKeptForTheNextOpening(t *testing.T) {
	root := chargeRepo(t, t.TempDir())
	const handle, charge = graph.ID("sym:go:internal/api:func:Handle"), graph.ID("sym:go:internal/charge:func:Charge")
	p := NewProvider()
	short, err := p.Open(OpenRequest{CWD: root, Mode: OpenMidTurnFast, Budget: time.Nanosecond, HeadCommit: atCommit(headOne)})
	if err != nil || short.Header.Refused == 0 {
		t.Fatalf("an opening with no time to read: %v, refused %d, want every file refused", err, short.Header.Refused)
	}
	whole, err := p.Open(OpenRequest{CWD: root, Mode: OpenTurnPreflight, Budget: time.Minute, HeadCommit: atCommit(headOne)})
	if err != nil {
		t.Fatal(err)
	}
	if whole.Store == short.Store || whole.Header.Refused != 0 {
		t.Fatalf("the prompt's opening after one cut short: the same store %v, refused %d", whole.Store == short.Store, whole.Header.Refused)
	}
	if _, ok := whole.Store.Edge(handle, graph.Calls, charge, whole.Rev); !ok {
		t.Error("the prompt's index does not hold the call across packages")
	}
	// The whole index is kept, and a post that asks with no focus is handed it.
	if again, err := p.Open(OpenRequest{CWD: root, Mode: OpenMidTurnFast, Budget: time.Nanosecond, HeadCommit: atCommit(headOne)}); err != nil || again.Store != whole.Store {
		t.Errorf("a post after the prompt's opening: %v, the prompt's store %v", err, again != nil && again.Store == whole.Store)
	}

	// A whole index read between two calls with no focus is one any opening
	// would build, and is kept; one read with a focus is not.
	p = NewProvider()
	mid, err := p.Open(OpenRequest{CWD: root, Mode: OpenMidTurnFast, Budget: time.Minute, HeadCommit: atCommit(headOne)})
	if err != nil || mid.Header.Refused != 0 {
		t.Fatalf("a post's opening with time to read: %v", err)
	}
	if next, err := p.Open(OpenRequest{CWD: root, Mode: OpenTurnPreflight, Budget: time.Minute, HeadCommit: atCommit(headOne)}); err != nil || next.Store != mid.Store {
		t.Errorf("a whole index built between two calls is not kept: %v", err)
	}
	p = NewProvider()
	focused, err := p.Open(OpenRequest{CWD: root, Mode: OpenMidTurnFast, Budget: time.Minute, FocusDir: "internal/charge", HeadCommit: atCommit(headOne)})
	if err != nil || focused.Header.Refused != 0 {
		t.Fatalf("an opening with a focus: %v", err)
	}
	if _, ok := focused.Store.Edge(handle, graph.Calls, charge, focused.Rev); !ok {
		t.Error("an index read with a focus does not hold the call from outside it")
	}
	if next, err := p.Open(OpenRequest{CWD: root, Mode: OpenTurnPreflight, Budget: time.Minute, HeadCommit: atCommit(headOne)}); err != nil || next.Store == focused.Store {
		t.Errorf("an index read with a focus was kept for the next opening: %v", err)
	}
}

// An opening that names its root is built for that directory as it is
// spelled: no saved index is looked for above it and no repository walked up
// to. Break: look above it all the same, and a caller that has ruled out a
// saved index is handed one.
func TestProvider_AnExactRootIsBuiltForAsSpelled(t *testing.T) {
	top := t.TempDir()
	root := chargeRepo(t, top)
	saved(t, top, filepath.Base(root), "saved/rid", "c9", graph.NewStore())
	p := NewProvider()
	req := OpenRequest{CWD: root, Mode: OpenCLIOrMCP, HeadCommit: atCommit(headOne)}
	if ri, err := p.Open(req); err != nil || ri.Auto || ri.Header.Repo != "saved/rid" {
		t.Fatalf("an opening under a saved index: %v, want the saved one", err)
	}
	req.ExactRoot = true
	ri, err := p.Open(req)
	if err != nil || !ri.Auto || ri.Root != root || ri.Header.Rev.Commit != headOne {
		t.Fatalf("an opening that names its root: %v, %+v", err, ri)
	}
	// No repository is walked up to: a hook that names a directory inside one
	// as its root has named no checkout.
	req.CWD, req.Mode = filepath.Join(root, "internal", "charge"), OpenTurnPreflight
	if _, err := p.Open(req); !errors.Is(err, ErrNoRepoIndex) {
		t.Errorf("a hook's opening of a root that is no checkout: %v, want ErrNoRepoIndex", err)
	}
}

// keptFiles collects what SyncSessionArtifacts hands its writer.
type keptFiles map[string]string

func (k keptFiles) write(path string, data []byte) error {
	k[filepath.Base(path)] = string(data)
	return nil
}

func syncRequest(st string, kept keptFiles) ArtifactSyncRequest {
	return ArtifactSyncRequest{StoreRoot: st, SessionID: "s1", MaxUnits: 8,
		EncodeHead: func(h graph.Header, auto bool) ([]byte, error) { return []byte("head " + h.Rev.Commit), nil },
		EncodeUnit: func(unit, first graph.ID, tier graph.Tier, ub engine.Brief) ([]byte, error) {
			if first != ub.FirstKey() || tier == "" {
				return nil, errors.New("the first row is not the brief's")
			}
			return []byte(string(unit) + "\n" + ub.Text()), nil
		},
		WriteUnitFile: kept.write}
}

// A session keeps the head of an index built for it and, where its prompt
// named no unit, the briefs of the index's units, each under the name the
// post of a write reads; the provider writes none itself. The post's read
// then finds the kept brief, and with none kept reads the unit from the
// index. Break: keep a brief only for a unit the prompt named, and a cold
// repository's first edit has none.
func TestRepoIndex_SessionArtifactsAndTheUnitBriefOfALandedWrite(t *testing.T) {
	root := chargeRepo(t, t.TempDir())
	ri, err := NewProvider().Open(OpenRequest{CWD: root, Mode: OpenTurnPreflight, Budget: time.Minute, HeadCommit: atCommit(headOne)})
	if err != nil {
		t.Fatal(err)
	}
	st := t.TempDir()
	kept := keptFiles{}
	ri.SyncSessionArtifacts(syncRequest(st, kept))
	const unit = graph.ID("unit:go:internal/charge")
	name := graph.UnitBriefFileName(ri.Root, unit)
	if kept[graph.IndexHeadFileName(ri.Root)] != "head "+headOne {
		t.Errorf("the head kept: %q", kept[graph.IndexHeadFileName(ri.Root)])
	}
	if !strings.Contains(kept[name], "internal/api") {
		t.Fatalf("the brief kept for %s names no caller in another package:\n%s\nkept %d files", unit, kept[name], len(kept))
	}
	for n := range kept {
		if !graph.IsUnitBriefFileName(n) {
			t.Errorf("%q is no unit-brief name", n)
		}
	}
	if entries, _ := os.ReadDir(st); len(entries) != 0 {
		t.Errorf("the provider wrote under the store root: %v", entries)
	}

	// Units the prompt named are the only ones kept; a saved index keeps no
	// unit the prompt did not name.
	named := keptFiles{}
	req := syncRequest(st, named)
	req.Units = []graph.ID{"unit:go:internal/api"}
	ri.SyncSessionArtifacts(req)
	if _, ok := named[name]; ok || len(named) > 2 {
		t.Errorf("with a unit named, kept %v", named)
	}
	onDisk := *ri
	onDisk.Auto = false
	none := keptFiles{}
	onDisk.SyncSessionArtifacts(syncRequest(st, none))
	if len(none) != 1 {
		t.Errorf("a saved index with no unit named kept %v, want its head alone", none)
	}

	// The landed write: read from the index, the mutation itself carried.
	hit, ok := ri.UnitCallerBrief(events.LandedMutation{SessionID: "s1", RelPath: "internal/charge/charge.go", CWD: root, LandedSeq: 3, ScopeV5: true}, UnitBriefEnv{})
	if !ok || hit.Unit != unit || hit.Global != graph.GlobalID(ri.Header.Repo, unit) || hit.Mut.LandedSeq != 3 || !hit.Mut.ScopeV5 {
		t.Fatalf("the unit of a landed write, read from the index: %+v, %v", hit, ok)
	}
	if text := hit.Brief.Text(); !strings.Contains(text, "internal/api") || hit.Tier == "" {
		t.Errorf("the unit's brief names no caller in another package (tier %q):\n%s", hit.Tier, text)
	}
	// What the prompt's brief delivered is left out of a saved index's unit
	// brief, and kept in the brief of an index built for the session, which
	// the post would otherwise read whole from the index again.
	told := syncRequest(st, nil)
	told.Units, told.Prompt = []graph.ID{unit}, hit.Brief
	whole, cut := keptFiles{}, keptFiles{}
	told.WriteUnitFile = whole.write
	ri.SyncSessionArtifacts(told)
	told.WriteUnitFile = cut.write
	onDisk.SyncSessionArtifacts(told)
	if _, ok := cut[name]; ok || !strings.Contains(whole[name], "internal/api") {
		t.Errorf("against a prompt that named the caller, the built index kept %q and the saved one %q", whole[name], cut[name])
	}
	// A brief the session keeps for the unit is not this read's answer: the
	// caller judges that file (it may be of a commit the checkout has left),
	// and the unit is read from the index whatever is kept.
	put(t, filepath.Join(graph.UnitBriefDir(st, "s1"), name), "a brief of another commit")
	hit, ok = ri.UnitCallerBrief(events.LandedMutation{SessionID: "s1", Actor: events.Actor{AgentID: "a1"}, RelPath: "internal/charge/charge.go", CWD: root, LandedSeq: 4, ScopeV5: false}, UnitBriefEnv{})
	if !ok || !strings.Contains(hit.Brief.Text(), "internal/api") || hit.Mut.Actor.AgentID != "a1" || hit.Mut.LandedSeq != 4 {
		t.Errorf("the unit of a landed write, with a brief kept: %+v, %v", hit, ok)
	}
	if _, ok := ri.UnitCallerBrief(events.LandedMutation{SessionID: "s1", RelPath: "README.md", CWD: root, LandedSeq: 5, ScopeV5: true}, UnitBriefEnv{}); ok {
		t.Error("a file no reader claims has a unit brief")
	}
}

// The checkouts a landed change is held against are the ones the join
// reads: those beside the root, each repository once, and none for a
// directory a test runner numbers. Break: list every directory beside the
// root, and a second clone of one repository reads as another reader.
func TestWireTrees_AreTheCheckoutsTheJoinReads(t *testing.T) {
	top := t.TempDir()
	root := chargeRepo(t, top)
	py := gitRepo(t, top, "checkout-py", map[string]string{"pyproject.toml": "[project]\nname = \"checkout\"\n"})
	gitRepo(t, top, "checkout-py-again", map[string]string{".git/config": "[remote \"origin\"]\n\turl = https://host.example/org/checkout-py.git\n"})
	gitRepo(t, top, "007", map[string]string{"a.txt": "x\n"})
	put(t, filepath.Join(top, "notes", "a.txt"), "no repository\n")
	var got []string
	for _, tr := range WireTrees(root) {
		got = append(got, tr.Label+"="+tr.Dir)
	}
	sameLines(t, "the trees of billing-go", got, []string{"=" + root, "checkout-py=" + py})

	numbered := gitRepo(t, top, "123", map[string]string{"a.txt": "x\n"})
	if trees := WireTrees(numbered); len(trees) != 1 {
		t.Errorf("a numbered directory has neighbours: %v", trees)
	}

	// A workspace decides, whatever stands beside the root: the checkout it
	// lists is one, and the one it does not list is none.
	put(t, filepath.Join(top, filepath.FromSlash(WorkspaceFile)),
		`{"schema":1,"repos":[{"rid":"host.example/org/billing-go","path":"billing-go"},{"rid":"host.example/org/007","path":"007"}]}`)
	if _, dir, err := ReadWorkspace(root); err != nil || dir != top {
		t.Fatalf("the workspace reads from %q: %v", dir, err)
	}
	got = got[:0]
	for _, tr := range WireTrees(root) {
		got = append(got, tr.Label)
	}
	sameLines(t, "the trees a workspace lists", got, []string{"", "007"})
}

// A change that concerns no wire name and takes out no guard meets nothing,
// and the packages of a repository with no platform log are not judged.
// Break: read the log's path as set, and a cold repository's packages read
// as unreadable.
func TestRepoIndex_WireFencesAndPackageFactsOfAColdRepository(t *testing.T) {
	root := chargeRepo(t, t.TempDir())
	ri := &RepoIndex{Root: root}
	set := ri.CheckWireAndFences(events.LandedMutation{RelPath: "internal/charge/charge.go"}, lang.LandedChange{From: []string{"return nil"}, To: []string{"return err"}})
	if set.HasNote || set.HasFence || len(set.Worktrees) != 0 || set.Gone != 0 {
		t.Errorf("a plain change in a cold repository meets %+v", set)
	}
	res := ri.PackageFacts([]string{"internal/charge/charge.go"}, time.Second)
	if res.Log != platform.LogNone || len(res.Families) != 1 || res.Families[0].Facts != platform.FactsUnknown {
		t.Errorf("the packages of a repository with no log: %+v", res)
	}
}
