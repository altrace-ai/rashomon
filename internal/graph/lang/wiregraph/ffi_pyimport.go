package wiregraph

import (
	"path"
	"strings"
)

// pyTree is the Python files of a repository and the directories they are in.
type pyTree struct {
	files map[string][]byte
	dirs  map[string]bool
}

func newPyTree(files map[string][]byte) *pyTree {
	t := &pyTree{files: files, dirs: map[string]bool{}}
	for p := range files {
		for d := path.Dir(p); d != "." && d != "/" && !t.dirs[d]; d = path.Dir(d) {
			t.dirs[d] = true
		}
	}
	return t
}

// pyLink is one export an import names, the line it is named on and how sure
// the match is.
type pyLink struct {
	exp  PyO3Export
	line int
	conf float64
}

// linksOf is the exports of crates the import im of the file at rel names.
func linksOf(crates []*crate, rel string, im pyImport, py *pyTree) []pyLink {
	var out []pyLink
	in, last := cutLast(im.module)
	for _, m := range nearest(crates, rel, last, in, im.dots, py) {
		if len(im.names) == 0 {
			out = append(out, pyLink{m.c.modules[last], im.line, m.conf})
		}
		for _, n := range im.names {
			out = append(out, m.c.named(last, n, m.conf)...)
		}
	}
	for _, n := range im.names { // from package import module
		if n.s == last {
			continue
		}
		for _, m := range nearest(crates, rel, n.s, im.module, im.dots, py) {
			out = append(out, pyLink{m.c.modules[n.s], n.line, m.conf})
		}
	}
	return out
}

// named is what the name n taken from the module mod is, or, less surely, the
// module itself for a name no export is seen to have: a constant, a submodule,
// or all.
func (c *crate) named(mod string, n tok, conf float64) []pyLink {
	var out []pyLink
	for _, e := range c.exports {
		if e.Module == mod && e.PyName == n.s && (e.Kind == "function" || e.Kind == "class") {
			out = append(out, pyLink{e, n.line, conf})
		}
	}
	if len(out) == 0 {
		out = append(out, pyLink{c.modules[mod], n.line, pyo3WeakConf})
	}
	return out
}

// crateMatch is a crate an import may mean, and how surely.
type crateMatch struct {
	c    *crate
	conf float64
}

// nearest is the crates whose module mod an import from in may mean, those
// that share the most of the importing file's path where there are more than
// one: each package of a repository may have its own _native. Where as many
// are as near it is a guess which is meant. There are none where a Python file
// is the module.
func nearest(crates []*crate, rel, mod, in string, dots int, py *pyTree) []crateMatch {
	var out []crateMatch
	best := -1
	for _, c := range crates {
		conf := c.answers(rel, mod, in, dots, py)
		if conf == 0 {
			continue
		}
		n, dirs := 0, strings.Split(rel, "/")
		for _, s := range strings.Split(c.dir, "/") {
			if n >= len(dirs)-1 || dirs[n] != s {
				break
			}
			n++
		}
		if n > best {
			best, out = n, nil
		}
		if n == best {
			out = append(out, crateMatch{c, conf})
		}
	}
	if len(out) > 0 && py.module(rel, dots, strings.TrimPrefix(in+"."+mod, ".")) {
		return nil
	}
	if len(out) > 1 {
		for i := range out {
			out[i].conf = pyo3WeakConf
		}
	}
	return out
}

// answers is how surely the crate's module mod is what the file at rel imports
// from in, 0 for not at all. The last name of an import is not enough: the
// names before it are the module's own parents, or a package of this
// repository, and with none before it the module is one the crate has at its
// top and Python has not.
func (c *crate) answers(rel, mod, in string, dots int, py *pyTree) float64 {
	if _, ok := c.modules[mod]; !ok {
		return 0
	}
	lead, conf := in, pyo3Conf
	if up := c.above(mod); up != "" {
		rest, ok := strings.CutSuffix("."+in, "."+up)
		switch {
		case ok:
			lead = strings.TrimPrefix(rest, ".")
		case in == "" && dots == 0:
			return 0
		default: // a package may give a submodule out as its own
			conf = pyo3WeakConf
		}
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(in+"."+mod, "."), ".")
	switch {
	case dots > 0:
		return conf
	case pyStdlib(first), lead != "" && !c.packaged(rel, lead, py):
		return 0
	}
	return conf
}

// above is the modules of the crate that mod is inside, in dots.
func (c *crate) above(mod string) string {
	up := ""
	for range len(c.parents) { // no more steps than there are, should two be in each other
		if mod = c.parents[mod]; mod == "" {
			break
		}
		up = strings.TrimSuffix(mod+"."+up, ".")
	}
	return up
}

// packaged reports whether pkg is a package of this repository as the file at
// rel sees it: named for the crate's directory or the one that is in, or a
// directory of Python files under one that imports are looked up from.
func (c *crate) packaged(rel, pkg string, py *pyTree) bool {
	first, _, _ := strings.Cut(pkg, ".")
	for _, d := range []string{c.dir, path.Dir(c.dir)} {
		if strings.ReplaceAll(path.Base(d), "-", "_") == first {
			return true
		}
	}
	at := strings.ReplaceAll(pkg, ".", "/")
	under := func(root string) bool {
		return py.dirs[path.Join(root, at)] || py.dirs[path.Join(root, "src", at)] || py.dirs[path.Join(root, "python", at)]
	}
	if under(c.dir) {
		return true
	}
	for d := path.Dir(rel); ; d = path.Dir(d) {
		if under(d) {
			return true
		}
		if d == "." || d == "/" {
			return false
		}
	}
}

// module reports whether a module imported by the file at rel is one of the
// tree's files, an empty one too, and so is no extension of the same name.
func (py *pyTree) module(rel string, dots int, module string) bool {
	at := strings.ReplaceAll(module, ".", "/")
	held := func(p string) bool {
		_, file := py.files[p+".py"]
		_, pkg := py.files[p+"/__init__.py"]
		return file || pkg
	}
	dir := path.Dir(rel)
	if dots > 0 {
		for ; dots > 1; dots-- {
			dir = path.Dir(dir)
		}
		return held(path.Join(dir, at))
	}
	if held(at) || held("src/"+at) || held(path.Join(dir, at)) {
		return true
	}
	if !strings.Contains(at, "/") {
		return false
	}
	for p := range py.files {
		if strings.HasSuffix(p, "/"+at+".py") || strings.HasSuffix(p, "/"+at+"/__init__.py") {
			return true
		}
	}
	return false
}

// pyStdlib reports a top-level module Python comes with, which an import of
// that name means whatever a crate calls its own.
func pyStdlib(name string) bool {
	switch name {
	case "abc", "aifc", "argparse", "array", "ast", "asyncio", "atexit", "audioop", "base64", "bdb", "binascii", "bisect",
		"builtins", "bz2", "calendar", "cgi", "cgitb", "chunk", "cmath", "cmd", "code", "codecs", "codeop", "collections",
		"colorsys", "compileall", "compression", "concurrent", "configparser", "contextlib", "contextvars", "copy", "copyreg",
		"cProfile", "crypt", "csv", "ctypes", "curses", "dataclasses", "datetime", "dbm", "decimal", "difflib", "dis",
		"distutils", "doctest", "email", "encodings", "ensurepip", "enum", "errno", "faulthandler", "fcntl", "filecmp",
		"fileinput", "fnmatch", "fractions", "ftplib", "functools", "gc", "getopt", "getpass", "gettext", "glob", "graphlib",
		"grp", "gzip", "hashlib", "heapq", "hmac", "html", "http", "imaplib", "imghdr", "imp", "importlib", "inspect", "io",
		"ipaddress", "itertools", "json", "keyword", "lib2to3", "linecache", "locale", "logging", "lzma", "mailbox",
		"mailcap", "marshal", "math", "mimetypes", "mmap", "modulefinder", "multiprocessing", "netrc", "nntplib", "numbers",
		"operator", "optparse", "os", "pathlib", "pdb", "pickle", "pickletools", "pipes", "pkgutil", "platform", "plistlib",
		"poplib", "posix", "pprint", "profile", "pstats", "pty", "pwd", "py_compile", "pyclbr", "pydoc", "queue", "quopri",
		"random", "re", "readline", "reprlib", "resource", "rlcompleter", "runpy", "sched", "secrets", "select", "selectors",
		"shelve", "shlex", "shutil", "signal", "site", "smtplib", "sndhdr", "socket", "socketserver", "sqlite3", "ssl",
		"stat", "statistics", "string", "stringprep", "struct", "subprocess", "sunau", "symtable", "sys", "sysconfig",
		"syslog", "tabnanny", "tarfile", "telnetlib", "tempfile", "termios", "textwrap", "threading", "time", "timeit",
		"tkinter", "token", "tokenize", "tomllib", "trace", "traceback", "tracemalloc", "tty", "turtle", "types", "typing",
		"unicodedata", "unittest", "urllib", "uuid", "venv", "warnings", "wave", "weakref", "webbrowser", "winreg",
		"winsound", "wsgiref", "xml", "xmlrpc", "zipapp", "zipfile", "zipimport", "zlib", "zoneinfo":
		return true
	}
	return false
}
