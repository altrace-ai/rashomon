package main

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
)

const rowDir = "common/unsafe/src/main/java/org/apache/spark/"

// rowFiles is one unit of a language that has a reader, with a method nothing
// in it calls and one that two methods call.
var rowFiles = map[string]string{
	"common/unsafe/pom.xml": "<project/>\n",
	rowDir + "UnsafeRow.java": "package org.apache.spark;\n\npublic class UnsafeRow {\n" +
		"  public static UnsafeRow createFromByteArray(int n) {\n    return null;\n  }\n" +
		"  public static int width(int n) {\n    return n;\n  }\n}\n",
	rowDir + "Reader.java": "package org.apache.spark;\n\npublic class Reader {\n" +
		"  int one() {\n    return UnsafeRow.width(1);\n  }\n  int two() {\n    return UnsafeRow.width(2);\n  }\n}\n",
}

// impactOf is what graph impact prints of name in dir.
func impactOf(t *testing.T, name, dir string) string {
	t.Helper()
	out, errs, code := said(t, "graph", "impact", name, dir)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errs)
	}
	return out
}

// TestGraphImpact_AnUnindexedPeerIsNeverAZero (PF-PL11): the callers of a
// method are in files no reader claims. With none of those beside it the
// count is a zero, for every file was read; with one it is unknown, from the
// source and from the index alike, and the extension and its files are said.
func TestGraphImpact_AnUnindexedPeerIsNeverAZero(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, rowFiles)
	has(t, impactOf(t, "createFromByteArray", dir), "used directly by: unknown proven, 0 with possible uses\n")

	putFiles(t, dir, map[string]string{"sql/core/src/main/groovy/Exec.groovy": "class Exec { def run() { UnsafeRow.createFromByteArray(1) } }\n"})
	has(t, impactOf(t, "createFromByteArray", dir), "used directly by: unknown proven, unknown with possible uses\n",
		"  1 file with unindexed extension .groovy (calls)\n")
	var indexed strings.Builder
	if err := graphIndex([]string{dir}, &indexed); err != nil {
		t.Fatal(err)
	}
	has(t, indexed.String(), "warning: 1 .groovy file(s) not indexed: no reader\n")
	s, h, err := graph.LoadFile(dir)
	if err != nil || len(h.Unclaimed) != 1 {
		t.Fatalf("unclaimed %+v, %v; want the one extension", h.Unclaimed, err)
	}
	h.Unclaimed[0].Files = 6825
	if err := graph.SaveFile(dir, s, h); err != nil {
		t.Fatal(err)
	}

	out := impactOf(t, "createFromByteArray", dir)
	has(t, out, "UnsafeRow.createFromByteArray (method)",
		"used directly by: unknown proven, unknown with possible uses\n",
		"reached in up to 3 steps: unknown proven, unknown with possible uses\n",
		"not read, so a use there is in no count:\n  6825 files with unindexed extension .groovy (calls)\nfrom the index")
	for line := range strings.Lines(out) {
		// What the method calls is in its own file, which was read.
		if !strings.HasPrefix(line, "  calls: ") && strings.Contains(line, "0 with possible uses") {
			t.Errorf("a count that was not read is a zero:\n%s", out)
		}
	}
	if strings.Contains(out, " more") {
		t.Errorf("the files are said to be more than the extension named:\n%s", out)
	}

	has(t, impactOf(t, "width", dir), "used directly by: unknown proven, at least 2 with possible uses\n",
		"  6825 files with unindexed extension .groovy (calls)\n")
}

// TestUnclaimedLabels_AreTheHeadersCounts: what a brief's tables are told of
// the kinds of file no reader claimed, none for a kind of no file.
func TestUnclaimedLabels_AreTheHeadersCounts(t *testing.T) {
	got := unclaimedLabels([]graph.UnclaimedLang{{Ext: ".swift", Files: 12}, {Ext: ".lua"}, {Ext: ".zig", Files: 1}})
	if want := []string{".swift (12 files)", ".zig (1 file)"}; !slices.Equal(got, want) {
		t.Errorf("labels %q, want %q", got, want)
	}
	if got := unclaimedLabels(nil); got != nil {
		t.Errorf("of none: %q", got)
	}
}

// TestGraphBrief_SaysWhatNoReaderClaimed: the tables graph brief prints name
// the kinds of file the index counted and did not read. Break: leave the
// header's count out of the engine's options.
func TestGraphBrief_SaysWhatNoReaderClaimed(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, rowFiles)
	brief := func() string {
		if err := graphIndex([]string{dir}, io.Discard); err != nil {
			t.Fatal(err)
		}
		out, errs, code := said(t, "graph", "brief", "--prompt", "fix UnsafeRow width", dir)
		if code != exitOK {
			t.Fatalf("exit %d: %s", code, errs)
		}
		return out
	}
	if out := brief(); strings.Contains(out, "unclaimed: ") {
		t.Errorf("every file has a reader:\n%s", out)
	}
	putFiles(t, dir, map[string]string{"ios/A.swift": "", "ios/B.swift": ""})
	has(t, brief(), "unclaimed: .swift (2 files)\n")
}

// TestUnclaimedLines_OneForEachExtension: graph index says each extension it
// has no reader for, in the header's order, one of no file not at all, and one
// that is not plain text quoted.
func TestUnclaimedLines_OneForEachExtension(t *testing.T) {
	var got strings.Builder
	unclaimedLines(&got, []graph.UnclaimedLang{{Ext: ".scala", Files: 6825}, {Ext: ".lua"}, {Ext: ".kt", Files: 1}, {Ext: ".a\nb", Files: 2}})
	want := "warning: 6825 .scala file(s) not indexed: no reader\n" +
		"warning: 1 .kt file(s) not indexed: no reader\n" +
		"warning: 2 \".a\\nb\" file(s) not indexed: no reader\n"
	if got.String() != want {
		t.Errorf("printed %q, want %q", got.String(), want)
	}
}

func TestGapWords_AnUnindexedExtension(t *testing.T) {
	for want, g := range map[string]engine.Gap{
		"6825 files with unindexed extension .scala (calls)": {Pred: graph.Calls, Why: engine.Unclaimed, Files: 6825, Named: []string{".scala"}},
		"1 file with unindexed extension .kt (may call)":     {Pred: graph.MayCall, Why: engine.Unclaimed, Files: 1, Named: []string{".kt"}},
	} {
		if got := gapWords(g); got != want {
			t.Errorf("gapWords(%+v) = %q, want %q", g, got, want)
		}
	}
}
