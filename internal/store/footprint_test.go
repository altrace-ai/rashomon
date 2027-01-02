package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func footprintRoots(base string) FootprintRoots {
	at := func(n string) string { return filepath.Join(base, n) }
	return FootprintRoots{
		Graph: at("graph"), Metadata: at("metadata"), Transcript: at("transcript"),
		Export: at("export"), Cache: at("cache"),
	}
}

func footprintWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// footprintOutside is a directory no store declares, with links to it planted
// in the cache store.
func footprintOutside(t *testing.T, cache string) string {
	t.Helper()
	outside := t.TempDir()
	footprintWrite(t, filepath.Join(outside, "keep"), "SYNTH_SECRET_outside")
	for name, target := range map[string]string{"dirlink": outside, "filelink": filepath.Join(outside, "keep")} {
		if err := os.Symlink(target, filepath.Join(cache, name)); err != nil {
			t.Skip(err)
		}
	}
	return outside
}

func footprintUntouched(t *testing.T, outside string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(outside, "keep"))
	if err != nil || string(b) != "SYNTH_SECRET_outside" {
		t.Fatalf("outside file changed: %q %v", b, err)
	}
}

func TestFootprint_MeasureAndNoSymlinkEscape(t *testing.T) {
	roots := footprintRoots(t.TempDir())
	for _, s := range roots.stores() {
		footprintWrite(t, filepath.Join(s.root, "a"), "12345")
		footprintWrite(t, filepath.Join(s.root, "sub", "b"), "123")
	}
	outside := footprintOutside(t, roots.Cache)
	rep, err := MeasureFootprint(roots)
	if err != nil {
		t.Fatal(err)
	}
	if rep.TotalFiles != 10 || rep.TotalBytes != 40 || rep.TotalSkippedSymlinks != 2 || rep.TotalUnreadable != 0 {
		t.Fatalf("report: %+v", rep)
	}
	var order []string
	for _, c := range rep.Categories {
		order = append(order, string(c.Category))
	}
	if got := strings.Join(order, ","); got != "cache,export,graph,metadata,transcript" {
		t.Fatalf("order %s", got)
	}
	if c := rep.Categories[0]; len(c.Gaps) != 2 || !strings.Contains(c.Gaps[0], "outside the store") {
		t.Fatalf("gaps: %v", c.Gaps)
	}
	hits, err := ScanMarkers(roots, nil)
	if err != nil || len(hits) != 0 {
		t.Fatalf("scan followed a link: %v %v", hits, err)
	}
	if _, err := RedactMarkers(roots, nil); err != nil {
		t.Fatal(err)
	}
	footprintUntouched(t, outside)
}

func TestFootprint_MissingAndUnreadableRoots(t *testing.T) {
	base := t.TempDir()
	rep, err := MeasureFootprint(FootprintRoots{Graph: filepath.Join(base, "absent")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Categories {
		if c.Exists || c.Files != 0 || c.Bytes != 0 || c.Unreadable != 0 {
			t.Fatalf("absent store: %+v", c)
		}
	}
	if os.Geteuid() <= 0 {
		t.Skip("permissions do not bind this user")
	}
	locked := filepath.Join(base, "locked")
	footprintWrite(t, filepath.Join(locked, "f"), "x")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Error(err)
		}
	})
	rep, err = MeasureFootprint(FootprintRoots{Graph: locked})
	if err != nil || rep.TotalUnreadable == 0 || len(rep.Categories[2].Gaps) == 0 {
		t.Fatalf("unreadable store: %+v %v", rep, err)
	}
	if _, err := ScanMarkers(FootprintRoots{Graph: locked}, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("scan err = %v", err)
	}
}

func TestFootprint_RootSafety(t *testing.T) {
	base := t.TempDir()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for name, roots := range map[string]FootprintRoots{
		"home":     {Graph: home},
		"top":      {Graph: string(filepath.Separator)},
		"relative": {Graph: "graph"},
		"nested":   {Graph: base, Cache: filepath.Join(base, "c")},
	} {
		if _, err := RedactMarkers(roots, nil); !errors.Is(err, ErrInvalidRoots) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	roots := footprintRoots(base)
	footprintWrite(t, filepath.Join(roots.Export, "theirs"), "x")
	l := NewFirstRunLifecycle(roots, LifecycleOptions{})
	if _, err := l.Preview(); err != nil {
		t.Fatal(err)
	}
	if err := l.Enable(); !errors.Is(err, ErrRootNotEmpty) {
		t.Fatalf("enable err = %v", err)
	}
	if _, err := os.Lstat(roots.Cache); !os.IsNotExist(err) {
		t.Fatal("a refused enable created a store")
	}
	if _, err := VerifyFirstRunAndPurge(roots, nil); !errors.Is(err, ErrRootNotEmpty) {
		t.Fatalf("verify err = %v", err)
	}
}

func TestFootprint_OversizeFileReported(t *testing.T) {
	roots := footprintRoots(t.TempDir())
	footprintWrite(t, filepath.Join(roots.Graph, "big"), strings.Repeat("a", fpMaxReadBytes+1))
	if _, err := ScanMarkers(roots, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("err = %v", err)
	}
}

func TestFirstRun_LifecycleOrderEnforced(t *testing.T) {
	roots := footprintRoots(t.TempDir())
	l := NewFirstRunLifecycle(roots, LifecycleOptions{RedactOnWrite: true})
	inspect := func() error {
		_, err := l.InspectOneSession("s1", SessionSeed{Transcript: "sk-synth-abc"})
		return err
	}
	del := func() error { _, err := l.Delete(); return err }
	refused := func(ops ...func() error) {
		t.Helper()
		for i, op := range ops {
			if err := op(); !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("op %d at %q: err = %v", i, l.Stage(), err)
			}
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	preview := func() error { _, err := l.Preview(); return err }

	refused(l.Enable, inspect, l.Detach, del)
	must(preview())
	if entries, err := os.ReadDir(filepath.Dir(roots.Graph)); err != nil || len(entries) != 0 {
		t.Fatalf("preview wrote: %v %v", entries, err)
	}
	refused(inspect, l.Detach, del)
	must(l.Enable())
	refused(preview, l.Enable, l.Detach, del)
	must(inspect())
	hits, err := ScanMarkers(roots, nil)
	if err != nil || len(hits) != 0 {
		t.Fatalf("redact on write left %v %v", hits, err)
	}
	refused(l.Enable, inspect, del)
	must(l.Detach())
	before, err := MeasureFootprint(roots)
	must(err)
	refused(l.Enable, inspect, l.Detach)
	after, err := MeasureFootprint(roots)
	must(err)
	if before.TotalFiles != after.TotalFiles || before.TotalBytes != after.TotalBytes || after.TotalFiles == 0 {
		t.Fatalf("stores changed after detach: %+v %+v", before, after)
	}
	must(del())
	refused(preview, l.Enable, inspect, l.Detach, del)
}

func TestFirstRun_VerifyFirstRunAndPurge(t *testing.T) {
	custom := []string{"CUSTOMER-CANARY-42"}
	v, err := VerifyFirstRunAndPurge(footprintRoots(t.TempDir()), custom)
	if err != nil {
		t.Fatal(err)
	}
	// Five built-in patterns and one custom marker in each of five stores.
	if !v.Verified || v.BeforeRedactionHits != 30 || v.Redaction.TotalMarkers != 30 || v.AfterRedactionHits != 0 {
		t.Fatalf("verification: %+v", v)
	}
	if !v.PreviewWroteNothing || v.Preview.TotalFiles != 0 || v.AfterPurge.TotalFiles != 0 ||
		v.AfterPurge.TotalBytes != 0 || v.AfterPurgeHits != 0 {
		t.Fatalf("footprint: %+v", v)
	}

	roots := footprintRoots(t.TempDir())
	l := NewFirstRunLifecycle(roots, LifecycleOptions{CustomMarkers: custom})
	if _, err := l.Preview(); err != nil {
		t.Fatal(err)
	}
	if err := l.Enable(); err != nil {
		t.Fatal(err)
	}
	secret := "sk-synth-DoNotEcho"
	got, err := l.InspectOneSession("s1", SessionSeed{Cache: secret + " " + custom[0]})
	if err != nil || len(got.Markers) != 2 {
		t.Fatalf("inspect: %+v %v", got, err)
	}
	if text := fmt.Sprintf("%+v", got.Markers); strings.Contains(text, "DoNotEcho") || strings.Contains(text, custom[0]) {
		t.Fatalf("hit carries a secret: %s", text)
	}
	outside := footprintOutside(t, roots.Cache)
	if err := l.Detach(); err != nil {
		t.Fatal(err)
	}
	purge, err := l.Delete()
	if err != nil || !purge.Complete || purge.Removed[0].SymlinksUnlinked != 2 {
		t.Fatalf("purge: %+v %v", purge, err)
	}
	footprintUntouched(t, outside)
	for _, s := range roots.stores() {
		if _, err := os.Lstat(s.root); !os.IsNotExist(err) {
			t.Fatalf("%s root remains: %v", s.category, err)
		}
	}
	if _, err := ScanMarkers(roots, []string{"ab"}); !errors.Is(err, ErrInvalidMarker) {
		t.Fatalf("short marker: %v", err)
	}
}
