package toolchain

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// The two mismatches that are no newer construct: a loop variable's copy the
// floor still needs, and a file written for the module system its package does
// not use. Kept apart from syntax_mismatch.go so that file stays inside Law
// 10's 500 code lines.

// loopVar is the version of Go whose loops make a variable an iteration.
var loopVar = Version{1, 22, 0, 2}

// loopCopy is a removed `x := x` of a loop's own variable where the floor
// still shares one variable between the iterations.
func (s *scan) loopCopy() (Note, bool) {
	for i, from := range s.ch.From {
		for line := range strings.Lines(from) {
			name, value, ok := strings.Cut(strings.TrimSpace(line), " := ")
			if !ok || name != value || !isName(name) || i < len(s.ch.To) && strings.Contains(s.ch.To[i], name+" := "+name) || !s.loops(name) {
				continue
			}
			floor, ok := s.pinned()
			if !ok || floor.Version.Compare(loopVar) >= 0 {
				return Note{}, false
			}
			return Note{Class: LoopCopy, Runtime: Go.Name(), Construct: "the copy of a loop variable into its iteration",
				Rewrite: "x := x as the first line of the loop body", Since: loopVar.String(),
				Floor: floor.Version.Short().String(), Source: floor.Source}, true
		}
	}
	return Note{}, false
}

func isName(s string) bool {
	for i := range len(s) {
		if !isWord(s[i]) {
			return false
		}
	}
	return s != ""
}

// loops reports whether a for statement of the file declares name and its body
// keeps it past the iteration: in a function literal, or by its address.
func (s *scan) loops(name string) bool {
	for i, l := range s.code {
		head, ok := bytes.CutPrefix(bytes.TrimSpace(l), []byte("for "))
		if !ok {
			continue
		}
		vars, _, ok := bytes.Cut(head, []byte(" := "))
		if !ok {
			continue
		}
		for _, v := range bytes.Split(vars, []byte{','}) {
			if string(bytes.TrimSpace(v)) == name && s.keeps(i, name) {
				return true
			}
		}
	}
	return false
}

// keeps reports whether the body of the loop at line i holds name in a
// function literal or takes its address, and makes no copy of it.
func (s *scan) keeps(i int, name string) bool {
	kept, inFunc := false, false
	for _, l := range s.code[i+1:] {
		if len(bytes.TrimSpace(l)) > 0 && indentOf(l) <= indentOf(s.code[i]) {
			break
		}
		if bytes.Contains(l, []byte(name+" := "+name)) {
			return false
		}
		inFunc = inFunc || bytes.Contains(l, []byte("func("))
		kept = kept || inFunc && bytes.Contains(l, []byte(name)) || bytes.Contains(l, []byte("&"+name))
	}
	return kept
}

// detects is the Node that reads a file's own syntax to choose its module
// system where no package.json says one.
var detects = Version{22, 7, 0, 2}

// modules is an added line of the module system the file is not loaded by.
func (s *scan) modules() (Note, bool) {
	ext := path.Ext(s.ch.Rel)
	if ext == ".jsx" || ext == ".tsx" {
		return Note{}, false
	}
	for i := range moduleRules {
		r := &moduleRules[i]
		re := regexp.MustCompile(r.pattern)
		added, before := false, false
		for n, l := range s.code {
			// TypeScript's `import x = require("x")` is its compiler's to read.
			if !re.Match(l) || s.guarded(n) || r.esm && bytes.HasPrefix(bytes.TrimSpace(l), []byte("import ")) {
				continue
			}
			added, before = added || s.added[n], before || !s.added[n]
		}
		// A file that held the form before the call is loaded by something that
		// reads it.
		if !added || before {
			continue
		}
		if note, ok := s.module(r, ext); ok {
			return note, true
		}
	}
	return Note{}, false
}

// module is r's note where the file is loaded by the system r is not of.
func (s *scan) module(r *moduleRule, ext string) (Note, bool) {
	m := ReadModules(s.t, s.ch.Rel)
	typed := strings.HasSuffix(ext, "ts")
	switch {
	case m.Source == "" || m.Bundled || m.ESM != r.esm:
		return Note{}, false
	case typed && (!r.esm || !strings.HasPrefix(m.Emits, "node") && !strings.HasPrefix(m.Emits, "es")):
		return Note{}, false // the compiler writes the import the file is loaded by
	case r.esm && bytes.Contains(s.v.code, []byte("createRequire")), r.esm && bytes.Contains(s.v.code, []byte("const __dirname")):
		return Note{}, false
	}
	if !m.Stated {
		base := path.Base(s.ch.Rel)
		if strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
			return Note{}, false // a test runner may load it by its own rules
		}
		if floor, ok := s.pinned(); !ok || floor.Version.Compare(detects) >= 0 {
			return Note{}, false
		}
	}
	loaded := "a CommonJS script"
	if m.ESM {
		loaded = "an ES module"
	}
	return Note{Class: Module, Runtime: loaded, Construct: r.construct, Rewrite: r.rewrite, Source: m.Source}, true
}
