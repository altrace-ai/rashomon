package treesit

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
)

// A .proto file is read by the one parser there is of it, which package
// wiregraph binds servers and clients by (wiregraph.ParseProtoFile), so what
// the two say of a method agree. It calls nothing: what joins one declaration
// to another is the types it names (refsProto).

// protoFile is what a .proto file says past its declarations.
type protoFile struct {
	imports []wiregraph.ProtoImport
	refs    []wiregraph.ProtoRef
}

// readProto reads a .proto file: a service as a class, its methods as methods,
// and messages, groups and enumerations as types.
func readProto(r *reader) error {
	a := wiregraph.ParseProtoFile("", []byte(r.src))
	r.f.Package = a.Package
	r.f.proto = &protoFile{imports: a.Imports, refs: a.Refs}
	for _, im := range a.Imports {
		r.imports(im.Path, im.Line)
	}
	starts := []int{0} // of each line
	for i := range len(r.src) {
		if r.src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	at := func(line, col int) int { return min(starts[min(line, len(starts))-1]+col, len(r.src)) }
	for _, d := range a.Decls {
		key := d.Kind + " " + d.Qual
		if _, ok := r.at[key]; ok || !plain(d.Name) {
			continue
		}
		r.at[key] = len(r.f.Decls)
		r.f.Decls = append(r.f.Decls, Decl{Kind: d.Kind, Name: d.Name, Qual: d.Qual, Line: d.Line, End: d.EndLine,
			From: at(d.Line, d.Col), To: at(d.EndLine, d.EndCol), body: true})
	}
	return nil
}

// rootsProto is the directories projects keep their .proto files in, from the
// one their build is run in.
var rootsProto = [...]string{"", "proto", "protos", "src/main/protobuf", "src/main/proto"}

// targetsProto is where a .proto import may lie. Its path is from a root the
// build names and no file does: the directory the file's own package starts
// under, those its unit and the others keep such files in, and then each
// directory above the file, the nearest first.
func targetsProto(im Import, at place) [][]string {
	rel, ok := strings.CutSuffix(im.Spec, ".proto")
	if !ok {
		return nil
	}
	var alts []string
	if pkg := strings.ReplaceAll(at.pkg, ".", "/"); pkg != "" {
		if at.dir() == pkg {
			alts = append(alts, path.Join(".", rel))
		} else if root, ok := strings.CutSuffix(at.dir(), "/"+pkg); ok {
			alts = append(alts, path.Join(root, rel))
		}
	}
	for _, u := range append([]string{at.unit}, at.units...) {
		for _, d := range rootsProto {
			alts = append(alts, path.Join(u, d, rel))
		}
	}
	for d, n := at.dir(), 0; n < maxSegments; d, n = path.Dir(d), n+1 {
		alts = append(alts, path.Join(d, rel))
		if d == "." || d == "/" {
			break
		}
	}
	return [][]string{alts}
}

// refsProto writes a reference from each declaration of the files to each type
// it names, by the rule protoc resolves a name by: in the file, in what it
// imports, and in what those import publicly.
func refsProto(w *writer, files []scanned) {
	x := &protoIndex{w: w, files: map[string]scanned{}, types: map[string]map[string]Decl{}}
	for _, s := range files {
		x.files[s.at.stem] = s
		in := map[string]Decl{}
		for _, d := range s.all {
			if d.Kind == "type" {
				in[within(s.at.pkg, d.Qual)] = d
			}
		}
		x.types[s.at.stem] = in
	}
	for _, s := range files {
		x.refs(s)
	}
}

// protoIndex is every .proto file read, by its path less its suffix, and the
// types each declares by their whole names.
type protoIndex struct {
	w     *writer
	files map[string]scanned
	types map[string]map[string]Decl
}

// seen is the files whose declarations s may name, itself first.
func (x *protoIndex) seen(s scanned) []string {
	out := []string{s.at.stem}
	for n := 0; n < len(out); n++ {
		of := x.files[out[n]]
		if of.f.proto == nil {
			continue
		}
		for _, im := range of.f.proto.imports {
			if n > 0 && im.Kind != "public" || len(im.Path) > maxSpecBytes {
				continue
			}
			for _, alts := range x.w.sp.targets(Import{Spec: im.Path}, of.at) {
				if stem, ok := x.w.r.first(x.w.sp, alts); ok && !slices.Contains(out, stem) {
					out = append(out, stem)
				}
			}
		}
	}
	return out
}

func (x *protoIndex) refs(s scanned) {
	if s.f.proto == nil || len(s.f.proto.refs) == 0 {
		return
	}
	files := x.seen(s)
	packages := map[string]bool{} // each package seen, and those around it
	for _, stem := range files {
		for p := x.files[stem].at.pkg; p != "" && !packages[p]; p = outer(p) {
			packages[p] = true
		}
	}
	wrote := map[[2]graph.ID]bool{}
	for _, ref := range s.f.proto.refs {
		stem, d, ok := x.find(files, packages, within(s.at.pkg, ref.Scope), ref.Name)
		if !ok {
			continue
		}
		src := graph.FileID(s.rel)
		if ref.From != "" {
			src = x.w.r.symbol(x.w.sp, s.at, Decl{Kind: ref.Kind, Qual: ref.From})
		}
		to := x.w.r.symbol(x.w.sp, x.files[stem].at, d)
		if key := [2]graph.ID{src, to}; src != to && !wrote[key] {
			wrote[key] = true
			x.w.edge(src, graph.References, to, x.w.conf, map[string]string{"line": strconv.Itoa(ref.Line)})
		}
	}
}

// find is the type name is from the scope, among files. The first part of the
// name is looked for from the innermost scope out, and where it is a message or
// a package the rest is looked for there and nowhere else: so protoc does, and
// a name it would refuse is no reference to another type of that name.
func (x *protoIndex) find(files []string, packages map[string]bool, scope, name string) (string, Decl, bool) {
	whole := func(name string) (string, Decl, bool) {
		for _, stem := range files {
			if d, ok := x.types[stem][name]; ok {
				return stem, d, true
			}
		}
		return "", Decl{}, false
	}
	if rooted, ok := strings.CutPrefix(name, "."); ok {
		return whole(rooted)
	}
	head, _, more := strings.Cut(name, ".")
	for ; ; scope = outer(scope) {
		first := within(scope, head)
		stem, d, ok := whole(first)
		switch {
		case !more && ok:
			return stem, d, true
		case more && (ok || packages[first]):
			return whole(within(scope, name))
		case scope == "":
			return "", Decl{}, false
		}
	}
}
