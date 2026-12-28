package knowledge

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

var packNow = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

const packTarget = "g:" + rid + "#file:cmd/rashomon/graph.go"

// packBody is a pack as the producer digests it, written out by hand and not
// through teamPack, so a member out of order there, or an encoder that leaves
// < and & as they are, does not agree with itself here. Its row is approved
// for the 90 days that end at expires, where that is a time.
func packBody(expires string) string {
	from := "2026-12-01T12:00:00Z"
	if end, err := time.Parse(time.RFC3339, expires); err == nil {
		from = end.Add(-MaxPackTTL).Format(time.RFC3339)
	}
	return `{"schema":1,"repo":"github.com/x/y","tier":"repository","expires_at":"` + expires + `","digest":"","rows":[` +
		`{"schema":1,"id":"altrace-no-print-0a1b2c3d","kind":"lesson","title":"Keep the list",` +
		`"clause":"Use a \u003c b \u0026\u0026 c, not a \u003e b.","text":"Read it first.",` +
		`"source":{"file":"pr-7","row":"` + strings.Repeat("0a1b", 10) + `","digest":"` + strings.Repeat("ab", 32) + `"},` +
		`"applies_to":["` + packTarget + `"],"scope":{"paths":[],"languages":[]},"status":"approved",` +
		`"supersedes":[],"contradicts":[],"evidence":["approved by octocat at 2026-12-01T12:00:00Z"],"tier":"DECLARED",` +
		`"tally":{"k":0,"n":0},"valid_from":"` + from + `","invalid_at":"` + expires + `",` +
		`"steps":[],"invariants":[],"predicates":[]}],"artifacts":[]}`
}

// sealPack writes body's digest into it and indents it, as the producer's
// file is.
func sealPack(t *testing.T, body string) []byte {
	t.Helper()
	sealed := strings.Replace(body, `"digest":"","rows"`, fmt.Sprintf(`"digest":"sha256:%x","rows"`, sha256.Sum256([]byte(body))), 1)
	if sealed == body {
		t.Fatal("the pack's digest was not written")
	}
	var b bytes.Buffer
	if err := json.Indent(&b, []byte(sealed), "", "  "); err != nil {
		t.Fatal(err)
	}
	b.WriteByte('\n')
	return b.Bytes()
}

func at(d time.Duration) string { return packNow.Add(d).Format(time.RFC3339) }

// TestTeamPack_ReadsTheProducersBytes (PF-HD7): a pack in the producer's
// encoding is read, indented or not, with its text unescaped.
func TestTeamPack_ReadsTheProducersBytes(t *testing.T) {
	b := sealPack(t, packBody(at(24*time.Hour)))
	var compact bytes.Buffer
	if err := json.Compact(&compact, b); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"indented": b, "compact": compact.Bytes()} {
		if !IsTeamPack(b) {
			t.Errorf("%s: not taken for a pack", name)
		}
		rows, err := ParseTeamPack(b, packNow)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(rows) != 1 || rows[0].ID != "altrace-no-print-0a1b2c3d" || rows[0].Clause != "Use a < b && c, not a > b." {
			t.Errorf("%s: rows %+v", name, rows)
		}
	}
	for _, other := range []string{truthTableText, `{"schema":"lessons/1","digest":"x","rows":[]}`, `{"schema":1,"rows":[]}`} {
		if IsTeamPack([]byte(other)) {
			t.Errorf("taken for a pack: %s", other)
		}
	}
}

// TestTeamPack_Expiry (PF-HD7): a pack is good to the second it names and no
// later, and for 90 days and five minutes ahead.
func TestTeamPack_Expiry(t *testing.T) {
	const day = 24 * time.Hour
	for name, c := range map[string]struct{ expires, refusal string }{
		"now":              {at(0), ""},
		"a second ago":     {at(-time.Second), "expired"},
		"90 days":          {at(90 * day), ""},
		"90 days and 2m":   {at(90*day + 2*time.Minute), ""},
		"90 days and 6m":   {at(90*day + 6*time.Minute), "more than 90 days"},
		"no time":          {"soon", "not an RFC 3339 time"},
		"a date, no clock": {"2027-01-01", "not an RFC 3339 time"},
	} {
		_, err := ParseTeamPack(sealPack(t, packBody(c.expires)), packNow)
		refused(t, name, err, c.refusal)
	}
	none := strings.Replace(packBody("X"), `"expires_at":"X",`, "", 1)
	_, err := ParseTeamPack(sealPack(t, none), packNow)
	refused(t, "no expires_at", err, "names no expires_at")
}

// TestTeamPack_ExpiryIsItsRows (PF-HD7): a pack sealed again with an
// expires_at its rows do not have is refused, whichever way the two differ, and
// so is a row whose approval is unbounded, runs backwards or lasts more than
// 90 days. The earliest row is the pack's end, in any zone. Break: judge the
// pack by its expires_at alone, and an ended approval is imported.
func TestTeamPack_ExpiryIsItsRows(t *testing.T) {
	const day = 24 * time.Hour
	row := func(id, from, end string) string {
		return strings.NewReplacer("0a1b2c3d", id, "FROM", from, "END", end).Replace(
			`{"schema":1,"id":"altrace-no-print-0a1b2c3d","kind":"lesson","title":"Keep the list","clause":"Read it.","text":"",` +
				`"source":{"file":"pr-7","row":"","digest":""},"applies_to":[],"scope":{"paths":[],"languages":[]},"status":"approved",` +
				`"supersedes":[],"contradicts":[],"evidence":[],"tier":"DECLARED","tally":{"k":0,"n":0},"valid_from":"FROM","invalid_at":"END",` +
				`"steps":[],"invariants":[],"predicates":[]}`)
	}
	zoned := packNow.Add(5 * day).In(time.FixedZone("", 2*60*60)).Format(time.RFC3339)
	for name, c := range map[string]struct {
		expires string
		rows    []string
		refusal string
	}{
		"the earliest of two":     {at(5 * day), []string{row("00000001", at(-day), at(9*day)), row("00000002", at(-day), at(5*day))}, ""},
		"the same time elsewhere": {at(5 * day), []string{row("00000001", at(-day), zoned)}, ""},
		"no beginning":            {at(5 * day), []string{row("00000001", "", at(5*day))}, ""},
		"exactly 90 days":         {at(5 * day), []string{row("00000001", at(-85*day), at(5*day))}, ""},
		"the later of two":        {at(9 * day), []string{row("00000001", at(-day), at(9*day)), row("00000002", at(-day), at(5*day))}, "not the earliest"},
		"an ended row":            {at(9 * day), []string{row("00000001", at(-9*day), at(-day))}, "not the earliest"},
		"before its row":          {at(5 * day), []string{row("00000001", at(-day), at(9*day))}, "not the earliest"},
		"no end":                  {at(5 * day), []string{row("00000001", at(-day), "")}, "row 1: invalid_at"},
		"an end that is no time":  {at(5 * day), []string{row("00000001", at(-day), at(5*day)), row("00000002", at(-day), "later")}, "row 2: invalid_at"},
		"a beginning of no time":  {at(5 * day), []string{row("00000001", "then", at(5*day))}, "row 1: valid_from"},
		"backwards":               {at(5 * day), []string{row("00000001", at(5*day), at(5*day))}, "row 1 ends before"},
		"over 90 days":            {at(5 * day), []string{row("00000001", at(-85*day-time.Second), at(5*day))}, "row 1 is approved for more"},
	} {
		body := `{"schema":1,"repo":"github.com/x/y","expires_at":"` + c.expires + `","digest":"","rows":[` + strings.Join(c.rows, ",") + `],"artifacts":[]}`
		_, err := ParseTeamPack(sealPack(t, body), packNow)
		refused(t, name, err, c.refusal)
	}
}

// TestTeamPack_Refuses (PF-HD7): a pack changed after it was sealed, or
// sealed over content a pack may not hold, is refused for that reason.
func TestTeamPack_Refuses(t *testing.T) {
	body := packBody(at(24 * time.Hour))
	edit := func(s, old, new string) string {
		t.Helper()
		if !strings.Contains(s, old) {
			t.Fatalf("the pack holds no %q", old)
		}
		return strings.Replace(s, old, new, 1)
	}
	key := "AKIA" + strings.Repeat("Q", 16)
	good := string(sealPack(t, body))
	for name, c := range map[string]struct{ pack, refusal string }{
		"tampered":        {edit(good, "Keep the list", "Drop the list"), "digest does not match"},
		"unknown member":  {edit(good, `"repo":`, `"note": "x", "repo":`), "unknown"},
		"repeated member": {edit(good, `"repo":`, `"repo": "github.com/a/b", "repo":`), "unknown"},
		"raw escape":      {edit(good, `\u003c`, `<`), "unknown"},
		"trailing text":   {good + "{}", "not JSON"},
		"another schema":  {string(sealPack(t, edit(body, `{"schema":1`, `{"schema":2`))), "schema 2"},
		"another tier":    {string(sealPack(t, edit(body, `"tier":"repository"`, `"tier":"galaxy"`))), "tier"},
		"bad repository":  {string(sealPack(t, edit(body, "github.com/x/y", "y"))), "host/owner/name"},
		"not approved":    {string(sealPack(t, edit(body, `"status":"approved"`, `"status":"candidate"`))), "row 1 is not approved"},
		"no id":           {string(sealPack(t, edit(body, "altrace-no-print-0a1b2c3d", ""))), "row 1 has no id"},
	} {
		_, err := ParseTeamPack([]byte(c.pack), packNow)
		refused(t, name, err, c.refusal)
	}
	for _, old := range []string{"altrace-no-print-0a1b2c3d", "Keep the list", "Read it first.", "pr-7", strings.Repeat("0a1b", 10), packTarget, "approved by octocat"} {
		_, err := ParseTeamPack(sealPack(t, edit(body, old, key)), packNow)
		if !errors.Is(err, slot.ErrSecretShaped) || strings.Contains(err.Error(), key) {
			t.Errorf("a key in place of %q: %v", old, err)
		}
	}
}

// specRule is a rule as the producer encodes it, approved for the 85 days
// before end and 5 after, or with the origin given.
func specRule(id, origin string) string {
	return `{"id":"` + id + `","kind":"forbid_code","why":"Keep a \u003c b.","hard_control":"Stop.","pattern":"fmt\\.Print",` +
		`"languages":["go"],"paths":["internal/**"],"exclude_paths":["internal/x/**"],"clause":"Do not print.","origin":` + origin + `}`
}

func specOrigin(from, until string) string {
	return `{"source_kind":"diagnose","source_ref":"pr-7:` + strings.Repeat("0a1b", 10) + `","valid_from":"` + from + `","invalid_at":"` + until + `"}`
}

// specBody is a pack of no row, or of packBody's, whose spec is written out by
// hand as packBody is.
func specBody(expires, rows, spec string) string {
	return `{"schema":1,"repo":"github.com/x/y","expires_at":"` + expires + `","digest":"","rows":[` + rows + `],"spec":` + spec + `,"artifacts":[]}`
}

func packSpec(gates, rules string) string {
	s := `{"rashomon_spec":1`
	if gates != "" {
		s += `,"gates":[` + gates + `]`
	}
	if rules != "" {
		s += `,"rules":[` + rules + `]`
	}
	return s + `}`
}

// TestTeamPack_SpecIsSealed (C3): a pack's spec is read in the producer's
// encoding, between its rows and its artifacts, with rows and without; one
// changed after it was sealed, or written in another place, is refused. Break:
// put Spec after Artifacts, or fill a default into it before the digest is
// computed, and the first pack is refused.
func TestTeamPack_SpecIsSealed(t *testing.T) {
	const day = 24 * time.Hour
	end := at(5 * day)
	o := specOrigin(at(-85*day), end)
	gate := `{"id":"gate-test-go-test","kind":"test","argv":["go","test","./..."],"exit_codes":{"1":"fail"},"origin":` + o + `}`
	sp := packSpec(gate, specRule("no-print-in-app-0a1b2c3d", o)+","+specRule("no-print-in-web-0a1b2c3d", o))
	row := packBody(end)
	row = row[strings.Index(row, `"rows":[`)+len(`"rows":[`) : strings.Index(row, `],"artifacts"`)]
	for name, c := range map[string]struct {
		rows string
		n    int
	}{"no rows": {"", 0}, "a row": {row, 1}} {
		b := sealPack(t, specBody(end, c.rows, sp))
		rows, f, err := ParsePackSpecFor(b, packNow, rid)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(rows) != c.n || f == nil || len(f.Gates) != 1 || len(f.Rules) != 2 || f.Rules[0].Why != "Keep a < b." || f.Rules[0].Origin.InvalidAt != end {
			t.Errorf("%s: %d rows and the spec %+v", name, len(rows), f)
		}
		if !IsTeamPack(b) {
			t.Errorf("%s: not taken for a pack", name)
		}
		if old, err := ParseTeamPack(b, packNow); err != nil || len(old) != c.n {
			t.Errorf("%s: ParseTeamPack gives %d rows, %v", name, len(old), err)
		}
		_, _, err = ParsePackSpecFor(b, packNow, "github.com/x/z")
		refused(t, name+", for another repository", err, "another repository's")
	}
	good := string(sealPack(t, specBody(end, "", sp)))
	_, _, err := ParseTeamPackSpec([]byte(strings.Replace(good, "Do not print.", "Do print.", 1)), packNow)
	refused(t, "tampered", err, "digest does not match")
	last := strings.Replace(specBody(end, "", "X"), `"spec":X,"artifacts":[]`, `"artifacts":[],"spec":`+sp, 1)
	_, _, err = ParseTeamPackSpec(sealPack(t, last), packNow)
	refused(t, "after the artifacts", err, "out of order")
	if _, f, err := ParseTeamPackSpec(sealPack(t, packBody(end)), packNow); err != nil || f != nil {
		t.Errorf("a pack of no spec gives the spec %+v, %v", f, err)
	}
}

// TestTeamPack_SpecRefuses (C3): what a pack's spec may hold, and that each
// gate and rule in it says when its approval ends, as a row does.
func TestTeamPack_SpecRefuses(t *testing.T) {
	const day = 24 * time.Hour
	end := at(5 * day)
	o := specOrigin(at(-day), end)
	a, b := specRule("no-print-a", o), specRule("no-print-b", o)
	gate := `{"id":"gate-test","kind":"test","argv":["go","test"],"origin":` + o + `}`
	for name, c := range map[string]struct{ spec, refusal string }{
		"good":               {packSpec(gate, a+","+b), ""},
		"gates alone":        {packSpec(gate, ""), ""},
		"empty":              {packSpec("", ""), "holds no row, gate or rule"},
		"another version":    {strings.Replace(packSpec("", a), `"rashomon_spec":1`, `"rashomon_spec":2`, 1), "version 1"},
		"a CI command":       {strings.Replace(packSpec("", a), `,"rules"`, `,"ci_commands":[["make"]],"rules"`, 1), "nothing else"},
		"out of order":       {packSpec("", b+","+a), "rule 2 repeats"},
		"one id twice":       {packSpec("", a+","+a), "rule 2 repeats"},
		"gates out of order": {packSpec(gate+","+gate, ""), "gate 2 repeats"},
		"no such kind":       {packSpec("", strings.Replace(a, "forbid_code", "forbid_all", 1)), "its spec: "},
		"no origin":          {packSpec("", strings.Replace(a, `,"origin":`+o, "", 1)), "rule 1 has no origin"},
		"a gate of none":     {packSpec(strings.Replace(gate, `,"origin":`+o, "", 1), a), "gate 1 has no origin"},
		"no end":             {packSpec("", a+","+specRule("no-print-b", `{"source_kind":"teampack"}`)), "rule 2: invalid_at"},
		"no beginning":       {packSpec("", specRule("no-print-a", `{"source_kind":"teampack","invalid_at":"`+end+`"}`)), "rule 1: valid_from"},
		"starts 5m from now": {packSpec("", specRule("no-print-a", specOrigin(at(5*time.Minute), end))), ""},
		"starts 6m from now": {packSpec("", specRule("no-print-a", specOrigin(at(6*time.Minute), end))), "rule 1 is not valid until"},
		"backwards":          {packSpec("", specRule("no-print-a", specOrigin(end, end))), "rule 1 ends before"},
		"over 90 days":       {packSpec("", specRule("no-print-a", specOrigin(at(-85*day-time.Second), end))), "rule 1 is approved for more"},
		"ends later":         {packSpec("", specRule("no-print-a", specOrigin(at(-day), at(9*day)))), "not the earliest"},
		"one ends sooner":    {packSpec("", a+","+specRule("no-print-b", specOrigin(at(-day), at(2*day)))), "not the earliest"},
	} {
		_, _, err := ParseTeamPackSpec(sealPack(t, specBody(end, "", c.spec)), packNow)
		refused(t, name, err, c.refusal)
	}
	none := strings.Replace(specBody(end, "", "X"), `"spec":X,`, "", 1)
	_, _, err := ParseTeamPackSpec(sealPack(t, none), packNow)
	refused(t, "no row and no spec", err, "holds no row, gate or rule")
	// A row that ends sooner than the rules is the pack's end too.
	soon := packBody(at(2 * day))
	soon = soon[strings.Index(soon, `"rows":[`)+len(`"rows":[`) : strings.Index(soon, `],"artifacts"`)]
	_, _, err = ParseTeamPackSpec(sealPack(t, specBody(end, soon, packSpec("", a))), packNow)
	refused(t, "a row that ends sooner", err, "not the earliest")
}

// TestTeamPack_SpecSecrets (C3): a key in any string of a gate or a rule is
// refused as secret-shaped, by an error that does not quote it. The strings are
// planted by reflection, so a field added to either and not to the screen fails
// here.
func TestTeamPack_SpecSecrets(t *testing.T) {
	key := "AKIA" + strings.Repeat("Q", 16)
	n := 0
	for _, v := range []any{&spec.Gate{}, &spec.Rule{}} {
		plant(reflect.ValueOf(v).Elem(), key, "", func(field string) {
			f := &spec.File{RashomonSpec: 1}
			switch x := v.(type) {
			case *spec.Gate:
				f.Gates = []spec.Gate{*x}
			case *spec.Rule:
				f.Rules = []spec.Rule{*x}
			}
			n++
			if !secretSpec(f) {
				t.Errorf("a key in %T%s passes the screen", v, field)
			}
		})
	}
	if n < 60 {
		t.Errorf("a key was planted in %d places, want every string of a gate and a rule", n)
	}
	if secretSpec(&spec.File{Gates: []spec.Gate{{ID: "gate-test"}}, Rules: []spec.Rule{{ID: "no-print"}}}) {
		t.Error("premise: a spec with no key in it is refused")
	}

	end := at(24 * time.Hour)
	o := specOrigin(at(0), end)
	for _, old := range []string{"Do not print.", "internal/x/**", "Stop."} {
		body := specBody(end, "", packSpec("", strings.Replace(specRule("no-print-a", o), old, key, 1)))
		_, _, err := ParseTeamPackSpec(sealPack(t, body), packNow)
		if !errors.Is(err, slot.ErrSecretShaped) || strings.Contains(err.Error(), key) {
			t.Errorf("a key in place of %q: %v", old, err)
		}
	}

	// Script paths in Gate.Argv and pronounceable snake_case identifiers pass
	// Rashomon's screen just as they pass Altrace's.
	scriptGate := `{"id":"gate-allowlist-owner","kind":"custom","argv":["sh","scripts/guard-allowlist-owner.sh"],"origin":` + o + `}`
	snakeRule := strings.Replace(specRule("no-legacy-discount-0a1b2c3d", o), `fmt\\.Print`, `legacy_discount_tier`, 1)
	if _, f, err := ParseTeamPackSpec(sealPack(t, specBody(end, "", packSpec(scriptGate, snakeRule))), packNow); err != nil || f == nil {
		t.Errorf("script path + snake_case rule refused: %v", err)
	}
	badGate := `{"id":"gate-allowlist-owner","kind":"custom","argv":["sh","--token=` + key + `"],"origin":` + o + `}`
	if _, _, err := ParseTeamPackSpec(sealPack(t, specBody(end, "", packSpec(badGate, ""))), packNow); !errors.Is(err, slot.ErrSecretShaped) {
		t.Errorf("secret in argv flag: %v", err)
	}
}

// plant sets each string under v to key, one at a time, calls see, and puts it
// back.
func plant(v reflect.Value, key, field string, see func(field string)) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(key)
		see(field)
		v.SetString("")
	case reflect.Struct:
		for i := range v.NumField() {
			plant(v.Field(i), key, field+"."+v.Type().Field(i).Name, see)
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		plant(v.Elem(), key, field, see)
		v.SetZero()
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		plant(v.Index(0), key, field, see)
		v.SetZero()
	case reflect.Map:
		val := reflect.New(v.Type().Elem()).Elem()
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf(key), val)
		see(field + " (key)")
		plant(val, key, field, func(field string) {
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(reflect.ValueOf("a"), val)
			see(field)
		})
		v.SetZero()
	}
}

// TestMadeID (C3): the ids that skip the screen are those altrace's skip, and a
// source_ref skips it only as a commit's id.
func TestMadeID(t *testing.T) {
	random := "9f3a7c1e5b2d" + "8064af1c3e7b9d25" // assembled, for the scanners
	for id, want := range map[string]bool{
		"diagnose-0a1b2c3d4e5f":                  true,
		"altrace-no-print-0a1b2c3d":              true,
		"no-print-in-app-0a1b2c3d":               true,
		"no-git-push-0a1b2c3d":                   true,
		"gate-test-go-test":                      true,
		"allowlist-owner":                        true,
		"no-hand-edits":                          true,
		"a-_b":                                   true,
		"print":                                  false,
		"no--print":                              false,
		"no-print-":                              false,
		"no-print-" + random:                     false,
		"diagnose-" + random:                     false,
		"s" + "k-ant-abcdefghijklmnopqrst":       false,
		"no-s" + "k-ant-abcdefghij-0a1b2c3d":     false,
		"no-gl" + "pat-abcdefghij":               false,
		"no-xo" + "xb-abcdefghij":                false,
		"altrace-s" + "k-ant-abcdefghi-0a1b2c3d": false,
	} {
		if got := madeID(id); got != want {
			t.Errorf("madeID(%q) = %v, want %v", id, got, want)
		}
	}
	for ref, want := range map[string]bool{
		fullSHA: false, "pr-7:" + fullSHA: false, "pr-:" + fullSHA: true, "x-7:" + fullSHA: true, fullSHA + "_a": true,
	} {
		f := &spec.File{Rules: []spec.Rule{{Origin: &spec.RuleOrigin{SourceRef: ref}}}}
		if got := secretSpec(f); got != want {
			t.Errorf("source_ref %q: secret-shaped %v, want %v", ref, got, want)
		}
	}
}

func refused(t *testing.T, name string, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Errorf("%s: refused: %v", name, err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Errorf("%s: error %v, want one that says %q", name, err, want)
	}
}

// TestGeneratedID: only a tool's own form of id skips the secret screen.
func TestGeneratedID(t *testing.T) {
	random := "9f3a7c1e5b2d" + "8064af1c3e7b9d25" // assembled, for the scanners
	for id, want := range map[string]string{
		"diagnose-0a1b2c3d4e5f":                  "0a1b2c3d4e5f",
		"altrace-no-print-0a1b2c3d":              "0a1b2c3d",
		"altrace-documentation-6f7e8d9c":         "6f7e8d9c",
		"diagnose-" + random:                     "",
		"diagnose-0A1B2C3D4E5F":                  "",
		"altrace-" + random:                      "",
		"altrace-no-print-" + random:             "",
		"altrace-q7x9k2m4v8z1w5-0a1b2c3d":        "",
		"altrace-s" + "k-ant-abcdefghi-0a1b2c3d": "",
		"other-no-print-0a1b2c3d":                "",
		"altrace-":                               "",
	} {
		if got, ok := GeneratedID(id); got != want || ok != (want != "") {
			t.Errorf("GeneratedID(%q) = %q, %v; want %q", id, got, ok, want)
		}
	}
}

// TestImport_TeamPack (PF-HD7): a pack imports with the source and targets
// its rows name; one that is not good writes nothing, and is not read as a
// truth table instead, whatever its file is called.
func TestImport_TeamPack(t *testing.T) {
	root := t.TempDir()
	body := packBody(time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339))
	src := put(t, filepath.Join(root, ".rashomon", TeamPackFile), string(sealPack(t, body)))
	if _, err := Import(root, []string{src}, indexed(), rid, rev); err != nil {
		t.Fatal(err)
	}
	rows, err := ReadDir(root)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v, %v", rows, err)
	}
	r := rows[0]
	if r.Source.File != "pr-7" || r.Source.Digest != strings.Repeat("ab", 32) || r.Kind != KindLesson || r.Clause == "" {
		t.Errorf("row = %+v; want its own source, kind and clause", r)
	}
	if len(r.AppliesTo) != 1 || r.AppliesTo[0] != packTarget {
		t.Errorf("applies_to %v, want the pack's %q", r.AppliesTo, packTarget)
	}
	for name, text := range map[string]string{
		"tampered.json": strings.Replace(string(sealPack(t, body)), "Keep the list", "Drop the list", 1),
		"schema.json":   string(sealPack(t, strings.Replace(body, `{"schema":1`, `{"schema":2`, 1))),
		TeamPackFile:    `{"rows":[{"id":"PF-1","title":"No digest"}]}`,
	} {
		root := t.TempDir()
		if _, err := Import(root, []string{put(t, filepath.Join(root, "in", name), text)}, indexed(), rid, rev); err == nil {
			t.Errorf("%s was imported", name)
		}
		if rows, err := ReadDir(root); err != nil || len(rows) != 0 {
			t.Errorf("%s: wrote %+v, %v", name, rows, err)
		}
	}
}
