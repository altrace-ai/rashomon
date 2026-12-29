package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/gad"
	"github.com/altrace-ai/rashomon/v2/internal/wrap"
)

func TestWrapSnapshotAndVerifyCLI_RoundTripAndTamperDetection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RASHOMON_HOME", filepath.Join(home, ".rashomon"))

	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := os.MkdirAll(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	testFile := filepath.Join(dir, "tests", "calc_test.txt")
	if err := os.WriteFile(testFile, []byte("func TestCalc() {\n\tassert(1 == 1)\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var snapBuf bytes.Buffer
	if err := cmdWrap([]string{"snapshot", "--agent", "codex"}, &snapBuf); err != nil {
		t.Fatalf("wrap snapshot: %v", err)
	}
	snap, err := wrap.ParseSnapshot(snapBuf.Bytes())
	if err != nil {
		t.Fatalf("parse snapshot: %v", err)
	}
	var cleanOut bytes.Buffer
	if err := wrapVerify([]string{"--agent", "codex", "--seal", snap.Seal, "--json"}, bytes.NewReader(snapBuf.Bytes()), &cleanOut); err != nil {
		t.Fatalf("clean wrap verify failed: %v", err)
	}
	var cleanReceipt wrap.VerifyReceipt
	if err := json.Unmarshal(cleanOut.Bytes(), &cleanReceipt); err != nil {
		t.Fatalf("decode clean receipt: %v", err)
	}
	if !cleanReceipt.SealValid || cleanReceipt.Tampered || !cleanReceipt.VerifyDigest() {
		t.Fatalf("unexpected clean receipt: %+v", cleanReceipt)
	}
	if err := os.WriteFile(testFile, []byte("func TestCalc() {\n\tt.Skip(\"skip\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var dirtyOut bytes.Buffer
	err = wrapVerify([]string{"--agent", "codex", "--seal", snap.Seal, "--json"}, bytes.NewReader(snapBuf.Bytes()), &dirtyOut)
	if err == nil || !strings.Contains(err.Error(), "assertion/test tampering detected") {
		t.Fatalf("expected tampering error, got %v", err)
	}
	var dirtyReceipt wrap.VerifyReceipt
	if err := json.Unmarshal(dirtyOut.Bytes(), &dirtyReceipt); err != nil {
		t.Fatalf("decode dirty receipt: %v", err)
	}
	if !dirtyReceipt.Tampered || !dirtyReceipt.VerifyDigest() {
		t.Fatalf("unexpected dirty receipt: %+v", dirtyReceipt)
	}
	var textOut bytes.Buffer
	if err := wrapVerify([]string{"--agent", "codex"}, bytes.NewReader(snapBuf.Bytes()), &textOut); err == nil {
		t.Fatalf("expected tampering error in text mode")
	}
	for _, want := range []string{"  receipt_digest: ", "edit_marks: 1 file(s) flagged (tampered=true)", "  limits:", "No external --seal supplied"} {
		if !strings.Contains(textOut.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, textOut.String())
		}
	}
	var badSealOut bytes.Buffer
	if err := wrapVerify([]string{"--agent", "codex", "--seal", "deadbeef"}, bytes.NewReader(snapBuf.Bytes()), &badSealOut); err == nil || !strings.Contains(err.Error(), "snapshot seal mismatch") {
		t.Errorf("expected seal mismatch error, got %v", err)
	}
	for name, rec := range map[string]wrap.VerifyReceipt{
		"unknown":  {SealValid: true, UnknownRules: []gad.Observation{{Row: "rule:a", Verdict: gad.Unknown}}},
		"partial":  {SealValid: true, PartialRules: []gad.Observation{{Row: "rule:b", Verdict: gad.Held, Partial: true}}},
		"withheld": {SealValid: true, Withheld: notJudged + "1 rule untrusted"},
		"marks":    {SealValid: true, MarksIncomplete: true},
		"cut":      {SealValid: true, TreeIncomplete: true},
	} {
		if err := verifyOutcomeError(rec); err == nil || !strings.HasPrefix(err.Error(), "wrap verify inconclusive:") {
			t.Errorf("case %s: expected inconclusive error, got %v", name, err)
		}
	}
}
