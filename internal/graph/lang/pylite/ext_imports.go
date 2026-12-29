package pylite

import (
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// isPyStdlib reports whether top is a Python standard-library top-level module.
// Generic stdlib hubs (os, sys, json, typing, re, pathlib, etc.) are excluded
// from pkg: nodes so depth-2 Traverse neighborhoods stay bounded.
func isPyStdlib(top string) bool {
	if isCriticalPyStdlib(top) {
		return true
	}
	switch top {
	case "abc", "argparse", "array", "atexit",
		"base64", "bdb", "bisect", "builtins",
		"calendar", "cgi", "codecs", "collections", "concurrent", "configparser", "contextlib", "copy", "cProfile", "csv",
		"dataclasses", "datetime", "decimal", "difflib", "dis", "doctest",
		"ensurepip", "enum", "errno",
		"fnmatch", "fractions", "functools",
		"gc", "getpass", "glob", "graphlib", "gzip",
		"heapq", "inspect", "io", "ipaddress", "itertools",
		"json",
		"locale", "logging",
		"math", "mimetypes",
		"netrc", "numbers",
		"operator", "os",
		"pathlib", "pdb", "pkgutil", "platform", "pprint", "profile",
		"queue",
		"random", "re", "reprlib",
		"selectors", "shlex", "stat", "statistics", "string", "struct", "sys",
		"textwrap", "time", "timeit", "token", "tokenize", "tomllib", "trace", "traceback", "types", "typing",
		"unittest", "uuid",
		"venv",
		"warnings", "weakref", "wsgiref",
		"zlib", "zoneinfo":
		return true
	}
	return false
}

// isCriticalPyStdlib reports security, network, DB, crypto, exec,
// serialization, and concurrency stdlib modules that warrant pkg:py: nodes.
func isCriticalPyStdlib(top string) bool {
	switch top {
	case "ast", "asyncio", "ctypes", "email", "fcntl", "ftplib",
		"hashlib", "hmac", "html", "http", "imaplib", "importlib",
		"mmap", "multiprocessing", "pickle", "poplib", "secrets",
		"shutil", "signal", "smtplib", "socket", "sqlite3", "ssl",
		"subprocess", "tarfile", "tempfile", "threading", "urllib",
		"xml", "xmlrpc", "zipfile":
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

// pyExtImports emits external PyPI and critical stdlib top-level package nodes
// plus graph.Imports edges for every import in f that does not resolve to an
// internal repository module under r. Non-critical stdlib hubs are skipped.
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
		if _, hasMod := r.Modules[top]; hasMod || len(r.Owners[top]) > 0 {
			continue
		}
		if !isValidPyPkgName(top) || seen[top] {
			continue
		}
		if isPyStdlib(top) && !isCriticalPyStdlib(top) {
			continue
		}
		seen[top] = true
		tops = append(tops, top)
	}
	sort.Strings(tops)
	var out []graph.Record
	for _, top := range tops {
		attrs := map[string]string{"name": top, "lang": Lang, "external": "true"}
		if isCriticalPyStdlib(top) {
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
