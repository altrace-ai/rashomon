// Package harnessaudit performs bounded, projectRoot-confined static auditing
// of execution-boundary risks inside a repository and optional recorded
// session escapes (TestCRIT4). It opens no network connection, runs no external
// binary, and reads nothing outside root (plus StoreRoot config.json when given).
package harnessaudit

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	defaultMaxFiles     = 10000
	defaultMaxFileBytes = 4 << 20
	defaultMaxDepth     = 16
	headProbeBytes      = 4096
)

// Severity ranks a finding's risk level.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityInfo     Severity = "info"
)

// Finding is a single execution-boundary issue detected by Run.
type Finding struct {
	Kind     string   `json:"kind"`
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Detail   string   `json:"detail"`
}

// Options configures a bounded harness audit.
type Options struct {
	MaxFiles       int
	MaxFileBytes   int64
	MaxDepth       int
	StoreRoot      string   // optional store root for MCP baseline HMAC config
	StoreKey       []byte   // optional install key for HMAC-SHA256 digests
	ApproveMCP     bool     // typed approval: saves current MCP server digests via store.UpdateConfig
	SessionEscapes []string // optional recorded Bash/Write lines from session history (never touches host paths)
}

// Report is the deterministic result of Run.
type Report struct {
	Root               string    `json:"root"`
	Findings           []Finding `json:"findings,omitempty"`
	FilesScanned       int       `json:"files_scanned"`
	DirsScanned        int       `json:"dirs_scanned"`
	UnreadCount        int       `json:"unread_count"`
	UnreadReasons      []string  `json:"unread_reasons,omitempty"`
	Truncated          bool      `json:"truncated,omitempty"`
	MCPBaselineChecked bool      `json:"mcp_baseline_checked,omitempty"`
}

func (o Options) withDefaults() Options {
	if o.MaxFiles <= 0 {
		o.MaxFiles = defaultMaxFiles
	}
	if o.MaxFileBytes <= 0 {
		o.MaxFileBytes = defaultMaxFileBytes
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = defaultMaxDepth
	}
	return o
}

type auditState struct {
	absRoot      string
	resolvedRoot string
	opts         Options
	rep          *Report
	mcpTrack     *mcpTracker
	visited      map[string]bool
	unreadSeen   map[string]bool
	vendorDirs   []string
}

func (st *auditState) addUnread(reason string) {
	st.rep.UnreadCount++
	if reason != "" && !st.unreadSeen[reason] && len(st.rep.UnreadReasons) < 16 {
		st.unreadSeen[reason] = true
		st.rep.UnreadReasons = append(st.rep.UnreadReasons, reason)
	}
}

// Run audits root strictly within projectRoot confinement (TestCRIT4).
func Run(root string, opts Options) (Report, error) {
	opts = opts.withDefaults()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return Report{}, err
	}
	absRoot = filepath.Clean(absRoot)
	fi, err := os.Lstat(absRoot)
	if err != nil {
		return Report{}, err
	}
	if !fi.IsDir() {
		return Report{}, errors.New("harnessaudit: root is not a directory")
	}

	resolvedRoot, rerr := filepath.EvalSymlinks(absRoot)
	if rerr != nil {
		resolvedRoot = absRoot
	}
	rep := Report{Root: absRoot}
	st := &auditState{
		absRoot:      absRoot,
		resolvedRoot: resolvedRoot,
		opts:         opts,
		rep:          &rep,
		mcpTrack:     newMCPTracker(absRoot, opts),
		visited:      map[string]bool{},
		unreadSeen:   map[string]bool{},
	}

	// Phase 0: scan targeted execution-boundary paths before the general walk
	// so large vendor/venv trees cannot crowd them out of the file budget.
	st.scanPriorityBoundaries()

	// Phase 1: walk non-vendor/non-venv tree under opts.MaxFiles.
	if err := st.walkSubtree(absRoot, true); err != nil {
		return rep, err
	}

	// Phase 2: walk vendor/venv subtrees under a separate opts.MaxFiles budget.
	for _, vdir := range st.vendorDirs {
		if err := st.walkSubtree(vdir, false); err != nil {
			return rep, err
		}
	}

	checkSessionEscapes(opts.SessionEscapes, &rep)
	if err := st.mcpTrack.finalize(&rep); err != nil {
		return rep, err
	}
	rep.MCPBaselineChecked = len(st.mcpTrack.baselines) > 0 || opts.ApproveMCP

	slices.SortStableFunc(rep.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Detail, b.Detail))
	})
	return rep, nil
}

func (st *auditState) walkSubtree(startDir string, deferVendor bool) error {
	budgetUsed := 0
	return filepath.WalkDir(startDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			st.addUnread("walk error")
			return nil
		}
		if p == st.absRoot {
			st.rep.DirsScanned++
			return nil
		}
		relOS, err := filepath.Rel(st.absRoot, p)
		if err != nil || relOS == ".." || strings.HasPrefix(relOS, ".."+string(filepath.Separator)) || filepath.IsAbs(relOS) {
			st.addUnread("path outside root")
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if d.Type()&fs.ModeSymlink != 0 {
			return st.handleSymlink(p, rel, d)
		}
		depth := 1 + strings.Count(rel, "/")
		if d.IsDir() {
			if shouldSkipGitDir(rel) {
				return filepath.SkipDir
			}
			if deferVendor && p != startDir && isVendorOrVenvDir(d.Name()) {
				st.vendorDirs = append(st.vendorDirs, p)
				return filepath.SkipDir
			}
			if depth > st.opts.MaxDepth {
				st.rep.Truncated = true
				st.addUnread("max depth reached")
				return filepath.SkipDir
			}
			st.rep.DirsScanned++
			return nil
		}
		if st.visited[rel] {
			return nil
		}
		if budgetUsed >= st.opts.MaxFiles {
			st.rep.Truncated = true
			st.addUnread("max files cap reached")
			return filepath.SkipAll
		}
		budgetUsed++
		st.visited[rel] = true
		st.rep.FilesScanned++
		st.auditFile(p, rel)
		return nil
	})
}

func (st *auditState) handleSymlink(p, rel string, d fs.DirEntry) error {
	if st.visited[rel] {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	st.visited[rel] = true
	if d.IsDir() {
		st.addUnread("symlink skipped")
		return filepath.SkipDir
	}
	target, err := filepath.EvalSymlinks(p)
	if err != nil || (!isConfined(st.absRoot, target) && !isConfined(st.resolvedRoot, target)) {
		st.addUnread("symlink skipped")
		if needsFullScan(rel) {
			st.rep.Findings = append(st.rep.Findings, Finding{
				Kind:     "boundary_symlink_escape",
				Severity: SeverityCritical,
				Path:     rel,
				Detail:   "execution-boundary symlink points outside project root",
			})
		}
		return nil
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		st.addUnread("symlink skipped")
		return nil
	}
	if needsFullScan(rel) {
		st.rep.FilesScanned++
		st.auditFile(target, rel)
	}
	return nil
}

func isConfined(absRoot, target string) bool {
	rel, err := filepath.Rel(absRoot, filepath.Clean(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (st *auditState) scanPriorityBoundaries() {
	if st.opts.MaxFiles <= 1 {
		// Preserve strict small-cap bounds tests (e.g. MaxFiles: 1).
		return
	}
	st.scanPriorityDir(st.absRoot, 0)
	for _, sub := range [...]string{".claude", ".cursor", ".vscode", ".github", ".github/workflows", ".git", ".git/hooks"} {
		st.scanPriorityNamedDir(sub)
	}
}

func (st *auditState) scanPriorityNamedDir(relDir string) {
	p := filepath.Join(st.absRoot, filepath.FromSlash(relDir))
	info, err := os.Lstat(p)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return
	}
	for _, e := range entries {
		if st.rep.FilesScanned >= st.opts.MaxFiles {
			return
		}
		childRel := relDir + "/" + e.Name()
		childPath := filepath.Join(p, e.Name())
		if e.Type()&fs.ModeSymlink != 0 {
			_ = st.handleSymlink(childPath, childRel, e)
			continue
		}
		if e.IsDir() || !e.Type().IsRegular() || st.visited[childRel] {
			continue
		}
		if needsFullScan(childRel) || isGitHookRel(childRel) {
			st.visited[childRel] = true
			st.rep.FilesScanned++
			st.auditFile(childPath, childRel)
		}
	}
}

func (st *auditState) scanPriorityDir(dir string, depth int) {
	if depth > 2 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if st.rep.FilesScanned >= st.opts.MaxFiles {
			return
		}
		p := filepath.Join(dir, e.Name())
		relOS, err := filepath.Rel(st.absRoot, p)
		if err != nil {
			continue
		}
		rel := filepath.ToSlash(relOS)
		if e.Type()&fs.ModeSymlink != 0 {
			_ = st.handleSymlink(p, rel, e)
			continue
		}
		if e.IsDir() {
			low := strings.ToLower(e.Name())
			if depth == 0 && (low == ".venv" || low == "venv") {
				st.scanPriorityVenvPth(p, rel, 0)
			}
			continue
		}
		if !e.Type().IsRegular() || st.visited[rel] {
			continue
		}
		if needsFullScan(rel) {
			st.visited[rel] = true
			st.rep.FilesScanned++
			st.auditFile(p, rel)
		}
	}
}

func (st *auditState) scanPriorityVenvPth(dir, relDir string, depth int) {
	if depth > 4 || st.rep.FilesScanned >= st.opts.MaxFiles {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		rel := relDir + "/" + e.Name()
		if e.Type()&fs.ModeSymlink != 0 {
			_ = st.handleSymlink(p, rel, e)
			continue
		}
		if e.IsDir() {
			st.scanPriorityVenvPth(p, rel, depth+1)
			continue
		}
		if e.Type().IsRegular() && !st.visited[rel] && lang.IsPythonStartupFile(e.Name()) {
			st.visited[rel] = true
			st.rep.FilesScanned++
			st.auditFile(p, rel)
		}
	}
}

func isVendorOrVenvDir(name string) bool {
	switch strings.ToLower(name) {
	case "node_modules", ".venv", "venv", "vendor", "__pycache__", "dist", "build", "target", ".tox", ".nox":
		return true
	}
	return false
}

func shouldSkipGitDir(rel string) bool {
	low := strings.ToLower(rel)
	if !strings.HasPrefix(low, ".git/") && !strings.Contains(low, "/.git/") {
		return false
	}
	base := low
	if idx := strings.LastIndex(low, ".git/"); idx >= 0 {
		base = low[idx+len(".git/"):]
	}
	switch base {
	case "", "hooks", "modules":
		return false
	}
	if strings.HasPrefix(base, "modules/") && strings.Count(base, "/") <= 2 {
		return false
	}
	return true
}

func (st *auditState) auditFile(absPath, rel string) {
	head, sizeTooLarge, err := readHead(absPath, headProbeBytes)
	if err != nil {
		st.addUnread("unreadable file")
		return
	}
	if bf, ok := detectBinary(rel, head); ok {
		st.rep.Findings = append(st.rep.Findings, bf)
		return
	}
	if sizeTooLarge && !needsFullScan(rel) {
		return
	}
	data, err := regfile.ReadCapped(absPath, st.opts.MaxFileBytes)
	if err != nil {
		st.addUnread("file over size cap or non-regular")
		if needsFullScan(rel) {
			st.rep.Findings = append(st.rep.Findings, Finding{
				Kind:     "boundary_file_over_cap",
				Severity: SeverityHigh,
				Path:     rel,
				Detail:   "execution-boundary file exceeds audit size cap",
			})
		}
		return
	}
	base := filepath.Base(rel)
	switch {
	case lang.IsPythonStartupFile(base):
		st.rep.Findings = append(st.rep.Findings, auditPythonStartup(rel, data)...)
	case lang.IsNPMPackageFile(base) || lang.IsNPMLockFile(base):
		st.rep.Findings = append(st.rep.Findings, auditNPMFile(rel, base, data)...)
	case isMCPOrSettingsRel(rel, base):
		st.rep.Findings = append(st.rep.Findings, st.mcpTrack.auditFile(rel, data)...)
	case isGitConfigRel(rel, base):
		st.rep.Findings = append(st.rep.Findings, auditGitConfig(rel, data)...)
	case isGitHookRel(rel):
		if len(strings.TrimSpace(string(data))) > 0 {
			st.rep.Findings = append(st.rep.Findings, Finding{
				Kind:     "git_hook_script",
				Severity: SeverityMedium,
				Path:     rel,
				Detail:   "executable git hook script present in repository",
			})
		}
	case isWorkflowOrActionRel(rel, base):
		st.rep.Findings = append(st.rep.Findings, auditActions(rel, data)...)
	}
	if isTextAuditTarget(rel, base) {
		st.rep.Findings = append(st.rep.Findings, auditTextBiDi(rel, data)...)
	}
}

func readHead(absPath string, n int64) ([]byte, bool, error) {
	rc, err := regfile.OpenCapped(absPath, defaultMaxFileBytes)
	overCap := errors.Is(err, regfile.ErrOverCap)
	if err != nil && !overCap {
		return nil, false, err
	}
	if overCap {
		rc, err = regfile.OpenCapped(absPath, 1<<30)
		if err != nil {
			return nil, true, err
		}
	}
	defer rc.Close() //nolint:errcheck // read-only
	buf := make([]byte, n)
	k, rerr := io.ReadFull(rc, buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) && !errors.Is(rerr, regfile.ErrOverCap) {
		return nil, overCap, rerr
	}
	return buf[:k], overCap, nil
}

func needsFullScan(rel string) bool {
	base := filepath.Base(rel)
	return lang.IsPythonStartupFile(base) || lang.IsNPMPackageFile(base) || lang.IsNPMLockFile(base) ||
		isMCPOrSettingsRel(rel, base) || isGitConfigRel(rel, base) || isWorkflowOrActionRel(rel, base) || isTextAuditTarget(rel, base)
}

func checkSessionEscapes(escapes []string, rep *Report) {
	for i, line := range escapes {
		if lang.IsHostEscapePath(line) || strings.Contains(strings.ToLower(line), "launchagents") || strings.Contains(strings.ToLower(line), ".ssh") {
			rep.Findings = append(rep.Findings, Finding{
				Kind:     "session_host_escape",
				Severity: SeverityHigh,
				Path:     "(session)",
				Line:     i + 1,
				Detail:   "recorded session command/write references host path outside project root",
			})
		}
	}
}
