// Package guardrails holds what rashomon knows of each ecosystem's tools that
// a guardrail reads: which generator wrote a file and from what source
// (generated.go), which commands destroy a database or live infrastructure or
// grant an approval, which files only a package manager writes, and which
// lines switch a module boundary off (shield_rules.go, shield_state.go).
//
// It is pure. It opens no file: a caller hands it a reader. Every word that
// names a language or its tools stays here, under internal/graph/lang
// (LANG-0), and package lang exposes the neutral half (guardrails_bridge.go).
// Nothing is built at init (RES-2): the tables are static data and switches.
package guardrails

import (
	"bytes"
	"path"
	"strings"
)

const (
	// MaxGeneratedHead is how much of a file's start is read for a header.
	MaxGeneratedHead = 4 << 10
	// maxClimb bounds the directories searched above a file, itself included.
	maxClimb = 8
	// maxProbes bounds the reads one question makes, whatever it searches for.
	maxProbes = 64
	// maxSourcePath is the longest source path a caller is given.
	maxSourcePath = 160
)

// GeneratedSource is the generator that wrote the file relPath, the source a
// change belongs in, and the command that writes the file again. head is the
// file's first bytes (MaxGeneratedHead of them are read), root the project's
// directory, which relPath may start with, and readFile reads a file by its
// slash path under root, false for one that is missing or refused.
//
// ok is false where no generator is known or its source is not established: a
// header alone says that a tool wrote the file, never which file to edit. A
// name the project's own text supplies is returned only as a plain relative
// path (safePath), and regenHint is made of this package's words and such
// paths alone, since both can reach a model. regenHint is "" where only
// .gitattributes says the file is generated, which names no tool.
func GeneratedSource(head []byte, root, relPath string, readFile func(string) ([]byte, bool)) (tool, source, regenHint string, ok bool) {
	rel, ok := relativeTo(root, relPath)
	if !ok || readFile == nil {
		return "", "", "", false
	}
	p := &project{rel: rel, dir: path.Dir(rel), read: readFile}
	o, ok := p.origin(string(head[:min(len(head), MaxGeneratedHead)]))
	if !ok {
		return "", "", "", false
	}
	if o.source, ok = safePath(o.source); !ok || o.source == rel {
		return "", "", "", false
	}
	return o.tool, o.source, o.regen, true
}

// origin is where a generated file came from.
type origin struct{ tool, source, regen string }

// project is the tree one question is asked of.
type project struct {
	rel, dir string
	read     func(string) ([]byte, bool)
	probes   int
}

// origin asks the file's own path, then its header, then what the project's
// configuration says of it.
func (p *project) origin(head string) (origin, bool) {
	if o, ok := p.buildOutput(); ok {
		return o, true
	}
	if o, ok := p.fromHeader(head); ok {
		return o, true
	}
	if o, ok := p.bazelBuild(head); ok {
		return o, true
	}
	if o, ok := p.graphqlOutput(); ok {
		return o, true
	}
	return p.attributed()
}

// relativeTo is relPath as a clean slash path under root, false for one that
// leaves it.
func relativeTo(root, relPath string) (string, bool) {
	rel := strings.ReplaceAll(relPath, `\`, "/")
	if path.IsAbs(rel) {
		under, ok := strings.CutPrefix(rel, strings.TrimSuffix(strings.ReplaceAll(root, `\`, "/"), "/")+"/")
		if !ok || root == "" {
			return "", false
		}
		rel = under
	}
	return safePath(rel)
}

// safePath is s cleaned, false for anything but a relative path that stays
// inside its root, in the characters a source path is written with. It is the
// gate on every name a repository's text supplies.
func safePath(s string) (string, bool) {
	if s == "" || len(s) > maxSourcePath || path.IsAbs(s) || s[0] == '-' {
		return "", false // a leading "-" would read as an option in a command
	}
	for i := 0; i < len(s); i++ {
		if !pathByte(s[i]) {
			return "", false
		}
	}
	s = path.Clean(s)
	if s == "." || s == ".." || strings.HasPrefix(s, "../") {
		return "", false
	}
	return s, true
}

func pathByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-/+@", c) >= 0
}

// at is name in the directory dir.
func at(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

// load reads rel, within the question's bound.
func (p *project) load(rel string) ([]byte, bool) {
	if p.probes >= maxProbes {
		return nil, false
	}
	p.probes++
	return p.read(rel)
}

func (p *project) has(rel string) bool {
	_, ok := p.load(rel)
	return ok
}

// nearest is the first of names in the file's own directory, else in the
// nearest one above it, up to the root.
func (p *project) nearest(names ...string) (string, []byte, bool) {
	dir := p.dir
	for range maxClimb {
		for _, n := range names {
			if b, ok := p.load(at(dir, n)); ok {
				return at(dir, n), b, true
			}
		}
		if dir == "." {
			break
		}
		dir = path.Dir(dir)
	}
	return "", nil, false
}

// locate is stated, a source as a header names it, where the project has it: a
// generator writes a path relative to its own root, which is seldom the
// repository's. A path found nowhere is given as stated.
func (p *project) locate(stated string) string {
	base := path.Base(stated)
	if sib := at(p.dir, base); p.has(sib) {
		return sib
	}
	if p.has(stated) {
		return stated
	}
	if found, _, ok := p.nearest(stated, "proto/"+stated); ok {
		return found
	}
	return stated
}

// commentText is the text of a comment line past its opening, false for a
// line that opens with none.
func commentText(line string) (string, bool) {
	line = strings.TrimSpace(line)
	rest := strings.TrimLeft(line, `/#*-;<!"`)
	return strings.TrimSpace(rest), len(rest) < len(line)
}

// headerKind is which generator a header names.
type headerKind uint8

const (
	noHeader headerKind = iota
	protocHeader
	sqlcHeader
	oapiHeader
	openapiHeader
	prismaHeader
	mockgenHeader
	entHeader
	pipHeader
	uvHeader
	prostHeader
)

// headerOf is the generator the comment text s names. Each phrase is the
// generator's own, and those a sentence could hold must open the comment.
func headerOf(s string) headerKind {
	switch {
	case strings.HasPrefix(s, "Code generated by protoc-gen-"),
		strings.HasPrefix(s, "Generated by the protocol buffer compiler"),
		strings.HasPrefix(s, "@generated by protoc-gen-"),
		strings.HasPrefix(s, "@generated by protobuf-ts"):
		return protocHeader
	case strings.HasPrefix(s, "Code generated by sqlc"):
		return sqlcHeader
	case strings.HasPrefix(s, "Code generated by ") && strings.Contains(s, "oapi-codegen"):
		return oapiHeader
	case strings.Contains(s, "auto generated by OpenAPI Generator"), strings.Contains(s, "auto-generated by OpenAPI Generator"),
		strings.HasPrefix(s, "Generated by OpenAPI Generator"), strings.HasPrefix(s, "Generated by: https://openapi-generator.tech"):
		return openapiHeader
	case strings.Contains(s, "This is code generated by Prisma"), strings.HasPrefix(s, "generated by Prisma"):
		return prismaHeader
	case strings.HasPrefix(s, "Code generated by MockGen"):
		return mockgenHeader
	case strings.HasPrefix(s, "Code generated by ent,"), strings.HasPrefix(s, "Code generated by entc,"):
		return entHeader
	case strings.HasPrefix(s, "This file is autogenerated by pip-compile"):
		return pipHeader
	case strings.HasPrefix(s, "This file was autogenerated by uv"):
		return uvHeader
	case strings.HasPrefix(s, "This file is @generated by prost-build"):
		return prostHeader
	}
	return noHeader
}

// fromHeader is the origin a generator's own header states.
func (p *project) fromHeader(head string) (origin, bool) {
	if !strings.Contains(head, "enerated") {
		return origin{}, false
	}
	kind := noHeader
	for line := range strings.Lines(head) {
		s, comment := commentText(line)
		// The Python templates open a docstring on a line of its own.
		if !comment && !strings.HasPrefix(s, "Generated by OpenAPI Generator") {
			continue
		}
		if kind = headerOf(s); kind != noHeader {
			break
		}
	}
	switch kind {
	case protocHeader:
		return p.protoc(head)
	case sqlcHeader:
		return p.sqlc(head)
	case oapiHeader:
		return p.openapi("oapi-codegen", "oapi-codegen")
	case openapiHeader:
		return p.openapi("openapi-generator", "openapi-generator generate")
	case prismaHeader:
		src, _, ok := p.nearest("prisma/schema.prisma", "schema.prisma")
		return origin{"Prisma", src, "prisma generate"}, ok
	case mockgenHeader:
		return p.mockgen(head)
	case entHeader:
		return p.ent()
	case pipHeader:
		return p.pinned(head, "pip-compile", "pip-compile ")
	case uvHeader:
		return p.pinned(head, "uv", "uv pip compile ")
	case prostHeader:
		src, _, ok := p.nearest("build.rs")
		return origin{"prost-build", src, "cargo build"}, ok
	}
	return origin{}, false
}

// stated is the path a comment line of head gives after key, "" for none.
func stated(head, key string) string {
	for line := range strings.Lines(head) {
		s, comment := commentText(line)
		if !comment {
			continue
		}
		rest, ok := strings.CutPrefix(s, key)
		if !ok {
			continue
		}
		word, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
		if src, ok := safePath(word); ok {
			return src
		}
	}
	return ""
}

func (p *project) protoc(head string) (origin, bool) {
	o := origin{tool: "protoc", regen: "protoc"}
	config, _, buf := p.nearest("buf.gen.yaml", "buf.gen.yml")
	if buf {
		o.source, o.regen = config, "buf generate"
	}
	src := stated(head, "source:")
	if src == "" {
		src = stated(head, "@generated from file ")
	}
	if strings.HasSuffix(src, ".proto") {
		o.source = p.locate(src)
	}
	return o, o.source != ""
}

func (p *project) sqlc(head string) (origin, bool) {
	o := origin{tool: "sqlc", regen: "sqlc generate"}
	if src := stated(head, "source:"); strings.HasSuffix(src, ".sql") {
		// sqlc writes the query file's name and no directory.
		if o.source = p.locate(src); p.has(o.source) {
			return o, true
		}
	}
	if config, _, ok := p.nearest("sqlc.yaml", "sqlc.yml", "sqlc.json"); ok {
		o.source = config
	}
	return o, o.source != ""
}

func (p *project) openapi(tool, regen string) (origin, bool) {
	src, _, ok := p.nearest("openapi.yaml", "openapi.yml", "openapi.json", "swagger.yaml", "swagger.json", "api/openapi.yaml")
	return origin{tool, src, regen}, ok
}

// mockgen reads the interface's file. In reflect mode the header names a
// package by its import path, which is a directory only under the module's own.
func (p *project) mockgen(head string) (origin, bool) {
	o := origin{tool: "mockgen", source: stated(head, "Source:"), regen: "mockgen"}
	if strings.HasSuffix(o.source, ".go") {
		o.source = p.locate(o.source)
		return o, true
	}
	if mod, ok := p.load("go.mod"); ok && o.source != "" {
		for line := range strings.Lines(string(mod)) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
				if dir, ok := strings.CutPrefix(o.source, strings.Trim(strings.TrimSpace(name), `"`)+"/"); ok {
					o.source = dir
				}
				break
			}
		}
	}
	return o, o.source != ""
}

// ent finds the schema an ent file was made from: ent/user.go, user_query.go
// and user/where.go are all ent/schema/user.go's.
func (p *project) ent() (origin, bool) {
	segs := strings.Split(p.rel, "/")
	for i := len(segs) - 2; i >= 0; i-- {
		dir := strings.Join(segs[:i+1], "/")
		if segs[i] != "ent" && !p.has(at(dir, "generate.go")) {
			continue
		}
		o := origin{tool: "ent", source: dir + "/schema", regen: "go generate ./" + dir}
		name := strings.TrimSuffix(segs[i+1], ".go")
		if entity, _, ok := strings.Cut(name, "_"); ok {
			name = entity
		}
		if file := dir + "/schema/" + name + ".go"; p.has(file) {
			o.source = file
		}
		return o, true
	}
	return origin{}, false
}

// pinned is the requirements a compiled requirements file was resolved from:
// the input its header's command names, else the .in file beside it.
func (p *project) pinned(head, tool, regen string) (origin, bool) {
	for line := range strings.Lines(head) {
		s, comment := commentText(line)
		if !comment || !strings.HasPrefix(s, "pip-compile ") && !strings.HasPrefix(s, "uv pip compile ") {
			continue
		}
		for _, w := range strings.Fields(s) {
			if src, ok := safePath(w); ok && (strings.HasSuffix(src, ".in") || path.Base(src) == "pyproject.toml") {
				src = p.locate(src)
				return origin{tool, src, regen + src}, true
			}
		}
	}
	src := strings.TrimSuffix(p.rel, ".txt") + ".in"
	return origin{tool, src, regen + src}, p.has(src)
}

// buildOutput is a file a build script wrote to its OUT_DIR,
// target/<profile>/build/<crate>-<hash>/out/.
func (p *project) buildOutput() (origin, bool) {
	if !strings.HasSuffix(p.rel, ".rs") {
		return origin{}, false
	}
	segs := strings.Split(p.rel, "/")
	for i, s := range segs {
		if s != "target" {
			continue
		}
		for j := i + 1; j+3 < len(segs); j++ {
			if segs[j] != "build" || segs[j+2] != "out" {
				continue
			}
			dir, crate := strings.Join(segs[:i], "/"), segs[j+1]
			if n := strings.LastIndexByte(crate, '-'); n > 0 {
				crate = crate[:n]
			}
			var candidates []string
			if crate != "" && crate != "." && crate != ".." && !strings.ContainsAny(crate, `/\`) {
				candidates = append(candidates, "crates/"+crate+"/build.rs", crate+"/build.rs")
			}
			candidates = append(candidates, "build.rs")
			for _, src := range candidates {
				if p.has(at(dir, src)) {
					return origin{"build script", at(dir, src), "cargo build"}, true
				}
			}
		}
	}
	return origin{}, false
}

// bazelBuild is a BUILD file in a repository whose root build file runs
// gazelle: gazelle writes its rules from the sources beside it. A file that
// holds a directive of its own is written by hand in part, and is not named.
func (p *project) bazelBuild(head string) (origin, bool) {
	base := path.Base(p.rel)
	if base != "BUILD.bazel" && base != "BUILD" || p.dir == "." || strings.Contains(head, "# gazelle:") {
		return origin{}, false
	}
	for _, name := range [...]string{"BUILD.bazel", "BUILD"} {
		if b, ok := p.load(name); ok {
			return origin{"gazelle", p.dir, "bazel run //:gazelle"},
				bytes.Contains(b, []byte("gazelle(")) || bytes.Contains(b, []byte("# gazelle:"))
		}
	}
	return origin{}, false
}

// graphqlOutput is a file graphql-codegen's configuration lists under
// generates. The generator writes no header, so the configuration is all that
// says so.
func (p *project) graphqlOutput() (origin, bool) {
	switch path.Ext(p.rel) {
	case ".ts", ".tsx", ".graphql":
	default:
		return origin{}, false
	}
	config, body, ok := p.nearest("codegen.ts", "codegen.yml", "codegen.yaml")
	if !ok || config == p.rel {
		return origin{}, false
	}
	_, generates, ok := strings.Cut(string(body), "generates")
	if !ok {
		return origin{}, false
	}
	out := p.rel
	if dir := path.Dir(config); dir != "." {
		out = strings.TrimPrefix(out, dir+"/")
	}
	o := origin{"graphql-codegen", config, "graphql-codegen"}
	if lists(generates, out) {
		return o, true
	}
	// near-operation-file names the directory it reads and writes beside each
	// operation, so there only the generated suffix tells its output apart.
	if strings.Contains(generates, "near-operation-file") && !strings.Contains(path.Base(out), ".generated.") {
		return origin{}, false
	}
	for i := range len(out) {
		if out[i] == '/' && lists(generates, out[:i+1]) {
			return o, true
		}
	}
	return origin{}, false
}

// lists reports name as a whole key or quoted path of text, with or without a
// leading "./".
func lists(text, name string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		before := strings.TrimSuffix(text[:start], "./")
		if before != "" && strings.IndexByte("'\"` \t\n", before[len(before)-1]) >= 0 &&
			end < len(text) && strings.IndexByte("'\"`:", text[end]) >= 0 {
			return true
		}
		from = end
	}
}

// attributed is a file .gitattributes marks linguist-generated. That names no
// tool, so there is no command to give.
func (p *project) attributed() (origin, bool) {
	body, ok := p.load(".gitattributes")
	if !ok || !bytes.Contains(body, []byte("linguist-generated")) {
		return origin{}, false
	}
	marked := false // the last line that matches decides, as git reads it
	for line := range strings.Lines(string(body)) {
		f := strings.Fields(line)
		if len(f) < 2 || f[0][0] == '#' {
			continue
		}
		for _, a := range f[1:] {
			switch a {
			case "linguist-generated", "linguist-generated=true":
				marked = marked || matches(f[0], p.rel)
			case "-linguist-generated", "!linguist-generated", "linguist-generated=false":
				marked = marked && !matches(f[0], p.rel)
			}
		}
	}
	return origin{tool: "a generator", source: ".gitattributes"}, marked
}

// matches reports a .gitattributes pattern over rel: one with no slash is the
// base name's, any other the whole path's, "**" standing for any directories.
func matches(pattern, rel string) bool {
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(rel))
		return ok && err == nil
	}
	pat, segs := strings.Split(strings.TrimPrefix(pattern, "/"), "/"), strings.Split(rel, "/")
	// The usual wildcard walk: on a mismatch the last "**" takes one more.
	i, j, star, mark := 0, 0, -1, 0
	for j < len(segs) {
		if i < len(pat) && pat[i] == "**" {
			star, mark = i, j
			i++
			continue
		}
		if i < len(pat) {
			if ok, err := path.Match(pat[i], segs[j]); ok && err == nil {
				i, j = i+1, j+1
				continue
			}
		}
		if star < 0 {
			return false
		}
		mark++
		i, j = star+1, mark
	}
	for i < len(pat) && pat[i] == "**" && i > 0 && pat[i-1] == "**" {
		i++
	}
	return i == len(pat)
}
