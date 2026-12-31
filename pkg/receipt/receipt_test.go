package receipt_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
	"github.com/altrace-ai/rashomon/v2/pkg/receipt"
)

const green = `{"type":"verify","gates":[{"gate":"go test","state":"green"}],"record_green":true}`

func TestDigestIsVerbatimAndParseNoteTakesOneNewline(t *testing.T) {
	const abc = "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := receipt.Digest([]byte("abc")); got != abc {
		t.Errorf("Digest(abc) = %s, want %s", got, abc)
	}
	if receipt.Digest([]byte("abc\n")) == abc {
		t.Error("Digest took a newline off")
	}
	if got := receipt.Trailer([]byte("abc")); got != "Rashomon-Receipt: "+abc {
		t.Errorf("Trailer = %q", got)
	}
	want := receipt.Digest([]byte(green))
	for note, status := range map[string]receipt.NoteStatus{
		green:                receipt.NoteVerifiedVerify,
		green + "\n":         receipt.NoteVerifiedVerify,
		green + "\n\n":       receipt.NoteMismatch,
		green + "\r\n":       receipt.NoteMismatch,
		" " + green:          receipt.NoteMismatch,
		"":                   receipt.NoteMismatch,
		green[:len(green)-1]: receipt.NoteMismatch,
	} {
		if cp, got := receipt.ParseNote([]byte(note), want); got != status || (got == receipt.NoteMismatch && cp.Type != "") {
			t.Errorf("%q: status %d (%+v), want %d", note, got, cp, status)
		}
	}
	// A record that itself ends in a newline is named with it, and the note's
	// one newline is taken for git's: the two never meet.
	if _, got := receipt.ParseNote([]byte(green+"\n"), receipt.Digest([]byte(green+"\n"))); got != receipt.NoteMismatch {
		t.Errorf("a digest over the newline: status %d, want a mismatch", got)
	}
}

// TestParseNoteFailsClosed holds each case of altrace's
// TestACheckpointThatDoesNotDecodeIsAMismatch, the digest matching in all.
func TestParseNoteFailsClosed(t *testing.T) {
	const yes = `"record_green":true`
	red := strings.Replace(green, `"green"`, `"red"`, 1)
	swap := func(from, to string) string { return strings.Replace(red, from, to, 1) }
	for name, c := range map[string]struct {
		record string
		want   receipt.NoteStatus
		typ    string
	}{
		"a checkpoint":                        {red, receipt.NoteVerifiedVerify, "verify"},
		"space before it":                     {" \t" + red, receipt.NoteVerifiedVerify, "verify"},
		"a word for record_green, red gate":   {swap(yes, `"record_green":"true"`), receipt.NoteMismatch, ""},
		"a number for it, green gate":         {strings.Replace(green, yes, `"record_green":1`, 1), receipt.NoteMismatch, ""},
		"a word for gates_omitted":            {swap(yes, yes+`,"gates_omitted":"0"`), receipt.NoteMismatch, ""},
		"gates that are no list":              {`{"type":"verify","gates":"red"}`, receipt.NoteMismatch, ""},
		"the type after what does not decode": {`{"record_green":"no","gates":[],"type":"verify"}`, receipt.NoteMismatch, ""},
		"a record cut short":                  {strings.TrimSuffix(red, "}"), receipt.NoteMismatch, ""},
		"something after the record":          {red + "{}", receipt.NoteMismatch, ""},
		"a record of another type":            {`{"type":"session","gates":"none"}`, receipt.NoteVerifiedOtherRecord, "session"},
		"another, its type last":              {`{"gates":"none","type":"session"}`, receipt.NoteVerifiedOtherRecord, "session"},
		"no type":                             {`{"record_green":false,"gates":[]}`, receipt.NoteMismatch, ""},
		"no type, and a red gate":             {swap(`"type":"verify",`, ""), receipt.NoteMismatch, ""},
		"an empty type":                       {swap(`"type":"verify"`, `"type":""`), receipt.NoteMismatch, ""},
		"a type that is null":                 {swap(`"type":"verify"`, `"type":null`), receipt.NoteMismatch, ""},
		"a type that is a number":             {swap(`"type":"verify"`, `"type":5`), receipt.NoteMismatch, ""},
		"a type in capitals":                  {swap(`"type":"verify"`, `"type":"Verify"`), receipt.NoteUnknownRecordType, "Verify"},
		"a type there is none of":             {swap(`"type":"verify"`, `"type":"note"`), receipt.NoteUnknownRecordType, "note"},
		"no record but null":                  {`null`, receipt.NoteMismatch, ""},
		"a list":                              {`[{"type":"verify"}]`, receipt.NoteMismatch, ""},
		"a word":                              {`"verify"`, receipt.NoteMismatch, ""},
		"nothing":                             {``, receipt.NoteMismatch, ""},
		"gates left out under -1":             {`{"type":"verify","gates":[],"gates_omitted":-1}`, receipt.NoteMismatch, ""},
	} {
		cp, got := receipt.ParseNote([]byte(c.record+"\n"), receipt.Digest([]byte(c.record)))
		if got != c.want || cp.Type != c.typ {
			t.Errorf("%s: status %d type %q, want %d and %q", name, got, cp.Type, c.want, c.typ)
		}
		if got != receipt.NoteVerifiedVerify && (len(cp.Gates) != 0 || cp.RecordGreen) {
			t.Errorf("%s: shows gates %+v, green %v, and it is no checkpoint", name, cp.Gates, cp.RecordGreen)
		}
	}
}

// TestParseNoteReadsWhatVerifyWrites decodes a checkpoint marshalled from the
// writer's own types, with every key this package reads set: a field typed
// otherwise here than there makes a genuine receipt a mismatch. The tree pin is
// the one that did.
func TestParseNoteReadsWhatVerifyWrites(t *testing.T) {
	no := false
	pin := &verify.TreePin{State: &verify.StatePin{Changed: 1}, Bound: "met"}
	gate := verify.CheckpointGate{
		Gate:                "learned:test:go",
		Kind:                "test",
		Source:              "learned",
		Required:            true,
		State:               verify.Green,
		Reason:              verify.OK,
		Tree:                pin,
		Scope:               verify.ScopePartial,
		ImpactedUnitsTotal:  3,
		ImpactedUnitsTested: 1,
		RequiredFlagsOK:     &no,
		NarrowedFilter:      true,
		BlastConeComplete:   true,
	}
	cp := verify.Checkpoint{
		Type:          store.TypeVerify,
		SchemaVersion: store.EventSchemaVersion,
		Recording:     verify.Incomplete,
		Gates:         []verify.CheckpointGate{gate},
		GatesOmitted:  2,
		RecordGreen:   true,
	}
	cp.Stop = &verify.StopPins{Row: "verified", Inferred: &verify.InferredPin{Argv: "ab", Learned: true, Pending: true}, Indexed: true}
	raw, err := json.Marshal(&cp)
	if err != nil {
		t.Fatal(err)
	}
	got, status := receipt.ParseNote(append(raw, '\n'), receipt.Digest(raw))
	if status != receipt.NoteVerifiedVerify || len(got.Gates) != 1 || got.Stop == nil || got.Stop.Inferred == nil {
		t.Fatalf("status %d, %+v from %s", status, got, raw)
	}
	if got.SchemaVersion != store.EventSchemaVersion || got.Recording != receipt.RecordingIncomplete || got.GatesOmitted != 2 ||
		!got.RecordGreen || got.EffectiveRow() != "verified" || !got.Stop.Indexed || *got.Stop.Inferred != (receipt.InferredRecord{ArgvDigest: "ab", Learned: true, Pending: true}) {
		t.Errorf("read %+v, stop %+v", got, *got.Stop)
	}
	g := got.Gates[0]
	if g.Gate != "learned:test:go" || g.Kind != "test" || g.Source != "learned" || !g.Required || g.State != receipt.StateGreen ||
		g.Reason != string(verify.OK) || g.Scope != receipt.ScopePartial || g.ImpactedUnitsTotal != 3 || g.ImpactedUnitsTested != 1 ||
		g.RequiredFlagsOK == nil || *g.RequiredFlagsOK || !g.NarrowedFilter || !g.BlastConeComplete ||
		string(g.Tree) != `{"state":{"changed":1},"bound":"met"}` {
		t.Errorf("read the gate as %+v, its tree %s", g, g.Tree)
	}
	for _, w := range [][2]string{
		{receipt.TypeVerify, store.TypeVerify},
		{receipt.StateGreen, string(verify.Green)},
		{receipt.StateRed, string(verify.Red)},
		{receipt.ScopeFull, string(verify.ScopeFull)},
		{receipt.ScopeBlastComplete, string(verify.ScopeBlastComplete)},
		{receipt.ScopePartial, string(verify.ScopePartial)},
		{receipt.ScopeDisjoint, string(verify.ScopeDisjoint)},
		{receipt.RecordingIncomplete, string(verify.Incomplete)},
	} {
		if w[0] != w[1] {
			t.Errorf("this package says %q where the writer says %q", w[0], w[1])
		}
	}
}

func TestPartialScope(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		gate receipt.GateRecord
		want bool
	}{
		"nothing said":                  {receipt.GateRecord{}, false},
		"flags kept":                    {receipt.GateRecord{RequiredFlagsOK: &yes}, false},
		"flags lost":                    {receipt.GateRecord{RequiredFlagsOK: &no}, true},
		"narrowed":                      {receipt.GateRecord{NarrowedFilter: true}, true},
		"other arguments":               {receipt.GateRecord{OtherArgs: true}, true},
		"full":                          {receipt.GateRecord{Scope: receipt.ScopeFull}, false},
		"all the change reaches":        {receipt.GateRecord{Scope: receipt.ScopeBlastComplete, OtherArgs: true}, false},
		"a narrow run after a full one": {receipt.GateRecord{Scope: receipt.ScopeBlastComplete, NarrowedFilter: true, RequiredFlagsOK: &no}, false},
		"partial":                       {receipt.GateRecord{Scope: receipt.ScopePartial, RequiredFlagsOK: &yes}, true},
		"disjoint":                      {receipt.GateRecord{Scope: receipt.ScopeDisjoint}, true},
		"a word there is none of":       {receipt.GateRecord{Scope: "Partial"}, true},
		"a later version's word":        {receipt.GateRecord{Scope: "some"}, true},
	} {
		if got := c.gate.PartialScope(); got != c.want {
			t.Errorf("%s: partial %v, want %v", name, got, c.want)
		}
	}
}

func TestEffectiveRow(t *testing.T) {
	stop := &receipt.StopRecord{Row: "stop"}
	for want, n := range map[string]receipt.CheckpointNote{
		"":     {},
		"own":  {Row: "own", Stop: stop},
		"stop": {Stop: stop},
		"bare": {Row: "bare"},
	} {
		if got := n.EffectiveRow(); got != want {
			t.Errorf("row %q, want %q", got, want)
		}
	}
}

func TestNonVerifyTypes(t *testing.T) {
	kinds := receipt.NonVerifyTypes()
	if len(kinds) != 27 || !slices.IsSorted(kinds) || len(slices.Compact(slices.Clone(kinds))) != len(kinds) {
		t.Errorf("%d kinds, sorted %v: %q", len(kinds), slices.IsSorted(kinds), kinds)
	}
	for _, k := range kinds {
		if !receipt.IsKnownNonVerifyType(k) || receipt.IsKnownNonVerifyType(strings.ToUpper(k)) {
			t.Errorf("%q is not known as written, or is in capitals", k)
		}
	}
	for _, k := range []string{"", receipt.TypeVerify, "note", "zzz"} {
		if receipt.IsKnownNonVerifyType(k) {
			t.Errorf("%q is known", k)
		}
	}
	kinds[0] = "changed"
	if receipt.NonVerifyTypes()[0] == "changed" {
		t.Error("a caller can write to the list")
	}
}

// TestEveryStoreKindIsKnown reads the store's kinds from its source, since the
// table is unexported, and asks the store of each: a kind added there and not
// here is named.
func TestEveryStoreKindIsKnown(t *testing.T) {
	kinds := storeKinds(t)
	if len(kinds) < 26 {
		t.Fatalf("read %d kinds from the store's source, want its 26 or more: %q", len(kinds), kinds)
	}
	for _, k := range append(kinds, store.TypeForgottenHost) {
		if k != receipt.TypeVerify && !receipt.IsKnownNonVerifyType(k) {
			t.Errorf("the store holds records of kind %q, and pkg/receipt has no name for it", k)
		}
	}
}

func storeKinds(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "internal", "store", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	consts, keys := map[string]string{}, []ast.Expr(nil)
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			vs, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, val := range vs.Values {
				switch val := val.(type) {
				case *ast.BasicLit:
					if val.Kind == token.STRING {
						consts[vs.Names[i].Name], _ = strconv.Unquote(val.Value)
					}
				case *ast.CompositeLit:
					if vs.Names[i].Name != "kindVersion" {
						continue
					}
					for _, e := range val.Elts {
						keys = append(keys, e.(*ast.KeyValueExpr).Key)
					}
				}
			}
			return true
		})
	}
	var kinds []string
	for _, key := range keys {
		var kind string
		switch key := key.(type) {
		case *ast.Ident:
			kind = consts[key.Name]
		case *ast.BasicLit:
			kind, _ = strconv.Unquote(key.Value)
		}
		if _, ok := store.KindVersion(kind); !ok {
			t.Fatalf("read the kind %q from the store's source, and the store has none", kind)
		}
		kinds = append(kinds, kind)
	}
	return kinds
}
