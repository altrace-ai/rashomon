// Package treesit is the structural reader: TypeScript and JavaScript,
// Python, Rust, Java, PHP, Ruby, C and C++, Scala, Kotlin and Protocol
// Buffers, one file at a time, in process, with no toolchain, no parser generated from a grammar and no
// cgo. It is breadth, not proof: from a file's tokens it reads the
// declarations with the lines they span and the names of their parameters,
// what the file imports, and the routes, requests, events and tables its
// literals name. It reads the calls too, where the names a file binds lead
// to the callee (calls.go), of every one of these languages but Python and
// Protocol Buffers, which calls nothing (proto.go):
// TypeScript and JavaScript, Rust, Java, PHP, Ruby, C and C++, Scala and
// Kotlin. Those of Java, Scala and Kotlin, and their imports, end in one
// another's files too (jvm_peers.go). Python's calls are package pylite's
// to read, as Go's are package gopg's. It infers no type, so every record is
// algorithmic and none is proven; a language with a reader of its own
// (package gopg, package pylite, package scip) is read by that one.
//
// Everything a language differs by is one entry of specs, and nothing
// outside this package names one (LANG-0). A record copies no text of a
// value, a default, a type or a comment: a signature names its parameters
// only, and of a string it keeps a path, a topic or a table's name where
// the string's place says it is one.
package treesit

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// provExtractor and provVersion are the provenance of every record this
// package writes, and the string Producer states. The second version reads
// the calls of TypeScript, JavaScript and Rust (spec.calls), and marks a
// route a test or a benchmark serves or requests (routeScope); the third
// reads those of Java, PHP, Ruby, and C and C++ as well; and the fifth reads
// Scala and Kotlin and ends what Java imports and calls in their files,
// follows the aliases a TypeScript project configures and the files Rust's
// path attributes name, and writes the references to types of a Java file's
// own package; and the sixth joins those with external package imports,
// file-based routes and enterprise contracts; and the seventh reads Protocol
// Buffers, and what the types of TypeScript, Java, Scala and Kotlin inherit and
// implement. An index an older version wrote is without them.
const (
	provExtractor = "treesit"
	provVersion   = "7"
)

// Decl is one declaration: its kind (func, method, class, type, const or
// var), its name, the name with those of what it lies in, the lines from
// the one that names it to its last, its bytes, annotations and modifiers
// included, and its parameters. Min and Max are the arguments a call may
// pass, Max -1 for any number, where Counted: a language that drops or
// fills in an argument is not counted.
type Decl struct {
	Kind, Name, Qual string
	Line, End        int
	From, To         int
	Sig              string
	Min, Max         int
	Counted          bool

	body  bool   // it is defined here, not named for another file to define
	local bool   // file-local storage (static or anonymous namespace in C/C++)
	stem  string // canonical defining module stem when unified across C/C++ headers
}

// Import is what one import names, as the file spells it, and the names it
// takes from it where the language states them apart.
type Import struct {
	Spec  string
	Names []string
	Line  int
}

// Contract is one end of a contract the file holds: a route, with its
// method, an event or a table, by name; the predicate says which end. Base
// is what a request's address starts with, a name or a host. At is its
// byte in the file.
type Contract struct {
	Kind, Method, Name, Base string
	Pred                     graph.Pred
	Line, At                 int
}

// File is what one file says. Package is the package or namespace it
// states, where its language has the file state one.
type File struct {
	Lang      string
	Package   string
	Decls     []Decl
	Imports   []Import
	Contracts []Contract

	supers []SuperRef // what the headers of its types name (supers.go)
	proto  *protoFile // what a .proto file imports and names, nil for any other

	// What Extract joins the calls of a language by, and Scan leaves out:
	// the calls, the names the file takes from other modules and those it
	// gives, and every declaration at every place it is written.
	calls          []Call
	binds, exports []binding
	spans          []Decl
	refs           []typeRef // the types it names where one stands (refsJava)
	mayCalls       []Call    // member calls whose receiver type is unknown (cpp)
	fnRefs         []Call    // names in value position that may name a function (cpp)
}

// ParseError is a file refused: the line it was refused at, and why.
type ParseError struct {
	Line int
	Why  string
}

func (e ParseError) Error() string { return fmt.Sprintf("treesit: line %d: %s", e.Line, e.Why) }

// Resolver is one language's lang.Resolver. Units is the path of every unit
// of the language. Modules reports whether a file of the language has the
// path stem, from the root and less its suffix, and Names maps the name a
// manifest gives its project to the project's unit: an import ends at a
// file Modules finds or a unit Names holds, and one of neither writes
// nothing. Aliases is what the configuration of a unit's project says of where
// an import lies, nil for nothing. Extract makes each of what it is given where
// it is nil; a hook sets all three (ModulesUnder, NamesUnder, AliasesUnder): one
// that sets no Modules gets an overlay that says nothing of imports, and one
// that sets Modules and not the others an overlay that lacks some. PeerUnits
// is the path of every unit of each other language this one's files name types
// of (Peers), by the language, nil where none has a unit: a file of one of
// those is read, and an edge ends at it, only where one of these units holds it.
type Resolver struct {
	Of        string
	Units     []string
	Modules   func(stem string) bool
	Names     map[string]string
	Aliases   func(unit string) *tsPathConfig
	PeerUnits map[string][]string
}

// Langs is the languages this package reads.
func Langs() []string {
	out := make([]string, 0, len(specs))
	for i := range specs {
		out = append(out, specs[i].lang)
	}
	return out
}

// Lang is the language the resolver reads.
func (r Resolver) Lang() string { return r.Of }

// Name is the language's name in a line printed to the person (lang.Named).
func (r Resolver) Name() string {
	if sp := specOf(r.Of); sp != nil {
		return sp.name
	}
	return ""
}

// Producer is the string this version of the reader writes into an index
// header as the producer of its records (lang.Versioned).
func (Resolver) Producer() string { return provExtractor + "/" + provVersion }

// Manifests is the files that mark a project of the language.
func (r Resolver) Manifests() []string {
	return manifestsOf(r.Of)
}

// PeerLangs is the other languages whose files name types or functions of this
// language's units directly.
func (r Resolver) PeerLangs() []string {
	return Peers(r.Of)
}

// Claims is every file whose suffix is the language's, but a build's own
// script, which is no source of the project (gradleScript).
func (r Resolver) Claims(_, rel string) bool {
	sp := specOf(r.Of)
	return sp != nil && sp.suffix(rel) != "" && !gradleScript(rel)
}

// Unit is the id of the unit whose path is rel's longest prefix.
func (r Resolver) Unit(_, rel string) (graph.ID, bool) {
	u, ok := unitOf(r.Units, rel)
	if !ok {
		return "", false
	}
	return graph.UnitID(r.Of, u), true
}

// unitOf is the longest of units that holds rel; "." holds every path.
func unitOf(units []string, rel string) (string, bool) {
	best, found := "", false
	for _, u := range units {
		if (u == "." || rel == u || strings.HasPrefix(rel, u+"/")) && (!found || best == "." || u != "." && len(u) > len(best)) {
			best, found = u, true
		}
	}
	return best, found
}

// OverlayCarried is the predicates Overlay emits: declarations, and imports
// where the resolver can tell which end at a file. An overlay that carried
// imports without that check would retract the index's true ones; so would
// one of a language of the JVM with it, since the index ends some of those
// at what other files declare (jvmImports), which an overlay does not read,
// or one of a Rust file, since where its modules lie an attribute in another
// file of the crate may say (moveRust), which an edit alone does not show.
func (r Resolver) OverlayCarried() graph.Carried {
	if isJVMLang(r.Of) {
		return graph.Carried{graph.Declares}
	}
	if r.Modules == nil {
		return graph.Carried{graph.Declares}
	}
	if r.Of == "rust" {
		return graph.Carried{graph.Declares}
	}
	return graph.Carried{graph.Declares, graph.Imports}
}

// Uses is what the text of a file says of uses: the contracts and tables
// its literals name, and, of a language whose calls are read, the calls
// whose callee its names lead to, and, of one whose headers are (heritageOf),
// what its types inherit and implement, none of them proven. A .proto file's
// imports and the types it names are all it uses, and each is read (refsProto).
// The references written of any other language are to types of a Java file's own
// package and no others, so none is claimed, nor is a call of any other
// language: who uses a symbol there is unknown under this reader alone.
func (r Resolver) Uses() []lang.Uses {
	u := lang.Uses{Extractor: provExtractor, Lang: r.Of, Carried: contractPreds()}
	if sp := specOf(r.Of); sp != nil && sp.calls != nil {
		u.Carried = append(u.Carried, graph.Calls)
	}
	if _, ok := heritageOf(r.Of); ok {
		u.Carried = append(u.Carried, graph.Inherits, graph.Implements)
	}
	if r.Of == "proto" {
		u.Carried = append(u.Carried, graph.Imports, graph.References)
	}
	if sp := specOf(r.Of); sp != nil {
		u.Suffixes = slices.Clone(sp.suffixes)
	}
	return []lang.Uses{u}
}

// contractPreds is the predicates a contract or a table is written under.
func contractPreds() graph.Carried {
	return graph.Carried{graph.Exposes, graph.Consumes, graph.Publishes, graph.Subscribes, graph.Reads, graph.Writes, graph.Migrates}
}

// ModulesUnder is the Modules of a hook under root: a regular file of the
// language at that path. It reads no file, only its mode.
func (r Resolver) ModulesUnder(root string) func(stem string) bool {
	sp := specOf(r.Of)
	return func(stem string) bool {
		if sp == nil {
			return false
		}
		for _, s := range sp.suffixes {
			if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(stem+s))); err == nil && fi.Mode().IsRegular() {
				return true
			}
		}
		return false
	}
}

// maxSourceBytes bounds one file read, a source or a manifest: the 4 MiB cap
// pylite holds a source to. A file over it is refused, not read.
const maxSourceBytes = 4 << 20

// NamesUnder is the Names of the resolver's units under root, read from the
// one manifest that is data and states the name other projects import it
// by. A manifest that cannot be read or states none names nothing.
func (r Resolver) NamesUnder(root string) map[string]string {
	sp := specOf(r.Of)
	if sp == nil || sp.manifests[0] != "package.json" {
		return nil
	}
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer rt.Close() //nolint:errcheck // the root holds only a directory handle
	out := map[string]string{}
	for _, u := range r.Units {
		b, err := rootio.ReadRegular(rt, filepath.FromSlash(path.Join(u, sp.manifests[0])), maxSourceBytes)
		if err != nil {
			continue
		}
		var m struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(b, &m) == nil && m.Name != "" {
			out[m.Name] = u
		}
	}
	return out
}
