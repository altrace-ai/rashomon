package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/intent"
)

func TestReportHTML_WritesRedactedStandalonePageAndRefusesInvalidCombos(t *testing.T) {
	f := newLW(t)
	f.bind(lwSpec("unit"))
	f.land("toolu_e", "Edit", lwEdit(f.file("a.go", "package a\n")), nil)
	f.stop()

	outFile := filepath.Join(t.TempDir(), "session-report.html")
	var out, errBuf bytes.Buffer
	if code := run([]string{"report", "--html", outFile, "--session", "s", "--redact"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("report --html: exit %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Wrote "+outFile) {
		t.Errorf("unexpected stdout %q", out.String())
	}
	body, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	for _, want := range []string{
		`Content-Security-Policy" content="default-src 'none'`,
		`Rashomon Session Report`,
		`"redacted":true`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("report HTML missing %q", want)
		}
	}

	for _, bad := range []struct {
		args []string
		want string
	}{
		{[]string{"--overview", "--html"}, "--overview takes only --session and --redact: drop --html"},
		{[]string{"--ledger", "--session", "s", "--html"}, "--ledger prints alone: drop --html"},
		{[]string{"--html", outFile, "--json"}, "--html takes only --session and --redact: drop --json"},
		{[]string{"--html", outFile, "--full"}, "--html takes only --session and --redact: drop --full"},
		{[]string{"--html="}, "--html needs a file name"},
		{[]string{"--html", ""}, "--html needs a file name"},
	} {
		var o bytes.Buffer
		err := cmdReport(bad.args, &o)
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("cmdReport(%v): err=%v, want %q", bad.args, err, bad.want)
		}
	}

	got := withoutGraphSymbols(intent.Intent{
		Symbols: []intent.Symbol{{Name: "Foo"}},
		Unknown: []string{"no spec", unknownNoPlatformSyms},
	}, true)
	if len(got.Symbols) != 0 || slices.Contains(got.Unknown, unknownNoPlatformSyms) || !slices.Contains(got.Unknown, "no spec") {
		t.Errorf("withoutGraphSymbols leaked platform unknown or dropped other unknown: %+v", got)
	}
}
