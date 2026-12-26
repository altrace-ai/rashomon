package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/internal/graph"
	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/hook"
	"github.com/altrace-ai/rashomon/internal/intent"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/steer"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/toolchain"
)

const (
	maxTelemetryFiles = 24
	maxTelemetryBytes = 128 << 10
	maxTelemetryDepth = 4
)

// domainRedirect executes Phase 3B/3C high-precision domain packs, local
// Telemetry Contract Index checks, graph-backed transitive async-blocking
// checks, and O1 closed-vocab sibling-invariant parity checks.
func domainRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	tr := toolchain.Open(root)
	dch := lang.DomainChange{
		Rel:                 ch.Rel,
		Src:                 ch.Src,
		From:                ch.From,
		To:                  ch.To,
		Whole:               ch.Whole,
		GoUnder122:          lang.GoUnder122(tr),
		HasVettedHTTPClient: repoHasVettedHTTP(root),
		RoomSchemaVersion:   repoRoomVersion(root),
	}
	if df, ok := lang.ScanDomain(dch); ok {
		return emitDomainFinding(st, p, call, ch.Rel, df.Rule, df.Clause, lines)
	}
	if metric, alertRef, ok := checkTelemetryContract(root, ch); ok {
		shownMetric := strings.ReplaceAll(metric, "_", ".")
		shownRef := alertRef
		if len(shownRef) >= 20 {
			shownRef = strings.ReplaceAll(shownRef, "/", " / ")
		}
		clause := "dropped metric " + shownMetric + " referenced by alert " + shownRef
		return emitDomainFinding(st, p, call, ch.Rel, "obs-alert-blind", clause, lines)
	}
	if rule, clause, ok := checkGraphInvariants(root, ch); ok {
		return emitDomainFinding(st, p, call, ch.Rel, rule, clause, lines)
	}
	return steer.Finding{}, false
}

func emitDomainFinding(st *store.Store, p *hook.Post, call hook.CallFacts, rel, rule, clause string, lines [][]byte) (steer.Finding, bool) {
	key := guardrailKeyPrefix + rule + ":" + intent.PathDigest(st.Key(), rel)
	if alreadyGiven(lines, key) {
		return steer.Finding{}, false
	}
	f, ok := buildGuardrailFinding(st, call, p.ScopeV5(), rel, rule, clause, key)
	if !ok || p.ScopeV5() {
		return f, ok
	}
	f.Record, ok = guardrailRecord(rule, "domain rule "+rule+" triggered")
	return f, ok
}

func checkTelemetryContract(root string, ch lang.LandedChange) (metric, alertRef string, ok bool) {
	if len(ch.From) == 0 {
		return "", "", false
	}
	removed := strings.Join(ch.From, "\n")
	added := strings.Join(ch.To, "\n")
	if !strings.Contains(removed, "_total") && !strings.Contains(removed, "_seconds") &&
		!strings.Contains(removed, "_count") && !strings.Contains(removed, "_bytes") &&
		!strings.Contains(removed, "_errors") {
		return "", "", false
	}
	alerts := scanAlertMetrics(root)
	for _, sib := range workspaceSiblings(root) {
		for k, v := range scanAlertMetrics(sib) {
			if _, exists := alerts[k]; !exists {
				alerts[k] = filepath.Base(sib) + "/" + v
			}
		}
	}
	if len(alerts) == 0 {
		return "", "", false
	}
	return lang.TelemetryContractBroken(alerts, removed, added)
}

func scanAlertMetrics(root string) map[string]string {
	out := map[string]string{}
	seen := 0
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > maxTelemetryDepth || seen >= maxTelemetryFiles {
			return
		}
		d, err := regfile.OpenDir(dir)
		if err != nil {
			return
		}
		entries, err := d.ReadDir(128)
		_ = d.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return
		}
		for _, e := range entries {
			if seen >= maxTelemetryFiles {
				return
			}
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				continue
			}
			full := filepath.Join(dir, name)
			if e.IsDir() {
				walk(full, depth+1)
				continue
			}
			rel, err := filepath.Rel(root, full)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			slash := filepath.ToSlash(rel)
			if !lang.IsTelemetryFile(slash) {
				continue
			}
			b, err := regfile.ReadCapped(full, maxTelemetryBytes)
			if err != nil {
				continue
			}
			seen++
			for k, v := range lang.ExtractAlertMetrics(slash, b) {
				if _, exists := out[k]; !exists {
					out[k] = v
				}
			}
		}
	}
	walk(root, 0)
	return out
}

var (
	wsReposOnce sync.Once
	wsReposVal  *jsonscan.KeySet
	wsPathOnce  sync.Once
	wsPathVal   *jsonscan.KeySet
)

func workspaceSiblings(root string) []string {
	wsPath := filepath.Join(root, ".rashomon", "workspace.json")
	b, err := regfile.ReadCapped(wsPath, 64<<10)
	if err != nil {
		return nil
	}
	wsReposOnce.Do(func() { wsReposVal = jsonscan.NewKeySet("repos") })
	wsPathOnce.Do(func() { wsPathVal = jsonscan.NewKeySet("path") })
	var sp [1]jsonscan.Span
	if jsonscan.Top(b, wsReposVal, sp[:]) != nil || sp[0].Kind != jsonscan.Array {
		return nil
	}
	var out []string
	_ = jsonscan.Elements(b, sp[0], func(el jsonscan.Span) bool {
		if el.Kind != jsonscan.Object {
			return true
		}
		var ps [1]jsonscan.Span
		if jsonscan.Field(b, el, wsPathVal, ps[:]) == nil && ps[0].Kind == jsonscan.String {
			if p, err := jsonscan.DecodeString(b, ps[0]); err == nil && p != "" && p != root {
				if info, err := os.Stat(p); err == nil && info.IsDir() {
					out = append(out, p)
				}
			}
		}
		return len(out) < 8
	})
	return out
}

func checkGraphInvariants(root string, ch lang.LandedChange) (rule, clause string, ok bool) {
	gs, hdr, err := graph.LoadFile(root)
	if err != nil || gs == nil {
		return "", "", false
	}
	rev := graph.RevCommit(hdr.Rev.Commit)
	nodes := gs.Nodes(rev)
	added := strings.Join(ch.To, "\n")
	// 1. Transitive blocking-in-async chain on newly added async root/call.
	if lang.AsyncSinkHit("root", added) || lang.AsyncSinkHit("sink", added) {
		roots, sinks, barriers := map[string]bool{}, map[string]bool{}, map[string]bool{}
		edges := map[string][]string{}
		for _, n := range nodes {
			if n.Attrs == nil {
				continue
			}
			label := n.Attrs["name"] + " " + n.Attrs["sig"] + " " + string(n.ID)
			if lang.AsyncSinkHit("root", label) || n.Attrs["async"] == "true" {
				roots[string(n.ID)] = true
			}
			if lang.AsyncSinkHit("sink", label) || n.Attrs["blocking_sink"] == "true" {
				sinks[string(n.ID)] = true
			}
			if lang.AsyncSinkHit("barrier", label) {
				barriers[string(n.ID)] = true
			}
		}
		for _, e := range gs.Edges(rev) {
			if e.Pred == graph.Calls {
				edges[string(e.Src)] = append(edges[string(e.Src)], string(e.Dst))
			}
		}
		if lang.AsyncSinkHit("root", added) && lang.AsyncSinkHit("sink", added) && !lang.AsyncSinkHit("barrier", added) {
			return "async-blocking-path", "async handler calls blocking sink without offload barrier", true
		}
		if chain, hit := lang.TransitiveAsyncBlocking(roots, sinks, barriers, edges); hit && len(chain) > 1 {
			return "async-blocking-path", "async chain reaches blocking sink: " + chain[0] + " -> " + chain[len(chain)-1], true
		}
	}
	// 2. O1 closed-vocab sibling invariant parity (n >= 8 && k == n -> HIGH).
	cand := "file:" + ch.Rel
	for _, attr := range lang.SiblingAttrNames() {
		peers, withAttr := 0, 0
		candHas := false
		for _, n := range nodes {
			if n.Attrs == nil {
				continue
			}
			v, known := n.Attrs[attr]
			if !known || v == "UNKNOWN" {
				continue
			}
			if string(n.ID) == cand || n.Attrs["file"] == ch.Rel {
				candHas = v == "true"
				continue
			}
			peers++
			if v == "true" {
				withAttr++
			}
		}
		if !candHas && lang.SiblingVerdict(withAttr, peers) == "HIGH" {
			return "sibling-parity", "all " + itoa(peers) + " sibling handlers set " + attr + " except this file", true
		}
	}
	return "", "", false
}

func repoHasVettedHTTP(root string) bool {
	gs, hdr, err := graph.LoadFile(root)
	if err != nil || gs == nil {
		return false
	}
	for _, n := range gs.Nodes(graph.RevCommit(hdr.Rev.Commit)) {
		if lang.VettedHTTPWrapper(n.Attrs["name"]) {
			return true
		}
	}
	return false
}

func repoRoomVersion(root string) int {
	gs, hdr, err := graph.LoadFile(root)
	if err != nil || gs == nil {
		return 0
	}
	for _, n := range gs.Nodes(graph.RevCommit(hdr.Rev.Commit)) {
		if n.Attrs == nil || n.Attrs["file"] == "" {
			continue
		}
		b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(n.Attrs["file"])), 32<<10)
		if err != nil {
			continue
		}
		if v := lang.RoomDBVersion(b); v > 0 {
			return v
		}
	}
	return 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
