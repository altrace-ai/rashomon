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

// ExtractDir walks root read-only and extracts static log anchors from source files.
func ExtractDir(root string) ([]Anchor, error) {
	var all []Anchor
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || isBinaryPath(name) {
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

func isBinaryPath(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".pdf", ".zip", ".gz", ".tar", ".wasm", ".bin", ".exe", ".so", ".dylib", ".a", ".o":
		return true
	}
	return false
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
	argIdx := 0
	if isContextArg(call.Args[0], meth) && len(call.Args) > 1 {
		argIdx = 1
	}
	raw, ok := evalStringExpr(call.Args[argIdx])
	if !ok || strings.TrimSpace(raw) == "" {
		return Anchor{}, false
	}
	var fields []string
	for i := argIdx + 1; i+1 < len(call.Args); i += 2 {
		if k, ok := evalStringExpr(call.Args[i]); ok && isFieldKey(k) {
			fields = append(fields, k)
		}
	}
	pos := fset.Position(call.Pos())
	return buildAnchor(file, pos.Line, curFunc, callee, raw, sev, fields), true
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

// buildAnchor creates a deterministic contract:log:<template_hash> Anchor.
func buildAnchor(file string, line int, fn, logger, raw string, sev Severity, fields []string) Anchor {
	tmpl, segs := NormalizeTemplate(raw)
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
	}
}

// NormalizeTemplate normalizes format verbs and interpolation placeholders into <*>
// and returns the static literal segments between placeholders.
func NormalizeTemplate(raw string) (string, []string) {
	var tmpl strings.Builder
	var segs []string
	var cur strings.Builder
	flushSeg := func() {
		if cur.Len() > 0 {
			segs = append(segs, cur.String())
			cur.Reset()
		}
	}
	emitWild := func() {
		flushSeg()
		tmpl.WriteString("<*>")
	}
	for i := 0; i < len(raw); {
		c := raw[i]
		if c == '%' && i+1 < len(raw) {
			if raw[i+1] == '%' {
				tmpl.WriteByte('%')
				cur.WriteByte('%')
				i += 2
				continue
			}
			if next := consumePrintfVerb(raw, i); next > i {
				emitWild()
				i = next
				continue
			}
		}
		if (c == '$' || c == '#') && i+1 < len(raw) && raw[i+1] == '{' {
			if end := strings.IndexByte(raw[i+2:], '}'); end >= 0 && end < 64 {
				emitWild()
				i += 3 + end
				continue
			}
		}
		if c == '{' {
			if end := strings.IndexByte(raw[i+1:], '}'); end >= 0 && end < 48 {
				inner := raw[i+1 : i+1+end]
				if isPlaceholderBody(inner) {
					emitWild()
					i += 2 + end
					continue
				}
			}
		}
		tmpl.WriteByte(c)
		cur.WriteByte(c)
		i++
	}
	flushSeg()
	return tmpl.String(), segs
}

func consumePrintfVerb(s string, i int) int {
	j := i + 1
	if j < len(s) && s[j] == '(' {
		end := strings.IndexByte(s[j+1:], ')')
		if end < 0 || end > 32 {
			return i
		}
		j += end + 2
	}
	sawSpace, sawOther := false, false
	for j < len(s) && strings.ContainsRune("+-#0 *.0123456789", rune(s[j])) {
		if s[j] == ' ' {
			sawSpace = true
		} else {
			sawOther = true
		}
		j++
	}
	if j >= len(s) {
		return i
	}
	onlySpace := sawSpace && !sawOther
	if s[j] == 'q' {
		if onlySpace {
			return i
		}
		return j + 1
	}
	if s[j] == 't' {
		if j+1 < len(s) && strings.ContainsRune("diuoxX", rune(s[j+1])) {
			return j + 2
		}
		if onlySpace {
			return i
		}
		return j + 1
	}
	for j < len(s) && strings.ContainsRune("hlLzj", rune(s[j])) {
		j++
	}
	if j >= len(s) {
		return i
	}
	if onlySpace && !strings.ContainsRune("diuoxXeEfFgGoO", rune(s[j])) {
		return i
	}
	if strings.ContainsRune("vTtbcdoOqxXUeEfFgGspwriu", rune(s[j])) {
		return j + 1
	}
	return i
}

// isSpecificAnchor reports whether segs has enough static literal content
// (at least 6 static bytes and 3 ASCII alphanumeric bytes) to avoid matching
// arbitrary log lines via punctuation alone.
func isSpecificAnchor(segs []string) bool {
	totalBytes, alnum := 0, 0
	for _, seg := range segs {
		totalBytes += len(seg)
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
				alnum++
			}
		}
	}
	return totalBytes >= 6 && alnum >= 3
}

func isPlaceholderBody(s string) bool {
	if s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '{' || c == '}' || c == '\n' {
			return false
		}
	}
	return true
}

func classifyLogger(recv, meth string) (Severity, bool) {
	m := strings.ToLower(meth)
	r := strings.ToLower(recv)
	switch m {
	case "fatal", "fatalf", "fatalln", "panic", "panicf", "panicln", "critical":
		return SevFatal, true
	case "error", "errorf", "errorln", "err", "errorcontext":
		return SevError, true
	case "warn", "warnf", "warnln", "warning", "warncontext":
		return SevWarn, true
	case "info", "infof", "infoln", "infocontext":
		return SevInfo, true
	case "debug", "debugf", "debugln", "trace", "tracef", "debugcontext":
		return SevDebug, true
	}
	isLogSink := strings.Contains(r, "log") || strings.Contains(r, "zap") ||
		strings.Contains(r, "console") || strings.Contains(r, "tracing") ||
		strings.Contains(r, "klog") || r == "fmt" || r == "errors"
	if isLogSink && (strings.HasPrefix(m, "print") || strings.HasPrefix(m, "log") || m == "msg" || m == "msgf" || m == "new") {
		return SevInfo, true
	}
	if r == "" && (m == "println" || m == "printf" || m == "eprintf" || m == "log" || m == "logf") {
		return SevInfo, true
	}
	return SevUnknown, false
}
