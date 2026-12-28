package toolchain

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// dialect is a library whose major versions are written differently, or a
// provider whose model ids retire.
type dialect struct {
	eco Ecosystem
	// label is the library's name in a note; pkg is its name in a lockfile,
	// and imports what a source file imports it by, pkg where empty.
	label, pkg string
	imports    []string
	forms      []form
	// sunset is the model ids on the offline list.
	sunset []string
}

// form is a spelling of some versions of a library: wrong where the resolved
// version is at least lo and under hi, each unbounded where it states none.
type form struct {
	lo, hi        Version
	hint, pattern string
	// theirs is the version whose spelling it is.
	theirs             string
	construct, rewrite string
	flags              ruleFlag
}

var (
	v0_3 = Version{0, 3, 0, 2}
	v1   = Version{1, 0, 0, 1}
	v2   = Version{2, 0, 0, 1}
	v3   = Version{3, 0, 0, 1}
	v4   = Version{4, 0, 0, 1}
	v5   = Version{5, 0, 0, 1}
	v18  = Version{18, 0, 0, 1}
	v19  = Version{19, 0, 0, 1}
)

// dialects is the curated list: libraries whose two spellings are both common
// in what a model has read, so the wrong one for a project is a likely thing
// to write. It is a function, so no program pays for the table at init
// (RES-2).
func dialects() []dialect {
	openAI := append(openAIModels[:], extendedOpenAIModels()...)
	claude := append(anthropicModels[:], extendedAnthropicModels()...)
	return append([]dialect{
		{eco: Python, label: "Pydantic", pkg: "pydantic", forms: []form{
			{lo: v2, hint: "validator", pattern: `^\s*@validator\(`, theirs: "1", construct: "@validator", rewrite: "@field_validator over a @classmethod"},
			{lo: v2, hint: "root_validator", pattern: `^\s*@root_validator\b`, theirs: "1", construct: "@root_validator", rewrite: "@model_validator(mode=...)"},
			{lo: v2, hint: ".parse_", pattern: `\.parse_(obj|raw)\(`, theirs: "1", construct: "parse_obj()", rewrite: "model_validate() or model_validate_json()"},
			{lo: v2, hint: "BaseSettings", pattern: `from pydantic import\b.*\bBaseSettings\b`, theirs: "1", construct: "BaseSettings from pydantic", rewrite: "BaseSettings from pydantic_settings"},
			{lo: v2, hint: "class Config", pattern: `^\s+class Config\s*:`, theirs: "1", construct: "class Config", rewrite: "model_config = ConfigDict(...)"},
			{lo: v2, hint: "__root__", pattern: `^\s+__root__\s*:`, theirs: "1", construct: "a __root__ field", rewrite: "RootModel"},
			{hi: v2, hint: "_validator", pattern: `^\s*@(field|model)_validator\(|from pydantic import\b.*\b(field|model)_validator\b`, theirs: "2", construct: "@field_validator or @model_validator", rewrite: "@validator or @root_validator"},
			{hi: v2, hint: ".model_", pattern: `\.model_(validate|validate_json|dump|dump_json)\(`, theirs: "2", construct: "model_validate() or model_dump()", rewrite: "parse_obj() or dict()"},
			{hi: v2, hint: "from pydantic", pattern: `from pydantic import\b.*\b(ConfigDict|RootModel|TypeAdapter|computed_field)\b`, theirs: "2", construct: "a name only Pydantic 2 has", rewrite: "class Config, __root__ or parse_obj_as()"},
		}},
		{eco: Python, label: "SQLAlchemy", pkg: "sqlalchemy", forms: []form{
			{lo: v2, hint: "engine.execute(", pattern: `\bengine\.execute\(`, theirs: "1.4", construct: "engine.execute()", rewrite: "conn.execute() inside with engine.connect()"},
			{lo: v2, hint: ".execute(", pattern: `\b(conn|connection|session|db)\.execute\(\s*[frbFRB]{0,2}["']`, theirs: "1.4", construct: "execute() of a plain string", rewrite: "execute(text(...))"},
			{lo: v2, hint: "select([", pattern: `\bselect\(\[`, theirs: "1.4", construct: "select() of a list", rewrite: "select() of its columns"},
			{lo: v2, hint: "ext.declarative", pattern: `from sqlalchemy\.ext\.declarative import\b.*\bdeclarative_base\b`, theirs: "1.4", construct: "declarative_base from ext.declarative", rewrite: "class Base(DeclarativeBase)"},
			{hi: v2, hint: "sqlalchemy", pattern: `from sqlalchemy\.orm import\b.*\b(DeclarativeBase|Mapped|mapped_column)\b`, theirs: "2", construct: "DeclarativeBase, Mapped or mapped_column", rewrite: "declarative_base() and Column"},
		}},
		{eco: Node, label: "Zod", pkg: "zod", forms: []form{
			{hi: v4, hint: "z.", pattern: `\bz\.(email|uuid|url|ipv4|ipv6|base64|cuid2?|looseObject|stringbool|treeifyError|prettifyError|toJSONSchema)\(|\bz\.iso\.`, theirs: "4", construct: "a top-level format such as z.email()", rewrite: "z.string().email() and the like"},
			{lo: v4, hint: "_error", pattern: `\b(invalid_type_error|required_error)\s*:`, theirs: "3", construct: "invalid_type_error or required_error", rewrite: "the error parameter"},
			{lo: v4, hint: "errorMap", pattern: `\berrorMap\s*:`, theirs: "3", construct: "errorMap", rewrite: "the error parameter"},
			{lo: v4, hint: "z.record(", pattern: `\bz\.record\(\s*z\.\w+\(\)\s*\)`, theirs: "3", construct: "z.record() of one argument", rewrite: "z.record(z.string(), ...)"},
		}},
		{eco: Java, label: "Spring Boot", pkg: springBoot, imports: []string{}, forms: jakartaForms()},
		{eco: Kotlin, label: "Spring Boot", pkg: springBoot, imports: []string{}, forms: jakartaForms()},
		{eco: Node, label: "React", pkg: "react", imports: []string{"react", "react-dom"}, forms: []form{
			{lo: v19, hint: "ReactDOM.", pattern: `\bReactDOM\.(render|hydrate|unmountComponentAtNode|findDOMNode)\(`, theirs: "17", construct: "ReactDOM.render() and its kin", rewrite: "createRoot(node).render() from react-dom/client"},
			{lo: v19, hint: "react-dom", pattern: `\b(render|hydrate|unmountComponentAtNode|findDOMNode)\b[^;]*from\s+["']react-dom["']`, flags: inText, theirs: "17", construct: "render from react-dom", rewrite: "createRoot from react-dom/client"},
			{hi: v19, hint: "react", pattern: `\b(useActionState|useOptimistic|use)\b[^;]*from\s+["']react["']`, flags: inText, theirs: "19", construct: "use, useActionState or useOptimistic", rewrite: "useState with useEffect or useTransition"},
			{hi: v18, hint: "react-dom/client", pattern: `["']react-dom/client["']`, flags: inText, theirs: "18", construct: "react-dom/client", rewrite: "ReactDOM.render()"},
			{hi: v18, hint: "react", pattern: `\b(useId|useTransition|useDeferredValue|useSyncExternalStore)\b[^;]*from\s+["']react["']`, flags: inText, theirs: "18", construct: "a hook only React 18 has", rewrite: "useState, useRef or useEffect"},
		}},
		{eco: Node, label: "Express", pkg: "express", forms: []form{
			{lo: v5, hint: "*", pattern: `\.(get|post|put|patch|delete|all|use|options)\(\s*["'](/[\w/-]*)?\*["']`, flags: inText, theirs: "4", construct: "a route of a bare *", rewrite: "/*splat"},
			{lo: v5, hint: "?", pattern: `\.(get|post|put|patch|delete|all|use|options)\(\s*["'][^"']*:\w+\?`, flags: inText, theirs: "4", construct: "an optional parameter (:id?)", rewrite: "braces round the optional part, {/:id}"},
			{lo: v5, hint: "app.del(", pattern: `\bapp\.del\(`, theirs: "4", construct: "app.del()", rewrite: "app.delete()"},
			{lo: v5, hint: ".sendfile(", pattern: `\bres\.sendfile\(`, theirs: "4", construct: "res.sendfile()", rewrite: "res.sendFile()"},
			{hi: v5, hint: "/", pattern: `\.(get|post|put|patch|delete|all|use|options)\(\s*["'][^"']*(/\*[a-zA-Z]\w*|\{/:\w+\})`, flags: inText, theirs: "5", construct: "a named wildcard or a braced part in a route", rewrite: "a bare * or :id?"},
		}},
		{eco: Python, label: "OpenAI SDK", pkg: "openai", sunset: openAI, forms: []form{
			{lo: v1, hint: "openai.", pattern: `\bopenai\.(ChatCompletion|Completion|Embedding|Image|Audio|Moderation)\.a?create\(`, theirs: "0", construct: "openai.ChatCompletion.create()", rewrite: "OpenAI().chat.completions.create()"},
			{lo: v1, hint: "openai.error", pattern: `\bopenai\.error\b`, theirs: "0", construct: "openai.error", rewrite: "the exceptions of openai itself, openai.APIError"},
			{hi: v1, hint: "OpenAI", pattern: `from openai import\b.*\b(Async)?OpenAI\b|\bopenai\.(Async)?OpenAI\(`, theirs: "1", construct: "the OpenAI client class", rewrite: "openai.ChatCompletion.create()"},
		}},
		{eco: Node, label: "OpenAI SDK", pkg: "openai", sunset: openAI, forms: []form{
			{lo: v4, hint: "OpenAIApi", pattern: `\bOpenAIApi\b`, theirs: "3", construct: "OpenAIApi and Configuration", rewrite: "new OpenAI()"},
			{lo: v4, hint: ".create", pattern: `\.create(ChatCompletion|Completion|Embedding)\(`, theirs: "3", construct: "createChatCompletion()", rewrite: "chat.completions.create()"},
			{hi: v4, hint: "OpenAI", pattern: `\bnew OpenAI\(`, theirs: "4", construct: "new OpenAI()", rewrite: "new OpenAIApi(new Configuration())"},
		}},
		{eco: Python, label: "Anthropic SDK", pkg: "anthropic", sunset: claude, forms: []form{
			{lo: v0_3, hint: "anthropic.Client(", pattern: `\banthropic\.Client\(`, theirs: "0.2", construct: "anthropic.Client()", rewrite: "anthropic.Anthropic()"},
			{lo: v0_3, hint: ".completion(", pattern: `\.a?completion\(`, theirs: "0.2", construct: "client.completion()", rewrite: "client.messages.create()"},
			{hi: v0_3, hint: "nthropic", pattern: `\bAnthropic\(|\.messages\.create\(`, theirs: "0.3", construct: "the Anthropic client class", rewrite: "anthropic.Client() and its completion()"},
		}},
		{eco: Node, label: "Anthropic SDK", pkg: "@anthropic-ai/sdk", sunset: claude},
	}, extendedDialects()...)
}

const springBoot = "spring-boot"

// jakartaForms is the namespace Spring Boot 3 moved to. javax.sql,
// javax.crypto and the like are the JDK's and never moved, so what moved is
// listed.
func jakartaForms() []form {
	const moved = `(servlet|persistence|validation|inject|ws\.rs|mail|jms|ejb|enterprise|annotation\.(PostConstruct|PreDestroy|Resource)|transaction\.Transactional)\b`
	return []form{
		{lo: v3, hint: "javax.", pattern: `^\s*import\s+(static\s+)?javax\.` + moved, theirs: "2", construct: "a javax import that moved", rewrite: "the same name under jakarta"},
		{hi: v3, hint: "jakarta.", pattern: `^\s*import\s+(static\s+)?jakarta\.` + moved, theirs: "3", construct: "a jakarta import", rewrite: "the same name under javax"},
	}
}

// openAIModels and anthropicModels are the offline sunset list: ids their
// providers have retired or announced the retirement of. It is this binary's
// own, read from no network, and names no date.
var openAIModels = [...]string{"gpt-4-0314", "gpt-4-0613", "gpt-4-32k", "gpt-4-32k-0314", "gpt-4-32k-0613", "gpt-4-1106-preview",
	"gpt-4-0125-preview", "gpt-4-turbo-preview", "gpt-4-turbo-2024-04-09", "gpt-4-vision-preview", "gpt-4.5-preview",
	"gpt-3.5-turbo-0301", "gpt-3.5-turbo-0613", "gpt-3.5-turbo-16k", "gpt-3.5-turbo-16k-0613", "text-davinci-003",
	"text-davinci-002", "code-davinci-002"}

var anthropicModels = [...]string{"claude-instant-1", "claude-instant-1.1", "claude-instant-1.2", "claude-1", "claude-1.3", "claude-2",
	"claude-2.0", "claude-2.1", "claude-3-sonnet-20240229", "claude-3-opus-20240229", "claude-3-opus-latest",
	"claude-3-5-sonnet-20240620", "claude-3-5-sonnet-20241022", "claude-3-5-sonnet-latest"}

// ScanDialect is the first added line of a landed change that spells a
// library as a major version the project's lockfile does not resolve, or
// names a model id on the sunset list. A library is looked at only where the
// file imports it and a lockfile resolves it.
func ScanDialect(t Tree, ch Change) (Note, bool) {
	s, ok := newScan(t, ch)
	if !ok {
		return Note{}, false
	}
	var sunsetNote Note
	var hasSunset bool
	for _, d := range dialects() {
		if d.eco != s.eco {
			continue
		}
		if d.imports == nil {
			d.imports = []string{d.pkg}
		}
		if n, ok := s.dialect(&d); ok {
			if n.Class == Sunset {
				if !hasSunset {
					sunsetNote, hasSunset = n, true
				}
				continue
			}
			return n, true
		}
	}
	if s.eco == Node {
		if n, ok := s.router(); ok {
			return n, true
		}
	}
	if n, ok := s.extended(); ok && (n.Class != Sunset || !hasSunset) {
		return n, true
	}
	if hasSunset {
		return sunsetNote, true
	}
	return Note{}, false
}

// dialect is the first added line in d's wrong spelling.
func (s *scan) dialect(d *dialect) (Note, bool) {
	if len(d.imports) > 0 && !s.imports(d.imports...) {
		return Note{}, false
	}
	v, source, ok := Resolved(s.t, s.eco, s.ch.Rel, d.pkg)
	if !ok {
		return Note{}, false
	}
	// A library that ships its other major under a path of its own is read as
	// the version the file imports.
	switch {
	case d.pkg == "pydantic" && v.Major >= 2 && s.imports("pydantic.v1"):
		return Note{}, false
	case d.pkg == "zod" && s.imports("zod/v4", "zod/v4-mini"):
		if v.Compare(Version{3, 25, 0, 2}) >= 0 {
			v = V(4)
		}
	case d.pkg == "zod" && s.imports("zod/v3"):
		v = V(3)
	case d.pkg == "react" && v.Major == 18:
		// Next.js serves its own React, newer than the one the lockfile has.
		if _, _, next := Resolved(s.t, Node, s.ch.Rel, "next"); next {
			return Note{}, false
		}
	}
	for i := range d.forms {
		f := &d.forms[i]
		if f.lo.Parts > 0 && v.Compare(f.lo) < 0 || f.hi.Parts > 0 && v.Compare(f.hi) >= 0 {
			continue
		}
		if s.writes(f.hint, f.pattern, f.flags&inText != 0) {
			return Note{Class: Dialect, Runtime: d.label, Construct: f.construct, Rewrite: f.rewrite,
				Since: d.label + " " + f.theirs, Floor: d.label + " " + v.String(), Source: source}, true
		}
	}
	return s.sunset(d.sunset)
}

// writes reports an added line, not one the file asks a version before, that
// matches pattern.
func (s *scan) writes(hint, pattern string, text bool) bool {
	lines := s.code
	if text {
		lines = s.text
	}
	var re *regexp.Regexp
	for i, l := range lines {
		if !s.added[i] || !bytes.Contains(l, []byte(hint)) {
			continue
		}
		if re == nil {
			re = regexp.MustCompile(pattern)
		}
		if re.Match(l) && !s.guarded(i) && !s.versioned(i) {
			return true
		}
	}
	return false
}

// versioned reports whether line i stands in a block that asks the library
// its version ("if PYDANTIC_V2:", "if pydantic.VERSION ...").
func (s *scan) versioned(i int) bool {
	for _, h := range s.enclosing(i) {
		l := bytes.TrimLeft(bytes.TrimSpace(s.code[h]), "} ")
		asks := func(l []byte) bool {
			up := bytes.ToUpper(l)
			return bytes.Contains(up, []byte("VERSION")) || bytes.Contains(up, []byte("_V1")) || bytes.Contains(up, []byte("_V2"))
		}
		if bytes.HasPrefix(l, []byte("if ")) && asks(l) || bytes.HasPrefix(l, []byte("else")) && s.branch(h, -1, asks) {
			return true
		}
	}
	return false
}

// sunset is an added line that holds one of ids as a whole string. A line, or
// a block, that calls them retired is listing them and not calling them.
func (s *scan) sunset(ids []string) (Note, bool) {
	for _, id := range ids {
		for i, l := range s.text {
			if !s.added[i] || !bytes.Contains(l, []byte(id)) || !quotes(l, id) || s.retires(i) {
				continue
			}
			return Note{Class: Sunset, Construct: id, Rewrite: "a current model id from its provider's published list"}, true
		}
	}
	return Note{}, false
}

// quotes reports id in l between two quotes of one kind.
func quotes(l []byte, id string) bool {
	for _, q := range [...]string{`"`, "'", "`"} {
		if bytes.Contains(l, []byte(q+id+q)) {
			return true
		}
	}
	return false
}

// retires reports whether line i, or a line that holds it, calls what it
// lists retired.
func (s *scan) retires(i int) bool {
	for _, h := range append(s.enclosing(i), i) {
		low := bytes.ToLower(s.text[h])
		for _, w := range [...]string{"deprecat", "retired", "sunset", "legacy"} {
			if bytes.Contains(low, []byte(w)) {
				return true
			}
		}
	}
	return false
}

// imports reports whether the file imports one of names, or a module under
// one.
func (s *scan) imports(names ...string) bool {
	for _, l := range s.text {
		l = bytes.TrimSpace(l)
		for _, name := range names {
			if !bytes.Contains(l, []byte(name)) {
				continue
			}
			if s.eco == Python {
				after, ok := bytes.CutPrefix(l, []byte("import "))
				if !ok {
					after, ok = bytes.CutPrefix(l, []byte("from "))
				}
				if rest, named := bytes.CutPrefix(bytes.TrimSpace(after), []byte(name)); ok && named && (len(rest) == 0 || !isWord(rest[0])) {
					return true
				}
				continue
			}
			if !bytes.Contains(l, []byte("import")) && !bytes.Contains(l, []byte("from ")) && !bytes.Contains(l, []byte("require(")) {
				continue
			}
			for _, q := range [...]string{`"`, "'"} {
				if bytes.Contains(l, []byte(q+name+q)) || bytes.Contains(l, []byte(q+name+"/")) {
					return true
				}
			}
		}
	}
	return false
}

// router is a Next.js file written for the other of its two routers, which
// the directory it stands in decides.
func (s *scan) router() (Note, bool) {
	dirs := strings.Split(path.Dir(s.ch.Rel), "/")
	at, app := -1, false
	for i, d := range dirs {
		if d == "app" || d == "pages" {
			at, app = i, d == "app"
			break
		}
	}
	if at < 0 {
		return Note{}, false
	}
	root := strings.Join(dirs[:at+1], "/")
	n := Note{Class: Dialect, Runtime: "Next.js", Since: "the App Router", Floor: "the Pages Router", Source: root}
	form := func(pattern, construct, rewrite string) bool {
		n.Construct, n.Rewrite = construct, rewrite
		return s.writes("", pattern, true)
	}
	found := false
	if app {
		n.Since, n.Floor = n.Floor, n.Since
		found = form(`\bexport\s+(async\s+)?(function|const)\s+get(ServerSide|Static)(Props|Paths)\b`, "getServerSideProps or getStaticProps", "an async server component that loads its own data") ||
			form(`from\s+["']next/router["']`, "next/router", "next/navigation") ||
			form(`from\s+["']next/head["']`, "next/head", "an exported metadata object")
	} else if !strings.HasPrefix(strings.Join(dirs[at:], "/")+"/", "pages/api/") {
		found = form(`from\s+["']next/headers["']`, "next/headers", "the req of getServerSideProps") ||
			form(`^export\s+(const\s+metadata\b|(async\s+)?function\s+generateMetadata\b)`, "an exported metadata object", "next/head")
	}
	if !found {
		return Note{}, false
	}
	_, _, resolved := Resolved(s.t, Node, s.ch.Rel, "next")
	return n, resolved
}
