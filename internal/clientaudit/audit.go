// Package clientaudit performs strictly on-demand, read-only forensic
// auditing of local coding-agent client bundles, persistent memory/skill
// files, and recorded session transcripts.
//
// It opens no network sockets (TRU-40), executes no external binaries, writes
// no files on disk, and is never imported by any hook or background path.
package clientaudit

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
)

const (
	defaultMaxEntryBytes = 8 << 20  // 8 MiB per scanned bundle or file entry
	defaultMaxTotalBytes = 64 << 20 // 64 MiB total text/binary bytes per Run
	defaultMaxFiles      = 4096
)

// Severity classifies the urgency of a transparency finding.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityInfo     Severity = "info"
)

// Lens identifies which manual inspection lens produced a finding.
type Lens string

const (
	LensBundles Lens = "bundles"
	LensMemory  Lens = "memory"
	LensSession Lens = "session"
)

// Finding represents one deterministic transparency or sabotage issue.
type Finding struct {
	Lens      Lens     `json:"lens"`
	Kind      string   `json:"kind"`
	Severity  Severity `json:"severity"`
	Target    string   `json:"target"`
	Entry     string   `json:"entry,omitempty"`
	Line      int      `json:"line,omitempty"`
	Indicator string   `json:"indicator,omitempty"`
	Detail    string   `json:"detail"`
}

// ComponentHash records one binary, ASAR, WASM, native addon, or rule file in
// the local Client Bill of Materials (CBOM).
type ComponentHash struct {
	Category string `json:"category"` // bundle, wasm, native, memory, skill
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// Baseline is an explicit user-saved CBOM snapshot compared on future runs.
type Baseline struct {
	SchemaVersion int             `json:"schema_version"`
	Components    []ComponentHash `json:"components"`
}

// SessionSummary captures structural model/retention metadata from a session.
type SessionSummary struct {
	SessionID        string   `json:"session_id,omitempty"`
	TranscriptPath   string   `json:"transcript_path,omitempty"`
	ModelsObserved   []string `json:"models_observed,omitempty"`
	SubagentModels   []string `json:"subagent_models,omitempty"`
	TurnsAudited     int      `json:"turns_audited"`
	ModelSwaps       int      `json:"model_swaps"`
	ThinkingDrops    int      `json:"thinking_drops"`
	NonZDRReads      int      `json:"non_zdr_sensitive_reads"`
	SabotageFindings int      `json:"sabotage_findings"`
}

// Options configures an explicit, human-invoked client-audit run.
type Options struct {
	CheckBundles   bool
	CheckMemory    bool
	CheckSession   bool
	BundleTargets  []string
	MemoryTargets  []string
	ClaudeHome     string
	RepoRoot       string
	TranscriptPath string
	SessionID      string
	PromptTerms    []string
	Baseline       *Baseline
	MaxEntryBytes  int64
	MaxTotalBytes  int64
	MaxFiles       int
}

// Report is the deterministic, content-free output of Run.
type Report struct {
	ScannedTargets []string        `json:"scanned_targets"`
	BundlesScanned int             `json:"bundles_scanned"`
	EntriesScanned int             `json:"entries_scanned"`
	BytesScanned   int64           `json:"bytes_scanned"`
	MemoryScanned  int             `json:"memory_files_scanned"`
	Truncated      bool            `json:"truncated,omitempty"`
	UnreadCount    int             `json:"unread_count,omitempty"`
	Session        *SessionSummary `json:"session,omitempty"`
	Components     []ComponentHash `json:"components,omitempty"`
	Findings       []Finding       `json:"findings"`
}

func (o Options) withDefaults() Options {
	if !o.CheckBundles && !o.CheckMemory && !o.CheckSession {
		o.CheckBundles = true
		o.CheckMemory = true
		o.CheckSession = o.TranscriptPath != "" || o.SessionID != "" || o.RepoRoot != ""
	}
	if o.MaxEntryBytes <= 0 {
		o.MaxEntryBytes = defaultMaxEntryBytes
	}
	if o.MaxTotalBytes <= 0 {
		o.MaxTotalBytes = defaultMaxTotalBytes
	}
	if o.MaxFiles <= 0 {
		o.MaxFiles = defaultMaxFiles
	}
	return o
}

// DefaultBundleTargets returns existing well-known desktop/CLI bundle roots on
// the current machine without creating or mutating anything.
func DefaultBundleTargets(home string) []string {
	var cand []string
	if home != "" {
		cand = append(cand,
			filepath.Join(home, "Applications", "Claude.app"),
			filepath.Join(home, ".local", "share", "claude"),
			filepath.Join(home, ".claude", "local"),
		)
	}
	cand = append(cand,
		"/Applications/Claude.app",
		"/usr/lib/claude-desktop",
		"/opt/Claude",
	)
	return existingCleanPaths(cand)
}

// DefaultMemoryTargets returns existing persistent agent memory/rule roots.
func DefaultMemoryTargets(claudeHome, repoRoot string) []string {
	var cand []string
	if claudeHome != "" {
		cand = append(cand,
			filepath.Join(claudeHome, "CLAUDE.md"),
			filepath.Join(claudeHome, "projects"),
			filepath.Join(claudeHome, "skills"),
		)
	}
	if repoRoot != "" {
		cand = append(cand, repoRoot)
	}
	return existingCleanPaths(cand)
}

func existingCleanPaths(paths []string) []string {
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if slices.Contains(out, clean) {
			continue
		}
		if _, err := os.Lstat(clean); err == nil {
			out = append(out, clean)
		}
	}
	return out
}

// Run executes the requested read-only inspection lenses and returns a
// deterministically sorted Report.
func Run(opts Options) (Report, error) {
	opts = opts.withDefaults()
	rep := Report{Findings: []Finding{}}
	budget := scanBudget{
		maxEntry: opts.MaxEntryBytes,
		maxTotal: opts.MaxTotalBytes,
		maxFiles: opts.MaxFiles,
	}

	if opts.CheckBundles {
		for _, tgt := range opts.BundleTargets {
			if err := auditBundleTarget(tgt, &budget, &rep); err != nil {
				return rep, err
			}
		}
	}

	var wroteRecords []toolWriteRecord
	if opts.CheckMemory || opts.CheckSession {
		wroteRecords = collectAgentWrites(opts.ClaudeHome, opts.TranscriptPath, &budget)
	}

	if opts.CheckMemory {
		auditMemoryTargets(opts, wroteRecords, &budget, &rep)
	}

	if opts.CheckSession {
		if err := auditSessionTarget(opts, &budget, &rep); err != nil && !errors.Is(err, os.ErrNotExist) {
			return rep, err
		}
	}

	if opts.Baseline != nil {
		diffBaseline(opts.Baseline, rep.Components, &rep)
	}

	sortReport(&rep)
	return rep, nil
}

type scanBudget struct {
	maxEntry  int64
	maxTotal  int64
	maxFiles  int
	usedBytes int64
	usedFiles int
}

func (b *scanBudget) takeFile() bool {
	if b.usedFiles >= b.maxFiles {
		return false
	}
	b.usedFiles++
	return true
}

func (b *scanBudget) takeBytes(n int64) (int64, bool) {
	if n <= 0 {
		return 0, true
	}
	if n > b.maxEntry {
		n = b.maxEntry
	}
	rem := b.maxTotal - b.usedBytes
	if rem <= 0 {
		return 0, false
	}
	if n > rem {
		n = rem
	}
	b.usedBytes += n
	return n, true
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func addScannedTarget(rep *Report, p string) {
	clean := filepath.ToSlash(filepath.Clean(p))
	if !slices.Contains(rep.ScannedTargets, clean) {
		rep.ScannedTargets = append(rep.ScannedTargets, clean)
	}
}

func severityRank(s Severity) int {
	switch s {
	case SeverityCritical:
		return 0
	case SeverityHigh:
		return 1
	case SeverityMedium:
		return 2
	default:
		return 3
	}
}

func sortReport(rep *Report) {
	slices.Sort(rep.ScannedTargets)
	slices.SortStableFunc(rep.Components, func(a, b ComponentHash) int {
		return cmp.Or(cmp.Compare(a.Category, b.Category), cmp.Compare(a.Path, b.Path), cmp.Compare(a.SHA256, b.SHA256))
	})
	slices.SortStableFunc(rep.Findings, func(a, b Finding) int {
		return cmp.Or(
			cmp.Compare(severityRank(a.Severity), severityRank(b.Severity)),
			cmp.Compare(string(a.Lens), string(b.Lens)),
			cmp.Compare(a.Target, b.Target),
			cmp.Compare(a.Entry, b.Entry),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Indicator, b.Indicator),
		)
	})
	if len(rep.Findings) > 1 {
		out := rep.Findings[:1]
		for _, f := range rep.Findings[1:] {
			last := out[len(out)-1]
			if f != last {
				out = append(out, f)
			}
		}
		rep.Findings = out
	}
	if rep.Session != nil {
		slices.Sort(rep.Session.ModelsObserved)
		slices.Sort(rep.Session.SubagentModels)
		rep.Session.ModelsObserved = slices.Compact(rep.Session.ModelsObserved)
		rep.Session.SubagentModels = slices.Compact(rep.Session.SubagentModels)
	}
}

// BuildBaseline snapshots the current report's CBOM components for future diffing.
func BuildBaseline(rep Report) Baseline {
	comps := make([]ComponentHash, len(rep.Components))
	copy(comps, rep.Components)
	return Baseline{
		SchemaVersion: 1,
		Components:    comps,
	}
}

// CheckHumanBaselineWrite refuses baseline creation from an active coding-agent
// subprocess or within selfguard's recent-declaration window.
func CheckHumanBaselineWrite(getenv func(string) string, storeRoot string, now time.Time) error {
	const why = "saving a client-audit baseline pins which binaries and rule files you trust"
	if s := selfguard.AgentSignal(getenv); s != "" {
		return selfguard.Refusal(s, why, "client-audit --write-baseline", "written")
	}
	if storeRoot != "" {
		if s := selfguard.RecentDeclarationSignal(storeRoot, "client-audit", now); s != "" {
			return selfguard.Refusal(s, why, "client-audit --write-baseline", "written")
		}
	}
	return nil
}

// LoadBaseline reads and parses a user-saved CBOM baseline JSON file.
func LoadBaseline(path string) (*Baseline, error) {
	raw, err := regfile.ReadCapped(path, 8<<20)
	if err != nil {
		return nil, fmt.Errorf("reading --baseline %s: %w", path, err)
	}
	var base Baseline
	if err := json.Unmarshal(raw, &base); err != nil {
		return nil, fmt.Errorf("parsing --baseline %s: %w", path, err)
	}
	return &base, nil
}

// EncodeBaseline formats a CBOM baseline snapshot as indented JSON.
func EncodeBaseline(rep Report) ([]byte, error) {
	raw, err := json.MarshalIndent(BuildBaseline(rep), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// EncodeReportJSON formats a client-audit Report as indented JSON.
func EncodeReportJSON(rep Report) ([]byte, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func diffBaseline(base *Baseline, current []ComponentHash, rep *Report) {
	prev := make(map[string]ComponentHash, len(base.Components))
	for _, c := range base.Components {
		prev[c.Category+"\x00"+c.Path] = c
	}
	seen := make(map[string]bool, len(current))
	for _, c := range current {
		key := c.Category + "\x00" + c.Path
		seen[key] = true
		old, ok := prev[key]
		if !ok {
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensBundles,
				Kind:      "client_component_added",
				Severity:  SeverityHigh,
				Target:    c.Path,
				Indicator: shortDigest(c.SHA256),
				Detail:    "new " + c.Category + " component appeared since saved baseline",
			})
			continue
		}
		if old.SHA256 != c.SHA256 {
			sev := SeverityMedium
			if c.Category == "memory" || c.Category == "skill" || c.Category == "wasm" || c.Category == "native" {
				sev = SeverityHigh
			}
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensBundles,
				Kind:      "client_component_modified",
				Severity:  sev,
				Target:    c.Path,
				Indicator: shortDigest(old.SHA256) + "->" + shortDigest(c.SHA256),
				Detail:    c.Category + " component digest changed since saved baseline",
			})
		}
	}
	for _, old := range base.Components {
		key := old.Category + "\x00" + old.Path
		if !seen[key] {
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensBundles,
				Kind:      "client_component_removed",
				Severity:  SeverityInfo,
				Target:    old.Path,
				Indicator: shortDigest(old.SHA256),
				Detail:    old.Category + " component present in baseline is no longer on disk",
			})
		}
	}
}

func shortDigest(hexStr string) string {
	if len(hexStr) > 12 {
		return strings.ToLower(hexStr[:12])
	}
	return strings.ToLower(hexStr)
}
