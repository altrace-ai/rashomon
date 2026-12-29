package pylite

import (
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// isPyStdlib reports whether top is a Python standard-library top-level module.
func isPyStdlib(top string) bool {
	switch top {
	case "abc", "argparse", "array", "ast", "asyncio", "atexit",
		"base64", "bdb", "bisect", "builtins",
		"calendar", "cgi", "codecs", "collections", "concurrent", "configparser", "contextlib", "copy", "cProfile", "csv", "ctypes",
		"dataclasses", "datetime", "decimal", "difflib", "dis", "doctest",
		"email", "ensurepip", "enum", "errno",
		"fcntl", "fnmatch", "fractions", "ftplib", "functools",
		"gc", "getpass", "glob", "graphlib", "gzip",
		"hashlib", "heapq", "hmac", "html", "http",
		"imaplib", "importlib", "inspect", "io", "ipaddress", "itertools",
		"json",
		"locale", "logging",
		"math", "mimetypes", "mmap", "multiprocessing",
		"netrc", "numbers",
		"operator", "os",
		"pathlib", "pdb", "pickle", "pkgutil", "platform", "poplib", "pprint", "profile",
		"queue",
		"random", "re", "reprlib",
		"secrets", "select", "selectors", "shlex", "shutil", "signal", "smtplib", "socket", "sqlite3", "ssl", "stat", "statistics", "string", "struct", "subprocess", "sys",
		"tarfile", "tempfile", "textwrap", "threading", "time", "timeit", "token", "tokenize", "tomllib", "trace", "traceback", "types", "typing",
		"unittest", "urllib", "uuid",
		"venv",
		"warnings", "weakref", "wsgiref",
		"xml", "xmlrpc",
		"zipfile", "zlib", "zoneinfo":
		return true
	}
	return false
}

func isValidPyPkgName(top string) bool {
	if top == "" || top == "__future__" || len(top) > maxContractName {
		return false
	}
	for i := 0; i < len(top); i++ {
		if !wordByte(top[i]) {
			return false
		}
	}
	return true
}

// pyExtImports emits external PyPI and stdlib top-level package nodes plus
// graph.Imports edges for every import in f that does not resolve to an
// internal repository module under r.
func pyExtImports(r Resolver, u Unit, f fileScan, file graph.ID, rev graph.Rev, conf float64, prov graph.Prov) []graph.Record {
	seen := map[string]bool{}
	var tops []string
	for _, m := range f.importedModules() {
		if m == "" || strings.HasPrefix(m, ".") {
			continue
		}
		if _, known := r.owner(u, m); known {
			continue
		}
		top, _, _ := strings.Cut(m, ".")
		// Never treat an ambiguous internal module owner as an external PyPI package.
		if _, hasMod := r.Modules[top]; hasMod || len(r.Owners[top]) > 0 {
			continue
		}
		if !isValidPyPkgName(top) || seen[top] {
			continue
		}
		seen[top] = true
		tops = append(tops, top)
	}
	sort.Strings(tops)
	var out []graph.Record
	for _, top := range tops {
		attrs := map[string]string{"name": top, "lang": Lang, "external": "true"}
		if isPyStdlib(top) {
			attrs["stdlib"] = "true"
		}
		dst := graph.ID("pkg:" + Lang + ":" + top)
		out = append(out,
			graph.Record{Node: &graph.Node{ID: dst, Kind: "pkg", Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov, Attrs: attrs}},
			graph.Record{Edge: &graph.Edge{Src: file, Pred: graph.Imports, Dst: dst, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov}},
		)
	}
	return out
}
