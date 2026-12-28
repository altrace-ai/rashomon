package platform

// The module the snapshot, the resolve and the state-file tests read: four
// packages, their log, their digests and the walk file that vouches for the
// pair.

import (
	"path"
	"path/filepath"
	"testing"
)

// symLog is a log over packages a, b, c and yaml.v3 (a path whose last
// element holds a dot) of module example.com/m. F is called by a method of
// a, by b and by c (once under each of two configs), and also by an
// ALGORITHMIC record and a retracted one; T.M has only a may-call, PROVEN
// so that the predicate, not the tier, is what keeps it out; Read is
// declared in three packages and Pair in two; b's HasF ends in F.
func symLog() string {
	const a, b, c, y = "example.com/m/a", "example.com/m/b", "example.com/m/c", "example.com/m/yaml.v3"
	rec := func(op, s, p, o, tier, config string) string {
		return op + "\t" + s + "\t" + p + "\t" + o + "\t" + tier + "\t" + config + "\tc1\t" + writerOf(tier) + "\n"
	}
	const darwin = "darwin/arm64/cgo=1/tags="
	return LogHeader + "\n" +
		rec("+", "pkg:"+a, "declares", "func:"+a+".F", tierProven, cfg) +
		rec("+", "pkg:"+a, "declares", "type:"+a+".T", tierProven, cfg) +
		rec("+", "type:"+a+".T", "declares", "method:"+a+".T.M", tierProven, cfg) +
		rec("+", "pkg:"+a, "declares", "func:"+a+".Read", tierProven, cfg) +
		rec("+", "pkg:"+b, "declares", "func:"+b+".G", tierProven, cfg) +
		rec("+", "pkg:"+b, "declares", "func:"+b+".Read", tierProven, cfg) +
		rec("+", "pkg:"+b, "declares", "func:"+b+".Pair", tierProven, cfg) +
		rec("+", "pkg:"+b, "declares", "func:"+b+".HasF", tierProven, cfg) +
		rec("+", "pkg:"+c, "declares", "func:"+c+".H", tierProven, cfg) +
		rec("+", "pkg:"+c, "declares", "func:"+c+".K", tierProven, cfg) +
		rec("+", "pkg:"+c, "declares", "func:"+c+".Read", tierProven, cfg) +
		rec("+", "pkg:"+c, "declares", "func:"+c+".Pair", tierProven, cfg) +
		rec("+", "pkg:"+y, "declares", "func:"+y+".Marshal", tierProven, cfg) +
		rec("+", "method:"+a+".T.M", "calls", "func:"+a+".F", tierProven, cfg) +
		rec("+", "func:"+b+".G", "calls", "func:"+a+".F", tierProven, cfg) +
		rec("+", "func:"+c+".H", "calls", "func:"+a+".F", tierProven, cfg) +
		rec("+", "func:"+c+".H", "calls", "func:"+a+".F", tierProven, darwin) +
		rec("+", "func:"+c+".K", "calls", "func:"+a+".F", tierAlgorithmic, cfg) +
		rec("+", "func:"+b+".Old", "calls", "func:"+a+".F", tierProven, cfg) +
		rec("-", "func:"+b+".Old", "calls", "func:"+a+".F", tierProven, cfg) +
		rec("+", "func:"+b+".G", "may-call", "method:"+a+".T.M", tierProven, cfg) +
		rec("+", "func:"+b+".G", "calls", "func:"+y+".Marshal", tierProven, cfg)
}

// symSources is each package's one file as the sync read it.
var symSources = map[string]string{
	"a/a.go": "package a\n", "b/b.go": "package b\n", "c/c.go": "package c\n", "yaml.v3/y.go": "package yaml\n",
}

// symSynced is the module as a sync leaves it: the sources, symLog, their
// digests and, when walk is set, the walk file that vouches for the pair.
func symSynced(t *testing.T, walk bool) string {
	t.Helper()
	root := t.TempDir()
	put(t, filepath.Join(root, "go.mod"), []byte("module example.com/m\n\ngo 1.25\n"))
	for rel, src := range symSources {
		put(t, filepath.Join(root, filepath.FromSlash(rel)), []byte(src))
	}
	put(t, LogPath(root), []byte(symLog()))
	put(t, digestsPath(root), []byte(symDigests()))
	if walk {
		putWalk(t, root, sumOf(symLog()), sumOf(symDigests()))
	}
	return root
}

// symDigests is the digests file a sync of symSources writes.
func symDigests() string {
	digests := DigestsHeader + "\n"
	for _, rel := range []string{"a/a.go", "b/b.go", "c/c.go", "yaml.v3/y.go"} {
		digests += "example.com/m/" + path.Dir(rel) + "\t" + rel + "\t" + sumOf(symSources[rel]) + "\n"
	}
	return digests
}

// putWalk writes root's walk file naming log and digests as the pair.
func putWalk(t testing.TB, root, log, digests string) {
	t.Helper()
	put(t, filepath.Join(root, stateDir, walkFile), []byte(walkHeader+"\nwalk\t"+sumOf("walk")+"\nlog\t"+log+"\ndigests\t"+digests+"\n"))
}
