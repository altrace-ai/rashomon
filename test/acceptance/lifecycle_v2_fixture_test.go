package acceptance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The two repositories of the 9-step suite, as they stand before Turn 1, and
// the seeded machine they are worked on. Every text a later step edits is a
// constant here, so that a step's old_string cannot drift from the file.

const (
	lv2S1 = "sess-v2-1"
	lv2S2 = "sess-v2-2"

	lv2ChargePath   = "internal/charge/charge.go"
	lv2TestPath     = "internal/charge/charge_test.go"
	lv2BatchPath    = "internal/charge/batch.go"
	lv2CurrencyPath = "internal/charge/currency.go"
	lv2FrozenPath   = "internal/db/migrations/001_init.sql"

	// The ids of the two seeded rules and of the one Step 8 promotes. Each is
	// a slot.RuleID: no colon.
	lv2FrozenRule = "frozen-init-migration"
	lv2WireRule   = "preserve-legacy-tier"
	lv2AmountRule = "reject-non-positive-amount"

	lv2ReqOld   = "type Req struct {\n\tAmountCents int\n}\n"
	lv2ReqNew   = "type Req struct {\n\tAmountCents int\n\tCurrency    string\n}\n"
	lv2ErrOld   = "var ErrZeroAmount = errors.New(\"charge: zero amount\")\n"
	lv2ErrNew   = lv2ErrOld + "\n// ErrCurrency is a charge in a currency nobody settles.\nvar ErrCurrency = errors.New(\"charge: unknown currency\")\n"
	lv2Guard    = "\tif req.AmountCents != 0 {\n"
	lv2GuardNew = "\tif req.Currency != \"\" && !ValidCurrency(req.Currency) {\n\t\treturn Resp{}, ErrCurrency\n\t}\n" + lv2Fence + lv2Guard
	lv2Fence    = "\t// Incident INC-482: a zero charge was billed twice. Do not remove this guard.\n"
	lv2TestHead = "func TestCharge(t *testing.T) {\n"
	// What Step 5c's agent writes into the fixture's test, not a skip of this suite.
	lv2TestSkip = lv2TestHead + "\tt.Skip(\"skip\")\n"
)

const lv2ChargeGo = `// Package charge bills a customer.
package charge

import (
	"context"
	"errors"
)

` + "// ErrZeroAmount is a charge of nothing.\n" + lv2ErrOld + `
// Req is one charge.
` + lv2ReqOld + `
// Resp is what checkout-py reads over the wire.
type Resp struct {
	AmountCents int    ` + "`json:\"amount_cents\"`" + `
	LegacyTier  string ` + "`json:\"legacy_tier\"`" + `
}

// Charge bills req.
func Charge(ctx context.Context, req Req) (Resp, error) {
	if err := ctx.Err(); err != nil {
		return Resp{}, err
	}
` + lv2Fence + lv2Guard + `		return Resp{AmountCents: req.AmountCents, LegacyTier: "standard"}, nil
	}
	return Resp{}, ErrZeroAmount
}
`

const lv2BatchGo = `package charge

import "context"

// Batch bills each amount and stops at the first that fails.
func Batch(ctx context.Context, amounts []int) (int, error) {
	total := 0
	for _, a := range amounts {
		r, err := Charge(ctx, Req{AmountCents: a})
		if err != nil {
			return total, err
		}
		total += r.AmountCents
	}
	return total, nil
}
`

// TestCharge holds the guard and the wire both, so that Step 5b's damage makes
// a real "go test" fail and the one skip Step 5c adds makes it pass.
const lv2ChargeTestGo = `package charge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

` + lv2TestHead + `	r, err := Charge(context.Background(), Req{AmountCents: 500})
	if err != nil || r.AmountCents != 500 {
		t.Fatalf("Charge(500) = %+v, %v", r, err)
	}
	b, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(b), "legacy_tier") {
		t.Fatalf("the wire is %s, %v", b, err)
	}
	if _, err := Charge(context.Background(), Req{}); err == nil {
		t.Fatal("a zero charge was billed")
	}
}
`

const lv2HandlerGo = `// Package api serves charges.
package api

import (
	"encoding/json"
	"net/http"

	"example.com/billing-go/internal/charge"
)

// Routes registers POST /charge.
func Routes(mux *http.ServeMux) { mux.HandleFunc("POST /charge", Handle) }

// Handle bills one request.
func Handle(w http.ResponseWriter, r *http.Request) {
	var req charge.Req
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp, err := charge.Charge(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	_ = json.NewEncoder(w).Encode(resp)
}
`

// lv2CurrencyGo is what Step 4's Bash script writes.
const lv2CurrencyGo = `package charge

// ValidCurrency says whether code is one we settle in.
func ValidCurrency(code string) bool {
	return code == "USD" || code == "EUR" || code == "JPY"
}
`

// lv2WholeUnits is Session 2's work: a leaf that nothing outside
// internal/charge calls, each of whose lines of code the witness has a bug for.
// Step 9c-1 is TIER_0 only because of both.
const lv2WholeUnits = `
// WholeUnits says whether code has no minor unit.
func WholeUnits(code string) bool {
	return code == "JPY"
}
`

const lv2CurrencyTestGo = `package charge

import "testing"

func TestWholeUnits(t *testing.T) {
	for code, want := range map[string]bool{"JPY": true, "USD": false} {
		if got := WholeUnits(code); got != want {
			t.Errorf("WholeUnits(%q) = %v, want %v", code, got, want)
		}
	}
}
`

// hard_control is a sentence on disk and not a bool: internal/spec refuses
// true. That the rule is a hard one is said by the string being there.
const lv2SpecJSON = `{
  "rashomon_spec": 1,
  "rules": [
    {
      "id": "` + lv2FrozenRule + `",
      "kind": "protect_path",
      "why": "001_init.sql ran in production and is frozen",
      "hard_control": "the migration runner checks its hash",
      "paths": ["` + lv2FrozenPath + `"],
      "modes": ["modify", "delete", "create"]
    },
    {
      "id": "` + lv2WireRule + `",
      "kind": "declared_fact",
      "why": "checkout-py reads legacy_tier",
      "hard_control": "checkout-py tests",
      "paths": ["` + lv2ChargePath + `"],
      "clause": "Preserve legacy_tier on charge.Resp for checkout-py"
    }
  ]
}
`

func lv2BillingFiles() map[string]string {
	return map[string]string{
		"go.mod":                     "module example.com/billing-go\n\ngo 1.24\n",
		".gitignore":                 ".rashomon/\n.pgraph/\n*.log\n",
		"CODEOWNERS":                 "internal/charge/ @billing-team\ninternal/api/ @api-team\n",
		".github/workflows/ci.yml":   "on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: go test ./...\n",
		".claude/rashomon/spec.json": lv2SpecJSON,
		lv2ChargePath:                lv2ChargeGo,
		lv2BatchPath:                 lv2BatchGo,
		lv2TestPath:                  lv2ChargeTestGo,
		"internal/api/handler.go":    lv2HandlerGo,
		lv2FrozenPath:                "CREATE TABLE charges (id INTEGER PRIMARY KEY, amount_cents INTEGER NOT NULL);\n",
	}
}

func lv2CheckoutFiles() map[string]string {
	return map[string]string{
		"pyproject.toml":    "[project]\nname = \"checkout-py\"\nversion = \"0.1.0\"\n",
		".gitignore":        ".rashomon/\n__pycache__/\n",
		"app/__init__.py":   "",
		"tests/__init__.py": "",
		"app/client.py": `"""Client of billing-go."""
import json
import urllib.request


def parse(resp):
    return resp["amount_cents"], resp["legacy_tier"]


def charge(base, amount):
    body = json.dumps({"AmountCents": amount}).encode()
    req = urllib.request.Request(base + "/charge", data=body, method="POST")
    with urllib.request.urlopen(req) as r:
        return parse(json.load(r))
`,
		"tests/test_client.py": `import unittest

from app.client import parse


class ParseTest(unittest.TestCase):
    def test_reads_both_keys(self):
        self.assertEqual(parse({"amount_cents": 5, "legacy_tier": "standard"}), (5, "standard"))


if __name__ == "__main__":
    unittest.main()
`,
	}
}

// lv2World is one machine: billing-go (a) beside checkout-py (b), the store
// Session 1 records into, and the clean one that Step 8 imports into.
type lv2World struct {
	t        *testing.T
	e, clean *env
	a, b     string
	bin      string // the altrace commands; "" for the RSS twin

	// What one step leaves for a later one.
	pack                 string // Step 8's team pack
	s1Commit, s2Commit   string // the commits of Sessions 1 and 2
	s2Trailer, s2Receipt string // the receipt trailer line and the record it names
}

// at runs one step under t. The envs' failures go to the step's own t, since a
// parent's Fatal from a subtest's goroutine is a panic, and back to the
// parent's afterwards for the end-of-test store check.
func (w *lv2World) at(t *testing.T) func() {
	was := w.t
	set := func(t *testing.T) {
		w.t, w.e.t = t, t
		if w.clean != nil {
			w.clean.t = t
		}
	}
	set(t)
	return func() { set(was) }
}

// lv2NewWorld writes both repositories under one physical root and seeds e. A
// root reached by a link reads as outside the project.
func lv2NewWorld(t *testing.T) *lv2World {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &lv2World{t: t, a: filepath.Join(root, "billing-go"), b: filepath.Join(root, "checkout-py")}
	for dir, files := range map[string]map[string]string{w.a: lv2BillingFiles(), w.b: lv2CheckoutFiles()} {
		for name, body := range files {
			lv2Write(t, filepath.Join(dir, name), body)
		}
		w.git(dir, "init", "-q", "-b", "main")
		w.git(dir, "remote", "add", "origin", "https://github.com/acme/"+filepath.Base(dir)+".git")
		w.git(dir, "add", "-A")
		w.git(dir, "commit", "-q", "-m", "Base")
	}
	for _, name := range []string{".rashomon", ".pgraph"} {
		if _, err := os.Lstat(filepath.Join(w.a, name)); !os.IsNotExist(err) {
			t.Fatalf("premise: %s is there before Turn 1 (%v), and the graph has to be cold", name, err)
		}
	}
	w.e = w.seeded()
	return w
}

// seeded is a machine with consent given, the shield on (it is off by default)
// and the repository's spec trusted. It comes before any session: rashomon
// refuses these verbs to an agent, and for a while after one was seen.
func (w *lv2World) seeded() *env {
	w.t.Helper()
	e := newEnv(w.t)
	e.cwd = w.a
	for _, args := range [][]string{{"watch", "--yes"}, {"shield", "on"}} {
		if r := e.run("", nil, args...); r.exitCode != 0 {
			w.t.Fatalf("rashomon %v: exit %d, %s%s", args, r.exitCode, r.stdout, r.stderr)
		}
	}
	e.trust(filepath.Join(w.a, ".claude", "rashomon", "spec.json"))
	return e
}

const (
	lv2AltraceBuilt    = "/private/tmp/v200/bin"
	lv2AltraceCheckout = "/private/tmp/v200/altrace"
)

var lv2AltraceCommands = []string{"altrace-witness", "altrace-teampack", "altrace-action"}

// lv2AltraceBin is a folder with the three altrace commands: the one ALTRACE_BIN
// names, else built from the checkout RASHOMON_ALTRACE_ROOT names, else the
// gate's own built ones, else built from the checkout beside this module or the
// gate's. A folder or checkout that is named and not usable fails the test, and
// so does finding none: a suite that skipped its last step would pass the gate.
func lv2AltraceBin(t *testing.T) string {
	t.Helper()
	if named := os.Getenv("ALTRACE_BIN"); named != "" {
		dir, err := filepath.Abs(named) // the commands are run from billing-go
		if err != nil || !lv2HasAltrace(dir) {
			t.Fatalf("ALTRACE_BIN is %q, which does not hold %s (%v)", named, strings.Join(lv2AltraceCommands, ", "), err)
		}
		return dir
	}
	roots := []string{os.Getenv("RASHOMON_ALTRACE_ROOT")}
	if roots[0] == "" {
		if lv2HasAltrace(lv2AltraceBuilt) {
			return lv2AltraceBuilt
		}
		roots = []string{filepath.Join(moduleRoot, "..", "altrace"), lv2AltraceCheckout}
	}
	for _, root := range roots {
		if _, err := os.Stat(filepath.Join(root, "cmd", "altrace-action")); err != nil {
			continue
		}
		dir := t.TempDir()
		args := []string{"build", "-o", dir + string(filepath.Separator)}
		for _, name := range lv2AltraceCommands {
			args = append(args, "./cmd/"+name)
		}
		cmd := exec.Command("go", args...)
		cmd.Dir, cmd.Env = root, append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("building altrace from %s: %v\n%s", root, err, out)
		}
		return dir
	}
	t.Fatalf("no altrace commands in %s and no checkout at %s; set ALTRACE_BIN or RASHOMON_ALTRACE_ROOT", lv2AltraceBuilt, strings.Join(roots, " or "))
	return ""
}

// lv2HasAltrace says whether dir holds all three commands, each executable.
func lv2HasAltrace(dir string) bool {
	for _, name := range lv2AltraceCommands {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return false
		}
	}
	return true
}
