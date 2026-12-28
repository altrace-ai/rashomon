package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The kinds of RuleOrigin.SourceKind (C3, Pre-Freeze Q1). The first three are
// mined or inferred from sessions: a candidate of theirs must hit its target
// failure at least once on replay before it is promoted. The rest are
// declared by a person (a spec author, a session directive) or carried in a
// digest-sealed team pack, and need only never block clean history.
const (
	OriginCorrection = "correction" // learn corrections
	OriginEpisode    = "episode"    // learn mine
	OriginDiagnose   = "diagnose"   // rashomon diagnose
	OriginDeclared   = "declared"   // written by the spec's author
	OriginDirective  = "directive"  // a standing session directive
	OriginTeamPack   = "teampack"   // a digest-sealed altrace team pack
)

// OriginKinds is the closed list of RuleOrigin.SourceKind values. A function,
// not a package variable, so nothing is built at load (RES-2).
func OriginKinds() []string {
	return []string{OriginCorrection, OriginEpisode, OriginDiagnose, OriginDeclared, OriginDirective, OriginTeamPack}
}

// Mined reports whether a rule of this origin was mined or inferred from
// sessions, so its promotion needs TrueHits >= 1 as well as FalseBlocks == 0
// (Q1). A nil origin is a hand-written rule: declared, not mined.
func (o *RuleOrigin) Mined() bool {
	if o == nil {
		return false
	}
	switch o.SourceKind {
	case OriginCorrection, OriginEpisode, OriginDiagnose:
		return true
	}
	return false
}

// originKeys is the keys of an origin object, in RuleOrigin's order.
func originKeys() []string {
	return []string{"source_kind", "source_ref", "valid_from", "invalid_at"}
}

// origin reads a rule's or gate's origin object: source_kind from
// OriginKinds, source_ref plain text of at most MaxWhyRunes runes, and the
// two instants RFC 3339 in UTC.
func (r *reader) origin(n *node) *RuleOrigin {
	f := r.object(n, originKeys()...)
	o := &RuleOrigin{}
	o.SourceKind = field(r, f, "source_kind", true, r.oneOf(OriginKinds()))
	o.SourceRef = field(r, f, "source_ref", false, r.why)
	o.ValidFrom = field(r, f, "valid_from", false, r.instant)
	o.InvalidAt = field(r, f, "invalid_at", false, r.instant)
	return o
}

// instant reads an RFC 3339 instant written in UTC ("Z"), as a team pack's
// expiry is; any other spelling is refused as the wrong type.
func (r *reader) instant(n *node) string {
	s := r.plain(n)
	if r.err != nil {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		r.fail(ReasonType, 0)
		return ""
	}
	return s
}

// WithOrigin is rules with o set on every rule that has none, each a copy;
// the input is not mutated.
func WithOrigin(rules []Rule, o RuleOrigin) []Rule {
	out := slices.Clone(rules)
	for i := range out {
		if out[i].Origin == nil {
			c := o
			out[i].Origin = &c
		}
	}
	return out
}

// MadeID reports whether id is made of plain words or is a tool-generated id
// ending in 8/12 hex digest characters, matching altrace teampack.madeID.
func MadeID(id string) bool {
	for _, p := range [...]string{"-sk-", "-glpat-", "-xox"} {
		if strings.Contains(id, p) {
			return false
		}
	}
	if h, ok := strings.CutPrefix(id, "diagnose-"); ok && len(h) == 12 && lowerHexStr(h) {
		return true
	}
	slug := strings.TrimPrefix(id, "altrace-")
	if i := len(slug) - 9; i >= 2 && slug[i] == '-' && lowerHexStr(slug[i+1:]) && PlainWords(slug[:i], 1) {
		return true
	}
	return PlainWords(id, 2)
}

// PlainWords reports whether s is at least least plain words joined by - or _.
func PlainWords(s string, least int) bool {
	for _, p := range [...]string{"sk-", "rk-", "glpat-", "xox", "key-", "pmak-", "dop_", "shp", "atatt", "xapp-", "akia", "asia", "abia", "acca", "npm_", "hvs", "dapi"} {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	if strings.Trim(s, "-_") != s || strings.Contains(s, "--") || strings.Contains(s, "__") {
		return false
	}
	words := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' })
	return len(words) >= least && !slices.ContainsFunc(words, func(w string) bool { return !plainWordStr(w) })
}

func plainWordStr(w string) bool {
	if w == "" || len(w) >= 20 || w[0] < 'a' || w[0] > 'z' {
		return false
	}
	rest := strings.Trim(w, "abcdefghijklmnopqrstuvwxyz")
	return rest == "" || len(w) <= 10 && strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789") == ""
}

func lowerHexStr(s string) bool { return strings.Trim(s, "0123456789abcdef") == "" }

// WithoutSnakeWords removes standalone pronounceable lower-case snake_case
// identifiers (matching altrace secretshape.snakeWords) before secret checks.
func WithoutSnakeWords(s string) string {
	var b strings.Builder
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] == '_') {
			continue
		}
		tok := s[start:i]
		isCont := func(c byte) bool {
			return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
		}
		prevOK := start == 0 || !isCont(s[start-1])
		nextOK := i == len(s) || !isCont(s[i])
		if !(prevOK && nextOK && isSnakeWords(tok)) {
			b.WriteString(tok)
		}
		if i < len(s) {
			b.WriteByte(s[i])
		}
		start = i + 1
	}
	return b.String()
}

func isSnakeWords(run string) bool {
	if !strings.Contains(run, "_") || strings.HasPrefix(run, "dop_") || strings.HasPrefix(run, "npm_") {
		return false
	}
	for _, w := range strings.FieldsFunc(run, func(r rune) bool { return r == '_' }) {
		consonants := 0
		for i := 0; i < len(w); i++ {
			c := w[i]
			if c < 'a' || c > 'z' {
				return false
			}
			if strings.IndexByte("aeiouy", c) >= 0 {
				consonants = 0
			} else if consonants++; consonants > 5 {
				return false
			}
		}
		if w == "" {
			return false
		}
	}
	return true
}

// AllowedPathSegment reports whether seg in path segs is a plain multi-word
// file slug or a studio-compiled guard/policy/workflow path segment.
func AllowedPathSegment(segs []string, i int, seg string) bool {
	stem := seg
	if dot := strings.LastIndexByte(seg, '.'); dot > 0 {
		ext := seg[dot+1:]
		if len(ext) > 0 && len(ext) <= 8 && strings.Trim(ext, "abcdefghijklmnopqrstuvwxyz0123456789") == "" {
			stem = seg[:dot]
			if PlainWords(stem, 2) {
				return true
			}
		}
	} else if PlainWords(stem, 2) {
		return true
	}
	if i != 2 || len(segs) < 3 {
		return false
	}
	slug, ok := segs[2], false
	switch segs[0] + "/" + segs[1] {
	case ".altrace/guards":
		slug, ok = strings.CutSuffix(slug, ".sh")
	case ".altrace/policies":
		slug, ok = strings.CutSuffix(slug, ".cedar")
	case ".claude/skills":
		ok = len(segs) > 3
	case ".github/workflows":
		if slug, ok = strings.CutPrefix(slug, "guard-"); ok {
			slug, ok = strings.CutSuffix(slug, ".yml")
		}
	}
	n := len(slug) - 9
	return ok && n >= 2 && slug[n] == '-' && lowerHexStr(slug[n+1:]) && PlainWords(slug[:n], 1)
}

// HasMixedKey40 reports a 40-byte mixed upper/lower/digit base64-like key run.
func HasMixedKey40(s string) bool {
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && (s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9' || s[i] == '/' || s[i] == '+') {
			continue
		}
		if i-start == 40 {
			var u, l, d bool
			for j := start; j < i; j++ {
				c := s[j]
				u, l, d = u || (c >= 'A' && c <= 'Z'), l || (c >= 'a' && c <= 'z'), d || (c >= '0' && c <= '9')
			}
			if u && l && d {
				return true
			}
		}
		start = i + 1
	}
	return false
}

// SHIM-DELETE-AT-LANE6: pure helper used by knowledge.Rules shim until Merge Step 6.
func ShimCompileDecisionRow(rowID, clause, title, srcFile, srcRow string, appliesTo []string, preds [][2]string, taken map[string]bool) ([]Rule, [][2]string) {
	clean := func(s string) string {
		return strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, s))
	}
	clip := func(s string, runes int) string {
		for i := range s {
			if runes == 0 {
				return strings.TrimSpace(s[:i])
			}
			runes--
		}
		return strings.TrimSpace(s)
	}
	ruleID := func(id, tag string, i int) string {
		suffix := "-" + strconv.Itoa(i)
		if tag != "" {
			suffix = "-" + tag + suffix
		}
		b := []byte("k-")
		for _, c := range []byte(strings.ToLower(id)) {
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
				b = append(b, c)
			} else {
				b = append(b, '-')
			}
		}
		if max := MaxIDBytes - len(suffix); len(b) > max {
			b = b[:max]
		}
		return string(b) + suffix
	}
	why := clean(clause)
	if why == "" {
		why = clean(title)
	}
	why = clip(why, MaxWhyRunes)
	var rs []Rule
	var idx []int
	var refused [][2]string
	for i, p := range preds {
		switch {
		case !slices.Contains(RulePredicates, p[0]):
			refused = append(refused, [2]string{p[0], "predicate is not in spec.RulePredicates"})
		case why == "":
			refused = append(refused, [2]string{p[0], "row has no statement (clause and title are empty)"})
		default:
			r := Rule{
				ID: ruleID(rowID, "", i), Kind: string(Decision), Why: why,
				HardControl: "rashomon compiled this rule from approved knowledge row " + clip(clean(rowID), 60) + "; it is a nudge and blocks nothing",
				Predicate:   p[0], AppliesTo: slices.Clone(appliesTo), Source: rowID,
			}
			if p[0] == PredicatePathsUntouched && p[1] != "" {
				r.Paths = []string{p[1]}
			}
			rs, idx = append(rs, r), append(idx, i)
		}
	}
	for n := 0; slices.ContainsFunc(rs, func(r Rule) bool { return taken[r.ID] }); n++ {
		s := rowID + "\x00" + srcFile + "\x00" + srcRow
		if n > 0 {
			s += "\x00" + strconv.Itoa(n)
		}
		sum := sha256.Sum256([]byte(s))
		tag := hex.EncodeToString(sum[:4])
		for j := range rs {
			rs[j].ID = ruleID(rowID, tag, idx[j])
		}
	}
	for _, r := range rs {
		taken[r.ID] = true
	}
	return rs, refused
}
