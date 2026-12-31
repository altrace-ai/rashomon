package graphview_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/pkg/graphview"
)

const commit = "abcdef012345"

var header = graph.Header{Repo: "git.example.com/acme/shop", Rev: graph.HeaderRev{Commit: commit},
	Producers: map[string]string{"x": "y/1"}, LeftOut: 1, LeftOutDirs: []graph.LeftDir{{Path: "deps", Why: "vendored"}}}

// sample is a store of three nodes and five edges, one of them to an id that
// no node has.
func sample() *graph.Store {
	s := graph.NewStore()
	rev := graph.RevCommit(commit)
	for i, id := range []graph.ID{"sym:b", "file:a", "sym:c"} {
		s.AssertNode(graph.Node{ID: id, Kind: strings.Split(string(id), ":")[0], Tier: graph.Proven, Conf: 1, Rev: rev,
			Attrs: map[string]string{"line": fmt.Sprint(i), "same": "for all"},
			Prov:  graph.Prov{Extractor: "x", Version: "1", Evidence: []string{"ref"}}})
	}
	for _, e := range []struct {
		src  graph.ID
		pred graph.Pred
		dst  graph.ID
		tier graph.Tier
	}{
		{"file:a", graph.Declares, "sym:c", graph.Proven}, {"file:a", graph.Declares, "sym:b", graph.Proven},
		{"sym:b", graph.Calls, "sym:c", graph.Algorithmic}, {"sym:b", graph.References, "sym:c", graph.Inferred},
		{"sym:c", graph.Imports, "sym:gone", graph.Declared},
	} {
		s.AssertEdge(graph.Edge{Src: e.src, Pred: e.pred, Dst: e.dst, Tier: e.tier, Conf: 0.5, Rev: rev, Attrs: map[string]string{"of": string(e.src)}})
	}
	return s
}

// save writes the sample as schema 1, with the graph.ridx beside it.
func save(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := graph.SaveFile(root, sample(), header); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, filepath.FromSlash(graphview.GraphFile))
}

// ridxOf is the sample's graph.ridx and its digest under h.
func ridxOf(t *testing.T, s *graph.Store, h graph.Header) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	sum, err := graph.WriteRidxDigest(&b, s, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), hex.EncodeToString(sum[:])
}

// put writes a schema-2 index of ridx under the pointer h to digest.
func put(t *testing.T, s *graph.Store, h graph.Header, ridx []byte, digest string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "graph.jsonl")
	h.Ridx = digest
	var line bytes.Buffer
	if err := graph.SavePointer(&line, s, h); err != nil {
		t.Fatal(err)
	}
	write(t, path, line.Bytes())
	write(t, graphview.RidxBeside(path), ridx)
	return path
}

func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func open(t *testing.T, path string) graphview.View {
	t.Helper()
	v, err := graphview.OpenVerifiedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func refused(t *testing.T, name, path, want string) {
	t.Helper()
	if v, err := graphview.OpenVerifiedFile(path); err == nil || v != nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: view %v, err %v; want none and an error holding %q", name, v, err, want)
	}
}

func nodesOf(v graphview.View) (out []graphview.Node) {
	v.ForEachNode(func(n graphview.Node) { out = append(out, n) })
	return out
}

func edgesOf(v graphview.View) (out []graphview.Edge) {
	v.ForEachEdge(func(e graphview.Edge) { out = append(out, e) })
	return out
}

func ends(edges []graphview.Edge) string {
	var out []string
	for _, e := range edges {
		out = append(out, fmt.Sprintf("%s %s %s", e.Src, e.Pred, e.Dst))
	}
	return strings.Join(out, ", ")
}

// checkSample holds v to the store it was written from, as the store's own
// reader answers.
func checkSample(t *testing.T, v graphview.View) {
	t.Helper()
	s, rev := sample(), graph.RevCommit(commit)
	var nodes []graphview.Node
	for _, n := range s.Nodes(rev) {
		nodes = append(nodes, graphview.Node{ID: graphview.ID(n.ID), Kind: n.Kind, Attrs: n.Attrs, Tier: graphview.Tier(n.Tier), Conf: n.Conf, Status: graphview.Status(n.Status)})
	}
	conv := func(in []graph.Edge) (out []graphview.Edge) {
		for _, e := range in {
			out = append(out, graphview.Edge{Src: graphview.ID(e.Src), Pred: graphview.Pred(e.Pred), Dst: graphview.ID(e.Dst), Attrs: e.Attrs,
				Tier: graphview.Tier(e.Tier), Conf: e.Conf, Status: graphview.Status(e.Status)})
		}
		return out
	}
	same := func(what string, got, want any) {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
		}
	}
	same("nodes", nodesOf(v), nodes)
	same("edges", edgesOf(v), conv(s.Edges(rev)))
	same("integrity", v.Integrity(), graphview.Integrity{RecordsNamed: 8, RecordsHeld: 8})
	for _, id := range []graph.ID{"file:a", "sym:b", "sym:c", "sym:gone", "sym:none", ""} {
		gid := graphview.ID(id)
		same("out of "+string(id), v.Out(gid), conv(s.Out(id, rev)))
		same("into "+string(id), v.In(gid), conv(s.In(id, rev)))
		same("calls and references into "+string(id), v.In(gid, graphview.Calls, graphview.References), conv(s.In(id, rev, graph.Calls, graph.References)))
		same("imports of "+string(id), v.Out(gid, graphview.Imports), conv(s.Out(id, rev, graph.Imports)))
		same("inherits of "+string(id), len(v.Out(gid, graphview.Inherits)), 0)
		_, want := s.Node(id, rev)
		n, ok := v.Node(gid)
		if ok != want || ok && !slices.ContainsFunc(nodes, func(m graphview.Node) bool { return reflect.DeepEqual(m, n) }) {
			t.Errorf("Node(%q) = %+v, %v; want %v", id, n, ok, want)
		}
	}
	h := v.Header()
	if h.Repo != header.Repo || h.Commit != commit || h.Rev.Commit != commit || h.Records != 8 || h.Producers["x"] != "y/1" ||
		h.LeftOut != 1 || len(h.LeftOutDirs) != 1 || h.LeftOutDirs[0].Path != "deps" {
		t.Errorf("header %+v", h)
	}
	h.Producers["x"] = "mutated"
	h.LeftOutDirs[0].Path = "mutated"
	if again := v.Header(); again.Producers["x"] == "mutated" || again.LeftOutDirs[0].Path == "mutated" {
		t.Error("a caller's write to Header fields reached the view")
	}
	n, _ := v.Node("file:a")
	n.Attrs["line"] = "changed"
	v.Out("file:a")[0].Attrs["of"] = "changed"
	if again, _ := v.Node("file:a"); again.Attrs["line"] == "changed" || v.Out("file:a")[0].Attrs["of"] == "changed" {
		t.Error("a caller's write to Attrs reached the view")
	}
	if err := errors.Join(v.Err(), v.Close()); err != nil {
		t.Error(err)
	}
}

func TestSchema1RoundTrip(t *testing.T) {
	v := open(t, save(t))
	if v.Header().Schema != graphview.SchemaV1 {
		t.Fatalf("schema %d", v.Header().Schema)
	}
	checkSample(t, v)
}

func TestSchema2RoundTrip(t *testing.T) {
	ridx, digest := ridxOf(t, sample(), header)
	v := open(t, put(t, sample(), header, ridx, digest))
	if v.Header().Schema != graphview.SchemaRidx {
		t.Fatalf("schema %d", v.Header().Schema)
	}
	checkSample(t, v)

	empty, digest := ridxOf(t, graph.NewStore(), header)
	v = open(t, put(t, graph.NewStore(), header, empty, digest))
	if _, ok := v.Node("file:a"); ok || len(nodesOf(v)) != 0 || len(edgesOf(v)) != 0 || v.Out("a") != nil || v.Integrity() != (graphview.Integrity{}) {
		t.Errorf("an empty index holds %+v", v.Integrity())
	}
}

const head1 = `{"schema":1,"repo":"r","rev":{"commit":"C1"},"producers":{},"records":%d}` + "\n"

func fromBytes(t *testing.T, text string) graphview.View {
	t.Helper()
	v, err := graphview.OpenVerifiedBytes([]byte(text), "")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSchema1RecordsWithNoRevAreHeld(t *testing.T) {
	v := fromBytes(t, fmt.Sprintf(head1, 5)+
		`{"Node":{"ID":"file:a","Kind":"file"}}`+"\n"+
		`{"Node":{"ID":"file:b","Kind":"file","Status":"unresolved","Rev":{"Kind":"","Commit":"","Seq":0}}}`+"\n"+
		`{"node":{"id":"file:c","kind":"file","rev":{"kind":"commit","commit":"C1"}}}`+"\n"+
		`{"Edge":{"Src":"file:a","Pred":"imports","Dst":"file:b"}}`+"\n"+
		`{"Edge":{"Src":"file:a","Pred":"imports","Dst":"file:c","Rev":{"Kind":"commit","Commit":"C1"}}}`+"\n")
	if n, e := nodesOf(v), edgesOf(v); len(n) != 3 || len(e) != 2 || v.Integrity() != (graphview.Integrity{RecordsNamed: 5, RecordsHeld: 5}) {
		t.Fatalf("nodes %+v, edges %+v, integrity %+v", n, e, v.Integrity())
	}
	a, _ := v.Node("file:a")
	b, _ := v.Node("file:b")
	if a.Status != graphview.Asserted || b.Status != graphview.Unresolved {
		t.Errorf("statuses %q and %q", a.Status, b.Status)
	}

	// Records naming a different explicit non-empty commit neither overwrite nor retract C1's view.
	vOther := fromBytes(t, fmt.Sprintf(head1, 6)+
		`{"Node":{"ID":"file:a","Kind":"file","Rev":{"Kind":"commit","Commit":"C1"}}}`+"\n"+
		`{"Node":{"ID":"file:a","Kind":"wrong","Rev":{"Kind":"commit","Commit":"C0"}}}`+"\n"+
		`{"Node":{"ID":"file:a","Status":"retracted","Rev":{"Kind":"commit","Commit":"C0"}}}`+"\n"+
		`{"Edge":{"Src":"file:a","Pred":"imports","Dst":"file:b"}}`+"\n"+
		`{"Edge":{"Src":"file:a","Pred":"imports","Dst":"file:b","Status":"retracted","Rev":{"Kind":"commit","Commit":"C0"}}}`+"\n"+
		`{"Edge":{"Src":"file:a","Pred":"calls","Dst":"file:b","Rev":{"Kind":"commit","Commit":"C0"}}}`+"\n")
	na, ok := vOther.Node("file:a")
	if !ok || na.Kind != "file" || len(edgesOf(vOther)) != 1 || vOther.Integrity() != (graphview.Integrity{RecordsNamed: 6, RecordsHeld: 6}) {
		t.Errorf("foreign-commit records leaked into C1 view: node=%+v (%v) edges=%+v integ=%+v", na, ok, edgesOf(vOther), vOther.Integrity())
	}
}

func TestSchema1LatestRecordOfAKeyStands(t *testing.T) {
	v := fromBytes(t, fmt.Sprintf(head1, 10)+
		`{"Node":{"ID":"a","Kind":"old"}}{"Node":{"ID":"a","Kind":"new"}}`+
		`{"Node":{"ID":"b","Kind":"k"}}{"Node":{"ID":"b","Status":"retracted"}}`+
		`{"Node":{"ID":"a","Kind":"edited","Rev":{"Kind":"overlay","Commit":"C1","Seq":3}}}`+
		`{"Node":{"ID":"a","Status":"retracted","Rev":{"Kind":"overlay","Commit":"C1","Seq":4}}}`+
		`{"Edge":{"Src":"a","Pred":"calls","Dst":"b","Tier":"inferred"}}{"Edge":{"Src":"a","Pred":"calls","Dst":"b","Tier":"proven"}}`+
		`{"Edge":{"Src":"a","Pred":"reads","Dst":"b","Status":"retracted"}}`+
		`{"Edge":{"Src":"a","Pred":"writes","Dst":"b","Rev":{"Kind":"overlay"}}}`)
	n, e := nodesOf(v), edgesOf(v)
	if len(n) != 1 || n[0].Kind != "new" || len(e) != 1 || e[0].Tier != graphview.Proven || len(v.Out("a")) != 1 || len(v.In("b")) != 1 {
		t.Errorf("nodes %+v, edges %+v", n, e)
	}
	if got := v.Integrity(); got != (graphview.Integrity{RecordsNamed: 10, RecordsHeld: 10}) {
		t.Errorf("integrity %+v: every record written counts, shown or not", got)
	}
}

func TestSchema1IntegrityTellsACutIndex(t *testing.T) {
	path := save(t)
	whole := read(t, path)
	lines := bytes.SplitAfter(whole, []byte("\n"))
	last := len(lines) - 2 // past the last newline is an empty piece
	cut := bytes.Join(lines[:last], nil)
	for name, c := range map[string]struct {
		text []byte
		held int
	}{
		"whole":                         {whole, 8},
		"an empty object after":         {append(slices.Clone(whole), "{}\n"...), 8},
		"cut short":                     {cut, 7},
		"cut short, an object for each": {append(slices.Clone(cut), "{}\n"...), 7},
		"the header alone":              {lines[0], 0},
	} {
		// The graph.ridx beside it is whole and is the one the header names.
		write(t, path, c.text)
		if got := open(t, path).Integrity(); got != (graphview.Integrity{RecordsNamed: 8, RecordsHeld: c.held}) {
			t.Errorf("%s: %+v, want %d held of 8", name, got, c.held)
		}
	}
	write(t, path, whole[:len(whole)-5])
	refused(t, "a record cut in two", path, "record 8")
}

func TestOtherSchemasAndHeaders(t *testing.T) {
	for text, want := range map[string]string{
		`{"schema":3}`: "schema 3", `{}`: "schema 0", ``: "first line", `[]`: "first line", `{"schema":"1"}`: "first line",
	} {
		if v, err := graphview.OpenVerifiedBytes([]byte(text), ""); err == nil || v != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, %v; want an error holding %q", text, v, err, want)
		}
	}
}

func TestSchema2Pointer(t *testing.T) {
	ridx, digest := ridxOf(t, sample(), header)
	path := put(t, sample(), header, ridx, digest)
	line, beside := read(t, path), graphview.RidxBeside(path)
	for name, c := range map[string]struct{ text, path, want string }{
		"no path":          {string(line), "", "needs the path"},
		"no such file":     {string(line), beside + ".none", "no such file"},
		"a record after":   {string(line) + `{"Node":{"ID":"a"}}`, beside, "more than its header"},
		"a word after":     {string(line) + "x", beside, "more than its header"},
		"no digest":        {strings.Replace(string(line), digest, "", 1), beside, "lowercase hex"},
		"a short digest":   {strings.Replace(string(line), digest, digest[1:], 1), beside, "lowercase hex"},
		"in capitals":      {strings.Replace(string(line), digest, strings.Repeat("A", 64), 1), beside, "lowercase hex"},
		"another's digest": {strings.Replace(string(line), digest, strings.Repeat("a", 64), 1), beside, "digest mismatch"},
	} {
		if v, err := graphview.OpenVerifiedBytes([]byte(c.text), c.path); err == nil || v != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, %v; want an error holding %q", name, v, err, c.want)
		}
	}
	if _, err := graphview.OpenVerifiedBytes(append(line, " \r\n\n"...), beside); err != nil {
		t.Errorf("blank space after the header: %v", err)
	}
	// The header's count is held to the records there are.
	short := strings.Replace(string(line), `"records":8`, `"records":9`, 1)
	if v, err := graphview.OpenVerifiedBytes([]byte(short), beside); err != nil || v.Integrity() != (graphview.Integrity{RecordsNamed: 9, RecordsHeld: 8}) {
		t.Errorf("a header naming 9: %v, %v", v, err)
	}
}

func TestSchema2Tampered(t *testing.T) {
	good, digest := ridxOf(t, sample(), header)
	try := func(name, want string, edit func(b []byte) []byte) {
		t.Helper()
		refused(t, name, put(t, sample(), header, edit(slices.Clone(good)), digest), want)
	}
	flip := func(at int) func([]byte) []byte {
		return func(b []byte) []byte { b[at] ^= 1; return b }
	}
	try("magic", "corrupt", flip(0))
	try("version", "version", flip(6))
	try("a byte cut off", "corrupt", func(b []byte) []byte { return b[:len(b)-1] })
	try("a byte put on", "corrupt", func(b []byte) []byte { return append(b, 0) })
	try("the fixed header alone", "corrupt", func(b []byte) []byte { return b[:graphview.RidxHeaderSize] })
	try("nothing", "corrupt", func([]byte) []byte { return nil })
	try("a bit past the header", "digest mismatch", flip(graphview.RidxHeaderSize))
	try("the last bit", "digest mismatch", flip(len(good)-1))
	try("the digest in the header", "digest mismatch", flip(24))
	// These counts are in the fixed header, which no digest covers.
	try("one node more", "corrupt", flip(8))
	try("one edge less", "corrupt", flip(12))
	try("a table past the end", "corrupt", func(b []byte) []byte { b[63] = 0xFF; return b })

	other := header
	other.Rev.Commit = "C2"
	s := graph.NewStore()
	s.AssertNode(graph.Node{ID: "a", Rev: graph.RevCommit("C2")})
	ridx, sum := ridxOf(t, s, other)
	refused(t, "another commit's file", put(t, s, header, ridx, sum), "another repository or commit")
	other = header
	other.Repo = "git.example.com/acme/other"
	ridx, sum = ridxOf(t, sample(), other)
	refused(t, "another repository's file", put(t, sample(), header, ridx, sum), "another repository or commit")
}

// TestSchema2BoundsHoldUnderAMatchingDigest writes every 32-bit word of the
// payload over in turn and names the result by its own digest. Whoever can write
// both files can do so, and the reader must refuse such a file or answer from
// it, never panic.
func TestSchema2BoundsHoldUnderAMatchingDigest(t *testing.T) {
	good, _ := ridxOf(t, sample(), header)
	h := header
	path := filepath.Join(t.TempDir(), "graph.ridx")
	refusals := 0
	for at := graphview.RidxHeaderSize; at+4 <= len(good); at += 4 {
		for _, x := range []uint32{0, 1, 7, 1 << 27, ^uint32(0)} {
			b := slices.Clone(good)
			binary.LittleEndian.PutUint32(b[at:], x)
			sum := sha256.Sum256(b[graphview.RidxHeaderSize:])
			copy(b[24:56], sum[:])
			h.Ridx = hex.EncodeToString(sum[:])
			var line bytes.Buffer
			if err := graph.SavePointer(&line, sample(), h); err != nil {
				t.Fatal(err)
			}
			write(t, path, b)
			v, err := graphview.OpenVerifiedBytes(line.Bytes(), path)
			if err != nil {
				refusals++
				continue
			}
			for _, n := range nodesOf(v) {
				v.Node(n.ID)
				v.Out(n.ID)
				v.In(n.ID)
			}
			edgesOf(v)
		}
	}
	if refusals < 100 {
		t.Errorf("%d of the files were refused, so this reached few of the bounds", refusals)
	}
}

func TestSchema2EachSectionIsNeededOnce(t *testing.T) {
	good, _ := ridxOf(t, sample(), header)
	table := binary.LittleEndian.Uint64(good[56:])
	for i := range int(graphview.SecHeader) {
		b := slices.Clone(good)
		entry := b[int(table)+i*graphview.RidxSecEntrySize:]
		// The next section's kind in this one's place: one is missing, one twice.
		binary.LittleEndian.PutUint32(entry, binary.LittleEndian.Uint32(entry)%graphview.SecHeader+1)
		sum := sha256.Sum256(b[graphview.RidxHeaderSize:])
		copy(b[24:56], sum[:])
		refused(t, fmt.Sprintf("section %d", i+1), put(t, sample(), header, b, hex.EncodeToString(sum[:])), "corrupt")
	}
}

func TestLinksAndOversizedFilesAreRefused(t *testing.T) {
	ridx, digest := ridxOf(t, sample(), header)
	for _, i := range []int{0, 1} {
		path := put(t, sample(), header, ridx, digest)
		file := graphview.CompanionPaths(path)[i]
		if err := os.Rename(file, file+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file+".real", file); err != nil {
			t.Fatal(err)
		}
		if _, err := graphview.OpenVerifiedFile(path); !errors.Is(err, regfile.ErrNotRegular) {
			t.Errorf("%s is a link: %v", filepath.Base(file), err)
		}
		if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
			t.Fatal(err)
		}
		if _, err := graphview.OpenVerifiedFile(path); !errors.Is(err, regfile.ErrNotRegular) {
			t.Errorf("%s is a directory: %v", filepath.Base(file), err)
		}
		// Over the cap by a byte, with no block of it written.
		limit := []int64{graphview.MaxGraphFileBytes, graphview.MaxRidxFileBytes}[i]
		if err := errors.Join(os.Remove(file), os.Rename(file+".real", file), os.Truncate(file, limit+1)); err != nil {
			t.Fatal(err)
		}
		if _, err := graphview.OpenVerifiedFile(path); !errors.Is(err, regfile.ErrOverCap) {
			t.Errorf("%s is over its cap: %v", filepath.Base(file), err)
		}
	}
	if _, err := graphview.OpenVerifiedFile(filepath.Join(t.TempDir(), "graph.jsonl")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no index: %v, want fs.ErrNotExist for a caller to tell it by", err)
	}
}

// TestALaterWriteDoesNotReachAnOpenView writes over both files in place once
// the view is open, as a process an untrusted test left behind could.
func TestALaterWriteDoesNotReachAnOpenView(t *testing.T) {
	ridx, digest := ridxOf(t, sample(), header)
	path := put(t, sample(), header, ridx, digest)
	v := open(t, path)
	for _, p := range graphview.CompanionPaths(path) {
		write(t, p, bytes.Repeat([]byte{0xFF}, len(read(t, p))))
	}
	checkSample(t, v)
}

// TestSchema2IterationCopiesNoText: over edges with no attributes nothing is
// allocated for each one, also past the node count at which internal/graph's
// reader stops holding the ids (RidxMaxIDCacheCount).
func TestSchema2IterationCopiesNoText(t *testing.T) {
	const count = int(graphview.RidxMaxIDCacheCount) + 100
	s, rev := graph.NewStore(), graph.RevCommit(commit)
	for i := range count {
		s.AssertEdge(graph.Edge{Src: graph.ID(fmt.Sprintf("sym:%d", i)), Pred: graph.Calls, Dst: "sym:0", Rev: rev})
	}
	ridx, digest := ridxOf(t, s, header)
	v := open(t, put(t, s, header, ridx, digest))
	seen := 0
	if n := testing.AllocsPerRun(1, func() { v.ForEachEdge(func(graphview.Edge) { seen++ }) }); n > 2 || seen != 2*count {
		t.Errorf("%v allocations over %d edges (%d seen in two runs)", n, count, seen)
	}
	if in := v.In("sym:0"); len(in) != count || len(v.Out("sym:65600")) != 1 {
		t.Errorf("%d edges into sym:0, want %d", len(in), count)
	}
}

func TestIDsAndPaths(t *testing.T) {
	for _, id := range []string{"g:r#file:a", "g:r#a#b", "g:#a", "g:r#", "g:r", "g:", "file:a", ""} {
		repo, local, foreign := graphview.SplitGlobal(graphview.ID(id))
		r, l, ok := graph.SplitGlobal(graph.ID(id))
		if repo != r || string(local) != string(l) || foreign != ok {
			t.Errorf("SplitGlobal(%q) = %q, %q, %v; internal/graph says %q, %q, %v", id, repo, local, foreign, r, l, ok)
		}
	}
	if got := graphview.FileID("a/b.x"); string(got) != string(graph.FileID("a/b.x")) {
		t.Errorf("FileID = %q", got)
	}
	path := filepath.Join("x", ".rashomon", "graph.jsonl")
	want := filepath.Join("x", ".rashomon", "graph.ridx")
	if got := graphview.RidxBeside(path); got != want {
		t.Errorf("RidxBeside = %q", got)
	}
	if got := graphview.CompanionPaths(path); !slices.Equal(got, []string{path, want}) {
		t.Errorf("CompanionPaths = %q", got)
	}
}

// TestWordsAreInternalGraphs pins the words internal/graph still spells for
// itself. Inherits and Implements are not in its vocabulary yet.
func TestWordsAreInternalGraphs(t *testing.T) {
	if graphview.IgnoreLines != graph.IgnoreLines {
		t.Errorf("IgnoreLines is %q, and internal/graph writes %q", graphview.IgnoreLines, graph.IgnoreLines)
	}
	for _, p := range []graphview.Pred{graphview.Contains, graphview.Declares, graphview.Imports, graphview.Calls, graphview.MayCall,
		graphview.References, graphview.Reads, graphview.Writes, graphview.Exposes, graphview.Consumes, graphview.Publishes,
		graphview.Subscribes, graphview.Migrates, graphview.Crosses, graphview.ResolvesTo} {
		if !graph.IsPredicate(graph.Pred(p)) {
			t.Errorf("%q is no predicate of internal/graph", p)
		}
	}
	for _, w := range [][2]string{
		{string(graphview.Proven), string(graph.Proven)},
		{string(graphview.Algorithmic), string(graph.Algorithmic)},
		{string(graphview.Declared), string(graph.Declared)},
		{string(graphview.Observed), string(graph.Observed)},
		{string(graphview.Inferred), string(graph.Inferred)},
		{string(graphview.Asserted), string(graph.Asserted)},
		{string(graphview.Retracted), string(graph.Retracted)},
		{string(graphview.Unresolved), string(graph.Unresolved)},
		{string(graphview.NeedsRevalidation), string(graph.NeedsRevalidation)},
	} {
		if w[0] != w[1] {
			t.Errorf("%q here is %q in internal/graph", w[0], w[1])
		}
	}
}

// TestThePublicPackagesAreLeaves: a program that links one links no other
// package of this module than those named here, and nothing that starts a
// process or opens a socket.
func TestThePublicPackagesAreLeaves(t *testing.T) {
	const module = "github.com/altrace-ai/rashomon/v2/"
	for pkg, own := range map[string][]string{"graphview": {"internal/regfile", "pkg/graphview"}, "receipt": {"pkg/receipt"}} {
		out, err := exec.Command("go", "list", "-deps", module+"pkg/"+pkg).Output()
		if err != nil {
			t.Fatal(err)
		}
		deps := strings.Fields(string(out))
		if !slices.Contains(deps, "encoding/json") {
			t.Fatalf("%s: go list named %q", pkg, deps)
		}
		for _, d := range deps {
			rel, ours := strings.CutPrefix(d, module)
			if ours && !slices.Contains(own, rel) || d == "os/exec" || d == "net" {
				t.Errorf("pkg/%s links %s", pkg, d)
			}
		}
	}
}
