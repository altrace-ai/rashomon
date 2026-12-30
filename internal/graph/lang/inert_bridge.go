package lang

import (
	"math/bits"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// TokenHasher is a zero-allocation 128-bit prefix-framed lexical stream sponge.
// Injective over (tag, lexeme) sequences: tag in [1..254], length-framed before
// bytes, fed in 16-byte lanes through a 256-bit ARX permutation with no
// zero-multiply cancellation.
type TokenHasher struct {
	s0, s1, s2, s3 uint64
	n              uint64
	buf            [256]byte
	used           int
}

const (
	wy0 uint64 = 0xa0761d6478bd642f
	wy1 uint64 = 0xe7037ed1a0b428db
	wy2 uint64 = 0x8ebc6af09c88c6e3
	wy3 uint64 = 0x589965cc75374cc3
)

// Token classes shared across language token hashers.
const (
	TokIdent     byte = 1
	TokNum       byte = 2
	TokStr       byte = 3
	TokOp        byte = 4
	TokPunct     byte = 5
	TokSemi      byte = 6
	TokDirective byte = 7
	TokCgo       byte = 8
	TokIndent    byte = 9
	TokDedent    byte = 10
	TokNewline   byte = 11
	TokEncoding  byte = 12
	TokPragma    byte = 13
	TokOutput    byte = 14
	TokPreproc   byte = 15
	TokDoc       byte = 16
	TokRegex     byte = 17
)

func sipRound(v0, v1, v2, v3 uint64) (uint64, uint64, uint64, uint64) {
	v0 += v1
	v1 = bits.RotateLeft64(v1, 13) ^ v0
	v0 = bits.RotateLeft64(v0, 32)
	v2 += v3
	v3 = bits.RotateLeft64(v3, 16) ^ v2
	v0 += v3
	v3 = bits.RotateLeft64(v3, 21) ^ v0
	v2 += v1
	v1 = bits.RotateLeft64(v1, 17) ^ v2
	v2 = bits.RotateLeft64(v2, 32)
	return v0, v1, v2, v3
}

// Init resets the sponge with a per-language domain seed.
func (h *TokenHasher) Init(langSeed uint64) {
	h.s0 = wy0 ^ langSeed
	h.s1 = wy1 ^ bits.RotateLeft64(langSeed, 17)
	h.s2 = wy2 ^ (langSeed | 1)
	h.s3 = wy3 ^ bits.RotateLeft64(langSeed, 41)
	h.n, h.used = 0, 0
}

// Put writes one typed token slice into the prefix-framed sponge.
func (h *TokenHasher) Put(tag byte, lit []byte) {
	h.putByte(tag)
	if l := len(lit); l < 255 {
		h.putByte(byte(l))
	} else {
		h.putByte(0xff)
		var le [4]byte
		le[0], le[1], le[2], le[3] = byte(l), byte(l>>8), byte(l>>16), byte(l>>24)
		h.write(le[:])
	}
	h.write(lit)
}

func (h *TokenHasher) putByte(b byte) {
	h.buf[h.used] = b
	h.used++
	if h.used == len(h.buf) {
		h.flushFull()
	}
}

func (h *TokenHasher) write(p []byte) {
	for len(p) > 0 {
		n := copy(h.buf[h.used:], p)
		h.used += n
		p = p[n:]
		if h.used == len(h.buf) {
			h.flushFull()
		}
	}
}

func (h *TokenHasher) absorbLane(lo, hi uint64) {
	h.s0 ^= lo
	h.s1 ^= hi
	h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
	h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
}

func (h *TokenHasher) flushFull() {
	for i := 0; i < len(h.buf); i += 16 {
		lo := le64(h.buf[i : i+8])
		hi := le64(h.buf[i+8 : i+16])
		h.absorbLane(lo, hi)
	}
	h.n += uint64(len(h.buf))
	h.used = 0
}

func le64(b []byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

// Sum128 finalizes the sponge into a 128-bit digest.
func (h *TokenHasher) Sum128() [16]byte {
	if h.used > 0 {
		h.n += uint64(h.used)
		clear(h.buf[h.used:])
		for i := 0; i < h.used; i += 16 {
			lo := le64(h.buf[i : i+8])
			hi := le64(h.buf[i+8 : i+16])
			h.absorbLane(lo, hi)
		}
		h.used = 0
	}
	h.s2 ^= 0xff
	h.s0 ^= h.n
	for range 4 {
		h.s0, h.s1, h.s2, h.s3 = sipRound(h.s0, h.s1, h.s2, h.s3)
	}
	f0, f1 := h.s0^h.s2, h.s1^h.s3
	var out [16]byte
	for i := range 8 {
		out[i], out[8+i] = byte(f0>>(8*i)), byte(f1>>(8*i))
	}
	return out
}

// CSTHFunc computes the lexical token digest for rel's contents.
type CSTHFunc func(rel string, src []byte) (sum [16]byte, ok bool)

type csthEntry struct {
	ext string
	fn  CSTHFunc
}

var csthReaders []csthEntry

// RegisterCSTH registers fn for every extension in exts. Called from language
// reader init() functions; allocates no regexps (RES-2).
func RegisterCSTH(exts []string, fn CSTHFunc) {
	for _, ext := range exts {
		csthReaders = append(csthReaders, csthEntry{ext: ext, fn: fn})
	}
}

// CodeTokenDigest computes CSTH_L(src) for rel. ok is false on any lexical
// error, unsupported extension, or ambiguous/fail-closed construct.
func CodeTokenDigest(rel string, src []byte) ([16]byte, bool) {
	ext := strings.ToLower(path.Ext(rel))
	for i := range csthReaders {
		if csthReaders[i].ext == ext {
			return csthReaders[i].fn(rel, src)
		}
	}
	return [16]byte{}, false
}

// TokensIdentical reports whether before and after have identical AST-bearing
// token and compiler-directive streams. Fails closed (false) on any error.
func TokensIdentical(rel string, before, after []byte) bool {
	a, okA := CodeTokenDigest(rel, before)
	if !okA {
		return false
	}
	b, okB := CodeTokenDigest(rel, after)
	return okB && a == b
}

// CoveringTests partitions units into those reached by covering tests and
// uncovered production-only units using the repository graph. If units is empty,
// impacted units are derived from dirty file paths via graph contains/imports edges.
func CoveringTests(root string, dirty, units []string) (covered, uncoveredProd []string, whole bool) {
	if root == "" {
		return nil, nil, false
	}
	base, edges, ok := ScopeEdges(root)
	if !ok || base == "" {
		return nil, nil, false
	}
	hasTest := map[string]bool{}
	fileToUnit := map[string]string{}
	for _, e := range edges {
		if e[1] == "contains" && strings.HasPrefix(e[0], "unit:") && strings.HasPrefix(e[2], "file:") {
			rel := strings.TrimPrefix(e[2], "file:")
			fileToUnit[rel] = e[0]
			if isTestPath(rel) {
				hasTest[e[0]] = true
			}
		}
	}
	if len(units) == 0 && len(dirty) > 0 {
		seen := map[string]bool{}
		for _, rel := range dirty {
			clean := cleanUnit(rel)
			if u, ok := fileToUnit[clean]; ok {
				if _, relDir, ok2 := unitParts(u); ok2 && !seen[relDir] {
					seen[relDir] = true
					units = append(units, u)
				}
				continue
			}
			d := cleanUnit(path.Dir(clean))
			key := d
			if uLang := unitLang(clean); uLang != "" {
				key = "unit:" + uLang + ":" + d
			}
			if !seen[key] {
				seen[key] = true
				units = append(units, key)
			}
		}
	}
	for _, u := range units {
		rel := cleanUnit(u)
		uid := u
		if _, uRel, ok := unitParts(u); ok {
			rel = uRel
		}
		if hasTest[uid] || unitImportedByTested(uid, edges, hasTest) || dirHasTests(filepath.Join(root, filepath.FromSlash(rel))) {
			covered = append(covered, u)
		} else {
			uncoveredProd = append(uncoveredProd, u)
		}
	}
	slices.Sort(covered)
	slices.Sort(uncoveredProd)
	return covered, uncoveredProd, true
}

// PyUnitHasTests checks whether a Python unit on disk (or its project dir)
// holds test files. When the unit directory does not exist on disk (e.g.
// config-only fixture tests), it conservatively returns true.
func PyUnitHasTests(at, unitPath, projDir string) bool {
	uDir := filepath.Join(at, filepath.FromSlash(unitPath))
	if _, err := os.Stat(uDir); os.IsNotExist(err) {
		return true
	}
	if dirHasTests(uDir) || dirHasTests(filepath.Join(uDir, "tests")) {
		return true
	}
	if projDir != "" && projDir != unitPath {
		pDir := filepath.Join(at, filepath.FromSlash(projDir))
		if dirHasTests(pDir) || dirHasTests(filepath.Join(pDir, "tests")) {
			return true
		}
	}
	return false
}

func unitImportedByTested(uid string, edges [][3]string, hasTest map[string]bool) bool {
	up := map[string]string{}
	rev := map[string][]string{}
	children := map[string][]string{}
	for _, e := range edges {
		switch e[1] {
		case "contains", "declares":
			up[e[2]] = e[0]
			children[e[0]] = append(children[e[0]], e[2])
		case "imports", "calls", "may_call", "references", "resolves_to", "may_resolve_to":
			rev[e[2]] = append(rev[e[2]], e[0])
		}
	}
	unitOf := func(id string) string {
		cur := id
		for step := 0; step < 8 && cur != ""; step++ {
			if strings.HasPrefix(cur, "unit:") {
				return cur
			}
			cur = up[cur]
		}
		return ""
	}
	queue := []string{uid}
	for _, f := range children[uid] {
		queue = append(queue, f)
		queue = append(queue, children[f]...)
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		cur := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		if u := unitOf(cur); u != "" && u != uid && hasTest[u] {
			return true
		}
		if strings.HasPrefix(cur, "file:") && isTestPath(strings.TrimPrefix(cur, "file:")) {
			return true
		}
		for _, caller := range rev[cur] {
			if !seen[caller] {
				queue = append(queue, caller)
			}
		}
	}
	return false
}

func dirHasTests(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() && (name == "tests" || name == "__tests__") {
			return true
		}
		if !e.IsDir() && isTestPath(name) {
			return true
		}
	}
	return false
}

func isTestPath(p string) bool {
	low := strings.ToLower(p)
	base := path.Base(low)
	stem := strings.TrimSuffix(base, path.Ext(base))
	return strings.HasSuffix(stem, "_test") || strings.HasPrefix(stem, "test_") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") ||
		strings.HasSuffix(stem, "_spec") || hasDirSegment(path.Dir(low), "tests") ||
		hasDirSegment(path.Dir(low), "__tests__")
}

// DeclProbeSpec returns the candidate validator verbs and wrapper-unwrap
// settings for prog so verify can match HMAC command digests cleanly.
func DeclProbeSpec(prog string) (verbs []string, wrapPrefix string, subs []string) {
	switch path.Base(prog) {
	case "actionlint":
		return []string{""}, "", nil
	case "yamllint", "stylelint", "eslint":
		return []string{"", "-c", "--config"}, "", nil
	case "hadolint":
		return []string{"", "-c"}, "", nil
	case "terraform", "tofu":
		return []string{"validate", "plan"}, "", nil
	case "buf":
		return []string{"lint", "breaking", "build", "generate"}, "", nil
	case "sqlc":
		return []string{"compile", "vet", "generate", "verify"}, "", nil
	case "sqlfluff", "sqruff":
		return []string{"lint", "check"}, "", nil
	case "docker":
		return []string{"compose config", "build", "compose -f"}, "", nil
	case "tsc":
		return []string{"--noEmit", "-p", "--project", ""}, "", nil
	case "go":
		return []string{"vet ./...", "build ./...", "vet", "build"}, "", nil
	case "cargo":
		return []string{"check", "build", "clippy"}, "", nil
	case "npx", "bunx", "pnpx":
		wrapPrefix = path.Base(prog) + " "
	case "pnpm", "yarn":
		wrapPrefix = path.Base(prog) + " exec "
	case "uv", "poetry":
		wrapPrefix = path.Base(prog) + " run "
	default:
		return []string{"", "lint", "check", "validate"}, "", nil
	}
	subs = []string{"actionlint", "yamllint", "hadolint", "stylelint", "eslint", "prettier", "htmlhint", "sqlfluff", "sqruff", "buf", "tsc"}
	return nil, wrapPrefix, subs
}

var v4NonHarnessGateRunners = []string{
	"npm", "pnpm", "yarn", "jest", "vitest", "mocha", "make",
	"ruff", "mypy", "flake8", "golangci-lint", "uv", "poetry",
	"tox", "nox", "phpunit", "pre-commit",
}

// MatchesV4GateConfigRun reports whether argv runs a recognized v4 non-harness
// CI or gate-config validator or runner.
func MatchesV4GateConfigRun(argv []string) bool {
	if MatchesDeclarativeCheck(uint8(DeclCI), argv) || MatchesDeclarativeCheck(uint8(DeclBuildConfig), argv) {
		return true
	}
	argv = unwrapDeclArgv(argv)
	if len(argv) == 0 {
		return false
	}
	return slices.Contains(v4NonHarnessGateRunners, path.Base(argv[0]))
}
