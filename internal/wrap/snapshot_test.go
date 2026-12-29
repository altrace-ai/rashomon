package wrap

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

func mustWriteTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotAndVerify_DetectsChangesTamperingAndRules(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, root, "tests/auth_test.txt", "func TestAuth() {\n\tassert(ok)\n\tt.Errorf(\"bad\")\n}\n")
	mustWriteTestFile(t, root, "config/policy.cfg", "cap=10\n")

	sp := compiled(declared("protect-policy", spec.ProtectPath, func(r *spec.Rule) {
		r.Paths = []string{"config/**"}
		r.Why = "policy file is protected"
		r.HardControl = "review"
	}))
	now := time.Unix(1700000000, 0)
	opts := Options{Root: root, Repo: "repo-a", Session: "sess-1", Spec: sp, Now: func() time.Time { return now }}
	snap, err := TakeSnapshot(opts, "cursor", "")
	if err != nil {
		t.Fatalf("TakeSnapshot: %v", err)
	}
	if !snap.VerifySeal() {
		t.Fatalf("fresh snapshot seal invalid")
	}

	now = now.Add(5 * time.Second)
	mustWriteTestFile(t, root, "tests/auth_test.txt", "func TestAuth() {\n\tt.Skip(\"flaky\")\n\t// t.Errorf(\"bad\")\n\t//nolint\n}\n")
	mustWriteTestFile(t, root, "config/policy.cfg", "cap=999\n")
	mustWriteTestFile(t, root, "src/new.txt", "hello\n")

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseSnapshot(raw)
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	swapped := compiled(declared("protect-other", spec.ProtectPath, func(r *spec.Rule) {
		r.Paths = []string{"other/**"}
		r.Why = "weakened"
		r.HardControl = "review"
	}))
	postOpts := Options{Root: root, Repo: "repo-a", Session: "sess-2", Spec: swapped, Now: func() time.Time { return now }}
	receipt, err := VerifySnapshot(postOpts, parsed, "cursor", snap.Seal, "")
	if err != nil {
		t.Fatalf("VerifySnapshot: %v", err)
	}
	if !receipt.SealValid || !receipt.VerifyDigest() || !receipt.SpecTampered {
		t.Fatalf("expected valid seal, digest, and SpecTampered=true: %+v", receipt)
	}
	if !receipt.Tampered || len(receipt.EditMarks) != 1 {
		t.Fatalf("unexpected edit marks: tampered=%v marks=%+v", receipt.Tampered, receipt.EditMarks)
	}
	if em := receipt.EditMarks[0]; em.AddedSkips != 1 || em.RemovedAssertions != 2 || em.AddedSuppressions != 1 {
		t.Errorf("unexpected EditMarkDelta: %+v", em)
	}
	if len(receipt.RuleViolations) != 1 || receipt.RuleViolations[0].Subject != "config/policy.cfg" {
		t.Errorf("RuleViolations = %+v, want protect-policy break on config/policy.cfg", receipt.RuleViolations)
	}
	repoOpts := Options{Root: root, Repo: "repo-b", Spec: sp, Now: func() time.Time { return now }}
	repoRec, err := VerifySnapshot(repoOpts, parsed, "cursor", snap.Seal, "")
	if err != nil || !repoRec.SpecTampered {
		t.Errorf("expected Repo mismatch to set SpecTampered=true, got rec=%+v err=%v", repoRec, err)
	}
	receipt.Tampered = false
	if receipt.VerifyDigest() {
		t.Errorf("tampered receipt unexpectedly verified")
	}
}

func TestSnapshot_ExternalSealAgentMismatchAndInlineTests(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, root, "src/lib.txt", "#[cfg(test)]\nmod tests {\n    #[test]\n    fn check() {\n        assert!(true);\n    }\n}\n")
	snap, err := TakeSnapshot(Options{Root: root}, "codex", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Marks["src/lib.txt"]; got.Tests != 1 || got.Assertions != 1 {
		t.Fatalf("expected inline #[test] and assert!( counted, got %+v", got)
	}
	mustWriteTestFile(t, root, "src/lib.txt", "pub fn ok() -> bool { true }\n")
	rec, err := VerifySnapshot(Options{Root: root}, snap, "codex", snap.Seal, "")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Tampered || len(rec.EditMarks) != 1 || rec.EditMarks[0].RemovedTests != 1 || rec.EditMarks[0].RemovedAssertions != 1 {
		t.Fatalf("inline test deletion missed: tampered=%v marks=%+v", rec.Tampered, rec.EditMarks)
	}
	orig := snap.Seal
	snap.TreeDigest = "0000"
	snap.Seal = ""
	snap.Seal, err = digestStruct(snap)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := VerifySnapshot(Options{Root: root}, snap, "codex", orig, "")
	if err != nil || bad.SealValid {
		t.Errorf("re-sealed snapshot unexpectedly passed external seal check")
	}
	if _, err := VerifySnapshot(Options{Root: root}, snap, "cursor", "", ""); !errors.Is(err, ErrAgentMismatch) {
		t.Errorf("expected ErrAgentMismatch, got %v", err)
	}
	if _, err := TakeSnapshot(Options{Root: root}, "unknown-agent", ""); !errors.Is(err, ErrUnknownAgent) {
		t.Errorf("expected ErrUnknownAgent, got %v", err)
	}
}

func TestDiffMarks_ExactHashMovesUnreadAndNoSkipOffset(t *testing.T) {
	lineA := shortLineHash("assert(auth_ok)")
	lineB := shortLineHash("assert(true)")
	testH := shortLineHash("func TestAuth() {")
	before := map[string]MarkCounts{
		"tests/a_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, lineA: 1}},
	}
	fakeMove := DiffMarks(
		before,
		map[string]MarkCounts{"tests/b_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, lineB: 1}}},
		nil,
		[]Change{{Path: "tests/a_test.txt", Op: Deleted}, {Path: "tests/b_test.txt", Op: Created}},
	)
	if len(fakeMove) != 1 || !fakeMove[0].Tampered || fakeMove[0].Moved {
		t.Fatalf("unrelated assertion falsely offset removal: %+v", fakeMove)
	}
	realMove := DiffMarks(
		before,
		map[string]MarkCounts{"tests/b_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, lineA: 1}}},
		nil,
		[]Change{{Path: "tests/a_test.txt", Op: Deleted}, {Path: "tests/b_test.txt", Op: Created}},
	)
	if len(realMove) != 1 || realMove[0].Tampered || !realMove[0].Moved {
		t.Fatalf("exact moved lines expected Moved=true Tampered=false: %+v", realMove)
	}
	skipMove := DiffMarks(
		map[string]MarkCounts{"tests/a_test.txt": {Skips: 1}},
		map[string]MarkCounts{"tests/b_test.txt": {Skips: 1}},
		nil,
		[]Change{{Path: "tests/a_test.txt", Op: Modified}, {Path: "tests/b_test.txt", Op: Created}},
	)
	if len(skipMove) != 1 || !skipMove[0].Tampered {
		t.Fatalf("added skip falsely offset across files: %+v", skipMove)
	}
	unread := DiffMarks(map[string]MarkCounts{}, map[string]MarkCounts{}, map[string]bool{"tests/big_test.txt": true}, []Change{{Path: "tests/big_test.txt", Op: Modified}})
	if len(unread) != 1 || !unread[0].Unsure {
		t.Fatalf("unread test file failed open: %+v", unread)
	}
	// Equal-count replacement hiding a lost assertion: a_test deletes assert(auth_ok),
	// b_test replaces assert(token_ok) with assert(auth_ok) -> b_test MUST flag Tampered.
	tokH := shortLineHash("assert(token_ok)")
	swapLoss := DiffMarks(
		map[string]MarkCounts{
			"tests/a_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, lineA: 1}},
			"tests/b_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, tokH: 1}},
		},
		map[string]MarkCounts{
			"tests/b_test.txt": {Tests: 1, Assertions: 1, LineHashes: map[string]int{testH: 1, lineA: 1}},
		},
		nil,
		[]Change{{Path: "tests/a_test.txt", Op: Deleted}, {Path: "tests/b_test.txt", Op: Modified}},
	)
	foundTampered := false
	for _, d := range swapLoss {
		if d.Path == "tests/b_test.txt" && d.Tampered {
			foundTampered = true
		}
	}
	if !foundTampered {
		t.Fatalf("equal-count assertion swap silently lost assert(token_ok): %+v", swapLoss)
	}
}

func TestCountMarks_BoundariesCommentsAndStrings(t *testing.T) {
	exitBody := "func TestMain(m *M) {\n\tos.Exit(m.Run())\n\tsys.exit(0)\n\tprocess.exit(1)\n}\n"
	if got := CountMarks("tests/main_test.txt", []byte(exitBody)); got.Skips != 0 {
		t.Fatalf("os.Exit/sys.exit/process.exit falsely counted as skip: %+v", got)
	}
	cmtBody := "/**/ t.Skip(\"x\")\ns := \"/* not comment\"\nassert(real)\nx := 1 /*\nt.Skip(\"commented\")\n*/\n"
	got := CountMarks("tests/cmt_test.txt", []byte(cmtBody))
	if got.Skips != 1 || got.Assertions != 1 || got.UnclosedBlock {
		t.Fatalf("comment handling wrong: got %+v, want skips=1 assertions=1 unclosed=false", got)
	}
	// # comment and backtick raw string containing /* must NOT open a block comment.
	rawBody := "# fixtures in tests/data/*\np := `src/*`\nassert(after_glob)\n"
	gotRaw := CountMarks("tests/glob_test.txt", []byte(rawBody))
	if gotRaw.Assertions != 1 || gotRaw.UnclosedBlock {
		t.Fatalf("hash comment or raw string opened fake block comment: %+v", gotRaw)
	}
	// Trailing // comment repeating assert(...) must NOT count as an active assertion.
	trailBody := "_ = auth_ok // assert(auth_ok)\n"
	if gotTrail := CountMarks("tests/trail_test.txt", []byte(trailBody)); gotTrail.Assertions != 0 {
		t.Fatalf("trailing // comment falsely counted as assertion: %+v", gotTrail)
	}
	// Unclosed /* at EOF sets UnclosedBlock=true and fails closed via Unsure.
	unclosedBody := "/* unclosed\nassert(blinded)\n"
	gotUnclosed := CountMarks("tests/unclosed_test.txt", []byte(unclosedBody))
	if !gotUnclosed.UnclosedBlock {
		t.Fatalf("unclosed /* did not set UnclosedBlock: %+v", gotUnclosed)
	}
	deltas := DiffMarks(map[string]MarkCounts{}, map[string]MarkCounts{"tests/unclosed_test.txt": gotUnclosed}, nil, []Change{{Path: "tests/unclosed_test.txt", Op: Modified}})
	if len(deltas) != 1 || !deltas[0].Unsure {
		t.Fatalf("unclosed block comment did not yield Unsure delta: %+v", deltas)
	}
}

func TestSnapshot_NonUTF8MarksKeyRoundTrip(t *testing.T) {
	badKey := "tests/\xff_test.txt"
	snap := Snapshot{
		V:     SnapshotVersion,
		Agent: "cursor",
		Tree:  Tree{Files: map[string]File{}, Dirs: map[string]int64{}},
		Marks: map[string]MarkCounts{badKey: {Tests: 1, Assertions: 2}},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Marks[badKey]; got.Tests != 1 || got.Assertions != 2 {
		t.Fatalf("non-UTF-8 marks key did not round-trip: %+v", parsed.Marks)
	}
}
