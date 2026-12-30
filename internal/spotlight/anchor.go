// Package spotlight implements Plane-1 static AST log-template anchoring
// (contract:log:<template_hash>) and fixed-arena streaming log demuxing
// within a 280 KiB memory budget.
package spotlight

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// AnchorPrefix opens every static log contract anchor ID.
const AnchorPrefix = "contract:log:"

// MaxSourceFileBytes bounds a single source file read during static AST extraction.
const MaxSourceFileBytes = 2 << 20

// minAnchorAlnum requires at least 6 static letters/digits across a template's
// literal segments so near-empty templates (e.g. `": "`) cannot match unrelated
// log lines and distort severity/card counts.
const minAnchorAlnum = 6

// Severity represents a normalized log severity level.
type Severity uint8

const (
	SevUnknown Severity = iota
	SevDebug
	SevInfo
	SevWarn
	SevError
	SevFatal
)

// String returns the canonical uppercase label for a Severity.
func (s Severity) String() string {
	switch s {
	case SevDebug:
		return "DEBUG"
	case SevInfo:
		return "INFO"
	case SevWarn:
		return "WARN"
	case SevError:
		return "ERROR"
	case SevFatal:
		return "FATAL"
	default:
		return "UNKNOWN"
	}
}

// Anchor is a static log-template contract extracted from a source call site
// without runtime execution (TRU-40).
type Anchor struct {
	ID        string   `json:"id"`
	Hash      string   `json:"hash"`
	Template  string   `json:"template"`
	RawFormat string   `json:"raw_format"`
	File      string   `json:"file"`
	Line      int      `json:"line"`
	Func      string   `json:"func,omitempty"`
	Logger    string   `json:"logger"`
	LevelHint Severity `json:"level_hint"`
	Segments  []string `json:"segments"`
	Fields    []string `json:"fields,omitempty"`
}

// ExtractAnchors statically extracts contract:log:<template_hash> anchors from src
// using AST inspection when valid syntax parses as a tree, falling back to a
// balanced call-site token scanner for other source grammars.
func ExtractAnchors(file string, src []byte) []Anchor {
	if len(src) == 0 {
		return nil
	}
	anchors := extractGoAST(file, src)
	if anchors == nil {
		anchors = extractTokenAST(file, src)
	}
	sort.Slice(anchors, func(i, j int) bool {
		if anchors[i].File != anchors[j].File {
			return anchors[i].File < anchors[j].File
		}
		if anchors[i].Line != anchors[j].Line {
			return anchors[i].Line < anchors[j].Line
		}
		return anchors[i].ID < anchors[j].ID
	})
	return anchors
}

// ExtractDir walks root read-only and extracts static log anchors from source files,
// skipping test files, documentation, binaries, and non-regular files.
func ExtractDir(root string) ([]Anchor, error) {
	var all []Anchor
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if isSkippedDir(name, path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isSkippedSourceFile(name) {
			return nil
		}
		b, err := regfile.ReadCapped(path, MaxSourceFileBytes)
		if err != nil || len(b) == 0 || bytes.IndexByte(b, 0) >= 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		all = append(all, ExtractAnchors(filepath.ToSlash(rel), b)...)
		return nil
	})
	return all, err
}

func isSkippedDir(name string, notRoot bool) bool {
	if notRoot && strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case ".git", "vendor", "node_modules", "testdata", "__tests__", "docs", "doc":
		return true
	}
	return false
}

func isSkippedSourceFile(name string) bool {
	if isBinaryOrDocPath(name) {
		return true
	}
	return isTestFileName(name)
}

func isBinaryOrDocPath(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".pdf", ".zip", ".gz", ".tar", ".wasm", ".bin", ".exe", ".so", ".dylib", ".a", ".o",
		".md", ".markdown", ".txt", ".rst", ".adoc", ".org", ".json", ".yaml", ".yml", ".toml", ".xml", ".html", ".htm",
		".css", ".scss", ".svg", ".csv", ".tsv", ".lock", ".log", ".snap":
		return true
	}
	return false
}

// isTestFileName identifies test source files by language-agnostic naming
// conventions without referencing any source extension (LANG-0).
func isTestFileName(name string) bool {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	low := strings.ToLower(stem)
	if strings.HasSuffix(low, "_test") || strings.HasSuffix(low, ".test") ||
		strings.HasSuffix(low, "_spec") || strings.HasSuffix(low, ".spec") ||
		strings.HasPrefix(low, "test_") {
		return true
	}
	return strings.HasSuffix(stem, "Test") || strings.HasSuffix(stem, "Tests") || strings.HasSuffix(stem, "Spec")
}

func extractGoAST(file string, src []byte) []Anchor {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil || f == nil {
		return nil
	}
	var out []Anchor
	var curFunc string
	var walk func(n ast.Node) bool
	walk = func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncDecl:
			prev := curFunc
			curFunc = funcDeclName(x)
			if x.Body != nil {
				ast.Inspect(x.Body, walk)
			}
			curFunc = prev
			return false
		case *ast.CallExpr:
			if a, ok := anchorFromCallExpr(fset, file, curFunc, x); ok {
				out = append(out, a)
			}
		}
		return true
	}
	ast.Inspect(f, walk)
	if out == nil {
		return []Anchor{}
	}
	return out
}

func funcDeclName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

func anchorFromCallExpr(fset *token.FileSet, file, curFunc string, call *ast.CallExpr) (Anchor, bool) {
	if len(call.Args) == 0 {
		return Anchor{}, false
	}
	callee, recv, meth := calleeParts(call.Fun)
	sev, ok := classifyLogger(recv, meth)
	if !ok {
		return Anchor{}, false
	}
	argIdx, raw, levelSev, ok := resolveMessageArg(call.Args, meth)
	if !ok || strings.TrimSpace(raw) == "" {
		return Anchor{}, false
	}
	if levelSev != SevUnknown {
		sev = levelSev
	}
	var fields []string
	for i := argIdx + 1; i+1 < len(call.Args); i += 2 {
		if k, ok := evalStringExpr(call.Args[i]); ok && isFieldKey(k) {
			fields = append(fields, k)
		}
	}
	pos := fset.Position(call.Pos())
	return buildAnchor(file, pos.Line, curFunc, callee, raw, sev, fields)
}

func resolveMessageArg(args []ast.Expr, meth string) (idx int, raw string, levelSev Severity, ok bool) {
	low := strings.ToLower(meth)
	// slog.Log(ctx, level, "msg", ...) / slog.LogAttrs(ctx, level, "msg", ...)
	if (low == "log" || low == "logattrs") && len(args) >= 3 && isContextArg(args[0], meth) {
		if s, sok := evalStringExpr(args[2]); sok {
			return 2, s, levelFromExpr(args[1]), true
		}
	}
	if isContextArg(args[0], meth) && len(args) > 1 {
		if s, sok := evalStringExpr(args[1]); sok {
			return 1, s, SevUnknown, true
		}
	}
	if s, sok := evalStringExpr(args[0]); sok {
		return 0, s, SevUnknown, true
	}
	// logr / controller-runtime style: log.Error(err, "msg", "k", v...)
	if len(args) >= 2 && isLeadingErrArg(args[0], low, len(args)) {
		if s, sok := evalStringExpr(args[1]); sok {
			return 1, s, SevUnknown, true
		}
	}
	return 0, "", SevUnknown, false
}

func isLeadingErrArg(expr ast.Expr, lowMeth string, nArgs int) bool {
	if id, ok := expr.(*ast.Ident); ok {
		low := strings.ToLower(id.Name)
		if low == "err" || low == "error" || strings.HasSuffix(low, "err") {
			return true
		}
	}
	return (lowMeth == "error" || lowMeth == "warn" || lowMeth == "warning") && (nArgs-2)%2 == 0
}

func levelFromExpr(expr ast.Expr) Severity {
	var name string
	switch e := expr.(type) {
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		name = e.Sel.Name
	}
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "fatal") || strings.Contains(low, "crit") || strings.Contains(low, "panic"):
		return SevFatal
	case strings.Contains(low, "err"):
		return SevError
	case strings.Contains(low, "warn"):
		return SevWarn
	case strings.Contains(low, "info"):
		return SevInfo
	case strings.Contains(low, "debug") || strings.Contains(low, "trace"):
		return SevDebug
	}
	return SevUnknown
}

func calleeParts(expr ast.Expr) (full, recv, meth string) {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name, "", e.Name
	case *ast.SelectorExpr:
		meth = e.Sel.Name
		switch x := e.X.(type) {
		case *ast.Ident:
			recv = x.Name
		case *ast.SelectorExpr:
			recv = x.Sel.Name
		case *ast.CallExpr:
			_, r, m := calleeParts(x.Fun)
			recv = r + "." + m
		}
		if recv != "" {
			return recv + "." + meth, recv, meth
		}
		return meth, "", meth
	}
	return "", "", ""
}

func isContextArg(expr ast.Expr, meth string) bool {
	if strings.HasSuffix(strings.ToLower(meth), "context") {
		return true
	}
	id, ok := expr.(*ast.Ident)
	if !ok {
		return false
	}
	low := strings.ToLower(id.Name)
	return low == "ctx" || low == "context"
}

func evalStringExpr(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		if err != nil {
			return "", false
		}
		return s, true
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, lok := evalStringExpr(e.X)
		r, rok := evalStringExpr(e.Y)
		switch {
		case lok && rok:
			return l + r, true
		case lok:
			return l + "%v", true
		case rok:
			return "%v" + r, true
		}
	case *ast.ParenExpr:
		return evalStringExpr(e.X)
	}
	return "", false
}

func isFieldKey(s string) bool {
	if len(s) == 0 || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

// buildAnchor creates a deterministic contract:log:<template_hash> Anchor,
// returning false if the normalized template lacks sufficient static text.
func buildAnchor(file string, line int, fn, logger, raw string, sev Severity, fields []string) (Anchor, bool) {
	tmpl, segs := NormalizeTemplate(raw)
	if staticAlnumCount(segs) < minAnchorAlnum {
		return Anchor{}, false
	}
	sum := sha256.Sum256([]byte(tmpl))
	hash := hex.EncodeToString(sum[:8])
	return Anchor{
		ID:        AnchorPrefix + hash,
		Hash:      hash,
		Template:  tmpl,
		RawFormat: raw,
		File:      file,
		Line:      line,
		Func:      fn,
		Logger:    logger,
		LevelHint: sev,
		Segments:  segs,
		Fields:    fields,
	}, true
}
