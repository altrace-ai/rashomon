package lang

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestRem0659_RequiredRunFlags_GoOrAndNegatedAndImplicit(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("or_test.go", "//go:build integration || e2e\n\npackage p\n")
	write("implicit_or.go", "//go:build linux || integration\n\npackage p\n")
	write("negated.go", "//go:build !(integration && e2e)\n\npackage p\n")
	write("implicit_tags.go", "//go:build mipsle && sparc64 && msan && asan && boringcrypto && goexperiment.rangefunc && tools\n\npackage p\n")

	gotOr := RequiredRunFlags(dir, []string{"or_test.go"})
	if !slices.Equal(gotOr, []string{"-tags-any=e2e|integration"}) {
		t.Fatalf("or_test.go flags = %v, want [-tags-any=e2e|integration]", gotOr)
	}
	vPlain := CompareGateTargetsWithReqs("go test", []string{"go", "test", "./..."}, "go test", []string{"go", "test", "./..."}, nil, true, gotOr, nil)
	if vPlain.RequiredFlagsOK || vPlain.Scope != "partial" {
		t.Fatalf("plain go test against OR tags: %+v, want RequiredFlagsOK=false partial", vPlain)
	}
	vSat := CompareGateTargetsWithReqs("go test", []string{"go", "test", "./..."}, "go test", []string{"go", "test", "-tags=e2e", "./..."}, nil, true, gotOr, nil)
	if !vSat.RequiredFlagsOK || vSat.Scope != "full" {
		t.Fatalf("go test -tags=e2e against OR tags: %+v, want RequiredFlagsOK=true full", vSat)
	}

	for _, rel := range []string{"implicit_or.go", "negated.go", "implicit_tags.go"} {
		if flags := RequiredRunFlags(dir, []string{rel}); len(flags) != 0 {
			t.Errorf("RequiredRunFlags(%s) = %v, want empty", rel, flags)
		}
	}
}

func TestRem0659_RequiredRunFlags_RustNegatedAndDefaults(t *testing.T) {
	dir := t.TempDir()
	cargoToml := "[package]\nname = \"demo\"\n\n[features]\ndefault = [\"std\", \"serde\"]\nstd = []\nserde = [\"dep_serde\"]\ndep_serde = []\nextra = []\n"
	if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte(cargoToml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	rsDefaultAndNeg := "#[cfg(not(feature = \"extra\"))]\nfn a() {}\n#[cfg(feature = \"serde\")]\nfn b() {}\n#[cfg(feature = \"dep_serde\")]\nfn c() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "src", "ok.rs"), []byte(rsDefaultAndNeg), 0o600); err != nil {
		t.Fatal(err)
	}
	if flags := RequiredRunFlags(dir, []string{"src/ok.rs"}); len(flags) != 0 {
		t.Fatalf("default + negated rust features = %v, want empty", flags)
	}

	rsExtra := "#[cfg(feature = \"extra\")]\nfn d() {}\n#[cfg(any(feature = \"f1\", feature = \"f2\"))]\nfn e() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "src", "extra.rs"), []byte(rsExtra), 0o600); err != nil {
		t.Fatal(err)
	}
	got := RequiredRunFlags(dir, []string{"src/extra.rs"})
	want := []string{"--features-any=f1|f2", "--features=extra"}
	if !slices.Equal(got, want) {
		t.Fatalf("extra.rs flags = %v, want %v", got, want)
	}
	vMiss := CompareGateTargetsWithReqs("cargo test", []string{"cargo", "test"}, "cargo test", []string{"cargo", "test"}, nil, true, got, nil)
	if vMiss.RequiredFlagsOK || vMiss.Scope != "partial" {
		t.Fatalf("plain cargo test: %+v, want partial", vMiss)
	}
	vAll := CompareGateTargetsWithReqs("cargo test", []string{"cargo", "test"}, "cargo test", []string{"cargo", "test", "--all-features"}, nil, true, got, nil)
	if !vAll.RequiredFlagsOK || vAll.Scope != "full" {
		t.Fatalf("cargo test --all-features: %+v, want full", vAll)
	}
}

func TestRem0659_FileMatchesRunner_StrictAllowlistAndCgo(t *testing.T) {
	for _, foreign := range []string{"a.swift", "a.cs", "a.dart", "a.ex", "a.vue", "a.svelte", "schema.sql", "api.proto", "native.c", "native.h"} {
		if FileMatchesRunner("go test", foreign) {
			t.Errorf("FileMatchesRunner(go test, %s) = true, want false", foreign)
		}
	}
	for _, okFile := range []string{"pkg/a.go", "go.mod", "config.yaml", "README.md", "Makefile"} {
		if !FileMatchesRunner("go test", okFile) {
			t.Errorf("FileMatchesRunner(go test, %s) = false, want true", okFile)
		}
	}
	// Cgo + Go assembly partner detection via FileMatchesRunnerAt.
	root := t.TempDir()
	cgoDir := filepath.Join(root, "cgo")
	plainC := filepath.Join(root, "csrc")
	asmDir := filepath.Join(root, "asm")
	for _, d := range []string{cgoDir, plainC, asmDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(cgoDir, "bridge.go"), []byte("package cgo\nimport \"C\"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cgoDir, "helper.c"), []byte("int x(void) { return 1; }\n"), 0o600)
	_ = os.WriteFile(filepath.Join(plainC, "plain.c"), []byte("int y(void) { return 2; }\n"), 0o600)
	_ = os.WriteFile(filepath.Join(asmDir, "fast.go"), []byte("package asm\n"), 0o600)
	_ = os.WriteFile(filepath.Join(asmDir, "fast.s"), []byte("TEXT ·F(SB),$0\n"), 0o600)

	if !FileMatchesRunnerAt(root, "go test", "cgo/helper.c") {
		t.Error("FileMatchesRunnerAt rejected cgo helper.c inside cgo package")
	}
	if FileMatchesRunnerAt(root, "go test", "csrc/plain.c") {
		t.Error("FileMatchesRunnerAt accepted standalone C file outside cgo package")
	}
	if !FileMatchesRunnerAt(root, "go test", "asm/fast.s") {
		t.Error("FileMatchesRunnerAt rejected Go assembly .s inside Go package")
	}
}

func TestRem0659_WholeIndexRequiresLeftOutZero(t *testing.T) {
	dir := t.TempDir()
	h := graph.Header{
		Refused:   0,
		LeftOut:   1,
		Unclaimed: nil,
	}
	if WholeIndex(dir, h) {
		t.Fatal("WholeIndex returned true with LeftOut=1")
	}
}
