package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
)

const (
	maxFenceFiles     = 8
	maxFenceFileBytes = 256 << 10
)

// fenceRow is one fence of a file: its id, its words, its sha256 content
// digest, and the line its evidence gives the guard, 0 for none.
type fenceRow struct {
	id     string
	clause string
	digest string
	line   int
}

var (
	fenceKeysOnce sync.Once
	fenceKeysVal  *jsonscan.KeySet
	scopeKeysOnce sync.Once
	scopeKeysVal  *jsonscan.KeySet
	fileRowsOnce  sync.Once
	fileRowsVal   *jsonscan.KeySet
)

func fenceKeySet() *jsonscan.KeySet {
	fenceKeysOnce.Do(func() {
		fenceKeysVal = jsonscan.NewKeySet("id", "clause", "scope", "evidence")
	})
	return fenceKeysVal
}

func scopeKeySet() *jsonscan.KeySet {
	scopeKeysOnce.Do(func() {
		scopeKeysVal = jsonscan.NewKeySet("paths")
	})
	return scopeKeysVal
}

func fileRowsKeySet() *jsonscan.KeySet {
	fileRowsOnce.Do(func() {
		fileRowsVal = jsonscan.NewKeySet("rows")
	})
	return fileRowsVal
}

// fenceHit is a guard the change took out or altered that an incident put
// there. Three things say so, the nearest first: a comment right above the
// guard (inlineFence), a .rashomon/knowledge/fence-* sidecar altrace-audit
// exported, read with regfile and jsonscan alone, and, for a file with no
// sidecar, the repair in the project's own history (gitFenceRow), so the note
// needs no export run first.
func fenceHit(root string, c railChange) (railHit, bool) {
	return fenceHitTrusted(root, hook.TrustedRoot{}, c)
}

func fenceHitTrusted(root string, trustRoot hook.TrustedRoot, c railChange) (railHit, bool) {
	if !removesGuardShape(c.was, c.now) {
		return railHit{}, false
	}
	hit := railHit{kind: "chesterton-fence"}
	if id, cond, ok := inlineFence(c.was, c.now); ok {
		named := "fenced guard"
		if id != "" {
			named += " (" + id + ")"
		}
		hit.subject, hit.bare = id+":"+cond, "a guard an incident comment fences altered"
		hit.clauses = []string{named + " altered from " + cond, named + " altered"}
		return hit, true
	}
	fences := trustedFenceRows(root, trustRoot, readFenceRows(root, c.rel))
	for _, fr := range fences {
		if fr.line > 0 && stillThere(c.was, c.now, fr.line) {
			continue
		}
		gone := "guard from incident history (" + fr.id + ") removed"
		hit.subject, hit.bare = fr.id, "incident-born guard ("+fr.id+") removed from base hunk"
		if hit.clauses = []string{gone}; fr.clause != "" {
			if ap, ok := render.SanitizeClause(fr.clause); ok {
				hit.clauses = []string{string(ap), gone}
			}
		}
		return hit, true
	}
	if len(fences) > 0 {
		return railHit{}, false
	}
	fr, ok := gitFenceRow(root, c)
	hit.subject, hit.bare, hit.clauses = fr.id, "incident-born guard ("+fr.id+") removed from base hunk", []string{fr.clause}
	return hit, ok
}

func trustedFenceRows(root string, trustRoot hook.TrustedRoot, rows []fenceRow) []fenceRow {
	if len(rows) == 0 {
		return nil
	}
	kb, kbOK := hook.KnowBindingsAt(trustRoot)
	if !kbOK || kb == nil || len(kb.Bindings) == 0 {
		return nil
	}
	repo := baseline.Key(root)
	if repo == "" {
		return nil
	}
	var out []fenceRow
	for _, fr := range rows {
		if fenceRowTrusted(kb, repo, fr) {
			out = append(out, fr)
		}
	}
	return out
}

func (r *rail) knowTrustRoot() hook.TrustedRoot {
	if r == nil || r.st == nil {
		return hook.TrustedRoot{}
	}
	if b, err := hook.ReadKnowBindings(r.st.Root()); err != nil || len(b.Bindings) == 0 {
		return hook.TrustedRoot{}
	}
	run, err := r.st.ReadRunConsistent(r.call.Session, hook.SteerReadBudget)
	if err != nil {
		return hook.TrustedRoot{}
	}
	return hook.TrustRoot(run, r.st.Root(), r.call.Seq)
}

// stillThere reports that line n of was, a guard's, still stands in now.
func stillThere(was, now string, n int) bool {
	lines := strings.Split(was, "\n")
	if n > len(lines) || !removesGuardShape(lines[n-1], "") {
		return false
	}
	guard := strings.TrimSpace(lines[n-1])
	return slices.ContainsFunc(strings.Split(now, "\n"), func(l string) bool { return strings.TrimSpace(l) == guard })
}

// inlineFence is the first guard of was that a comment right above it lays to
// an incident and that now has no more as it was: the incident's id, "" for one
// the comment does not number, and the condition as it stood. Where the
// comment still stands, the guard under it is the one compared.
func inlineFence(was, now string) (id, cond string, ok bool) {
	old, cur := strings.Split(was, "\n"), strings.Split(now, "\n")
	for i, line := range old {
		if cond = guardCondition(line); cond == "" {
			continue
		}
		top := i
		for top > 0 && commentLine(old[top-1]) {
			top--
		}
		block := strings.Join(old[top:i], "\n")
		if !strings.Contains(block, "Incident ") && !strings.Contains(block, "INC-") && !strings.Contains(block, "Do not remove this guard") {
			continue
		}
		if stands := func() bool {
			for k, l := range cur {
				if strings.TrimSpace(l) != strings.TrimSpace(old[top]) {
					continue
				}
				for k < len(cur) && commentLine(cur[k]) {
					k++
				}
				return k < len(cur) && guardCondition(cur[k]) == cond
			}
			return slices.ContainsFunc(cur, func(l string) bool { return guardCondition(l) == cond })
		}(); stands {
			continue
		}
		if at := strings.Index(block, "INC-"); at >= 0 {
			end := at + len("INC-")
			for end < len(block) && block[end] >= '0' && block[end] <= '9' {
				end++
			}
			if end > at+len("INC-") {
				id = block[at:end]
			}
		}
		return id, cond, true
	}
	return "", "", false
}

// guardCondition is the condition of a line that opens an if, its spaces made
// one, "" for any other line.
func guardCondition(line string) string {
	line = strings.TrimSpace(line)
	rest, ok := strings.CutPrefix(line, "if")
	if !ok || rest == "" || rest[0] != ' ' && rest[0] != '(' {
		return ""
	}
	rest = strings.TrimRight(strings.TrimSpace(rest), "{: ")
	return strings.Join(strings.Fields(rest), " ")
}

func commentLine(line string) bool {
	line = strings.TrimSpace(line)
	for _, open := range [...]string{"//", "#", "/*", "*", "--"} {
		if strings.HasPrefix(line, open) {
			return true
		}
	}
	return false
}

// gitFenceRow is the fence the repository's own commits hold for a guard the
// change took out: the repair that put the line in, read from .git with no git
// run and nothing written. Its id is the commit's short name alone, which is
// all the record form holds; the clause carries the commit's subject only as
// the sanitizer leaves it, and a subject it refuses or rewrites is left out
// rather than said in other words.
func gitFenceRow(root string, c railChange) (fenceRow, bool) {
	gitDir, common, ok := baseline.GitDirs(root)
	if !ok {
		return fenceRow{}, false
	}
	sha, subj, ok := lang.FindIncidentFence(gitDir, common, c.rel, []string{c.was}, []string{c.now})
	if !ok {
		return fenceRow{}, false
	}
	clause := "guard introduced by incident commit " + sha + " removed"
	if subj != "" {
		full := "guard introduced by commit " + sha + " (" + subj + ") removed"
		if san, ok := render.SanitizeClause(full); ok && string(san) == full {
			clause = full
		}
	}
	return fenceRow{id: "git-" + sha, clause: clause}, true
}

// removesGuardShape reports a change that has fewer of a guard's words than
// there were, or an if whose condition no line has as it was: another operator
// in it, or a "!" taken off, lets through what it stopped.
func removesGuardShape(removed, added string) bool {
	tokens := []string{"if ", "return ", "throw ", "raise ", "Lock(", "lock(", "timeout", "retry", "sleep(", "panic(", "assert"}
	for _, tok := range tokens {
		if strings.Count(removed, tok) > strings.Count(added, tok) {
			return true
		}
	}
	var kept map[string]bool
	for line := range strings.Lines(removed) {
		cond := guardCondition(line)
		if cond == "" {
			continue
		}
		if kept == nil {
			kept = map[string]bool{}
			for l := range strings.Lines(added) {
				kept[guardCondition(l)] = true
			}
		}
		if !kept[cond] {
			return true
		}
	}
	return false
}

func readFenceRows(root, rel string) []fenceRow {
	dir := filepath.Join(root, filepath.FromSlash(knowledge.Dir))
	d, err := regfile.OpenDir(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(64)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	var out []fenceRow
	read := 0
	for _, e := range entries {
		if e.IsDir() || read >= maxFenceFiles {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "fence-") {
			continue
		}
		isJSONL := strings.HasSuffix(name, ".jsonl")
		isJSON := strings.HasSuffix(name, ".json")
		if !isJSONL && !isJSON {
			continue
		}
		b, err := regfile.ReadCapped(filepath.Join(dir, name), maxFenceFileBytes)
		if err != nil {
			continue
		}
		read++
		if isJSONL {
			for _, ln := range bytes.Split(b, []byte("\n")) {
				ln = bytes.TrimSpace(ln)
				if len(ln) == 0 {
					continue
				}
				if fr, ok := scanFenceLine(ln, rel); ok {
					out = append(out, fr)
				}
			}
			continue
		}
		var top [1]jsonscan.Span
		if jsonscan.Top(b, fileRowsKeySet(), top[:]) == nil && top[0].Kind == jsonscan.Array {
			_ = jsonscan.Elements(b, top[0], func(el jsonscan.Span) bool {
				if el.Kind == jsonscan.Object {
					if fr, ok := scanFenceObj(b, el, rel); ok {
						out = append(out, fr)
					}
				}
				return len(out) < 16
			})
		}
	}
	return out
}

var (
	knowRowKeysOnce sync.Once
	knowRowKeysVal  *jsonscan.KeySet
	srcKeysOnce     sync.Once
	srcKeysVal      *jsonscan.KeySet
	predKeysOnce    sync.Once
	predKeysVal     *jsonscan.KeySet
)

func knowRowKeySet() *jsonscan.KeySet {
	knowRowKeysOnce.Do(func() {
		knowRowKeysVal = jsonscan.NewKeySet("id", "kind", "title", "clause", "text", "source", "status", "tier", "evidence", "predicates", "invalid_at")
	})
	return knowRowKeysVal
}

func srcKeySet() *jsonscan.KeySet {
	srcKeysOnce.Do(func() {
		srcKeysVal = jsonscan.NewKeySet("file", "row")
	})
	return srcKeysVal
}

func predKeySet() *jsonscan.KeySet {
	predKeysOnce.Do(func() {
		predKeysVal = jsonscan.NewKeySet("kind", "arg")
	})
	return predKeysVal
}

func fenceRowDeclDigest(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	var sp [11]jsonscan.Span
	if jsonscan.Top(raw, knowRowKeySet(), sp[:]) != nil {
		return ""
	}
	var r knowledge.Row
	r.ID = spanText(raw, sp[0])
	r.Kind = spanText(raw, sp[1])
	r.Title = spanText(raw, sp[2])
	r.Clause = spanText(raw, sp[3])
	r.Text = spanText(raw, sp[4])
	if sp[5].Kind == jsonscan.Object {
		var src [2]jsonscan.Span
		if jsonscan.Field(raw, sp[5], srcKeySet(), src[:]) == nil {
			r.Source.File = spanText(raw, src[0])
			r.Source.Row = spanText(raw, src[1])
		}
	}
	r.Status = spanText(raw, sp[6])
	r.Tier = spanText(raw, sp[7])
	if sp[8].Kind == jsonscan.Array {
		r.Evidence = []string{}
		_ = jsonscan.Elements(raw, sp[8], func(el jsonscan.Span) bool {
			r.Evidence = append(r.Evidence, spanText(raw, el))
			return true
		})
	}
	if sp[9].Kind == jsonscan.Array {
		r.Predicates = []knowledge.Predicate{}
		_ = jsonscan.Elements(raw, sp[9], func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.Object {
				var ps [2]jsonscan.Span
				if jsonscan.Field(raw, el, predKeySet(), ps[:]) == nil {
					r.Predicates = append(r.Predicates, knowledge.Predicate{Kind: spanText(raw, ps[0]), Arg: spanText(raw, ps[1])})
				}
			}
			return true
		})
	}
	r.InvalidAt = spanText(raw, sp[10])
	return hook.KnowRowDeclDigest(r)
}

func scanFenceLine(buf []byte, wantRel string) (fenceRow, bool) {
	var sp [4]jsonscan.Span
	if jsonscan.Top(buf, fenceKeySet(), sp[:]) != nil {
		return fenceRow{}, false
	}
	fr, ok := parseFenceSpans(buf, sp, wantRel)
	if ok {
		fr.digest = fenceRowDeclDigest(buf)
	}
	return fr, ok
}

func scanFenceObj(buf []byte, obj jsonscan.Span, wantRel string) (fenceRow, bool) {
	var sp [4]jsonscan.Span
	if jsonscan.Field(buf, obj, fenceKeySet(), sp[:]) != nil {
		return fenceRow{}, false
	}
	fr, ok := parseFenceSpans(buf, sp, wantRel)
	if ok {
		fr.digest = fenceRowDeclDigest(obj.Raw(buf))
	}
	return fr, ok
}

func parseFenceSpans(buf []byte, sp [4]jsonscan.Span, wantRel string) (fenceRow, bool) {
	fr := fenceRow{id: spanText(buf, sp[0]), clause: spanText(buf, sp[1])}
	matched := false
	if sp[2].Kind == jsonscan.Object {
		var sc [1]jsonscan.Span
		if jsonscan.Field(buf, sp[2], scopeKeySet(), sc[:]) == nil && sc[0].Kind == jsonscan.Array {
			_ = jsonscan.Elements(buf, sc[0], func(el jsonscan.Span) bool {
				matched = matched || spanText(buf, el) == wantRel
				return !matched
			})
		}
	}
	if sp[3].Kind == jsonscan.Array {
		_ = jsonscan.Elements(buf, sp[3], func(el jsonscan.Span) bool {
			p, at, ok := strings.Cut(spanText(buf, el), ":")
			if !ok || p != wantRel {
				return true
			}
			matched = true
			fr.line, _ = strconv.Atoi(at)
			return false
		})
	}
	if !matched || fr.id == "" {
		return fenceRow{}, false
	}
	return fr, true
}
