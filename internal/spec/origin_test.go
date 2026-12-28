package spec

import (
	"encoding/json"
	"testing"
)

// fullOrigin is an origin object with every key.
const fullOrigin = `{"source_kind": "teampack", "source_ref": "sha256:ab", "valid_from": "2026-11-01T00:00:00Z", "invalid_at": "2027-01-30T00:00:00Z"}`

// TestC3_OriginIsStrict: an origin is read on a gate and on a rule alike, its
// kind from the closed list and its instants RFC 3339 in UTC, and nothing else
// is taken.
func TestC3_OriginIsStrict(t *testing.T) {
	for _, on := range []struct {
		at   string
		with func(...kv) string
	}{{"/gates/0/origin", withGate}, {"/rules/0/origin", withRule}} {
		in := func(doc string) string { return on.with(kv{"origin", doc}) }
		rows := []row{
			ok("every key "+on.at, in(fullOrigin)),
			bad("no kind", in(`{"source_ref": "c1"}`), ReasonRequired, on.at+"/source_kind"),
			bad("another kind", in(`{"source_kind": "guess"}`), ReasonEnum, on.at+"/source_kind"),
			bad("a kind in another case", in(`{"source_kind": "Teampack"}`), ReasonEnum, on.at+"/source_kind"),
			bad("another key", in(`{"source_kind": "declared", "by": "me"}`), ReasonUnknownKey, on.at+"/by"),
			bad("not an object", in(`"declared"`), ReasonType, on.at),
		}
		for _, kind := range OriginKinds() {
			rows = append(rows, ok(kind+on.at, in(`{"source_kind": "`+kind+`"}`)))
		}
		for _, key := range []string{"valid_from", "invalid_at"} {
			for _, s := range []string{"2026-11-01T00:00:00+01:00", "2026-11-01T00:00:00+00:00", "2026-11-01", "2026-11-31T00:00:00Z", "soon"} {
				rows = append(rows, bad(key+" "+s, in(`{"source_kind": "declared", "`+key+`": "`+s+`"}`), ReasonType, on.at+"/"+key))
			}
		}
		runRows(t, rows)
	}
	want := RuleOrigin{OriginTeamPack, "sha256:ab", "2026-11-01T00:00:00Z", "2027-01-30T00:00:00Z"}
	g, r := parsed(t, withGate(kv{"origin", fullOrigin})).Gates[0].Origin, parsed(t, withRule(kv{"origin", fullOrigin})).Rules[0].Origin
	if g == nil || r == nil || *g != want || *r != want {
		t.Errorf("read as %+v and %+v, want %+v", g, r, want)
	}
	if parsed(t, withGate()).Gates[0].Origin != nil || parsed(t, withRule()).Rules[0].Origin != nil {
		t.Error("a file that names no origin has one")
	}
}

// TestC3_OriginSurvivesARoundTrip: a File written by this package's types reads
// back with its origins.
func TestC3_OriginSurvivesARoundTrip(t *testing.T) {
	f := parsed(t, withRule(kv{"origin", fullOrigin}))
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if back := parsed(t, string(b)); *back.Rules[0].Origin != *f.Rules[0].Origin {
		t.Errorf("read back as %+v, want %+v", back.Rules[0].Origin, f.Rules[0].Origin)
	}
}

// TestC3_MinedAndWithOrigin: the three kinds taken from sessions are mined and
// no other, and WithOrigin stamps only a rule that has no origin, on a copy.
func TestC3_MinedAndWithOrigin(t *testing.T) {
	want := map[string]bool{OriginCorrection: true, OriginEpisode: true, OriginDiagnose: true}
	for _, kind := range OriginKinds() {
		if got := (&RuleOrigin{SourceKind: kind}).Mined(); got != want[kind] {
			t.Errorf("%s: mined %v, want %v", kind, got, want[kind])
		}
	}
	if (*RuleOrigin)(nil).Mined() {
		t.Error("a hand-written rule is mined")
	}
	own := &RuleOrigin{SourceKind: OriginDeclared}
	in := []Rule{{ID: "a"}, {ID: "b", Origin: own}}
	out := WithOrigin(in, RuleOrigin{SourceKind: OriginEpisode})
	if in[0].Origin != nil || out[0].Origin == nil || out[0].Origin.SourceKind != OriginEpisode || out[1].Origin != own {
		t.Errorf("WithOrigin gave %+v from %+v", out, in)
	}
}
