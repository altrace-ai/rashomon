package main

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	maxTelemetryFiles = 24
	maxTelemetryBytes = 128 << 10
	maxTelemetryDepth = 4
	// maxGraphHookBytes is the longest index a landed edit is checked against:
	// a longer one takes longer to decode than the agent should wait for a hint.
	maxGraphHookBytes = 4 << 20
	maxRoomScanFiles  = 8
	// The files beside a changed one that stand in for an index that was not
	// built: the names listed, the files read, and what is read of each.
	maxPeerNames = 128
	maxPeerFiles = 16
	maxPeerBytes = 64 << 10
)

// graphSummary is what the checks below ask of a project: its calls between
// async entries and blocking sinks, whether it has an HTTP wrapper of its own,
// its files, and how many of a changed handler's siblings set each attribute.
type graphSummary struct {
	roots, sinks, barriers map[string]bool
	edges                  map[string][]string
	hasVettedHTTP          bool
	files                  []string
	attrPeers, attrTrue    map[string]int
}

// indexSummary is the summary of the project's index, for a change to candRel.
// absent is said only of an index that was never built: one that is there and
// does not read, or is too long to read here, is another answer.
func indexSummary(root, candRel string) (gs *graphSummary, absent bool) {
	p := filepath.Join(root, filepath.FromSlash(graph.GraphFile))
	info, statErr := os.Lstat(p)
	if statErr == nil && info.Size() > maxGraphHookBytes {
		return nil, false
	}
	if errors.Is(statErr, os.ErrNotExist) {
		return nil, true
	}
	ridxPath := filepath.Join(root, filepath.FromSlash(graph.RidxFile))
	if rinfo, rerr := os.Lstat(ridxPath); rerr == nil && rinfo.Size() > maxGraphHookBytes {
		return nil, false
	}
	ri, err := index.DefaultProvider().Open(index.OpenRequest{CWD: root, Mode: index.OpenMidTurnFast})
	if err != nil {
		return nil, errors.Is(err, graph.ErrNoGraph) || errors.Is(err, index.ErrNoRepoIndex)
	}
	defer ri.Close() //nolint:errcheck // releases non-auto mmap view
	s, rev := ri.Store, ri.Rev
	gs = &graphSummary{roots: map[string]bool{}, sinks: map[string]bool{}, barriers: map[string]bool{},
		edges: map[string][]string{}, attrPeers: map[string]int{}, attrTrue: map[string]int{}}
	seen := map[string]bool{}
	for _, n := range s.Nodes(rev) {
		id, name, file := string(n.ID), n.Attrs["name"], n.Attrs["file"]
		gs.hasVettedHTTP = gs.hasVettedHTTP || lang.VettedHTTPWrapper(name)
		if file != "" && filepath.IsLocal(filepath.FromSlash(file)) && !seen[file] && len(gs.files) < 64 {
			seen[file] = true
			gs.files = append(gs.files, file)
		}
		label := name + " " + n.Attrs["sig"] + " " + id
		if lang.AsyncSinkHit("root", label) || n.Attrs["async"] == "true" {
			gs.roots[id] = true
		}
		if lang.AsyncSinkHit("sink", label) || n.Attrs["blocking_sink"] == "true" {
			gs.sinks[id] = true
		}
		if lang.AsyncSinkHit("barrier", label) {
			gs.barriers[id] = true
		}
		if n.ID == graph.FileID(candRel) || file == candRel {
			continue
		}
		for _, attr := range lang.SiblingAttrNames() {
			if v := n.Attrs[attr]; v != "" && v != "UNKNOWN" {
				gs.attrPeers[attr]++
				if v == "true" {
					gs.attrTrue[attr]++
				}
			}
		}
	}
	if len(gs.roots) > 0 && len(gs.sinks) > 0 {
		for _, e := range s.Edges(rev) {
			if e.Pred == graph.Calls {
				gs.edges[string(e.Src)] = append(gs.edges[string(e.Src)], string(e.Dst))
			}
		}
	}
	return gs, false
}

// domainHits is the domain packs over the lines the change took out and put
// in, the metrics it dropped that an alert reads, and what the project's index
// says of it. The index is read only for a change one of them asks it about.
func domainHits(root string, c railChange) []railHit {
	var gs *graphSummary
	absent, loaded := false, false
	index := func() graphSummary {
		if !loaded {
			loaded = true
			gs, absent = indexSummary(root, c.rel)
		}
		if gs == nil {
			return graphSummary{}
		}
		return *gs
	}
	dch := lang.DomainChange{Rel: c.rel, Src: c.cur, From: []string{c.gone}, To: []string{c.new},
		SkipStaticRules: os.Getenv("RASHOMON_STATIC_RULES") != "1"}
	if lang.NeedsGoLoopCheck(c.rel, c.new) {
		dch.GoUnder122 = lang.GoUnder122(toolchain.Open(root))
	}
	if lang.IsMobileEntityEdit(c.rel, dch.To) {
		dch.RoomSchemaVersion = repoRoomVersion(root, index().files)
	}
	if lang.NeedsHTTPWrapperCheck(c.rel, c.new) {
		dch.HasVettedHTTPClient = index().hasVettedHTTP
	}
	var out []railHit
	add := func(kind, clause string, soft bool) {
		bare := "domain rule " + kind + " triggered"
		out = append(out, railHit{kind: kind, clauses: []string{clause, bare}, bare: bare, soft: soft})
	}
	if df, ok := lang.ScanDomain(dch); ok {
		add(df.Rule, df.Clause, false)
	}
	if metric, alert, ok := droppedMetric(root, c); ok {
		add("obs-alert-blind", "dropped metric "+metric+" referenced by alert "+alert, false)
	}
	async, blocks := lang.AsyncSinkHit("root", c.new), lang.AsyncSinkHit("sink", c.new)
	switch {
	case async && blocks && !lang.AsyncSinkHit("barrier", c.new):
		add("async-blocking-path", "async handler calls blocking sink without offload barrier", false)
	case async || blocks:
		// The index is of the last commit and not of this edit, so a repair
		// would not show in it: the chain is told and never owed.
		g := index()
		if chain, hit := lang.TransitiveAsyncBlocking(g.roots, g.sinks, g.barriers, g.edges); hit && len(chain) > 1 {
			add("async-blocking-path", "async chain reaches blocking sink across "+strconv.Itoa(len(chain))+" calls", true)
		}
	}
	if handler, has := lang.HandlerSiblingAttrs(c.rel, c.cur); handler {
		g := index()
		if absent {
			g = peerSummary(root, c.rel)
		}
		if clause, ok := siblingParity(g, has); ok {
			add("sibling-parity", clause, false)
		}
	}
	return out
}

// peerSummary is the sibling counts of a project with no index, read off the
// directory the changed handler is in: each handler among at most maxPeerFiles
// regular files beside it, of its own extension and in the order of their
// names, is a peer. A directory that does not list has none, and says nothing
// of calls.
func peerSummary(root, rel string) graphSummary {
	gs := graphSummary{attrPeers: map[string]int{}, attrTrue: map[string]int{}}
	local := filepath.FromSlash(rel)
	realRoot, err1 := filepath.EvalSymlinks(root)
	realDir, err2 := filepath.EvalSymlinks(filepath.Dir(filepath.Join(root, local)))
	if err1 != nil || err2 != nil || !filepath.IsLocal(local) {
		return gs
	}
	if in, err := filepath.Rel(realRoot, realDir); err != nil || (in != "." && !filepath.IsLocal(in)) {
		return gs
	}
	d, err := regfile.OpenDir(realDir)
	if err != nil {
		return gs
	}
	entries, err := d.ReadDir(maxPeerNames)
	_ = d.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return gs
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	opened := 0
	for _, e := range entries {
		name := e.Name()
		peerRel := path.Join(path.Dir(rel), name)
		if strings.HasPrefix(name, ".") || peerRel == rel || !e.Type().IsRegular() || filepath.Ext(name) != filepath.Ext(local) || lang.IsTestOrScript(peerRel) {
			continue
		}
		if opened == maxPeerFiles {
			break
		}
		opened++
		b, err := regfile.ReadNoLink(filepath.Join(realDir, name), maxPeerBytes)
		if err != nil {
			continue
		}
		if handler, attrs := lang.HandlerSiblingAttrs(peerRel, b); handler {
			for attr, has := range attrs {
				gs.attrPeers[attr]++
				if has {
					gs.attrTrue[attr]++
				}
			}
		}
	}
	return gs
}

// siblingParity is the O1 invariant over gs's counts: an attribute every peer
// handler has and the changed file, whose own are has, does not.
func siblingParity(gs graphSummary, has map[string]bool) (clause string, ok bool) {
	for _, attr := range lang.SiblingAttrNames() {
		if peers := gs.attrPeers[attr]; !has[attr] && lang.SiblingVerdict(gs.attrTrue[attr], peers) == "HIGH" {
			return "all " + strconv.Itoa(peers) + " sibling handlers set " + attr + " except this file", true
		}
	}
	return "", false
}

// droppedMetric is a metric the change took out of the file whole that an
// alert, of this project or of a checkout beside it, still reads.
func droppedMetric(root string, c railChange) (metric, alert string, ok bool) {
	named := false
	for _, end := range [...]string{"_total", "_seconds", "_count", "_bytes", "_errors"} {
		named = named || strings.Contains(c.gone, end)
	}
	if !named {
		return "", "", false
	}
	alerts := scanAlertMetrics(root)
	for _, dir := range siblingCheckouts(root) {
		for k, v := range scanAlertMetrics(dir) {
			if _, exists := alerts[k]; !exists {
				alerts[k] = filepath.Base(dir) + "/" + v
			}
		}
	}
	if len(alerts) == 0 {
		return "", "", false
	}
	return lang.TelemetryContractBroken(alerts, c.was, c.now)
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
