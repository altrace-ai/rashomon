package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/platform"
	"github.com/altrace-ai/rashomon/v2/internal/recap"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// plFact is a line of a pgraph log, under the producer that writes its tier:
// cha for an ALGORITHMIC fact and gotypes for any other.
func plFact(subject, predicate, object, tier string) string {
	writer := "gotypes@v2"
	if tier == platform.TierAlgorithmic {
		writer = "cha@v2"
	}
	return "+\t" + subject + "\t" + predicate + "\t" + object + "\t" + tier + "\tlinux/amd64/cgo=0/tags=\ttree:0\t" + writer + "\n"
}

// plStates is the verb's platform_impact rows, each "state family".
func plStates(o lwOut) []string {
	var out []string
	for _, line := range strings.Split(o.rows, "\n") {
		if fs := strings.Fields(line); len(fs) == 7 && fs[2] == string(verify.PlatformImpact) {
			out = append(out, fs[4]+" "+fs[6])
		}
	}
	return out
}

// TestPL11_StopAndLedgerWarnOnCallBoundary (PF-PL11): the written package
// calls through reflect and has a file that imports "C". After a green go
// test of it the ledger still owes its row, unknown under call_boundary, and
// warns under the platform header with the package and why; the Stop's lines
// warn too. Break: drop either warning, and the row reads unknown with no
// reason given.
func TestPL11_StopAndLedgerWarnOnCallBoundary(t *testing.T) {
	f := plwProject(t, true)
	log, err := os.ReadFile(platform.LogPath(f.cwd))
	if err != nil {
		t.Fatal(err)
	}
	f.file(".pgraph/pgraph.log", string(log)+plFact("func:example.com/m/pkg.F", "calls", "method:reflect.Value.Call", platform.TierProven))
	vouchPlatform(t, f.cwd)
	f.file("pkg/c.go", "package pkg\n\nimport \"C\"\n")
	f.land("toolu_e", "Edit", lwEdit(filepath.Join(f.cwd, "pkg", "a.go")), nil)
	f.land("toolu_g", "Bash", lwBash("go test ./pkg"), nil)
	const why = "platform: warning: pkg calls through reflect and cgo\n"
	const last = "  obligations read unknown past a call boundary\n"
	if got := recap.PlatformLines(f.stop(), false); !strings.Contains(got, why) || !strings.HasSuffix(got, last) {
		t.Errorf("the Stop's platform lines %q, want the warning", got)
	}
	o := f.out()
	if got, want := plStates(o), []string{"unknown example.com/m/pkg@call_boundary"}; !slices.Equal(got, want) {
		t.Errorf("rows %q, want %q", got, want)
	}
	if want := "Go files\n" + why + last; !strings.Contains(o.all, want) {
		t.Errorf("ledger %q, want %q under the platform header", o.all, want)
	}
}

// TestPL11_LedgerPrintsUnnamedPlatformRow (PF-PL11): a redirect to a variable
// names no path, so beside the edited package's row the Stop and the ledger
// verb owe one unknown row, which the verb names unnamed and not "-". With no
// such line there is none. Break: leave the word out of the verb's families,
// and the row prints with nothing to say what it is for.
func TestPL11_LedgerPrintsUnnamedPlatformRow(t *testing.T) {
	const pkg = "example.com/m/pkg@"
	for _, unnamed := range []bool{false, true} {
		f := plwProject(t, true)
		f.land("toolu_e", "Edit", lwEdit(filepath.Join(f.cwd, "pkg", "a.go")), nil)
		if unnamed {
			f.land("toolu_w", "Bash", lwBash(`echo x > "$OUT"`), nil)
		}
		id := verify.ObligationID(verify.ScopeSession, verify.PlatformImpact, verify.PlatformUnnamed)
		owed := slices.ContainsFunc(f.stop().Obligations, func(o verify.Obligation) bool {
			return o.ID == id && o.State == verify.ObligationUnknown
		})
		if owed != unnamed {
			t.Errorf("a write that names no path %v: the Stop owes its row %v", unnamed, owed)
		}
		got := plStates(f.out())
		rows := 1
		if unnamed {
			rows = 2
		}
		if len(got) != rows || !strings.HasPrefix(got[0], "open "+pkg) || unnamed && got[1] != "unknown "+verify.PlatformUnnamed {
			t.Errorf("a write that names no path %v: rows %q, want the open package's and %d in all", unnamed, got, rows)
		}
	}
}
