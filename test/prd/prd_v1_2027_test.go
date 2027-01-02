package prd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// prdV1Name is the PRD v1.0 baseline tracked by prd_v1_truth_table.json.
const prdV1Name = "prd-v1.0-2027-01-01"

// prdV1Table is prd_v1_truth_table.json. Field order matches sorted JSON keys
// so canonical encoding comparison is exact.
type prdV1Table struct {
	PRD  string     `json:"prd"`
	Rows []prdV1Row `json:"rows"`
}

// prdV1Row tracks one requirement across BR-01..44, FR-01..64, W01..33, and
// AC-01..08. Status is built, partial, or planned; built and partial must cite
// existing files (and optional declared symbols) in this module.
type prdV1Row struct {
	Evidence []evidence `json:"evidence"`
	Family   string     `json:"family"`
	ID       string     `json:"id"`
	Notes    string     `json:"notes"`
	Status   string     `json:"status"`
	Title    string     `json:"title"`
}

type prdV1Spec struct {
	family string
	prefix string
	width  int
	count  int
}

func prdV1Families() []prdV1Spec {
	return []prdV1Spec{
		{family: "BR", prefix: "BR-", width: 2, count: 44},
		{family: "FR", prefix: "FR-", width: 2, count: 64},
		{family: "W", prefix: "W", width: 2, count: 33},
		{family: "AC", prefix: "AC-", width: 2, count: 8},
	}
}

func prdV1ExpectedIDs() ([]string, map[string]string) {
	fams := prdV1Families()
	ids := make([]string, 0, 149)
	famOf := make(map[string]string, 149)
	for _, fam := range fams {
		for i := 1; i <= fam.count; i++ {
			id := fmt.Sprintf("%s%0*d", fam.prefix, fam.width, i)
			ids = append(ids, id)
			famOf[id] = fam.family
		}
	}
	return ids, famOf
}

func prdV1ForbiddenWords() []string {
	return []string{
		"gu" + "ild",
		"co" + "ry",
		"water" + "son",
		"wadding" + "ham",
		"found" + "able",
		"t" + "ed",
		"ste" + "fan",
		"ri" + "shi",
		"tu" + "ro",
	}
}

func prdV1ForbiddenHit(raw string) (string, bool) {
	re := regexp.MustCompile(`(?i)\b(` + strings.Join(prdV1ForbiddenWords(), "|") + `)\b`)
	if m := re.FindString(raw); m != "" {
		return m, true
	}
	return "", false
}

func encodePRDV1(tab prdV1Table) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(tab)
	return buf.Bytes(), err
}

func checkPRDV1Table(root string, b []byte) []string {
	var tab prdV1Table
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tab); err != nil {
		return []string{"table: does not decode: " + err.Error()}
	}
	var probs []string
	if canon, err := encodePRDV1(tab); err != nil || !bytes.Equal(canon, b) {
		probs = append(probs, "table: not in canonical form (sorted keys, two-space indent, trailing newline)"+firstDiff(canon, b))
	}
	if tab.PRD != prdV1Name {
		probs = append(probs, fmt.Sprintf("table: prd %q, want %q", tab.PRD, prdV1Name))
	}
	if word, hit := prdV1ForbiddenHit(string(b)); hit {
		probs = append(probs, fmt.Sprintf("table: forbidden token %q present", word))
	}
	probs = append(probs, checkPRDV1IDs(tab.Rows)...)
	_, famOf := prdV1ExpectedIDs()
	f := &files{root: root, text: map[string]string{}}
	for i, r := range tab.Rows {
		id := r.ID
		if id == "" {
			id = "row " + strconv.Itoa(i)
		}
		probs = append(probs, checkPRDV1Row(id, r, famOf[r.ID], f)...)
	}
	return probs
}

func checkPRDV1IDs(rows []prdV1Row) []string {
	want, _ := prdV1ExpectedIDs()
	at := make(map[string]int, len(want))
	for i, id := range want {
		at[id] = i
	}
	var probs []string
	seen := make(map[string]bool, len(rows))
	last := -1
	for i, r := range rows {
		id := r.ID
		if id == "" {
			id = "row " + strconv.Itoa(i)
		}
		pos, ok := at[r.ID]
		switch {
		case !ok:
			probs = append(probs, id+": ids: not in PRD v1.0 set (149 IDs)")
		case seen[r.ID]:
			probs = append(probs, r.ID+": ids: duplicated")
		case pos < last:
			probs = append(probs, r.ID+": ids: out of PRD v1.0 order")
		default:
			last = pos
		}
		seen[r.ID] = true
	}
	for _, id := range want {
		if !seen[id] {
			probs = append(probs, id+": ids: missing")
		}
	}
	return probs
}

func checkPRDV1Row(id string, r prdV1Row, wantFamily string, f *files) []string {
	var probs []string
	fail := func(check, format string, a ...any) {
		probs = append(probs, id+": "+check+": "+fmt.Sprintf(format, a...))
	}
	if wantFamily != "" && r.Family != wantFamily {
		fail("family", "%q does not match id prefix family %q", r.Family, wantFamily)
	}
	if strings.TrimSpace(r.Title) == "" {
		fail("title", "title is empty")
	}
	switch r.Status {
	case "built", "partial":
		if len(r.Evidence) == 0 {
			fail("evidence", "%s cites no evidence", r.Status)
		}
	case "planned":
	default:
		fail("status", "%q is not built, partial, or planned", r.Status)
	}
	for _, e := range r.Evidence {
		text, err := f.read(e.File)
		if err != nil {
			fail("evidence", "%s: %v", e.File, err)
			continue
		}
		if e.Symbol != "" && !declares(text, e.Symbol) {
			fail("symbol", "%s declares no func, method, or type %s", e.File, e.Symbol)
		}
	}
	return probs
}

func validPRDV1() prdV1Table {
	ids, famOf := prdV1ExpectedIDs()
	rows := make([]prdV1Row, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, prdV1Row{
			Evidence: []evidence{},
			Family:   famOf[id],
			ID:       id,
			Notes:    "Planned requirement.",
			Status:   "planned",
			Title:    id + " placeholder",
		})
	}
	rows[0].Status = "built"
	rows[0].Evidence = []evidence{{File: "test/prd/prd_v1_2027_test.go", Symbol: "checkPRDV1Table"}}
	return prdV1Table{PRD: prdV1Name, Rows: rows}
}

func TestPRDV1_TruthTableHoldsOnThisTree(t *testing.T) {
	b, err := os.ReadFile("prd_v1_truth_table.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range checkPRDV1Table(moduleRoot(t), b) {
		t.Error(p)
	}
}

func TestPRDV1_EachCheckDetectsDefects(t *testing.T) {
	root := moduleRoot(t)
	baseBytes, err := encodePRDV1(validPRDV1())
	if err != nil {
		t.Fatal(err)
	}
	if probs := checkPRDV1Table(root, baseBytes); len(probs) != 0 {
		t.Fatalf("valid baseline table failed: %q", probs)
	}
	cases := []struct {
		name string
		want string
		edit func(*prdV1Table)
	}{
		{"missing id", "AC-08: ids: ", func(tb *prdV1Table) { tb.Rows = tb.Rows[:148] }},
		{"duplicate id", "BR-02: ids: ", func(tb *prdV1Table) { tb.Rows[2].ID = "BR-02" }},
		{"unknown id", "BR-99: ids: ", func(tb *prdV1Table) { tb.Rows[1].ID = "BR-99" }},
		{"out of order", "BR-01: ids: ", func(tb *prdV1Table) { tb.Rows[0], tb.Rows[1] = tb.Rows[1], tb.Rows[0] }},
		{"wrong family", "BR-01: family: ", func(tb *prdV1Table) { tb.Rows[0].Family = "FR" }},
		{"unknown status", "BR-02: status: ", func(tb *prdV1Table) { tb.Rows[1].Status = "shipped" }},
		{"partial without evidence", "BR-02: evidence: ", func(tb *prdV1Table) { tb.Rows[1].Status = "partial" }},
		{"missing file", "BR-01: evidence: ", func(tb *prdV1Table) { tb.Rows[0].Evidence[0].File = "no/such/file.go" }},
		{"escaping path", "BR-01: evidence: ", func(tb *prdV1Table) { tb.Rows[0].Evidence[0].File = "../go.mod" }},
		{"missing symbol", "BR-01: symbol: ", func(tb *prdV1Table) { tb.Rows[0].Evidence[0].Symbol = "NoSuchFunc" }},
		{"empty title", "BR-02: title: ", func(tb *prdV1Table) { tb.Rows[1].Title = "   " }},
		{"forbidden token", "table: forbidden token ", func(tb *prdV1Table) { tb.Rows[1].Notes = "internal " + "gu" + "ild note" }},
	}
	for _, tc := range cases {
		tb := validPRDV1()
		tc.edit(&tb)
		b, err := encodePRDV1(tb)
		if err != nil {
			t.Fatalf("%s: encode: %v", tc.name, err)
		}
		if got := checkPRDV1Table(root, b); !hasPrefix(got, tc.want) {
			t.Errorf("%s: got %q, want prefix %q", tc.name, got, tc.want)
		}
	}
	nonCanon := bytes.TrimSuffix(baseBytes, []byte("\n"))
	if got := checkPRDV1Table(root, nonCanon); !hasPrefix(got, "table: not in canonical form") {
		t.Errorf("non-canonical trailing newline: got %q", got)
	}
	extraField := bytes.Replace(baseBytes, []byte(`"prd": "prd-v1.0-2027-01-01",`), []byte(`"extra": true, "prd": "prd-v1.0-2027-01-01",`), 1)
	if got := checkPRDV1Table(root, extraField); !hasPrefix(got, "table: does not decode") {
		t.Errorf("unknown field: got %q", got)
	}
}
