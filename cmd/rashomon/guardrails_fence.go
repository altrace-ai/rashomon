package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	maxFenceFiles     = 8
	maxFenceFileBytes = 256 << 10
)

type fenceRow struct {
	id     string
	clause string
	text   string
	path   string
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
		fenceKeysVal = jsonscan.NewKeySet("id", "clause", "text", "scope", "evidence")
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

// fenceRedirect reads offline .rashomon/knowledge/fence-*.jsonl (and .json)
// sidecars exported by altrace-audit via regfile+jsonscan (zero os/exec, zero
// json.Unmarshal). When an edit removes a fenced guard condition without
// keeping it, emits a model-visible declared-fact redirect citing the commit.
func fenceRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	if len(ch.From) == 0 {
		return steer.Finding{}, false
	}
	removed := strings.Join(ch.From, "\n")
	added := strings.Join(ch.To, "\n")
	if !removesGuardShape(removed, added) {
		return steer.Finding{}, false
	}
	fences := readFenceRows(root, ch.Rel)
	if len(fences) == 0 {
		return steer.Finding{}, false
	}
	fr := fences[0]
	const rule = "chesterton-fence"
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), ch.Rel+":"+fr.id)
	if alreadyGiven(lines, key) {
		return steer.Finding{}, false
	}
	clause := fr.clause
	if clause == "" {
		clause = "guard from incident history (" + fr.id + ") removed"
	}
	bare := "incident-born guard (" + fr.id + ") removed from base hunk"
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), ch.Rel, rule, clause, key)
	if !ok || p.ScopeV5() {
		return f, ok
	}
	f.Record, ok = guardrailRecord(rule, bare)
	return f, ok
}

func removesGuardShape(removed, added string) bool {
	tokens := []string{"if ", "return ", "throw ", "raise ", "Lock(", "lock(", "timeout", "retry", "sleep(", "panic(", "assert"}
	for _, tok := range tokens {
		if strings.Count(removed, tok) > strings.Count(added, tok) {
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

func scanFenceLine(buf []byte, wantRel string) (fenceRow, bool) {
	var sp [5]jsonscan.Span
	if jsonscan.Top(buf, fenceKeySet(), sp[:]) != nil {
		return fenceRow{}, false
	}
	return parseFenceSpans(buf, sp, wantRel)
}

func scanFenceObj(buf []byte, obj jsonscan.Span, wantRel string) (fenceRow, bool) {
	var sp [5]jsonscan.Span
	if jsonscan.Field(buf, obj, fenceKeySet(), sp[:]) != nil {
		return fenceRow{}, false
	}
	return parseFenceSpans(buf, sp, wantRel)
}

func parseFenceSpans(buf []byte, sp [5]jsonscan.Span, wantRel string) (fenceRow, bool) {
	var fr fenceRow
	if sp[0].Kind == jsonscan.String {
		fr.id, _ = jsonscan.DecodeString(buf, sp[0])
	}
	if sp[1].Kind == jsonscan.String {
		fr.clause, _ = jsonscan.DecodeString(buf, sp[1])
	}
	if sp[2].Kind == jsonscan.String {
		fr.text, _ = jsonscan.DecodeString(buf, sp[2])
	}
	matched := false
	if sp[3].Kind == jsonscan.Object {
		var sc [1]jsonscan.Span
		if jsonscan.Field(buf, sp[3], scopeKeySet(), sc[:]) == nil && sc[0].Kind == jsonscan.Array {
			_ = jsonscan.Elements(buf, sc[0], func(el jsonscan.Span) bool {
				if el.Kind == jsonscan.String {
					if p, err := jsonscan.DecodeString(buf, el); err == nil && p == wantRel {
						fr.path = p
						matched = true
						return false
					}
				}
				return true
			})
		}
	}
	if !matched && sp[4].Kind == jsonscan.Array {
		_ = jsonscan.Elements(buf, sp[4], func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.String {
				if ev, err := jsonscan.DecodeString(buf, el); err == nil {
					if p, _, ok := strings.Cut(ev, ":"); ok && p == wantRel {
						fr.path = p
						matched = true
						return false
					}
				}
			}
			return true
		})
	}
	if !matched || fr.id == "" {
		return fenceRow{}, false
	}
	return fr, true
}
