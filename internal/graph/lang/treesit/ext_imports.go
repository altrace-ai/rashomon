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

// externalImports returns distinct external package/SDK/stdlib dependencies
// imported by f that resolve neither to a workspace unit nor to an internal
// repository file. Returns nil when r.Modules is nil so Overlay stays scoped
// to Declares when no module resolver is supplied.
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

// looksInternalExternal filters unresolved imports that are likely local to
// the repository rather than external packages (local Rust mod files, same
// Java package prefix, etc.).
func (r Resolver) looksInternalExternal(sp *spec, at place, spec string) bool {
	switch sp.lang {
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
		strings.HasPrefix(spec, "$lib/") || strings.HasPrefix(spec, "$app/") || strings.HasPrefix(spec, "$env/") ||
		spec == "$service-worker" || strings.HasPrefix(spec, "/") {
		return extPkg{}, false
	}
	if rest, ok := strings.CutPrefix(spec, "node:"); ok && rest != "" {
		top, _, _ := strings.Cut(rest, "/")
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
	return extPkg{name: top, stdlib: isNodeStdlib(top)}, true
}

func isNodeStdlib(pkg string) bool {
	switch pkg {
	case "assert", "async_hooks", "buffer", "child_process", "cluster", "console",
		"constants", "crypto", "dgram", "diagnostics_channel", "dns", "domain",
		"events", "fs", "http", "http2", "https", "inspector", "module", "net",
		"os", "path", "perf_hooks", "process", "punycode", "querystring",
		"readline", "repl", "stream", "string_decoder", "timers", "tls",
		"trace_events", "tty", "url", "util", "v8", "vm", "wasi", "worker_threads", "zlib":
		return true
	}
	return false
}

func extJavaPkg(spec string) (extPkg, bool) {
	spec = strings.TrimSuffix(spec, ".*")
	parts := strings.Split(spec, ".")
	if len(parts) < 2 {
		return extPkg{}, false
	}
	if last := parts[len(parts)-1]; len(parts) >= 3 && last != "" && last[0] >= 'A' && last[0] <= 'Z' {
		parts = parts[:len(parts)-1]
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
	return extPkg{name: strings.Join(parts[:n], "."), stdlib: stdlib}, true
}

func extRustPkg(spec string) (extPkg, bool) {
	crate, _, _ := strings.Cut(spec, "::")
	switch crate {
	case "", "crate", "self", "super":
		return extPkg{}, false
	}
	stdlib := crate == "std" || crate == "core" || crate == "alloc" || crate == "proc_macro" || crate == "test"
	return extPkg{name: crate, stdlib: stdlib}, true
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
	return extPkg{name: top, stdlib: isRubyStdlib(top)}, true
}

func isRubyStdlib(pkg string) bool {
	switch pkg {
	case "base64", "benchmark", "cgi", "csv", "date", "digest", "erb", "fileutils",
		"forwardable", "io", "json", "logger", "monitor", "net", "open3", "openssl",
		"optparse", "pathname", "rexml", "securerandom", "set", "singleton", "socket",
		"stringio", "tempfile", "thread", "time", "timeout", "uri", "webrick", "yaml", "zlib":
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
	stdlib := path.Ext(hdr) == "" || isCStdlibHeader(hdr)
	return extPkg{name: hdr, stdlib: stdlib}, true
}

func isCStdlibHeader(hdr string) bool {
	switch hdr {
	case "assert.h", "ctype.h", "dlfcn.h", "errno.h", "fcntl.h", "float.h",
		"inttypes.h", "limits.h", "locale.h", "math.h", "netdb.h", "poll.h",
		"pthread.h", "signal.h", "stdarg.h", "stdbool.h", "stddef.h", "stdint.h",
		"stdio.h", "stdlib.h", "string.h", "strings.h", "time.h", "unistd.h",
		"arpa/inet.h", "netinet/in.h", "sys/mman.h", "sys/socket.h",
		"sys/stat.h", "sys/time.h", "sys/types.h", "sys/wait.h":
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
	stdlib := false
	switch top {
	case "abc", "argparse", "asyncio", "base64", "collections", "contextlib", "copy",
		"csv", "dataclasses", "datetime", "decimal", "enum", "functools", "glob",
		"hashlib", "hmac", "html", "http", "io", "itertools", "json", "logging",
		"math", "os", "pathlib", "pickle", "re", "secrets", "shutil", "signal",
		"socket", "sqlite3", "ssl", "subprocess", "sys", "tempfile", "threading",
		"time", "typing", "unittest", "urllib", "uuid", "xml", "zipfile":
		stdlib = true
	}
	return extPkg{name: top, stdlib: stdlib}, true
}

func (w *writer) writeExtImports(fileID graph.ID, s scanned) {
	for _, ep := range w.r.externalImports(w.sp, s.at, s.f) {
		attrs := map[string]string{"name": ep.name, "lang": w.r.Of, "external": "true"}
		if ep.stdlib {
			attrs["stdlib"] = "true"
		}
		dst := graph.ID("pkg:" + w.r.Of + ":" + ep.name)
		w.node(dst, "pkg", w.conf, "", attrs)
		w.edge(fileID, graph.Imports, dst, w.conf, nil)
	}
}
