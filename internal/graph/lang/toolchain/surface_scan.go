package toolchain

import (
	"bytes"
	"path"
	"slices"
	"strings"
)

const (
	// maxSurfaceNotes bounds the notes of one change.
	maxSurfaceNotes = 16
	// maxImportNames bounds the packages one file is said to import.
	maxImportNames = 32
	// maxNotedName is the longest name of a file's own a note repeats, and
	// maxNotedVersion the longest version.
	maxNotedName    = 64
	maxNotedVersion = 32
)

// surfaceKeeper is a Tree that keeps a value as long as it lives itself.
type surfaceKeeper interface {
	Keep(key string, fresh func() any) any
}

// pyVerifiers is the two Python verifiers of one directory.
type pyVerifiers struct {
	dir  string
	sdk  *Boto3Verifier
	mods *PySurfaceVerifier
}

// pyVerifiersAt is the verifiers for dir. They hold the service models and the
// modules they parsed, and one edit is scanned more than once, so a t that
// keeps values has the last directory's ones, and no more than those.
func pyVerifiersAt(t Tree, dir string) *pyVerifiers {
	v := &pyVerifiers{}
	if k, ok := t.(surfaceKeeper); ok {
		if kept, ok := k.Keep("py-surface", func() any { return v }).(*pyVerifiers); ok {
			v = kept
		}
	}
	if v.sdk == nil || v.dir != dir {
		*v = pyVerifiers{dir: dir, sdk: NewBoto3Verifier(t, dir), mods: NewPySurfaceVerifier(t, dir)}
	}
	return v
}

// ScanSurface is what a change asks of an installed package that the package,
// as it is installed beside the file, does not have: a service, an operation or
// a keyword of an SDK's client, a name of a module, or a named import. It reads
// what is installed only where the file imports something that may be, and says
// only what the change wrote. A change that says neither what it put in nor
// that it wrote the file whole is of a file as it stands, as a plan has it, and
// is read whole.
func ScanSurface(t Tree, ch Change) []Note {
	if len(ch.Src) == 0 || len(ch.Src) > MaxSource || Skipped(ch.Rel, ch.Src) {
		return nil
	}
	if !ch.Whole && len(ch.To) == 0 {
		if len(ch.From) > 0 {
			return nil // it only took text out
		}
		ch.Whole = true
	}
	var out []Note
	switch EcosystemOf(ch.Rel) {
	case Python:
		out = pySurfaceNotes(t, ch)
	case Node:
		out = ScanTSSurfaceAll(t, ch)
	}
	return out[:min(len(out), maxSurfaceNotes)]
}

// pySurfaceNotes is the two Python verifiers' findings on the change's lines.
func pySurfaceNotes(t Tree, ch Change) []Note {
	if !bytes.Contains(ch.Src, []byte("import")) || len(ImportNames(ch.Rel, ch.Src)) == 0 {
		return nil
	}
	v := pyVerifiersAt(t, path.Dir(ch.Rel))
	found := slices.Concat(v.sdk.Verify(ch.Rel, ch.Src), v.mods.Verify(ch.Rel, ch.Src))
	if len(found) == 0 {
		return nil
	}
	added := addedLines(ch, bytes.Count(ch.Src, []byte{'\n'})+1)
	var out []Note
	for _, f := range found {
		if f.Line < 1 || f.Line > len(added) || !added[f.Line-1] {
			continue
		}
		n := f.note()
		if n.Source = surfaceSource(t, v.mods.sites(), f.Package); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// surfaceSource is the installed package a finding is held against, as a path
// of the project.
func surfaceSource(t Tree, sites []string, pkg string) string {
	for _, site := range sites {
		for _, name := range [...]string{pkg, pkg + "-stubs"} {
			if len(t.List(site+"/"+name)) > 0 {
				return site + "/" + name
			}
		}
	}
	if len(sites) > 0 {
		return sites[0]
	}
	return ""
}

// note is f as a mismatch with the version installed. Every word of it that is
// the file's or the installed package's own is a plain name or a version: one
// that is long or is neither is not repeated, and a suggestion is left out.
func (f SurfaceFinding) note() Note {
	pkg := f.Package
	if !plainName(pkg) {
		pkg = "the package"
	}
	held := strings.TrimSpace(pkg + " " + publicVersion(f.Version))
	n := Note{Class: Dialect, Runtime: pkg, Since: held, Floor: held, Rewrite: "a name the installed package has"}
	name, of := notedName(f.Name), notedName(strings.TrimSuffix(f.Target, "."+f.Name))
	switch f.Kind {
	case SurfaceUnknownService:
		n.Construct = "the service " + name
	case SurfaceUnknownOp:
		n.Construct = "the operation " + of + "." + name
	case SurfaceUnknownKwarg:
		n.Construct = "the argument " + name + " of " + notedName(f.Target)
	case SurfaceMissingRequired:
		n.Construct, n.Rewrite = notedName(f.Target)+" without "+name, "the call with "+name
	default:
		n.Construct = "the name " + name + " of " + of
	}
	if near := slices.DeleteFunc(slices.Clone(f.Suggestions), func(s string) bool { return !plainName(s) }); len(near) > 0 {
		n.Rewrite = strings.Join(near, ", ")
		n.Construct += " (closest: " + near[0] + ")"
	}
	return n
}

// notedName is s where it is a plain name.
func notedName(s string) string {
	if !plainName(s) {
		return "it names"
	}
	return s
}

// plainName reports a short name in dots or dashes.
func plainName(s string) bool {
	for i := range len(s) {
		if !isWord(s[i]) && s[i] != '.' && s[i] != '-' {
			return false
		}
	}
	return s != "" && len(s) <= maxNotedName
}

// publicVersion is the public part of the version s, as PEP 440 writes one,
// and "" where s is none: numbers in dots, and after them only the words a
// version has for a release that is no plain one. What stands after a "+" is a
// builder's own word and is left out.
func publicVersion(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "+")
	if s == "" || len(s) > maxNotedVersion || !isDigit(s[0]) {
		return ""
	}
	for i := 0; i < len(s); {
		from := i
		for i < len(s) && isDigit(s[i]) {
			i++
		}
		if i > from {
			continue
		}
		for i < len(s) && isWord(s[i]) && !isDigit(s[i]) && s[i] != '_' {
			i++
		}
		switch strings.ToLower(s[from:i]) {
		case "a", "b", "c", "rc", "alpha", "beta", "pre", "preview", "post", "rev", "r", "dev":
		case "": // a separator, between two parts
			if i++; !strings.ContainsRune(".-_!", rune(s[from])) || i == len(s) || !isWord(s[i]) || s[i] == '_' {
				return ""
			}
		default:
			return ""
		}
	}
	return s
}

// ImportNames is the packages the source file rel imports, each once in the
// file's order, by the names ResolvePackage takes. A relative import and a
// module of the runtime's own are none. It reads no other file, and knows only
// the ecosystems whose imports name a package without a build file's help.
func ImportNames(rel string, src []byte) []string {
	if len(src) == 0 || len(src) > MaxSource {
		return nil
	}
	var out []string
	add := func(name string) {
		if name != "" && len(out) < maxImportNames && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	switch EcosystemOf(rel) {
	case Python:
		if !bytes.Contains(src, []byte("import")) {
			return nil
		}
		for _, st := range surfaceStmts(src) {
			for _, im := range surfaceImports(st.toks) {
				if top, _, _ := strings.Cut(im.mod, "."); im.level == 0 && !pyRuntimeModule(top) {
					add(top)
				}
			}
		}
	case Node:
		for _, spec := range nodeSpecs(lex(Node, src)) {
			if !strings.HasPrefix(spec, ".") && !strings.HasPrefix(spec, "node:") {
				if name := nodePackage(spec); name != "" && !nodeBuiltin(name) {
					add(name)
				}
			}
		}
	}
	return out
}

// nodeSpecs is the module each import, export-from and require of a file
// names, in its order. Where the words are found, strings and comments are
// blank, so none is of a quoted one.
func nodeSpecs(v views) (out []string) {
	for i := 0; i < len(v.code); i++ {
		if c := v.code[i]; c != '"' && c != '\'' {
			continue
		}
		n := bytes.IndexByte(v.code[i+1:], v.code[i])
		if n < 0 {
			return out
		}
		before := bytes.TrimRight(v.code[:i], " \t\r\n(")
		for _, word := range [...]string{"from", "import", "require"} {
			head, ok := bytes.CutSuffix(before, []byte(word))
			if ok && (len(head) == 0 || !isWord(head[len(head)-1]) && head[len(head)-1] != '.' && head[len(head)-1] != '$') {
				out = append(out, string(v.text[i+1:i+1+n]))
				break
			}
		}
		i += n + 1
	}
	return out
}

// pyRuntimeModule reports a module Python comes with that a file commonly
// imports: no package's version is asked for on its account. One it does not
// name costs a lookup that finds nothing.
func pyRuntimeModule(name string) bool {
	switch name {
	case "__future__", "abc", "argparse", "array", "ast", "asyncio", "base64", "bisect", "builtins", "calendar", "collections",
		"concurrent", "configparser", "contextlib", "contextvars", "copy", "csv", "ctypes", "dataclasses", "datetime", "decimal",
		"difflib", "email", "enum", "errno", "fcntl", "fnmatch", "fractions", "functools", "gc", "getpass", "glob", "gzip",
		"hashlib", "heapq", "hmac", "html", "http", "importlib", "inspect", "io", "ipaddress", "itertools", "json", "keyword",
		"locale", "logging", "math", "mimetypes", "multiprocessing", "numbers", "operator", "os", "pathlib", "pickle", "pkgutil",
		"platform", "pprint", "queue", "random", "re", "sched", "secrets", "select", "shlex", "shutil", "signal", "smtplib",
		"socket", "sqlite3", "ssl", "stat", "statistics", "string", "struct", "subprocess", "sys", "sysconfig", "tarfile",
		"tempfile", "textwrap", "threading", "time", "timeit", "tomllib", "traceback", "types", "typing", "unicodedata",
		"unittest", "urllib", "uuid", "venv", "warnings", "weakref", "xml", "zipfile", "zlib", "zoneinfo":
		return true
	}
	return false
}
