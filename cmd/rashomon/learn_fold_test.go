package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// foldSaid is a line of session s by origin o.
func foldSaid(o trace.Origin, text string) trace.Step {
	return trace.Step{Kind: trace.Said, Session: "s", Origin: o, Text: text}
}

// foldKeyed stands in for intent.SaidDigest under the install key: a value no
// plain hash of the words gives.
func foldKeyed(words string) string { return "keyed:" + graph.ContentDigest([]byte("k\x00"+words)) }

// TestFold13_Root: the root is the first line the person typed in the main
// conversation, a queued one included; a summary, a machine's line, a signal
// and a subagent's line are never intents, and a compaction keeps the root.
func TestFold13_Root(t *testing.T) {
	queued := foldSaid(trace.OriginPerson, "queued first")
	queued.Queued = true
	stop := foldSaid(trace.OriginPerson, "stop")
	stop.Signal = trace.SignalInterrupt
	side := foldSaid(trace.OriginPerson, "sub")
	side.Sidechain = true
	for _, c := range []struct {
		name  string
		steps []trace.Step
		root  string // the root's words, "" for none
		at    int64  // the root's place among the steps
		n     int
	}{
		{"empty", nil, "", 0, 0},
		{"first person line", []trace.Step{foldSaid(trace.OriginPerson, "a"), foldSaid(trace.OriginPerson, "b")}, "a", 1, 2},
		{"queued prompt is the root", []trace.Step{queued, {Kind: trace.Text, Text: "ok"}, foldSaid(trace.OriginPerson, "later")}, "queued first", 1, 2},
		{"only a summary leaves no root", []trace.Step{foldSaid(trace.OriginUnknown, "summary"), foldSaid(trace.OriginMachine, "out")}, "", 0, 0},
		{"compaction in the middle keeps the root", []trace.Step{{Kind: trace.Entry, Session: "s"}, foldSaid(trace.OriginPerson, "root"),
			foldSaid(trace.OriginUnknown, "compact summary"), foldSaid(trace.OriginPerson, "after")}, "root", 2, 2},
		{"signals and subagent lines are no intent", []trace.Step{stop, side, foldSaid(trace.OriginPerson, "x")}, "x", 3, 1},
	} {
		f := session.Fold(personEvents(c.steps, foldKeyed))
		if len(f.Intents) != c.n {
			t.Errorf("%s: %d intents, want %d", c.name, len(f.Intents), c.n)
			continue
		}
		if c.n == 0 {
			continue
		}
		want := session.IntentRef{ID: string(graph.PromptNodeID("s", 1)), Digest: foldKeyed(c.root), StatedAt: c.at, Status: session.ReqOpen}
		if f.Intents[0] != want || f.Session != "s" {
			t.Errorf("%s: root %+v of session %q, want %+v", c.name, f.Intents[0], f.Session, want)
		}
	}
}

// TestFold13_AnIntentsDigestIsTheCallersKeyedOne: an intent's digest is the
// one its caller gives, the keyed one of the person's words, and never a plain
// hash of them, which a guess at a short typed line reverses (D160). With no
// digest it has none, and keeps its id and its place. Break: hash the words
// here, or write a digest the caller did not give, and this fails.
func TestFold13_AnIntentsDigestIsTheCallersKeyedOne(t *testing.T) {
	steps := []trace.Step{foldSaid(trace.OriginPerson, "tigerlily"), foldSaid(trace.OriginPerson, "run the tests")}
	keyed, bare := session.Fold(personEvents(steps, foldKeyed)).Intents, session.Fold(personEvents(steps, nil)).Intents
	if len(keyed) != 2 || keyed[0].Digest != foldKeyed("tigerlily") || keyed[1].Digest != foldKeyed("run the tests") {
		t.Errorf("with a digest: %+v; want each intent's digest to be the caller's of its words", keyed)
	}
	if len(bare) != 2 || bare[0].Digest != "" || bare[1].Digest != "" || bare[0].ID != keyed[0].ID || bare[0].StatedAt != 1 || bare[1].StatedAt != 2 {
		t.Errorf("with no digest: %+v; want two intents with their ids and places and no digest", bare)
	}
}

// TestFold13_StandingInstructionsAreCounted: a transcript of kept records has
// its standing directives counted, and a line typed twice is two person lines,
// with a key as without one. A transcript with no origin key, whose typed
// lines cannot be told, is folded and says the instructions were not read.
func TestFold13_StandingInstructionsAreCounted(t *testing.T) {
	fold := func(key bool, lines ...string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := learnFold(p, func() ([]byte, bool) { return []byte("k"), key }, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	typed := func(uuid, parent, text string) string {
		return `{"type":"user","uuid":"` + uuid + `","parentUuid":` + parent + `,"sessionId":"s","origin":{"kind":"human"},"message":{"role":"user","content":"` + text + `"}}`
	}
	const never = "Never edit the generated files."
	for _, key := range []bool{true, false} {
		out := fold(key, typed("u1", "null", "Fix the parser."), typed("u2", `"u1"`, never), typed("u3", `"u2"`, "Fix the parser."))
		if !strings.Contains(out, "person lines: 3\n") || !strings.Contains(out, "standing instructions: 1\n") {
			t.Errorf("key %v: %q; want 3 person lines and 1 standing instruction", key, out)
		}
	}
	out := fold(true, `{"type":"user","uuid":"u1","sessionId":"s","message":{"role":"user","content":"`+never+`"}}`)
	if !strings.Contains(out, "root: none") || !strings.Contains(out, "standing instructions: not read (the trace has none)\n") {
		t.Errorf("no origin key: %q; want no root and the instructions not read", out)
	}
}

func TestFold13_Verb(t *testing.T) {
	t.Setenv("RASHOMON_HOME", t.TempDir()) // no store: the verb reads no key of this machine's
	p := filepath.Join(t.TempDir(), "s.jsonl")
	line := `{"type":"user","sessionId":"s","origin":{"kind":"human"},"message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := cmdLearn([]string{"fold", p}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "root: prompt:") || !strings.Contains(out.String(), "person lines: 1") {
		t.Errorf("out %q", out.String())
	}
	if err := cmdLearn([]string{"fold", filepath.Join(t.TempDir(), "none")}, &out); err == nil {
		t.Error("missing file: no error")
	}
}

// foldTranscript writes a transcript whose one typed line is text.
func foldTranscript(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	line := `{"type":"user","sessionId":"s","origin":{"kind":"human"},"message":{"role":"user","content":"` + text + `"}}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestFold13_TheVerbPrintsAKeyedDigestOrNone: `learn fold` prints the root's
// digest keyed under the install key (intent.SaidDigest), the digest a
// briefing's steer line holds for a quote, and never a plain hash of the
// typed line, which a guess at a short line reverses (D160). On a machine
// with no store it prints the root's id and no digest. Break: print the
// plain hash, key it under nothing, or print a digest where there is no key,
// and this fails.
func TestFold13_TheVerbPrintsAKeyedDigestOrNone(t *testing.T) {
	p := foldTranscript(t, "tigerlily")
	plain := graph.ContentDigest([]byte("tigerlily"))
	key := []byte("an install key of thirty-two byt")

	var out bytes.Buffer
	if err := learnFold(p, func() ([]byte, bool) { return key, true }, &out); err != nil {
		t.Fatal(err)
	}
	if want := intent.SaidDigest(key, "tigerlily"); !strings.Contains(out.String(), "root: prompt:") ||
		!strings.Contains(out.String(), " "+want+"\n") || strings.Contains(out.String(), plain) {
		t.Errorf("with a key the verb printed %q; want the root with the keyed digest %s and no plain hash", out.String(), want)
	}

	out.Reset()
	if err := learnFold(p, func() ([]byte, bool) { return nil, false }, &out); err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(out.String(), "\n", 2)[0]
	if !strings.HasPrefix(first, "root: prompt:") || !strings.HasSuffix(first, "(no digest: no store on this machine to key it)") ||
		strings.Contains(out.String(), plain) {
		t.Errorf("with no key the verb printed %q; want the root's id, the reason it has no digest, and no plain hash", out.String())
	}
}

// TestFold13_TheVerbsKeyIsTheStoresOrNone: the key `learn fold` digests
// under is the store's own, and a machine with no store gives none: the verb
// makes no store to get one. Break: mint a key, or read one from anywhere
// but the store, or hand the verb another key, and this fails.
func TestFold13_TheVerbsKeyIsTheStoresOrNone(t *testing.T) {
	empty := t.TempDir()
	t.Setenv("RASHOMON_HOME", empty)
	if key, ok := foldKey(); ok || key != nil {
		t.Errorf("with no store foldKey = %d bytes, %v; want none", len(key), ok)
	}
	if ents, err := os.ReadDir(empty); err != nil || len(ents) != 0 {
		t.Errorf("asking for the key left %d entries in an empty root (%v); want none", len(ents), err)
	}
	e := newLessonEnv(t)
	t.Setenv("RASHOMON_HOME", e.root)
	st, err := openStoreForRead()
	if err != nil {
		t.Fatal(err)
	}
	if key, ok := foldKey(); !ok || !bytes.Equal(key, st.Key()) || len(key) == 0 {
		t.Errorf("with a store foldKey = %d bytes, %v; want the store's key", len(key), ok)
	}
	var out bytes.Buffer
	if err := cmdLearn([]string{"fold", foldTranscript(t, "tigerlily")}, &out); err != nil {
		t.Fatal(err)
	}
	if want := intent.SaidDigest(st.Key(), "tigerlily"); !strings.Contains(out.String(), " "+want+"\n") {
		t.Errorf("with a store the verb printed %q; want the digest under its key, %s", out.String(), want)
	}
}
