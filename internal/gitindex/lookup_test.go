package gitindex

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// padded is rels with enough paths no index here holds to pass fewRels, so
// one set of paths is asked both ways a query compares.
func padded(rels []string) []string {
	out := append([]string(nil), rels...)
	for i := range fewRels + 1 {
		out = append(out, fmt.Sprintf("absent/%d", i))
	}
	return out
}

// sameAsParse fails unless HoldsPathsBy and ParseBy give data one answer: the
// same refusal, or Index.Holds of every path, for few paths and for many.
// Each is given a stop of its own from stop, nil for none.
func sameAsParse(t *testing.T, label string, data []byte, rels []string, stop func() func() bool) {
	t.Helper()
	ask := func() func() bool {
		if stop == nil {
			return nil
		}
		return stop()
	}
	ix, want := ParseBy(data, ask())
	for _, set := range [][]string{rels, padded(rels)} {
		held, err := HoldsPathsBy(data, set, ask())
		if want != nil {
			if held != nil || !reflect.DeepEqual(err, want) {
				t.Errorf("%s, %d paths: held %v, error %v; ParseBy says %v", label, len(set), held != nil, err, want)
			}
			continue
		}
		if err != nil || len(held) != len(set) {
			t.Errorf("%s, %d paths: %d values, error %v; ParseBy reads it", label, len(set), len(held), err)
			continue
		}
		for i, rel := range set {
			if held[i] != ix.Holds(rel) {
				t.Errorf("%s, %d paths: %q held %v, Index.Holds says %v", label, len(set), rel, held[i], ix.Holds(rel))
			}
		}
	}
}

// lookupEntries has a plain name, upper case, gitlinks at two depths, names
// that share a prefix, a conflict's stages and a non-ASCII name.
func lookupEntries() []ixEntry {
	return []ixEntry{
		{name: "Docs/READ.md", mode: 0o100644},
		{name: "Vendor/Mod", mode: 0o160000},
		{name: "a.txt", mode: 0o100644},
		{name: "c.txt", mode: 0o100644, high: 0x1000},
		{name: "c.txt", mode: 0o100644, high: 0x2000},
		{name: "dir/b.go", mode: 0o100755},
		{name: "dir/bb.go", mode: 0o100644},
		{name: "link", mode: 0o120000},
		{name: "mod", mode: 0o160000},
		{name: "\xc3\x89.txt", mode: 0o100644},
	}
}

// lookupRels asks of lookupEntries, paths that fold alike among them.
func lookupRels() []string {
	return []string{
		"a.txt", "A.TXT", "docs/read.md", "Docs/READ.md", "DOCS/read.MD", "dir", "dir/b.go", "DIR/bb.go", "dir/b.g",
		"c.txt", "link", "link/x", "mod", "MOD", "mod/x", "Mod/x/y", "module/x", "mo", "vendor/mod/a", "Vendor/Mod",
		"vendor", "vendor/other", "\xc3\x89.txt", "\xc3\xa9.txt", "", "/", "/mod/x", "mod/", "mod//x", "other", "a.txt",
	}
}

// TestHoldsPathsIsHolds: every form ParseBy reads gives each path what
// Index.Holds gives it. The rows below it say outright what is held.
func TestHoldsPathsIsHolds(t *testing.T) {
	if n := len(lookupRels()); n > fewRels {
		t.Fatalf("premise: %d paths are over fewRels, so the few are never compared one by one", n)
	}
	intent := append(lookupEntries(), ixEntry{name: "\xc3\x8a", mode: 0o100644, high: 0x4000, ext: 0x2000})
	withTree := append(indexBody(2, sha1.Size, lookupEntries()), 'T', 'R', 'E', 'E', 0, 0, 0, 2, 7, 7)
	for _, row := range []struct {
		label string
		data  []byte
	}{
		{"version 2", seal(indexBody(2, sha1.Size, lookupEntries()))},
		{"version 3", seal(indexBody(3, sha1.Size, intent))},
		{"version 4", seal(indexBody(4, sha1.Size, intent))},
		{"version 2, sha256", seal256(indexBody(2, sha256.Size, lookupEntries()))},
		{"version 4, sha256", seal256(indexBody(4, sha256.Size, lookupEntries()))},
		{"optional extension", seal(withTree)},
		{"no entries", seal(indexBody(2, sha1.Size, nil))},
	} {
		if _, err := Parse(row.data); err != nil {
			t.Fatalf("premise: %s: %v", row.label, err)
		}
		sameAsParse(t, row.label, row.data, lookupRels(), nil)
		sameAsParse(t, row.label+", no paths", row.data, nil, nil)
	}

	data := seal(indexBody(4, sha1.Size, lookupEntries()))
	rels := []string{"a.txt", "A.txt", "dir/bb.go", "mod/x", "vendor/MOD/x", "dir", "link/x", "module/x"}
	want := []bool{true, true, true, true, true, false, false, false}
	for _, set := range [][]string{rels, padded(rels)} {
		held, err := HoldsPaths(data, set)
		if err != nil {
			t.Errorf("%d paths: %v", len(set), err)
		} else if !reflect.DeepEqual(held[:len(rels)], want) {
			t.Errorf("%d paths: held %v, want %v", len(set), held[:len(rels)], want)
		}
	}
	if held, err := HoldsPaths(data, nil); err != nil || len(held) != 0 {
		t.Errorf("no paths: %v, %v", held, err)
	}
}

// TestHoldsPathsRefusesAsParse: whatever ParseBy refuses, HoldsPathsBy
// refuses with the same reason at the same byte, though no path asked about
// is near the fault. Each body has every byte changed in turn and every cut
// made, sealed again so the entries and not the checksum must refuse it, and
// each cut once unsealed.
func TestHoldsPathsRefusesAsParse(t *testing.T) {
	entries := []ixEntry{
		{name: "a/bc", mode: 0o100644},
		{name: "a/bd", mode: 0o100644, high: 0x1000},
		{name: "a/bd", mode: 0o160000, high: 0x2000},
	}
	extended := append(entries[:3:3], ixEntry{name: "b", mode: 0o100644, high: 0x4000, ext: 0x2000})
	rels := []string{"a/bc", "a/bd/x", "zz"}
	refused := 0
	for _, version := range []uint32{2, 3, 4} {
		ents := entries
		if version > 2 {
			ents = extended
		}
		body := append(indexBody(version, sha1.Size, ents), 'T', 'R', 'E', 'E', 0, 0, 0, 1, 9)
		sameAsParse(t, "whole", seal(body), rels, nil)
		for at := range body {
			for _, to := range []byte{0, 1, 2, 0x20, '.', '/', 'A', 'l', 0x40, 0x7f, 0x80, 0xff, body[at] + 1, body[at] - 1} {
				data := seal(patched(body, at, to))
				if _, err := Parse(data); err != nil {
					refused++
				}
				sameAsParse(t, fmt.Sprintf("version %d, byte %d set to %#x", version, at, to), data, rels, nil)
			}
			sameAsParse(t, fmt.Sprintf("version %d, cut at %d and sealed", version, at), seal(body[:at]), rels, nil)
			sameAsParse(t, fmt.Sprintf("version %d, cut at %d", version, at), body[:at], rels, nil)
		}
	}
	if refused < 500 {
		t.Errorf("premise: only %d changed bodies were refused", refused)
	}
	for label, data := range map[string][]byte{
		"over MaxSize":        make([]byte, MaxSize+1),
		"bad checksum":        patched(seal(indexBody(2, sha1.Size, entries)), 75, 'x'),
		"split index":         seal(append(indexBody(2, sha1.Size, entries), 'l', 'i', 'n', 'k', 0, 0, 0, 0)),
		"descending":          seal(indexBody(4, sha1.Size, regular("b", "a"))),
		"a name too long":     shared(strings.Repeat("n", maxPathV4), 1),
		"stage 0 and another": seal(indexBody(4, sha1.Size, append(regular("c"), ixEntry{name: "c", mode: 0o100644, high: 0x1000}))),
	} {
		if _, err := Parse(data); err == nil {
			t.Fatalf("premise: %s is read", label)
		}
		sameAsParse(t, label, data, rels, nil)
	}
}

// TestHoldsPathsV4SpellsOutIsBounded: maxPathsV4 holds here too.
func TestHoldsPathsV4SpellsOutIsBounded(t *testing.T) {
	data := shared(strings.Repeat("n", maxPathV4-7), maxPathsV4/maxPathV4+1)
	_, err := HoldsPaths(data, []string{"a"})
	var rf *Refusal
	if !errors.As(err, &rf) || rf.Reason != "names over 67108864 bytes together" {
		t.Errorf("error %v", err)
	}
}

// TestHoldsPathsStops: a stop that says true at its nth ask refuses the whole
// index where ParseBy does, in the checksum or in the entries.
func TestHoldsPathsStops(t *testing.T) {
	data := bigIndex(2*stopEvery + 1)
	for nth := 1; nth <= 6; nth++ {
		stop := func() func() bool {
			asks := 0
			return func() bool { asks++; return asks >= nth }
		}
		if _, err := ParseBy(data, stop()); nth <= 3 && err == nil {
			t.Fatalf("premise: ParseBy was not stopped at ask %d", nth)
		}
		sameAsParse(t, fmt.Sprintf("stop at ask %d", nth), data, []string{"src/pkg0000/file00000.go"}, stop)
	}
}

// TestContainsSortedPaths: the held paths alone, by the names asked with; a
// missing file and a cut one are errors.
func TestContainsSortedPaths(t *testing.T) {
	dir := t.TempDir()
	at := filepath.Join(dir, "index")
	if err := os.WriteFile(at, seal(indexBody(2, sha1.Size, lookupEntries())), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ContainsSortedPaths(at, []string{"A.txt", "a.txt", "mod/x", "zz"})
	if want := map[string]bool{"A.txt": true, "a.txt": true, "mod/x": true}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
	if _, err := ContainsSortedPaths(filepath.Join(dir, "none"), nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing index: %v", err)
	}
	if err := os.WriteFile(at, []byte("DIRC"), 0o600); err != nil {
		t.Fatal(err)
	}
	var rf *Refusal
	if _, err := ContainsSortedPaths(at, nil); !errors.As(err, &rf) {
		t.Errorf("a cut index: %v, want a *Refusal", err)
	}
}

// bigIndex is a version 2 index of n names, 100 to a folder.
func bigIndex(n int) []byte { return seal(indexBody(2, sha1.Size, regular(bigNames(n)...))) }

func bigNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("src/pkg%04d/file%05d.go", i/100, i)
	}
	return names
}

// spread is n of names, evenly apart.
func spread(names []string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = names[i*len(names)/n]
	}
	return out
}

// TestHoldsPathsAllocatesNothingPerEntry: a hundred times the entries cost no
// allocation more, in either way a query compares and in version 4 too.
// Break: build a string of an entry's name.
func TestHoldsPathsAllocatesNothingPerEntry(t *testing.T) {
	few, many := bigNames(100), bigNames(10000)
	for _, version := range []uint32{2, 4} {
		small, large := seal(indexBody(version, sha1.Size, regular(few...))), seal(indexBody(version, sha1.Size, regular(many...)))
		for _, n := range []int{5, 100} {
			rels := spread(few, n)
			cost := func(data []byte) float64 {
				return testing.AllocsPerRun(5, func() {
					if held, err := HoldsPaths(data, rels); err != nil || !held[n-1] {
						t.Fatalf("held %v, error %v", held, err)
					}
				})
			}
			if s, l := cost(small), cost(large); l > s+1 {
				t.Errorf("version %d, %d paths: %.0f allocations over %d entries, %.0f over %d", version, n, s, len(few), l, len(many))
			}
		}
	}
}

// TestHoldsPathsBy_28kPerf measures one query of an index the size of
// Apache Spark's (28,401 entries) for allocation count and latency without
// adding an unanchored Benchmark* row to test/perf/budgets.json. When
// SPARK_INDEX_BENCH_PATH is set, it also benchmarks ContainsSortedPaths vs
// ParseBy directly on that real git index file.
func TestHoldsPathsBy_28kPerf(t *testing.T) {
	const entries = 28401
	names := bigNames(entries)
	data := bigIndex(entries)
	if got := binary.BigEndian.Uint32(data[8:12]); got != entries {
		t.Fatalf("the index holds %d entries", got)
	}
	medianDur := func(runs int, fn func()) time.Duration {
		ds := make([]time.Duration, runs)
		for i := range runs {
			t0 := time.Now()
			fn()
			ds[i] = time.Since(t0)
		}
		slices.Sort(ds)
		return ds[runs/2]
	}
	for _, n := range []int{5, 500} {
		rels := spread(names, n)
		allocs := testing.AllocsPerRun(5, func() {
			held, err := HoldsPathsBy(data, rels, nil)
			if err != nil || !held[0] || !held[n-1] {
				t.Fatalf("paths=%d: error %v", n, err)
			}
		})
		med := medianDur(15, func() {
			_, _ = HoldsPathsBy(data, rels, nil)
		})
		t.Logf("synthetic 28,401-entry index paths=%d: median=%v allocs=%.0f", n, med, allocs)
		if allocs > 20.0 {
			t.Errorf("paths=%d: got %.0f allocs, want <= 20", n, allocs)
		}
	}
	if p := os.Getenv("SPARK_INDEX_BENCH_PATH"); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read SPARK_INDEX_BENCH_PATH: %v", err)
		}
		queries := []string{
			"pom.xml",
			"python/pyspark/sql/pandas/conversion.py",
			"python/pyspark/sql/pandas/map_ops.py",
			"sql/core/src/main/scala/org/apache/spark/sql/Dataset.scala",
			"untracked/scratch_file.py",
		}
		parseAllocs := testing.AllocsPerRun(3, func() {
			ix, err := ParseBy(raw, nil)
			if err != nil || !ix.Holds(queries[1]) {
				t.Fatalf("ParseBy: %v", err)
			}
		})
		parseMed := medianDur(11, func() {
			ix, _ := ParseBy(raw, nil)
			for _, q := range queries {
				_ = ix.Holds(q)
			}
		})
		fastAllocs := testing.AllocsPerRun(5, func() {
			m, err := ContainsSortedPaths(p, queries)
			if err != nil || !m[queries[1]] || m[queries[4]] {
				t.Fatalf("ContainsSortedPaths: %v %v", m, err)
			}
		})
		fastMed := medianDur(21, func() {
			_, _ = ContainsSortedPaths(p, queries)
		})
		memMed := medianDur(21, func() {
			_, _ = HoldsPathsBy(raw, queries, nil)
		})
		t.Logf("real Spark index (%d bytes, %d entries): ParseBy median=%v (%.0f allocs) vs ContainsSortedPaths median=%v (%.0f allocs) vs HoldsPathsBy median=%v",
			len(raw), binary.BigEndian.Uint32(raw[8:12]), parseMed, parseAllocs, fastMed, fastAllocs, memMed)
	}
}
