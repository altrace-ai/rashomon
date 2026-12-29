package treesit

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

type extPkg struct {
	name   string
	stdlib bool
}

// externalImports returns distinct external package/SDK and critical stdlib
// dependencies imported by f that resolve neither to a workspace unit nor to
// an internal repository file. Generic stdlib hubs (fs, path, java.util,
// Rust std, C++ vector, Ruby json, Python os) are skipped so depth-2 Traverse
// neighborhoods stay bounded.
func (r Resolver) externalImports(sp *spec, at place, f File) []extPkg {
	if r.Modules == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []extPkg
	for _, im := range f.Imports {
		if len(im.Spec) > maxSpecBytes {
			continue
		}
		if _, ok := r.named(im.Spec); ok {
			continue
		}
		internal := false
		for _, alts := range sp.targets(im, at) {
			if _, ok := r.first(sp, alts); ok {
				internal = true
				break
			}
		}
		if internal || r.looksInternalExternal(sp, at, im.Spec) {
			continue
		}
		ep, ok := extPkgOf(sp.lang, im.Spec)
		if !ok || seen[ep.name] {
			continue
		}
		seen[ep.name] = true
		out = append(out, ep)
	}
	return out
}

func (r Resolver) looksInternalExternal(sp *spec, at place, spec string) bool {
	switch sp.lang {
	case "ts":
		if at.tsPaths.matchesAlias(spec) {
			return true
		}
	case "rust":
		crate, _, _ := strings.Cut(spec, "::")
		if crate != "" && r.Modules != nil {
			srcMod := path.Join(at.unit, "src", crate)
			if r.Modules(srcMod) || r.Modules(path.Join(srcMod, "mod")) {
				return true
			}
		}
	case "java":
		if at.pkg != "" && strings.HasPrefix(spec, at.pkg+".") {
			return true
		}
	}
	return false
}

func extPkgOf(lang, spec string) (extPkg, bool) {
	if spec == "" || strings.ContainsAny(spec, " \t\r\n:") && !strings.HasPrefix(spec, "node:") && !strings.Contains(spec, "::") {
		return extPkg{}, false
	}
	switch lang {
	case "ts":
		return extTSPkg(spec)
	case "java":
		return extJavaPkg(spec)
	case "rust":
		return extRustPkg(spec)
	case "ruby":
		return extRubyPkg(spec)
	case "php":
		return extPHPPkg(spec)
	case "cpp":
		return extCppPkg(spec)
	case "py":
		return extPyPkg(spec)
	}
	return extPkg{}, false
}

func extTSPkg(spec string) (extPkg, bool) {
	if spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") ||
		strings.HasPrefix(spec, "@/") || strings.HasPrefix(spec, "~/") || strings.HasPrefix(spec, "#/") ||
		strings.HasPrefix(spec, "$") || strings.HasPrefix(spec, "/") {
		return extPkg{}, false
	}
	if rest, ok := strings.CutPrefix(spec, "node:"); ok && rest != "" {
		top, _, _ := strings.Cut(rest, "/")
		if !isCriticalNodeStdlib(top) {
			return extPkg{}, false
		}
		return extPkg{name: top, stdlib: true}, true
	}
	if strings.HasPrefix(spec, "@") {
		parts := strings.SplitN(spec, "/", 3)
		if len(parts) < 2 || parts[0] == "@" || parts[1] == "" {
			return extPkg{}, false
		}
		return extPkg{name: parts[0] + "/" + parts[1]}, true
	}
	top, _, _ := strings.Cut(spec, "/")
	if top == "" || strings.ContainsAny(top, ":?#") {
		return extPkg{}, false
	}
	if isNodeStdlib(top) {
		if !isCriticalNodeStdlib(top) {
			return extPkg{}, false
		}
		return extPkg{name: top, stdlib: true}, true
	}
	return extPkg{name: top}, true
}

func isCriticalNodeStdlib(pkg string) bool {
	switch pkg {
	case "child_process", "crypto", "dgram", "dns", "http", "http2", "https",
		"net", "tls", "vm", "worker_threads":
		return true
	}
	return false
}

func isNodeStdlib(pkg string) bool {
	if isCriticalNodeStdlib(pkg) {
		return true
	}
	switch pkg {
	case "assert", "async_hooks", "buffer", "cluster", "console", "constants",
		"diagnostics_channel", "domain", "events", "fs", "inspector", "module",
		"os", "path", "perf_hooks", "process", "punycode", "querystring",
		"readline", "repl", "stream", "string_decoder", "timers", "trace_events",
		"tty", "url", "util", "v8", "wasi", "zlib":
		return true
	}
	return false
}

func extJavaPkg(spec string) (extPkg, bool) {
	spec = strings.TrimSuffix(spec, ".*")
	parts := strings.Split(spec, ".")
	if len(parts) >= 2 {
		if last := parts[len(parts)-1]; last != "" && last[0] >= 'A' && last[0] <= 'Z' {
			parts = parts[:len(parts)-1]
		}
	}
	if len(parts) < 2 {
		return extPkg{}, false
	}
	stdlib := parts[0] == "java" || parts[0] == "javax"
	n := 2
	if len(parts) >= 3 && !stdlib {
		switch parts[0] {
		case "com", "org", "io", "net", "dev", "edu", "gov", "me":
			n = 3
		}
	}
	if n > len(parts) {
		n = len(parts)
	}
	name := strings.Join(parts[:n], ".")
	if stdlib && !isCriticalJavaStdlib(name) {
		return extPkg{}, false
	}
	return extPkg{name: name, stdlib: stdlib}, true
}

func isCriticalJavaStdlib(pkg string) bool {
	switch pkg {
	case "java.net", "java.security", "java.sql",
		"javax.crypto", "javax.net", "javax.security", "javax.sql":
		return true
	}
	return false
}

func extRustPkg(spec string) (extPkg, bool) {
	crate, _, _ := strings.Cut(spec, "::")
	switch crate {
	case "", "crate", "self", "super", "std", "core", "alloc", "proc_macro", "test":
		return extPkg{}, false
	}
	return extPkg{name: crate}, true
}

func extRubyPkg(spec string) (extPkg, bool) {
	spec = strings.TrimSuffix(spec, ".rb")
	if spec == "" || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return extPkg{}, false
	}
	top, _, _ := strings.Cut(spec, "/")
	if top == "" {
		return extPkg{}, false
	}
	if isRubyStdlib(top) {
		if !isCriticalRubyStdlib(top) {
			return extPkg{}, false
		}
		return extPkg{name: top, stdlib: true}, true
	}
	return extPkg{name: top}, true
}

func isCriticalRubyStdlib(pkg string) bool {
	switch pkg {
	case "digest", "net", "open3", "openssl", "securerandom", "socket", "webrick":
		return true
	}
	return false
}

func isRubyStdlib(pkg string) bool {
	if isCriticalRubyStdlib(pkg) {
		return true
	}
	switch pkg {
	case "base64", "benchmark", "cgi", "csv", "date", "erb", "fileutils",
		"forwardable", "io", "json", "logger", "monitor", "optparse",
		"pathname", "rexml", "set", "singleton", "stringio", "tempfile",
		"thread", "time", "timeout", "uri", "yaml", "zlib":
		return true
	}
	return false
}

func extPHPPkg(spec string) (extPkg, bool) {
	if spec == "" || strings.HasSuffix(spec, ".php") || strings.Contains(spec, "/") {
		return extPkg{}, false
	}
	spec = strings.TrimPrefix(spec, `\`)
	parts := strings.Split(spec, `\`)
	if len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
		return extPkg{name: parts[0] + `\` + parts[1]}, true
	}
	if len(parts) == 1 && parts[0] != "" {
		return extPkg{name: parts[0]}, true
	}
	return extPkg{}, false
}

func extCppPkg(spec string) (extPkg, bool) {
	if !strings.HasPrefix(spec, "<") || !strings.HasSuffix(spec, ">") {
		return extPkg{}, false
	}
	hdr := strings.TrimSpace(spec[1 : len(spec)-1])
	if hdr == "" || strings.ContainsAny(hdr, " \t\r\n:") {
		return extPkg{}, false
	}
	if path.Ext(hdr) == "" {
		return extPkg{}, false // generic C++ stdlib header (vector, string, etc.)
	}
	if isCStdlibHeader(hdr) {
		if !isCriticalCHeader(hdr) {
			return extPkg{}, false
		}
		return extPkg{name: hdr, stdlib: true}, true
	}
	return extPkg{name: hdr}, true
}

func isCriticalCHeader(hdr string) bool {
	switch hdr {
	case "arpa/inet.h", "dlfcn.h", "fcntl.h", "netdb.h", "netinet/in.h",
		"pthread.h", "sys/mman.h", "sys/socket.h", "unistd.h":
		return true
	}
	return false
}

func isCStdlibHeader(hdr string) bool {
	if isCriticalCHeader(hdr) {
		return true
	}
	switch hdr {
	case "assert.h", "ctype.h", "errno.h", "float.h", "inttypes.h", "limits.h",
		"locale.h", "math.h", "poll.h", "signal.h", "stdarg.h", "stdbool.h",
		"stddef.h", "stdint.h", "stdio.h", "stdlib.h", "string.h", "strings.h",
		"time.h", "sys/stat.h", "sys/time.h", "sys/types.h", "sys/wait.h":
		return true
	}
	return false
}

func extPyPkg(spec string) (extPkg, bool) {
	if spec == "" || strings.HasPrefix(spec, ".") {
		return extPkg{}, false
	}
	top, _, _ := strings.Cut(spec, ".")
	if top == "" || top == "__future__" {
		return extPkg{}, false
	}
	switch top {
	case "abc", "argparse", "base64", "collections", "contextlib", "copy", "csv",
		"dataclasses", "datetime", "decimal", "enum", "functools", "glob", "io",
		"itertools", "json", "logging", "math", "os", "pathlib", "re", "time",
		"typing", "unittest", "uuid":
		return extPkg{}, false
	case "asyncio", "hashlib", "hmac", "html", "http", "pickle", "secrets",
		"shutil", "signal", "socket", "sqlite3", "ssl", "subprocess", "tempfile",
		"threading", "urllib", "xml", "zipfile":
		return extPkg{name: top, stdlib: true}, true
	}
	return extPkg{name: top}, true
}

func (w *writer) writeExtImports(fileID graph.ID, s scanned) {
	f := s.f
	if w.peers != nil && len(f.Imports) > 0 {
		kept := make([]Import, 0, len(f.Imports))
		mod := w.peers.own.modules[s.at.stem]
		for _, im := range f.Imports {
			if len(im.Spec) <= maxSpecBytes && !strings.HasSuffix(im.Spec, ".*") && !strings.HasSuffix(im.Spec, "._") {
				if _, ok := w.peers.imported(mod, im.Spec); ok {
					continue
				}
			}
			kept = append(kept, im)
		}
		f.Imports = kept
	}
	for _, ep := range w.r.externalImports(w.sp, s.at, f) {
		attrs := map[string]string{"name": ep.name, "lang": w.r.Of, "external": "true"}
		if ep.stdlib {
			attrs["stdlib"] = "true"
		}
		dst := graph.ID("pkg:" + w.r.Of + ":" + ep.name)
		w.node(dst, "pkg", w.conf, "", attrs)
		w.edge(fileID, graph.Imports, dst, w.conf, nil)
	}
}
