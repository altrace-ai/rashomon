package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func seedGraphFile(t *testing.T, repoDir string, commit string, build func(s *graph.Store, rev graph.Rev)) {
	t.Helper()
	s := graph.NewStore()
	rev := graph.RevCommit(commit)
	build(s, rev)
	if err := graph.SaveFile(repoDir, s, graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: commit}}); err != nil {
		t.Fatal(err)
	}
}

func TestGraphCollisions_SemanticLiveSessionsWriteSkew(t *testing.T) {
	mainDir, _ := collisionTrees(t, map[string]string{
		"api/charge.txt":   "route POST /v1/charge\n",
		"web/checkout.txt": "fetch POST /v1/charge\n",
		"docs/readme.txt":  "hello\n",
	})
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("RASHOMON_HOME", home)
	t.Setenv("RASHOMON_RECORD_SCOPE", store.RecordScopeV5)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecordScopeMarker(home, store.RecordScopeV5); err != nil {
		t.Fatal(err)
	}
	_, common, err := baseline.GitDirsErr(baseline.Key(mainDir))
	if err != nil {
		t.Fatal(err)
	}
	seedGraphFile(t, mainDir, "abc123", func(s *graph.Store, rev graph.Rev) {
		api := graph.FileID("api/charge.txt")
		web := graph.FileID("web/checkout.txt")
		route := graph.ID("contract:route:POST /v1/charge")
		tbl := graph.ID("tbl:invoices")
		ev := graph.ID("contract:event:charge.created")
		fl := graph.ID("contract:flag:strict_tax")
		for _, n := range []graph.Node{
			{ID: api, Kind: "file", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: web, Kind: "file", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: route, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: tbl, Kind: "table", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: ev, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: fl, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
		} {
			s.AssertNode(n)
		}
		for _, e := range []graph.Edge{
			{Src: api, Pred: graph.Exposes, Dst: route, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: web, Pred: graph.Consumes, Dst: route, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: api, Pred: graph.Writes, Dst: tbl, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: web, Pred: graph.Reads, Dst: tbl, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: api, Pred: graph.Publishes, Dst: ev, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: web, Pred: graph.Subscribes, Dst: ev, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: api, Pred: graph.Exposes, Dst: fl, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: web, Pred: graph.Reads, Dst: fl, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
		} {
			s.AssertEdge(e)
		}
	})
	now := time.Now()
	if err := store.TouchLiveSession(home, store.LiveSessionEntry{Session: "sess-a", CommonDir: common, Worktree: mainDir, Paths: []string{"api/charge.txt"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchLiveSession(home, store.LiveSessionEntry{Session: "sess-b", CommonDir: common, Worktree: mainDir, Paths: []string{"web/checkout.txt"}}, now); err != nil {
		t.Fatal(err)
	}

	out, errs, code := said(t, "graph", "collisions", "--semantic", "--json", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("semantic json: exit %d, %s\n%s", code, errs, out)
	}
	var rep graphCollisionsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out)
	}
	if rep.Status != "write_skew" || rep.LiveSessions != 2 || len(rep.SemanticSkews) != 4 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	kinds := map[string]bool{}
	for _, sk := range rep.SemanticSkews {
		kinds[sk.Kind] = true
		if sk.DeclFile != "api/charge.txt" || sk.UseFile != "web/checkout.txt" || sk.Source != "live_session" {
			t.Errorf("unexpected skew entry: %+v", sk)
		}
	}
	for _, want := range []string{"route", "table", "event", "flag"} {
		if !kinds[want] {
			t.Errorf("missing skew kind %q in %+v", want, rep.SemanticSkews)
		}
	}

	textOut, errs, code := said(t, "graph", "collisions", "--semantic", "--exit-code", mainDir)
	if code != exitFail || errs == "" {
		t.Fatalf("expected exit 1 on write-skew, got exit %d, %q", code, errs)
	}
	has(t, textOut, "write-skew [route] POST /v1/charge", "write-skew [table] invoices", "write-skew [event] charge.created", "write-skew [flag] strict_tax")
}

func TestGraphCollisions_SemanticDisjointReportsClean(t *testing.T) {
	mainDir, side := collisionTrees(t, map[string]string{
		"a.txt": "alpha\n",
		"b.txt": "beta\n",
	})
	t.Setenv("RASHOMON_HOME", filepath.Join(t.TempDir(), "empty-home"))
	collisionEdit(t, mainDir, "a.txt", "alpha", "alpha2")
	collisionEdit(t, side, "b.txt", "beta", "beta2")
	out, errs, code := said(t, "graph", "collisions", "--semantic", "--json", "--exit-code", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("expected clean exit 0, got %d, %q\n%s", code, errs, out)
	}
	var rep graphCollisionsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status != "disjoint" || len(rep.SemanticSkews) != 0 {
		t.Errorf("unexpected report: %+v", rep)
	}
}

func TestGraphCollisions_SemanticResolvesToAndExpiryAndIncomplete(t *testing.T) {
	mainDir, side := collisionTrees(t, map[string]string{
		"api/orders.txt":   "POST /v1/orders\n",
		"web/orders.txt":   "fetch /v1/orders\n",
		"web/checkout.txt": "fetch /v1/checkout\n",
	})
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("RASHOMON_HOME", home)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecordScopeMarker(home, store.RecordScopeV5); err != nil {
		t.Fatal(err)
	}
	_, common, err := baseline.GitDirsErr(baseline.Key(mainDir))
	if err != nil {
		t.Fatal(err)
	}
	seedGraphFile(t, mainDir, "def456", func(s *graph.Store, rev graph.Rev) {
		api := graph.FileID("api/orders.txt")
		web := graph.FileID("web/orders.txt")
		chk := graph.FileID("web/checkout.txt")
		exp := graph.ID("contract:http:comp:api:POST:/v1/orders")
		con := graph.ID("contract:http:?:POST:/v1/orders")
		may := graph.ID("contract:http:?:POST:/v1/checkout")
		for _, n := range []graph.Node{
			{ID: api, Kind: "file", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: web, Kind: "file", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: chk, Kind: "file", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: exp, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: con, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{ID: may, Kind: "contract", Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
		} {
			s.AssertNode(n)
		}
		for _, e := range []graph.Edge{
			{Src: api, Pred: graph.Exposes, Dst: exp, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: con, Pred: graph.ResolvesTo, Dst: exp, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: web, Pred: graph.Consumes, Dst: con, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: may, Pred: graph.MayResolveTo, Dst: exp, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
			{Src: chk, Pred: graph.Consumes, Dst: may, Tier: graph.Declared, Status: graph.Asserted, Rev: rev},
		} {
			s.AssertEdge(e)
		}
	})

	now := time.Now()
	if err := store.TouchLiveSession(home, store.LiveSessionEntry{Session: "s-api", CommonDir: common, Worktree: mainDir, Paths: []string{"api/orders.txt"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchLiveSession(home, store.LiveSessionEntry{Session: "s-web", CommonDir: common, Worktree: mainDir, Paths: []string{"web/orders.txt", "web/checkout.txt"}}, now); err != nil {
		t.Fatal(err)
	}

	out, errs, code := said(t, "graph", "collisions", "--semantic", "--json", mainDir)
	if code != exitOK || errs != "" {
		t.Fatalf("exit %d, %q\n%s", code, errs, out)
	}
	var rep graphCollisionsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Status != "write_skew" || len(rep.SemanticSkews) != 2 {
		t.Fatalf("expected 2 skews (ResolvesTo + MayResolveTo), got %+v", rep)
	}
	sawCertain, sawUncertain := false, false
	for _, sk := range rep.SemanticSkews {
		if sk.UseFile == "web/orders.txt" && !sk.Uncertain {
			sawCertain = true
		}
		if sk.UseFile == "web/checkout.txt" && sk.Uncertain {
			sawUncertain = true
		}
	}
	if !sawCertain || !sawUncertain {
		t.Errorf("expected both certain ResolvesTo and uncertain MayResolveTo skews: %+v", rep.SemanticSkews)
	}

	if err := store.WriteRecordScopeMarker(home, store.RecordScopeV4); err != nil {
		t.Fatal(err)
	}
	if got := loadLiveSessionsForRepo(common, now); len(got) != 0 {
		t.Errorf("expected 0 sessions under v4, got %+v", got)
	}
	future := now.Add(2 * store.LiveSessionTTL).UnixMilli()
	raw := []byte(`{"v":1,"sessions":[{"session":"f","common_dir":"/r","updated_unix_ms":` + jsonNum(future) + `,"paths":["a.txt"]},{"session":"m","common_dir":"/r","paths":["b.txt"]}]}`)
	if got := parseLiveSessionsScan(raw, now); len(got) != 0 {
		t.Errorf("expected future/missing sessions dropped, got %+v", got)
	}
	collisionGit(t, side, "checkout", "-q", "--orphan", "apart")
	collisionGit(t, side, "commit", "-q", "-m", "apart")
	out, errs, code = said(t, "graph", "collisions", "--semantic", "--json", "--exit-code", mainDir)
	if code != exitFail || !strings.Contains(errs, "incomplete") {
		t.Fatalf("expected incomplete exit 1, got %d, %q\n%s", code, errs, out)
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || rep.Status != "incomplete" || rep.NotCompared != 1 {
		t.Errorf("unexpected incomplete report: %+v (err %v)", rep, err)
	}
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestDeclaringFileOfNode_CycleDoesNotOverflow(t *testing.T) {
	s := graph.NewStore()
	rev := graph.RevCommit("c1")
	symA := graph.ID("sym:go:pkg:func:A")
	symB := graph.ID("sym:go:pkg:func:B")
	symC := graph.ID("sym:go:pkg:func:C")
	file := graph.FileID("pkg/ok.go")
	for _, id := range []graph.ID{symA, symB, symC, file} {
		s.AssertNode(graph.Node{ID: id, Kind: "sym", Tier: graph.Declared, Status: graph.Asserted, Rev: rev})
	}
	// Self-loop and mutual Declares cycle with no file ancestor.
	s.AssertEdge(graph.Edge{Src: symA, Pred: graph.Declares, Dst: symB, Tier: graph.Declared, Status: graph.Asserted, Rev: rev})
	s.AssertEdge(graph.Edge{Src: symB, Pred: graph.Declares, Dst: symA, Tier: graph.Declared, Status: graph.Asserted, Rev: rev})
	s.AssertEdge(graph.Edge{Src: symC, Pred: graph.Declares, Dst: symC, Tier: graph.Declared, Status: graph.Asserted, Rev: rev})

	if got := declaringFileOfNode(s, rev, symA); got != "" {
		t.Errorf("mutual cycle: got %q, want empty", got)
	}
	if got := declaringFileOfNode(s, rev, symC); got != "" {
		t.Errorf("self cycle: got %q, want empty", got)
	}

	// Cycle on one incoming edge while another incoming edge resolves to a file.
	s.AssertEdge(graph.Edge{Src: file, Pred: graph.Declares, Dst: symB, Tier: graph.Declared, Status: graph.Asserted, Rev: rev})
	if got := declaringFileOfNode(s, rev, symA); got != "pkg/ok.go" {
		t.Errorf("cycle + valid file branch: got %q, want pkg/ok.go", got)
	}
}
