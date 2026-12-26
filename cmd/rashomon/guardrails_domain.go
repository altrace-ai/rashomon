package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	maxTelemetryFiles = 24
	maxTelemetryBytes = 128 << 10
	maxTelemetryDepth = 4
	maxGraphScanBytes = 4 << 20
	maxRoomScanFiles  = 8
)

var (
	grRecOnce   sync.Once
	grRecVal    *jsonscan.KeySet
	grNodeOnce  sync.Once
	grNodeVal   *jsonscan.KeySet
	grEdgeOnce  sync.Once
	grEdgeVal   *jsonscan.KeySet
	grAttrsOnce sync.Once
	grAttrsVal  *jsonscan.KeySet
)

func initGraphKeys() {
	grRecOnce.Do(func() { grRecVal = jsonscan.NewKeySet("node", "edge") })
	grNodeOnce.Do(func() { grNodeVal = jsonscan.NewKeySet("id", "attrs") })
	grEdgeOnce.Do(func() { grEdgeVal = jsonscan.NewKeySet("src", "pred", "dst") })
	grAttrsOnce.Do(func() {
		grAttrsVal = jsonscan.NewKeySet("name", "sig", "file", "async", "blocking_sink",
			"has_auth_mw", "has_tenant_filter", "has_soft_delete", "has_audit_emit")
	})
}

type graphSummary struct {
	roots, sinks, barriers map[string]bool
	edges                  map[string][]string
	hasVettedHTTP          bool
	files                  []string
	// attrPeers/attrTrue/candHas keyed by closed-vocab O1 attribute name.
	attrPeers, attrTrue map[string]int
	candHas             map[string]bool
}

// loadGraphSummary streams .rashomon/graph.jsonl using regfile.Open +
// bufio.Scanner + jsonscan (zero json.Unmarshal, lazy map allocation, edge
// pass only when both async roots and blocking sinks exist).
func loadGraphSummary(root, candRel string) (*graphSummary, bool) {
	f, err := regfile.Open(filepath.Join(root, filepath.FromSlash(graph.GraphFile)))
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	var gs *graphSummary
	var seenFiles map[string]bool
	var attrs []string
	candID := "file:" + candRel
	sc := bufio.NewScanner(io.LimitReader(f, maxGraphScanBytes))
	sc.Buffer(nil, 256<<10)
	for sc.Scan() {
		ln := bytes.TrimSpace(sc.Bytes())
		if len(ln) == 0 || ln[0] != '{' || !lang.GraphLineInteresting(ln) {
			continue
		}
		if gs == nil {
			initGraphKeys()
			gs = &graphSummary{
				roots:     map[string]bool{},
				sinks:     map[string]bool{},
				barriers:  map[string]bool{},
				edges:     map[string][]string{},
				attrPeers: map[string]int{},
				attrTrue:  map[string]int{},
				candHas:   map[string]bool{},
			}
			seenFiles = map[string]bool{}
			attrs = lang.SiblingAttrNames()
		}
		var top [2]jsonscan.Span
		if jsonscan.Top(ln, grRecVal, top[:]) != nil || top[0].Kind != jsonscan.Object {
			continue
		}
		scanGraphNode(ln, top[0], candID, candRel, attrs, gs, seenFiles)
	}
	if gs == nil || (len(gs.roots) == 0 && len(gs.sinks) == 0 && !gs.hasVettedHTTP && len(gs.attrPeers) == 0 && len(gs.files) == 0) {
		return nil, false
	}
	if len(gs.roots) > 0 && len(gs.sinks) > 0 {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			es := bufio.NewScanner(io.LimitReader(f, maxGraphScanBytes))
			es.Buffer(nil, 256<<10)
			for es.Scan() {
				ln := bytes.TrimSpace(es.Bytes())
				if len(ln) == 0 || ln[0] != '{' || !bytes.Contains(ln, []byte(`"edge"`)) {
					continue
				}
				var top [2]jsonscan.Span
				if jsonscan.Top(ln, grRecVal, top[:]) != nil || top[1].Kind != jsonscan.Object {
					continue
				}
				var ef [3]jsonscan.Span
				if jsonscan.Field(ln, top[1], grEdgeVal, ef[:]) == nil {
					pred, _ := jsonscan.DecodeString(ln, ef[1])
					if pred == string(graph.Calls) {
						src, _ := jsonscan.DecodeString(ln, ef[0])
						dst, _ := jsonscan.DecodeString(ln, ef[2])
						if src != "" && dst != "" {
							gs.edges[src] = append(gs.edges[src], dst)
						}
					}
				}
			}
		}
	}
	return gs, true
}

func scanGraphNode(ln []byte, obj jsonscan.Span, candID, candRel string, attrs []string, gs *graphSummary, seenFiles map[string]bool) {
	var ns [2]jsonscan.Span
	if jsonscan.Field(ln, obj, grNodeVal, ns[:]) != nil {
		return
	}
	id, _ := jsonscan.DecodeString(ln, ns[0])
	if id == "" || ns[1].Kind != jsonscan.Object {
		return
	}
	var as [9]jsonscan.Span
	if jsonscan.Field(ln, ns[1], grAttrsVal, as[:]) != nil {
		return
	}
	name, _ := jsonscan.DecodeString(ln, as[0])
	sig, _ := jsonscan.DecodeString(ln, as[1])
	file, _ := jsonscan.DecodeString(ln, as[2])
	asyncFlag, _ := jsonscan.DecodeString(ln, as[3])
	blockFlag, _ := jsonscan.DecodeString(ln, as[4])
	if lang.VettedHTTPWrapper(name) {
		gs.hasVettedHTTP = true
	}
	if file != "" && filepath.IsLocal(filepath.FromSlash(file)) && !seenFiles[file] && len(gs.files) < 64 {
		seenFiles[file] = true
		gs.files = append(gs.files, file)
	}
	label := name + " " + sig + " " + id
	if lang.AsyncSinkHit("root", label) || asyncFlag == "true" {
		gs.roots[id] = true
	}
	if lang.AsyncSinkHit("sink", label) || blockFlag == "true" {
		gs.sinks[id] = true
	}
	if lang.AsyncSinkHit("barrier", label) {
		gs.barriers[id] = true
	}
	isCand := id == candID || file == candRel
	for i, attr := range attrs {
		sp := as[5+i]
		if sp.Kind != jsonscan.String {
			continue
		}
		v, _ := jsonscan.DecodeString(ln, sp)
		if v == "" || v == "UNKNOWN" {
			continue
		}
		if isCand {
			gs.candHas[attr] = v == "true"
			continue
		}
		gs.attrPeers[attr]++
		if v == "true" {
			gs.attrTrue[attr]++
		}
	}
}

// domainRedirect executes Phase 3B/3C high-precision domain packs, local
// Telemetry Contract Index checks, and lazy streaming graph invariants.
func domainRedirect(st *store.Store, p *hook.Post, call hook.CallFacts, root string, ch lang.LandedChange, lines [][]byte) (steer.Finding, bool) {
	var gs *graphSummary
	hasGraph, loaded := false, false
	graphOf := func() (*graphSummary, bool) {
		if !loaded {
			loaded = true
			gs, hasGraph = loadGraphSummary(root, ch.Rel)
		}
		return gs, hasGraph
	}
	added := strings.Join(ch.To, "\n")
	goUnder122 := false
	if lang.NeedsGoLoopCheck(ch.Rel, added) {
		goUnder122 = lang.GoUnder122(toolchain.Open(root))
	}
	roomVer := 0
	if lang.IsMobileEntityEdit(ch.Rel, ch.To) {
		if g, ok := graphOf(); ok {
			roomVer = repoRoomVersion(root, g.files)
		}
	}
	hasVettedHTTP := false
	if lang.NeedsHTTPWrapperCheck(ch.Rel, added) {
		if g, ok := graphOf(); ok {
			hasVettedHTTP = g.hasVettedHTTP
		}
	}
	dch := lang.DomainChange{
		Rel:                 ch.Rel,
		Src:                 ch.Src,
		From:                ch.From,
		To:                  ch.To,
		Whole:               ch.Whole,
		GoUnder122:          goUnder122,
		HasVettedHTTPClient: hasVettedHTTP,
		RoomSchemaVersion:   roomVer,
		SkipStaticRules:     os.Getenv("RASHOMON_STATIC_RULES") != "1",
	}
	if df, ok := lang.ScanDomain(dch); ok {
		return emitDomainFinding(st, p, call, ch.Rel, df.Rule, df.Clause, lines)
	}
	if metric, alertRef, ok := checkTelemetryContract(root, ch); ok {
		clause := "dropped metric " + clauseSafeNames(metric) + " referenced by alert " + clauseSafeNames(alertRef)
		return emitDomainFinding(st, p, call, ch.Rel, "obs-alert-blind", clause, lines)
	}
	if g, ok := graphOf(); ok {
		if rule, clause, ok := checkGraphInvariants(g, ch); ok {
			return emitDomainFinding(st, p, call, ch.Rel, rule, clause, lines)
		}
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
	// Reuse wireTrees's confined besideTree check (no raw os.Stat on arbitrary paths).
	for _, tree := range wireTrees(root)[1:] {
		for k, v := range scanAlertMetrics(tree.Dir) {
			if _, exists := alerts[k]; !exists {
				alerts[k] = filepath.Base(tree.Dir) + "/" + v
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

func checkGraphInvariants(gs *graphSummary, ch lang.LandedChange) (rule, clause string, ok bool) {
	added := strings.Join(ch.To, "\n")
	if lang.AsyncSinkHit("root", added) || lang.AsyncSinkHit("sink", added) {
		if lang.AsyncSinkHit("root", added) && lang.AsyncSinkHit("sink", added) && !lang.AsyncSinkHit("barrier", added) {
			return "async-blocking-path", "async handler calls blocking sink without offload barrier", true
		}
		if chain, hit := lang.TransitiveAsyncBlocking(gs.roots, gs.sinks, gs.barriers, gs.edges); hit && len(chain) > 1 {
			return "async-blocking-path", "async chain reaches blocking sink across " + itoa(len(chain)) + " calls", true
		}
	}
	for _, attr := range lang.SiblingAttrNames() {
		peers := gs.attrPeers[attr]
		withAttr := gs.attrTrue[attr]
		if !gs.candHas[attr] && lang.SiblingVerdict(withAttr, peers) == "HIGH" {
			return "sibling-parity", "all " + itoa(peers) + " sibling handlers set " + attr + " except this file", true
		}
	}
	return "", "", false
}

func repoRoomVersion(root string, files []string) int {
	scanned := 0
	for _, rel := range files {
		if scanned >= maxRoomScanFiles {
			return 0
		}
		local := filepath.FromSlash(rel)
		if !filepath.IsLocal(local) {
			continue
		}
		b, err := regfile.ReadCapped(filepath.Join(root, local), 32<<10)
		if err != nil {
			continue
		}
		scanned++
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
