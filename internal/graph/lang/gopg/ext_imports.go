package gopg

import (
	"go/ast"
	"path"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// extGoPkg classifies a non-internal Go import path into its canonical
// external package node name, whether it is a critical stdlib package, and
// whether it should be emitted. Generic stdlib hubs (such as fmt, strconv,
// context, sync, encoding/json) return ok=false to avoid bloating traversal
// neighborhoods while preserving network, DB, exec, unsafe, crypto, and
// template stdlib dependencies.
func extGoPkg(importPath string) (canonical string, stdlib, ok bool) {
	if importPath == "" || importPath == "C" || importPath == "." || importPath == ".." ||
		strings.HasPrefix(importPath, "./") || strings.HasPrefix(importPath, "../") {
		return "", false, false
	}
	if strings.ContainsAny(importPath, " \t\r\n:") || len(importPath) > maxContractName {
		return "", false, false
	}
	first, _, _ := strings.Cut(importPath, "/")
	if !strings.Contains(first, ".") {
		if isCriticalGoStdlib(importPath) {
			return importPath, true, true
		}
		return "", false, false
	}
	return canonicalGoModule(importPath), false, true
}

// canonicalGoModule trims a third-party Go import path to its module/SDK root
// while preserving major version suffixes (/v2..) and per-service AWS SDK roots.
func canonicalGoModule(importPath string) string {
	parts := strings.Split(importPath, "/")
	if len(parts) <= 2 {
		return importPath
	}
	if parts[0] == "github.com" && len(parts) >= 5 && parts[1] == "aws" && parts[2] == "aws-sdk-go-v2" && parts[3] == "service" {
		return path.Join(parts[:5]...)
	}
	n := 3
	switch parts[0] {
	case "google.golang.org", "go.uber.org", "go.opentelemetry.io", "k8s.io", "sigs.k8s.io":
		n = 2
	case "gopkg.in":
		n = 2
		if len(parts) >= 3 && !strings.Contains(parts[1], ".") {
			n = 3
		}
	case "cloud.google.com":
		if parts[1] != "go" {
			n = 2
		}
	}
	if n > len(parts) {
		n = len(parts)
	}
	if len(parts) > n && isGoMajorVersion(parts[n]) {
		n++
	}
	return strings.Join(parts[:n], "/")
}

func isGoMajorVersion(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return seg != "v0" && seg != "v1"
}

func isCriticalGoStdlib(pkg string) bool {
	switch pkg {
	case "net", "net/http", "net/http/pprof", "net/rpc", "net/smtp",
		"database/sql", "database/sql/driver",
		"os/exec", "syscall", "unsafe", "plugin",
		"crypto/tls", "crypto/x509", "crypto/rsa", "crypto/ecdsa", "crypto/ed25519",
		"crypto/aes", "crypto/hmac", "crypto/sha256", "crypto/rand",
		"html/template", "text/template", "archive/tar", "archive/zip":
		return true
	}
	return false
}

func extGoPkgNodeID(canonical string) graph.ID {
	return graph.ID("pkg:" + Lang + ":" + canonical)
}

func extGoPkgRecords(file graph.ID, canonical string, stdlib bool, rev graph.Rev, prov graph.Prov, conf float64) []graph.Record {
	attrs := map[string]string{"name": canonical, "lang": Lang, "external": "true"}
	if stdlib {
		attrs["stdlib"] = "true"
	}
	dst := extGoPkgNodeID(canonical)
	return []graph.Record{
		{Node: &graph.Node{ID: dst, Kind: "pkg", Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov, Attrs: attrs}},
		{Edge: &graph.Edge{Src: file, Pred: graph.Imports, Dst: dst, Tier: graph.Algorithmic, Conf: conf, Rev: rev, Prov: prov}},
	}
}

// fileExtImports emits external module and critical stdlib package nodes plus
// graph.Imports edges for every import in f that does not resolve internally
// under m or match a synced package in synced. Test files are skipped.
func fileExtImports(f *ast.File, rel string, m ImportMap, synced map[string][]string, rev graph.Rev, p graph.Prov, conf float64) []graph.Record {
	if strings.HasSuffix(rel, "_test.go") {
		return nil
	}
	file := graph.FileID(rel)
	seen := map[string]bool{}
	var out []graph.Record
	for i, spec := range f.Imports {
		if i == MaxOverlayImports {
			break
		}
		impPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if len(synced[impPath]) > 0 {
			continue
		}
		if m.Module != "" && m.IsDir != nil {
			if _, ok := ImportUnit(m.Module, impPath, m.IsDir); ok {
				continue
			}
		}
		canonical, stdlib, ok := extGoPkg(impPath)
		if !ok || seen[canonical] {
			continue
		}
		seen[canonical] = true
		out = append(out, extGoPkgRecords(file, canonical, stdlib, rev, p, conf)...)
	}
	return out
}

// appendExtImports attaches external package and critical stdlib import
// nodes/edges for f's unresolved import specs during source-mode indexing.
func (s *source) appendExtImports(f *srcFile) {
	if strings.HasSuffix(f.rel, "_test.go") || len(f.specs) == 0 {
		return
	}
	file := graph.FileID(f.rel)
	seen := map[string]bool{}
	for _, spec := range f.specs {
		if _, ok := s.importedDir(f.pkg.dir, spec.Path); ok {
			continue
		}
		canonical, stdlib, ok := extGoPkg(spec.Path)
		if !ok || seen[canonical] {
			continue
		}
		seen[canonical] = true
		f.contracts = append(f.contracts, extGoPkgRecords(file, canonical, stdlib, s.rev, srcProv, 1.0)...)
	}
}
