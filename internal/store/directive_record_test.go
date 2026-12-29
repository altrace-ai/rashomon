package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// directiveItem is an item naming paths, with every other list left nil.
func directiveItem(paths ...string) DirectiveItem {
	return DirectiveItem{FactID: "fact:dir:0123456789abcdef01234567", Op: "add", Kind: "directive", Polarity: "neg",
		SaidDigest: strings.Repeat("ab", 32), SaidBytes: 41, ScopePaths: paths}
}

// gatedItem is that item in a record gated at scope.
func gatedItem(scope string, it DirectiveItem) DirectiveItem {
	rec := NewDirectiveRecord("s1", nil, []DirectiveItem{it}, 5)
	GateDirectiveRecord(rec, scope)
	return rec.Items[0]
}

// TestDirectiveRecord_KeysAreFrozen: the wire of both types, key and Go type
// in order, held as TestDEL22b holds the other schema-5 kinds: the header
// first, each key its tag with no option, no marshaler, and every key present
// on a zero value.
func TestDirectiveRecord_KeysAreFrozen(t *testing.T) {
	lists := map[reflect.Type][]string{
		reflect.TypeOf(DirectiveItem{}): {
			"fact_id string", "op string", "kind string", "polarity string", "said_digest string", "said_bytes int",
			"replaces_fact_ids []string", "scope_paths []string", "scope_path_digests []string", "programs []string",
			"scope_paths_withheld *string", "scope_mode uint8", "scope_flags uint16"},
		reflect.TypeOf(DirectiveRecord{}): withHeader("prompt_id *string", "items []store.DirectiveItem", "prompt_id_withheld *string"),
	}
	for typ, want := range lists {
		checkNoMarshaler(t, typ)
		zero := marshalDecode(t, reflect.New(typ).Interface()).(map[string]any)
		var got []string
		for _, f := range tagCheckedFields(t, typ) {
			key := f.Tag.Get("json")
			got = append(got, key+" "+f.Type.String())
			if _, ok := zero[key]; !ok {
				t.Errorf("the zero %s drops the key %q", typ.Name(), key)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s keys = %q, want %q", typ.Name(), got, want)
		}
	}
	b, err := json.Marshal(NewDirectiveRecord("s1", nil, []DirectiveItem{{}}, 5))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"directive","schema_version":5,"critical":false,"seq":null,"recorded_at_unix_ms":5,"session_id":"s1","prompt_id":null,` +
		`"items":[{"fact_id":"","op":"","kind":"","polarity":"","said_digest":"","said_bytes":0,"replaces_fact_ids":[],` +
		`"scope_paths":null,"scope_path_digests":[],"programs":[],"scope_paths_withheld":null,"scope_mode":0,"scope_flags":0}],"prompt_id_withheld":null}`
	if string(b) != want {
		t.Errorf("line\n got %s\nwant %s", b, want)
	}
}

// TestDirectiveRecord_NewCopiesItsItems: absent items are written [], and
// neither the constructor nor a gate changes the caller's list.
func TestDirectiveRecord_NewCopiesItsItems(t *testing.T) {
	if rec := NewDirectiveRecord("s1", nil, nil, 5); rec.Items == nil || len(rec.Items) != 0 {
		t.Errorf("nil items = %#v, want an empty list", rec.Items)
	}
	items := []DirectiveItem{directiveItem("a.go")}
	GateDirectiveRecord(NewDirectiveRecord("s1", nil, items, 5), RecordScopeV4)
	if !reflect.DeepEqual(items, []DirectiveItem{directiveItem("a.go")}) {
		t.Errorf("the caller's item is now %+v", items[0])
	}
}

// TestDirectiveRecord_GateBelowV5KeepsNoPath: at v4, and at any scope that is
// not v5, scope_paths is null; the reason is given only where a path was
// named, and the path digests stay.
func TestDirectiveRecord_GateBelowV5KeepsNoPath(t *testing.T) {
	for _, scope := range []string{RecordScopeV4, ""} {
		it := directiveItem("internal/pay/charge.go")
		it.ScopePathDigests = []string{"d1"}
		if got := gatedItem(scope, it); got.ScopePaths != nil || withheldAs(got.ScopePathsWithheld) != "no_consent" || !slices.Equal(got.ScopePathDigests, []string{"d1"}) {
			t.Errorf("scope %q: %+v; want null paths, no_consent, the digest kept", scope, got)
		}
		if got := gatedItem(scope, directiveItem([]string{}...)); got.ScopePaths != nil || got.ScopePathsWithheld != nil {
			t.Errorf("scope %q, no path named: %+v; want null and no reason", scope, got)
		}
	}
}

// TestDirectiveRecord_GateAtV5CapsPaths: at v5 scope_paths is a list, kept
// whole at the caps and cut from its end, marked oversize, past either.
func TestDirectiveRecord_GateAtV5CapsPaths(t *testing.T) {
	many := slices.Repeat([]string{"a.go"}, MaxWrittenPaths+1)
	wide := strings.Repeat("p", MaxWrittenPathsBytes/2)
	for _, c := range []struct {
		name  string
		paths []string
		keep  int
		why   string
	}{
		{"none", nil, 0, ""},
		{"at the count", many[:MaxWrittenPaths], MaxWrittenPaths, ""},
		{"over the count", many, MaxWrittenPaths, "oversize"},
		{"at the bytes", []string{wide, wide}, 2, ""},
		{"over the bytes", []string{wide, wide, "x"}, 2, "oversize"},
		{"one path over the bytes", []string{wide + wide + "x", "a.go"}, 0, "oversize"},
	} {
		got := gatedItem(RecordScopeV5, directiveItem(c.paths...))
		if got.ScopePaths == nil || !slices.Equal(got.ScopePaths, c.paths[:c.keep]) || withheldAs(got.ScopePathsWithheld) != c.why {
			t.Errorf("%s: %d paths (nil %v), withheld %q; want the first %d, %q", c.name, len(got.ScopePaths), got.ScopePaths == nil, withheldAs(got.ScopePathsWithheld), c.keep, c.why)
		}
	}
}

// TestDirectiveRecord_GateCapsIDsAndLists: at both scopes a prompt id over
// the cap is withheld and one at it kept, and the other lists are cut to the
// path count.
func TestDirectiveRecord_GateCapsIDsAndLists(t *testing.T) {
	for _, scope := range []string{RecordScopeV4, RecordScopeV5} {
		for _, over := range []bool{false, true} {
			id, why := strings.Repeat("p", MaxIDBytes), ""
			if over {
				id, why = id+"p", "oversize"
			}
			rec := NewDirectiveRecord("s1", &id, nil, 5)
			GateDirectiveRecord(rec, scope)
			if (rec.PromptID == nil) != over || withheldAs(rec.PromptIDWithheld) != why {
				t.Errorf("%s, a prompt id of %d bytes: null %v, withheld %q; want withheld %q", scope, len(id), rec.PromptID == nil, withheldAs(rec.PromptIDWithheld), why)
			}
		}
		it := directiveItem()
		long := slices.Repeat([]string{"x"}, MaxWrittenPaths+3)
		it.ReplacesFactIDs, it.ScopePathDigests, it.Programs = long, long, long
		got := gatedItem(scope, it)
		if len(got.ReplacesFactIDs) != MaxWrittenPaths || len(got.ScopePathDigests) != MaxWrittenPaths || len(got.Programs) != MaxWrittenPaths {
			t.Errorf("%s: %d, %d, %d entries; want %d each", scope, len(got.ReplacesFactIDs), len(got.ScopePathDigests), len(got.Programs), MaxWrittenPaths)
		}
	}
}

// TestDirectiveRecord_AppendRoundTrips: an appended record is one line of
// records.ndjson with the seq the store allocated, and decodes to what was
// written; a second takes the next seq.
func TestDirectiveRecord_AppendRoundTrips(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prompt := "p1"
	for want := int64(1); want <= 2; want++ {
		rec := NewDirectiveRecord("s1", &prompt, []DirectiveItem{directiveItem("a.go")}, 5)
		GateDirectiveRecord(rec, RecordScopeV5)
		if err := st.AppendDirective("s1", rec); err != nil {
			t.Fatal(err)
		}
		lines := recordLines(t, st, "s1")
		if int64(len(lines)) != want {
			t.Fatalf("%d lines, want %d", len(lines), want)
		}
		var got DirectiveRecord
		if err := json.Unmarshal([]byte(lines[want-1]), &got); err != nil {
			t.Fatal(err)
		}
		if got.Seq == nil || *got.Seq != want || !reflect.DeepEqual(&got, rec) {
			t.Errorf("read back %+v, want %+v at seq %d", got, rec, want)
		}
	}
}

// TestPromptRecord_AppendStampsAndGates: a prompt lands in the ordered stream
// under the event header with its own time, an id at the cap is kept, one over
// it is null and withheld as oversize, and the class and git state say they
// were not read. Break: append the ids as they came.
func TestPromptRecord_AppendStampsAndGates(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	atCap, over := strings.Repeat("p", MaxIDBytes), strings.Repeat("q", MaxIDBytes+1)
	rec := &Prompt{PromptID: &atCap, PreviousPromptID: &over, PermissionMode: &over, PromptSource: "typed_presumed",
		PromptBytes: 7, PreviousTurnState: "none"}
	rec.RecordedAtMS = 42
	if err := st.AppendPrompt("s1", rec); err != nil {
		t.Fatal(err)
	}
	var got Prompt
	if err := json.Unmarshal([]byte(recordLines(t, st, "s1")[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != TypePrompt || got.SchemaVersion != EventSchemaVersion || got.Critical || got.SessionID != "s1" || got.RecordedAtMS != 42 ||
		got.Seq == nil || *got.Seq != 1 || got.PromptBytes != 7 {
		t.Errorf("read back %+v", got)
	}
	if got.PromptID == nil || *got.PromptID != atCap || got.PromptIDWithheld != nil {
		t.Error("an id of exactly the cap was not kept")
	}
	if got.PreviousPromptID != nil || withheldAs(got.PreviousPromptIDWithheld) != "oversize" || got.PermissionMode != nil || withheldAs(got.PermissionModeWithheld) != "oversize" {
		t.Errorf("over the cap: %+v; want null and oversize", got)
	}
	if got.PromptClass != nil || withheldAs(got.PromptClassWithheld) != "switched_off" || got.Git != nil || withheldAs(got.GitWithheld) != "switched_off" {
		t.Errorf("not read: %+v; want null and switched_off", got)
	}
	if err := st.AppendPrompt("s1", nil); !errors.Is(err, ErrUnknownKind) {
		t.Errorf("no record: %v", err)
	}
	if err := (&Store{}).AppendPrompt("s1", rec); err == nil {
		t.Error("a Store never opened appended")
	}
}

// TestDirectiveRecord_AppendRefuses: a record of another kind or version, or
// none, is ErrUnknownKind and writes nothing; a Store never opened refuses
// first.
func TestDirectiveRecord_AppendRefuses(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kind, version := NewDirectiveRecord("s1", nil, nil, 5), NewDirectiveRecord("s1", nil, nil, 5)
	kind.Type, version.SchemaVersion = TypePrompt, EventSchemaVersion+1
	for name, rec := range map[string]*DirectiveRecord{"nil": nil, "another kind": kind, "another version": version} {
		if err := st.AppendDirective("s1", rec); !errors.Is(err, ErrUnknownKind) {
			t.Errorf("%s: %v, want ErrUnknownKind", name, err)
		}
	}
	if err := st.AppendDirective("s1", NewDirectiveRecord("s1", nil, nil, 5)); err != nil {
		t.Fatal(err)
	}
	if n := len(recordLines(t, st, "s1")); n != 1 {
		t.Errorf("%d lines after three refusals and one append, want 1", n)
	}
	if err := new(Store).AppendDirective("s1", nil); !errors.Is(err, errUnopenedStore) {
		t.Errorf("a Store never opened: %v, want errUnopenedStore", err)
	}
}
