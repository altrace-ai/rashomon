package wiregraph

import (
	"bytes"
	"encoding/hex"
	"strings"
	"time"
)

const (
	maxFenceCommits = 48
	maxFenceRead    = 8 << 20
	maxFenceTime    = 45 * time.Millisecond
	maxFenceLines   = 32
	minFenceLine    = 10
	maxFenceLine    = 200
	maxFenceSubject = 512
	maxFenceHint    = 72
	fenceSHA        = 12
)

var fenceGuards = [...]string{
	"if ", "throw ", "raise ", "Lock(", "lock(", "timeout", "retry", "sleep(", "panic(", "assert",
	"return nil", "return err", "return 0", "return false", "return \"\"", "return http.",
}

var (
	fenceSignals = [...]string{
		"hotfix", "revert", "reverts", "cve-", "security", "incident", "regression",
		"panic", "panics", "deadlock", "overflow", "race", "races", "bypass",
		"fix", "fixes", "fixed", "bug", "bugs", "guard", "guards",
	}
	fenceNot = [...]string{
		"feat", "docs", "style", "chore", "test", "refactor", "fixup!", "squash!", "merge branch",
	}
	fenceTrivial = [...]string{
		"fix typo", "fix lint", "fix format", "fix comment", "fix doc", "fix import", "fix test", "fixed-width",
	}
)

// FindIncidentFence finds a repair commit in the last maxFenceCommits first
// parents that introduced a guard line removed from rel without keeping its
// condition in added. It uses pure-Go regfile object reads with zero git exec.
func FindIncidentFence(gitDir, common, rel string, removed, added []string) (shortSHA, hint string, ok bool) {
	deadline := time.Now().Add(maxFenceTime)
	cands := fenceCandidates(removed, added)
	if len(cands) == 0 || time.Now().After(deadline) {
		return "", "", false
	}
	_, head := Head(gitDir, common)
	id, ok := parseID(head)
	if !ok || time.Now().After(deadline) {
		return "", "", false
	}
	o := OpenObjects(common)
	defer o.Close()
	o.left = maxFenceRead
	var raw []byte
	for n := 0; n < maxFenceCommits && time.Now().Before(deadline); n++ {
		if raw == nil {
			if raw = o.commitText(id); raw == nil {
				return "", "", false
			}
		}
		c := parseCommit(string(raw))
		if len(c.parents) == 0 {
			return "", "", false
		}
		subject := subjectOf(raw)
		raw = nil
		if len(c.parents) == 1 && incidentSubject(subject) && time.Now().Before(deadline) {
			if raw = o.commitText(c.parents[0]); raw == nil {
				return "", "", false
			}
			born, err := o.bornIn(c.tree, parseCommit(string(raw)).tree, rel, cands)
			if err != nil {
				return "", "", false
			}
			if born {
				return hex.EncodeToString(id[:])[:fenceSHA], fenceHint(subject), true
			}
		}
		id = c.parents[0]
	}
	return "", "", false
}

func fenceCandidates(removed, added []string) []string {
	var out []string
	var still map[string]bool
	addedAll := strings.Join(added, "\n")
	for _, hunk := range removed {
		for line := range strings.Lines(hunk) {
			line = strings.TrimSpace(line)
			if len(line) < minFenceLine || len(line) > maxFenceLine || isCommentLine(line) || !guards(line) {
				continue
			}
			if still == nil {
				still = map[string]bool{}
				for _, kept := range added {
					for l := range strings.Lines(kept) {
						still[strings.TrimSpace(l)] = true
					}
				}
			}
			if still[line] || conditionPreserved(line, addedAll) {
				continue
			}
			still[line] = true
			if out = append(out, line); len(out) == maxFenceLines {
				return out
			}
		}
	}
	return out
}

func isCommentLine(line string) bool {
	return strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#") ||
		strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "*")
}

// conditionPreserved checks whether an `if <cond>` guard was simply merged or
// strengthened into a compound condition in added.
func conditionPreserved(line, addedAll string) bool {
	if !strings.HasPrefix(line, "if ") || addedAll == "" {
		return false
	}
	cond := strings.TrimSpace(strings.TrimPrefix(line, "if "))
	cond = strings.TrimSpace(strings.TrimSuffix(cond, "{"))
	cond = strings.TrimSpace(strings.TrimSuffix(cond, ":"))
	cond = strings.TrimSpace(strings.TrimPrefix(cond, "("))
	cond = strings.TrimSpace(strings.TrimSuffix(cond, ")"))
	return len(cond) >= 6 && strings.Contains(addedAll, cond)
}

func guards(line string) bool {
	for _, g := range fenceGuards {
		if strings.Contains(line, g) {
			return true
		}
	}
	return false
}

func (o *Objects) commitText(id objectID) []byte {
	typ, b, err := o.object(id, 0)
	if err != nil || typ != "commit" {
		return nil
	}
	return b
}

func subjectOf(raw []byte) string {
	_, msg, ok := bytes.Cut(raw, []byte("\n\n"))
	if !ok {
		return ""
	}
	line, _, _ := bytes.Cut(bytes.TrimLeft(msg, "\n"), []byte{'\n'})
	if len(line) > maxFenceSubject {
		line = line[:maxFenceSubject]
	}
	return strings.TrimSpace(string(line))
}

func incidentSubject(subject string) bool {
	low := strings.ToLower(subject)
	for _, p := range fenceNot {
		if strings.HasPrefix(low, p) {
			return false
		}
	}
	for _, t := range fenceTrivial {
		if strings.Contains(low, t) {
			return false
		}
	}
	for _, w := range fenceSignals {
		for at := 0; ; {
			i := strings.Index(low[at:], w)
			if i < 0 {
				break
			}
			i += at
			end := i + len(w)
			at = end
			if i > 0 && alnumByte(low[i-1]) {
				continue
			}
			if !strings.HasSuffix(w, "-") && end < len(low) && alnumByte(low[end]) {
				continue
			}
			return true
		}
	}
	return false
}

func alnumByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func (o *Objects) fileID(tree objectID, rel string) (objectID, bool, error) {
	at, segs := tree, strings.Split(rel, "/")
	for i, seg := range segs {
		es, err := o.tree(at)
		if err != nil {
			return objectID{}, false, err
		}
		found := false
		for _, e := range es {
			if last := i == len(segs)-1; e.name == seg && (last && e.file || !last && e.dir) {
				at, found = e.id, true
				break
			}
		}
		if !found {
			return objectID{}, false, nil
		}
	}
	return at, true, nil
}

func (o *Objects) bornIn(child, parent objectID, rel string, cands []string) (bool, error) {
	if child == parent {
		return false, nil
	}
	at, ok, err := o.fileID(child, rel)
	if err != nil || !ok {
		return false, err
	}
	was, had, err := o.fileID(parent, rel)
	if err != nil || had && was == at {
		return false, err
	}
	now, err := o.blob(at)
	if err != nil {
		return false, err
	}
	in, some := held(now, cands)
	if !some {
		return false, nil
	}
	before := make([]bool, len(cands))
	if had {
		b, err := o.blob(was)
		if err != nil {
			return false, err
		}
		before, _ = held(b, cands)
	}
	for i := range cands {
		if in[i] && !before[i] {
			return true, nil
		}
	}
	return false, nil
}

func held(b []byte, cands []string) (has []bool, some bool) {
	has = make([]bool, len(cands))
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte{'\n'})
		b = rest
		if line = bytes.TrimSpace(line); len(line) < minFenceLine || len(line) > maxFenceLine {
			continue
		}
		for i, c := range cands {
			if string(line) == c {
				has[i], some = true, true
			}
		}
	}
	return has, some
}

func fenceHint(subject string) string {
	var b strings.Builder
	blank := true
	for i := 0; i < len(subject) && b.Len() < maxFenceHint; i++ {
		c := subject[i]
		if alnumByte(c) || strings.IndexByte(".,:;-_/+=", c) >= 0 {
			b.WriteByte(c)
			blank = false
			continue
		}
		if !blank {
			b.WriteByte(' ')
			blank = true
		}
	}
	return strings.TrimSpace(b.String())
}
