// Package wiregraph reads the names a project's files put on the wire, a JSON
// key, a GraphQL field, a proto field, and tells which file on the other end
// still has a name a change took away. It also reads what a repository has
// committed, with no git run (H-17), for what a change is compared with: the
// last commit, and the other work trees of the same repository.
//
// It is made to be right when it speaks: a name is reported where a reader of
// it was found, and never on the change alone, but for the two facts the
// change does prove, a proto field renumbered and a zero value whose encoding
// the json package decides. Every language's words stay here (LANG-0).
package wiregraph

import (
	"bytes"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/domainpack"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
)

// Class is what a Note says of a key.
type Class uint8

// The classes of a Note.
const (
	Renamed Class = iota + 1
	Removed
	Retyped
	// Omitted is a key left out of the message where it is empty, for a reader
	// that declares it always there.
	Omitted
	// ZeroKept and ZeroDropped are a file that moved between the two json
	// packages, whose omitempty differ on 0 and false.
	ZeroKept
	ZeroDropped
	Renumbered
	// ClientSkew is a key the web client reads by its new name and the phone
	// app by its old one.
	ClientSkew
	// InstalledApp is a key the same change moved in the phone app too: the
	// versions already installed still read the old one.
	InstalledApp
)

// Repo is what a change is held against.
type Repo struct {
	// Trees are the checkouts searched for a reader, the one the change landed
	// in first.
	Trees []Tree
	// Beside lazily returns sibling checkouts only when a drift needs witness search.
	Beside func() []Tree
	// Committed is a file of Trees[0] as its last commit has it. nil where the
	// history is not read.
	Committed func(rel string) ([]byte, bool)
}

// drift is one key a change altered: as it was, and as it is, the zero key
// where it is gone.
type drift struct {
	class    Class
	was, now key
	beside   []string // the names its holder had and still has
}

// Concerns reports a file whose change Drift may have something to say of, by
// its name alone.
func Concerns(rel string) bool {
	switch dialectOf(rel) {
	case golang, script, python, jvm, csharp, rust, swift, dart, proto, graphql:
		return !domainpack.IsTestOrScript(rel)
	}
	return false
}

// Drift is the first key a landed change took off the wire, or changed there,
// while a file on the other end still has it as it was.
func Drift(r Repo, ch toolchain.Change) (Note, bool) {
	if !Concerns(ch.Rel) || len(ch.Src) == 0 || len(ch.Src) > maxFile || len(r.Trees) == 0 {
		return Note{}, false
	}
	d := dialectOf(ch.Rel)
	if d == golang && !bytes.Contains(ch.Src, []byte(`json:"`)) && !anyHas(ch.From, `json:"`) && !anyHas(ch.To, `json:"`) {
		return Note{}, false
	}
	now := lex(string(ch.Src), d, 1)
	file := shapesOf(d, now, false)
	var ds []drift
	if was, ok := r.before(ch, d, len(file) > 0); ok {
		old := lex(was, d, 1)
		before := shapesOf(d, old, false)
		if n, ok := flipped(old, now, before, file); ok {
			return n, true
		}
		ds = drifts(before, file, file, jsonV2(now) == 2)
	} else if !ch.Whole { // the texts the call replaced, on their own
		ds = drifts(pieces(d, ch.From), pieces(d, ch.To), file, jsonV2(now) == 2)
	}
	return r.witness(ch.Rel, ds)
}

func anyHas(texts []string, sub string) bool {
	for _, s := range texts {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func pieces(d dialect, texts []string) []key {
	var out []key
	for _, s := range texts {
		out = append(out, shapesOf(d, lex(s, d, 1), true)...)
	}
	return out
}

// before is the file as it was: the last commit's where the call wrote the
// file whole, and for a proto, whose numbers bind from the day they ship; else
// the file with the call's own edits undone.
func (r Repo) before(ch toolchain.Change, d dialect, keyed bool) (string, bool) {
	if (ch.Whole && keyed || d == proto) && r.Committed != nil {
		if b, ok := r.Committed(ch.Rel); ok && len(b) <= maxFile {
			return string(b), true
		}
	}
	if ch.Whole || len(ch.From) != len(ch.To) {
		return "", false
	}
	s := string(ch.Src)
	for i := len(ch.To) - 1; i >= 0; i-- {
		if ch.To[i] == "" || strings.Count(s, ch.To[i]) != 1 {
			return "", false // where it went in is not known
		}
		s = strings.Replace(s, ch.To[i], ch.From[i], 1)
	}
	return s, true
}

// holder is what a key belongs to: its type, or the route whose handler sends
// the literal it is in.
func (k key) holder() string { return k.owner + "\x00" + k.route }

// named is the key of ks with k's holder and its name on the wire.
func named(ks []key, k key) (key, bool) {
	for _, o := range ks {
		if o.name == k.name && o.kind == k.kind && o.holder() == k.holder() {
			return o, true
		}
	}
	return key{}, false
}

// drifts is what became of each key of before, file being every key the file
// has now. A name the file still puts on the wire is no drift, and neither is
// a type that is gone whole: it may have moved to another file.
func drifts(before, after, file []key, v2 bool) []drift {
	kept, holders := map[string]bool{}, map[string]bool{}
	for _, k := range file {
		kept[k.name], holders[k.holder()] = true, true
	}
	var out []drift
	for _, b := range before {
		if b.kind == Proto {
			if d, ok := protoDrift(b, after); ok {
				out = append(out, d)
			}
			continue
		}
		d := drift{was: b}
		if a, ok := named(after, b); ok {
			d.now, d.class = a, changed(b, a, v2)
		} else if !kept[b.name] && (b.owner+b.route == "" || holders[b.holder()]) {
			d.now, d.class = successor(b, before, after)
		}
		if d.class == 0 {
			continue
		}
		for _, o := range before {
			if o.holder() == b.holder() && o.name != b.name && kept[o.name] {
				d.beside = append(d.beside, o.name)
			}
		}
		out = append(out, d)
	}
	return out
}

// successor is the key that took b's place: the same field under another
// name, or, where its holder lost as many names as it gained, the one gained
// in the same place.
func successor(b key, before, after []key) (key, Class) {
	for _, a := range after {
		if a.field == b.field && a.kind == b.kind && a.holder() == b.holder() {
			return a, Renamed
		}
	}
	lost, gained := unmatched(before, after, b), unmatched(after, before, b)
	if len(lost) == len(gained) {
		for i, l := range lost {
			if a := gained[i]; l.name == b.name && (a.class == "" || b.class == "" || a.class == b.class) {
				return a, Renamed
			}
		}
	}
	return key{}, Removed
}

// unmatched is the keys of ks, of the holder of, that others has under no such
// name.
func unmatched(ks, others []key, of key) []key {
	var out []key
	for _, k := range ks {
		if k.kind == of.kind && k.holder() == of.holder() {
			if _, ok := named(others, k); !ok {
				out = append(out, k)
			}
		}
	}
	return out
}

// changed is how a key that kept its name differs, 0 for not at all.
func changed(b, a key, v2 bool) Class {
	switch {
	case b.kind != JSON:
		return 0
	case b.class != "" && a.class != "" && a.class != b.class:
		return Retyped
	case !b.omit && !b.optional && omits(a, v2):
		return Omitted
	}
	return 0
}

// omits reports a key an empty value leaves out. The two json packages agree
// but on numbers and booleans, which the second one's omitempty keeps; of a
// struct neither is asked, since a zero one is not empty to the first.
func omits(k key, v2 bool) bool {
	switch {
	case k.omitZero:
		return true
	case !k.omit:
		return false
	case k.class == clsNumber || k.class == clsBool:
		return !v2
	}
	return k.class == clsString || k.class == clsList
}

func protoDrift(b key, after []key) (drift, bool) {
	for _, a := range after {
		switch {
		case a.owner != b.owner || a.field != b.field:
		case a.num != b.num:
			return drift{class: Renumbered, was: b, now: a}, true
		case protoWire(a.class) != protoWire(b.class):
			return drift{class: Retyped, was: b, now: a}, true
		}
	}
	return drift{}, false
}

// jsonV2 is the json package a file imports: 2 for the second one, 1 for the
// first, 0 for neither or, since then a key's own encoder is not told, both.
func jsonV2(t text) int {
	n := 0
	for i := range t {
		if !t.isStr(i) {
			continue
		}
		switch t[i].s {
		case "encoding/json":
			n |= 1
		case "encoding/json/v2", "github.com/go-json-experiment/json":
			n |= 2
		}
	}
	return n % 3
}

// flipped is a number or a boolean under omitempty in a file that moved from
// one json package to the other: the zero value is written by one and left out
// by the other, with the tag unchanged.
func flipped(old, now text, before, file []key) (Note, bool) {
	from, to := jsonV2(old), jsonV2(now)
	if from == 0 || to == 0 || from == to {
		return Note{}, false
	}
	for _, k := range file {
		if !k.omit || k.omitZero || k.optional || k.class != clsNumber && k.class != clsBool {
			continue
		}
		if b, ok := named(before, k); ok && b.omit && !b.omitZero && b.class == k.class {
			n := Note{Class: ZeroKept, Kind: JSON, Key: k.name, line: k.line}
			if to == 1 {
				n.Class = ZeroDropped
			}
			return n, true
		}
	}
	return Note{}, false
}
