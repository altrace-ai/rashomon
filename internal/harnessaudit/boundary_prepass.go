package harnessaudit

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// wellKnownBoundaryFiles are language-neutral nested boundary files audited
// before the main walk, outside opts.MaxFiles. Root-level language manifests and
// startup files are discovered via ReadDir(absRoot) + lang.* predicates (LANG-0).
var wellKnownBoundaryFiles = [...]string{
	".mcp.json",
	".cursor/mcp.json",
	".vscode/mcp.json",
	".claude/settings.json",
	".claude/settings.local.json",
	".git/config",
	".gitconfig",
	"action.yml",
	"action.yaml",
	"CLAUDE.md",
	"CLAUDE.local.md",
	"AGENTS.md",
	"GEMINI.md",
	"SKILL.md",
	".cursorrules",
	".windsurfrules",
}

// wellKnownBoundaryDirs are small boundary directories walked before the main
// file-count budget so high-risk hooks/workflows/settings are always inspected.
var wellKnownBoundaryDirs = [...]string{
	".git/hooks",
	".github/workflows",
	".claude",
	".cursor",
	".vscode",
}

func auditWellKnownBoundaries(absRoot string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string), seen map[string]bool) {
	if entries, err := os.ReadDir(absRoot); err == nil {
		for _, ent := range entries {
			name := ent.Name()
			p := filepath.Join(absRoot, name)
			if ent.Type()&fs.ModeSymlink != 0 {
				if isBoundaryTarget(p, name, name) || isBoundaryDirAlias(name) {
					auditSymlinkAlias(absRoot, p, name, opts, rep, mcpTrack, addUnread, seen)
				}
				continue
			}
			if ent.IsDir() {
				if isBoundaryDirAlias(name) {
					walkBoundedBoundaryDir(absRoot, p, name, opts, rep, mcpTrack, addUnread, seen, 0)
				}
				continue
			}
			if ent.Type().IsRegular() && isBoundaryTarget(p, name, name) && !seen[name] {
				seen[name] = true
				rep.FilesScanned++
				auditFile(p, name, opts, rep, mcpTrack, addUnread)
			}
		}
	}
	for _, rel := range wellKnownBoundaryFiles {
		p := filepath.Join(absRoot, filepath.FromSlash(rel))
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			auditSymlinkAlias(absRoot, p, rel, opts, rep, mcpTrack, addUnread, seen)
			continue
		}
		if !fi.Mode().IsRegular() || seen[rel] {
			continue
		}
		seen[rel] = true
		rep.FilesScanned++
		auditFile(p, rel, opts, rep, mcpTrack, addUnread)
	}
	for _, dirRel := range wellKnownBoundaryDirs {
		p := filepath.Join(absRoot, filepath.FromSlash(dirRel))
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			auditSymlinkAlias(absRoot, p, dirRel, opts, rep, mcpTrack, addUnread, seen)
			continue
		}
		if fi.IsDir() {
			walkBoundedBoundaryDir(absRoot, p, dirRel, opts, rep, mcpTrack, addUnread, seen, 0)
		}
	}
	auditStartupFilesPrepass(absRoot, opts, rep, mcpTrack, addUnread, seen)
}

func auditStartupFilesPrepass(absRoot string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string), seen map[string]bool) {
	walked := 0
	const maxStartupPrepassEntries = 20000
	for _, rootSub := range [...]string{".venv", "venv", "site-packages", "dist-packages", "lib", ".tox"} {
		dir := filepath.Join(absRoot, rootSub)
		if _, err := os.Lstat(dir); err != nil {
			continue
		}
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if walked++; walked > maxStartupPrepassEntries {
				return fs.SkipAll
			}
			relOS, rerr := filepath.Rel(absRoot, p)
			if rerr != nil {
				return nil
			}
			rel := filepath.ToSlash(relOS)
			if d.Type()&fs.ModeSymlink != 0 {
				if lang.IsPythonStartupFile(rel) {
					auditSymlinkAlias(absRoot, p, rel, opts, rep, mcpTrack, addUnread, seen)
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() || !lang.IsPythonStartupFile(rel) || seen[rel] {
				return nil
			}
			seen[rel] = true
			rep.FilesScanned++
			auditFile(p, rel, opts, rep, mcpTrack, addUnread)
			return nil
		})
	}
}

// auditSymlinkAlias checks whether a symlink at p (alias rel) resolves strictly
// inside absRoot. If it points outside absRoot, it is never read (TestCRIT4).
// If it points inside absRoot and rel is a boundary file or directory, it audits
// the resolved target under the alias name rel so symlink aliasing cannot evade
// name-based boundary checks.
func isVenvOrVendorRel(rel string) bool {
	low := strings.ToLower(rel)
	for _, seg := range strings.Split(low, "/") {
		switch seg {
		case ".venv", "venv", "node_modules", "vendor", ".tox", ".nox":
			return true
		}
	}
	return false
}

func auditSymlinkAlias(absRoot, p, rel string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string), seen map[string]bool) {
	base := filepath.Base(rel)
	inVendor := isVenvOrVendorRel(rel)
	noteSkip := func() {
		if !inVendor || isBoundaryTarget("", rel, base) {
			addUnread("symlink skipped")
		}
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		noteSkip()
		return
	}
	relTarget, err := filepath.Rel(absRoot, real)
	if err != nil || relTarget == "." || !filepath.IsLocal(relTarget) {
		noteSkip()
		return
	}
	fi, err := os.Stat(real)
	if err != nil {
		noteSkip()
		return
	}
	if fi.IsDir() {
		if isBoundaryDirAlias(rel) {
			walkBoundedBoundaryDir(absRoot, real, rel, opts, rep, mcpTrack, addUnread, seen, 0)
			return
		}
		noteSkip()
		return
	}
	if !fi.Mode().IsRegular() {
		noteSkip()
		return
	}
	if isBoundaryTarget(real, rel, base) || isTextAuditTarget(rel, base) {
		if !seen[rel] {
			seen[rel] = true
			rep.FilesScanned++
			auditFile(real, rel, opts, rep, mcpTrack, addUnread)
		}
		return
	}
	noteSkip()
}

func isBoundaryDirAlias(rel string) bool {
	switch rel {
	case ".claude", ".cursor", ".vscode", ".github", ".github/workflows", ".git/hooks", "sitecustomize", "usercustomize":
		return true
	}
	return strings.HasSuffix(rel, "/.claude") || strings.HasSuffix(rel, "/.cursor") ||
		strings.HasSuffix(rel, "/.vscode") ||
		strings.HasSuffix(rel, "/.github/workflows") || strings.HasSuffix(rel, "/.git/hooks") ||
		strings.HasSuffix(rel, "/sitecustomize") || strings.HasSuffix(rel, "/usercustomize")
}

func walkBoundedBoundaryDir(absRoot, realDir, aliasPrefix string, opts Options, rep *Report, mcpTrack *mcpTracker, addUnread func(string), seen map[string]bool, depth int) {
	if depth > 4 {
		return
	}
	entries, err := os.ReadDir(realDir)
	if err != nil {
		addUnread("walk error")
		return
	}
	const maxBoundaryDirEntries = 256
	for i, ent := range entries {
		if i >= maxBoundaryDirEntries {
			rep.Truncated = true
			addUnread("boundary dir entry cap reached")
			return
		}
		childReal := filepath.Join(realDir, ent.Name())
		childRel := aliasPrefix + "/" + ent.Name()
		if ent.Type()&fs.ModeSymlink != 0 {
			auditSymlinkAlias(absRoot, childReal, childRel, opts, rep, mcpTrack, addUnread, seen)
			continue
		}
		if ent.IsDir() {
			walkBoundedBoundaryDir(absRoot, childReal, childRel, opts, rep, mcpTrack, addUnread, seen, depth+1)
			continue
		}
		if !ent.Type().IsRegular() || seen[childRel] {
			continue
		}
		seen[childRel] = true
		rep.FilesScanned++
		auditFile(childReal, childRel, opts, rep, mcpTrack, addUnread)
	}
}

func isLangBoundaryPath(rel string) bool {
	if strings.ContainsAny(rel, `"\\`) {
		return false
	}
	return lang.BoundaryHint([]byte(`"Write"`), []byte(`{"file_path":"`+rel+`"}`))
}

func isBoundaryTarget(absPath, rel, base string) bool {
	return lang.IsPythonStartupFile(rel) ||
		lang.IsNPMPackageFile(base) || lang.IsNPMLockFile(base) ||
		isMCPOrSettingsRel(rel, base) ||
		isGitConfigRel(absPath, rel, base) ||
		isGitHookRel(rel) ||
		isWorkflowOrActionRel(rel, base) ||
		isLangBoundaryPath(rel)
}
