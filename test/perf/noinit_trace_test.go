package perf

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// noInitPackages have no init in the release binary: most hooks need none of
// them, and an init that stands alone in its window of the program costs every
// hook the resident pages around it (RES-28).
var noInitPackages = []string{
	"internal/diagnose",
	"internal/graph/knowledge",
	"internal/harness",
	"internal/learn",
	"internal/report",
	"internal/spend",
	"internal/ui/pagetext",
	"internal/wrap",
	"internal/xray/outage",
}

// modulePath is this module's path as go.mod declares it. The trace names
// packages by it, so a path written here would go stale at the next major
// version and every check against it would pass on nothing.
func modulePath(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-m")
	cmd.Dir = moduleRoot(t)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -m: %v\n%s", err, stderr.String())
	}
	mod := strings.TrimSpace(string(out))
	if mod == "" {
		t.Fatal("go list -m printed no module path")
	}
	return mod
}

// tracedPackage is the package of module mod that a line of the runtime's init
// trace names, by its path in the module. A path whose next element is a major
// version is another module's: example.com/m does not hold example.com/m/v2/x.
func tracedPackage(line, mod string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "init "+mod+"/")
	if !ok {
		return "", false
	}
	pkg, _, _ := strings.Cut(rest, " @")
	first, _, _ := strings.Cut(pkg, "/")
	if v, ok := strings.CutPrefix(first, "v"); ok {
		if _, err := strconv.Atoi(v); err == nil {
			return "", false
		}
	}
	return pkg, true
}

// checkNoInitTrace is an error where stderr, the init trace of a binary of
// module mod, names a package of noInitPackages, or where it cannot show that
// it would have: no init at all, or none of the module's own packages.
func checkNoInitTrace(stderr, mod string) error {
	tr, err := ParseInitTrace(stderr)
	if err != nil {
		return err
	}
	if tr.Packages == 0 {
		return errors.New("the trace reported no package init: GODEBUG did not reach the binary")
	}
	own := 0
	var errs []error
	for line := range strings.Lines(stderr) {
		pkg, ok := tracedPackage(line, mod)
		if !ok {
			continue
		}
		own++
		if slices.Contains(noInitPackages, pkg) {
			errs = append(errs, fmt.Errorf("%s has an init at start again", pkg))
		}
	}
	if own == 0 {
		return fmt.Errorf("no init %s/ package was observed among the %d traced: the module path is not the binary's, so the check would pass on nothing", mod, tr.Packages)
	}
	return errors.Join(errs...)
}

// TestNoInit_ColdPackagesHaveNoInit is TestRES28v_ColdPackagesHaveNoInit
// without the perf tag: it builds the release binary for itself.
func TestNoInit_ColdPackagesHaveNoInit(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "rashomon")
	build := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w", "-o", bin, "./cmd/rashomon")
	build.Dir = moduleRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the release binary: %v\n%s", err, out)
	}
	home := t.TempDir()
	cmd := exec.Command(bin, "version")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "GODEBUG=inittrace=1"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("rashomon version: %v\n%s", err, stderr.String())
	}
	if err := checkNoInitTrace(stderr.String(), modulePath(t)); err != nil {
		t.Error(err)
	}
}

// TestNoInit_PositiveControlAndModulePrefix: a trace that names none of the
// module's packages is refused, and so is a module path a major version behind
// the binary's, under which a cold package's init would go unseen.
func TestNoInit_PositiveControlAndModulePrefix(t *testing.T) {
	const (
		unversioned = "example.com/team/tool"
		mod         = unversioned + "/v2"
		figures     = " @0.1 ms, 0.01 ms clock, 48 bytes, 1 allocs\n"
		std         = "init internal/bytealg" + figures + "init runtime" + figures
		control     = "no init "
	)
	for _, tc := range []struct {
		name, stderr, mod string
		want              string // in the error, "" for none
	}{
		{"an empty trace", "", mod, "no package init"},
		{"a line of another form", "init runtime @0.1 ms\n", mod, "unrecognised init line"},
		{"the standard library alone", std, mod, control + mod + "/"},
		{"a module path without the binary's version", std + "init " + mod + "/internal/report" + figures, unversioned, control + unversioned + "/"},
		{"a binary without the module path's version", std + "init " + unversioned + "/internal/report" + figures, mod, control + mod + "/"},
		{"no cold package", std + "init " + mod + "/cmd/rashomon" + figures, mod, ""},
		{"a package below a cold one", std + "init " + mod + "/internal/report/gather" + figures, mod, ""},
		{"a cold package", std + "init " + mod + "/cmd/rashomon" + figures + "init " + mod + "/internal/report" + figures, mod, "internal/report has an init"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkNoInitTrace(tc.stderr, tc.mod)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("checkNoInitTrace = %v, want none", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("checkNoInitTrace = %v, want an error with %q", err, tc.want)
			}
		})
	}
}
