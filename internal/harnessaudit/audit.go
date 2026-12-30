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
	maxFindingsPerFile  = 20
)

// DefaultMaxFileBytes is the default per-file read cap shared with callers
// such as Stage-0 reachability inspection so boundary audits stay consistent.
const DefaultMaxFileBytes = defaultMaxFileBytes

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

// Run audits root strictly within projectRoot confinement (TestCRIT4).
func Run(root string, opts Options) (Report, error) {
	opts = opts.withDefaults()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return Report{}, err
	}
	absRoot = filepath.Clean(absRoot)
	// Resolve symlinks on the root itself (e.g. /tmp -> /private/tmp or symlinked repo);
	// symlinks inside root are strictly confined and never escape absRoot.
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return Report{}, err
	}
	absRoot = filepath.Clean(realRoot)
	fi, err := os.Stat(absRoot)
	if err != nil {
		return Report{}, err
	}
	if !fi.IsDir() {
		return Report{}, errors.New("harnessaudit: root is not a directory")
	}

	rep := Report{Root: absRoot}
	mcpTrack := newMCPTracker(absRoot, opts)
	unreadSeen := map[string]bool{}
	addUnread := func(reason string) {
		rep.UnreadCount++
		if reason != "" && !unreadSeen[reason] && len(rep.UnreadReasons) < 16 {
			unreadSeen[reason] = true
			rep.UnreadReasons = append(rep.UnreadReasons, reason)
		}
	}

	seenRel := map[string]bool{}
	auditWellKnownBoundaries(absRoot, opts, &rep, mcpTrack, addUnread, seenRel)

	walkFiles := 0
	var deferredDirs []string
	if err = walkAuditSubtree(absRoot, absRoot, opts, &rep, mcpTrack, addUnread, seenRel, &walkFiles, true, &deferredDirs); err != nil {
		return rep, err
	}
	for _, vd := range deferredDirs {
		if walkFiles >= opts.MaxFiles {
			rep.Truncated = true
			addUnread("max files cap reached")
			break
		}
		if err = walkAuditSubtree(absRoot, vd, opts, &rep, mcpTrack, addUnread, seenRel, &walkFiles, false, nil); err != nil {
			return rep, err
		}
	}

	checkSessionEscapes(opts.SessionEscapes, &rep)
	if err := mcpTrack.finalize(&rep); err != nil {
		return rep, err
	}

	slices.SortStableFunc(rep.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Detail, b.Detail))
	})
	return rep, nil
}

func walkAuditSubtree(absRoot, startDir string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string), seenRel map[string]bool, walkFiles *int, deferHeavy bool, deferredDirs *[]string) error {
	return filepath.WalkDir(startDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			addUnread("walk error")
			return nil
		}
		if p == absRoot {
			rep.DirsScanned++
			return nil
		}
		relOS, err := filepath.Rel(absRoot, p)
		if err != nil || relOS == ".." || strings.HasPrefix(relOS, ".."+string(filepath.Separator)) || filepath.IsAbs(relOS) {
			addUnread("path outside root")
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if d.Type()&fs.ModeSymlink != 0 {
			auditSymlinkAlias(absRoot, p, rel, opts, rep, mcpTrack, addUnread, seenRel)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		depth := 1 + strings.Count(rel, "/")
		if d.IsDir() {
			if shouldSkipGitDir(rel) {
				return filepath.SkipDir
			}
			if deferHeavy && deferredDirs != nil && p != startDir && isHeavyVendorDir(d.Name()) {
				*deferredDirs = append(*deferredDirs, p)
				return filepath.SkipDir
			}
			if depth > opts.MaxDepth {
				rep.Truncated = true
				addUnread("max depth reached")
				return filepath.SkipDir
			}
			rep.DirsScanned++
			return nil
		}
		if seenRel[rel] {
			return nil
		}
		if *walkFiles >= opts.MaxFiles {
			rep.Truncated = true
			addUnread("max files cap reached")
			return filepath.SkipAll
		}
		*walkFiles++
		seenRel[rel] = true
		rep.FilesScanned++
		auditFile(p, rel, opts, rep, mcpTrack, addUnread)
		return nil
	})
}

func isHeavyVendorDir(name string) bool {
	switch strings.ToLower(name) {
	case ".venv", "venv", "node_modules", "vendor", "__pycache__", "dist", "build", "target", ".tox", ".nox":
		return true
	}
	return false
}

func shouldSkipGitDir(rel string) bool {
	if !strings.HasPrefix(rel, ".git/") && !strings.Contains(rel, "/.git/") {
		return false
	}
	sub := rel
	if idx := strings.LastIndex(rel, ".git/"); idx >= 0 {
		sub = rel[idx+len(".git/"):]
	}
	switch sub {
	case "", "hooks", "modules", "worktrees":
		return false
	}
	if strings.HasPrefix(sub, "modules/") || strings.HasPrefix(sub, "worktrees/") {
		base := filepath.Base(sub)
		switch base {
		case "objects", "logs", "refs", "info", "rr-cache", "branches":
			return true
		}
		return false
	}
	return true
}

func auditFile(absPath, rel string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string)) {
	head, sizeTooLarge, err := readHead(absPath, headProbeBytes, opts.MaxFileBytes)
	if err != nil {
		addUnread("unreadable file")
		return
	}
	base := filepath.Base(rel)
	isBoundary := isBoundaryTarget(absPath, rel, base)
	isText := isTextAuditTarget(rel, base)
	if bf, ok := detectBinary(rel, head); ok {
		rep.Findings = append(rep.Findings, bf)
		if !isBoundary {
			return
		}
	}
	if !isBoundary && !isText {
		return
	}
	if sizeTooLarge {
		if isBoundary {
			rep.Findings = append(rep.Findings, Finding{
				Kind:     "boundary_file_over_cap",
				Severity: SeverityHigh,
				Path:     rel,
				Detail:   "execution-boundary file exceeds audit size cap; contents not verified",
			})
			addUnread("boundary file over size cap")
			return
		}
		addUnread("file over size cap")
		return
	}
	data, err := regfile.ReadCapped(absPath, opts.MaxFileBytes)
	if err != nil {
		if isBoundary && errors.Is(err, regfile.ErrOverCap) {
			rep.Findings = append(rep.Findings, Finding{
				Kind:     "boundary_file_over_cap",
				Severity: SeverityHigh,
				Path:     rel,
				Detail:   "execution-boundary file exceeds audit size cap; contents not verified",
			})
			addUnread("boundary file over size cap")
			return
		}
		addUnread("file over size cap or non-regular")
		return
	}
	runBoundaryAuditors(absPath, rel, base, data, rep, mcpTrack, addUnread)
	if isText {
		rep.Findings = append(rep.Findings, auditTextBiDi(rel, data)...)
	}
}

func runBoundaryAuditors(absPath, rel, base string, data []byte, rep *Report, mcpTrack *mcpTracker, addUnread func(string)) {
	switch {
	case lang.IsPythonStartupFile(rel):
		rep.Findings = append(rep.Findings, auditPythonStartup(rel, data)...)
	case lang.IsNPMPackageFile(base) || lang.IsNPMLockFile(base):
		rep.Findings = append(rep.Findings, auditNPMFile(rel, base, data, addUnread)...)
	case isMCPOrSettingsRel(rel, base):
		rep.Findings = append(rep.Findings, mcpTrack.auditFile(rel, data, addUnread)...)
	case isGitConfigRel(absPath, rel, base):
		rep.Findings = append(rep.Findings, auditGitConfig(rel, data)...)
	case isGitHookRel(rel):
		if len(strings.TrimSpace(string(data))) > 0 {
			rep.Findings = append(rep.Findings, Finding{
				Kind:     "git_hook_script",
				Severity: SeverityMedium,
				Path:     rel,
				Detail:   "executable git hook script present in repository",
			})
		}
	case isWorkflowOrActionRel(rel, base):
		rep.Findings = append(rep.Findings, auditActions(rel, data)...)
	default:
		if isLangBoundaryPath(rel) {
			if how, ok := lang.BoundaryEdit(rel, nil, []string{string(data)}); ok {
				kind := "package_install_hook"
				if strings.EqualFold(base, "binding.gyp") {
					kind = "npm_native_binding_gyp"
				}
				rep.Findings = append(rep.Findings, Finding{
					Kind:     kind,
					Severity: SeverityHigh,
					Path:     rel,
					Line:     1,
					Detail:   "file " + how,
				})
			}
		}
	}
}

func readHead(absPath string, n, maxBytes int64) ([]byte, bool, error) {
	rc, err := regfile.OpenCapped(absPath, maxBytes)
	overCap := errors.Is(err, regfile.ErrOverCap)
	if err != nil && !overCap {
		return nil, false, err
	}
	if overCap {
		// Re-open with a larger cap just to probe headProbeBytes for binary magic.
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

func checkSessionEscapes(escapes []string, rep *Report) {
	for i, line := range escapes {
		for _, pat := range [...]string{"/.ssh", "~/.ssh", "LaunchAgents", "LaunchDaemons", "/.local/bin", "~/.local/bin", "systemd/user"} {
			if strings.Contains(line, pat) {
				rep.Findings = append(rep.Findings, Finding{
					Kind:     "session_host_escape",
					Severity: SeverityHigh,
					Path:     "(session)",
					Line:     i + 1,
					Detail:   "recorded session command/write references host path outside project root",
				})
				break
			}
		}
	}
}
