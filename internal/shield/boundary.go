package shield

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// RuleExec is the shield rule for zero-day execution-boundary commands and
// edits (startup hooks, git config, MCP/settings overrides, unpinned actions,
// piped remote scripts, Trojan Source BiDi, and host path escapes).
const RuleExec = "shield-exec"

func boundaryCommand(words []string, line string) (Finding, bool) {
	r, ok := lang.BoundaryRuling(words, line)
	if !ok || r.Danger != lang.ExecBoundary {
		return Finding{}, false
	}
	clause := r.Act
	if r.Effect != "" {
		clause += "; " + r.Effect
	}
	return Finding{Rule: RuleExec, Clause: clause}, true
}

// HostPathFinding reports a RuleExec finding when rawPath is an absolute or
// home-relative path targeting a sensitive host directory or startup config
// outside the project root.
func HostPathFinding(rawPath string) (Finding, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(rawPath), `\`, "/")
	if norm == "" {
		return Finding{}, false
	}
	if !strings.HasPrefix(norm, "/") && !strings.HasPrefix(norm, "~/") &&
		!strings.HasPrefix(norm, "$HOME/") && !strings.HasPrefix(norm, "${HOME}/") {
		return Finding{}, false
	}
	if how, ok := lang.BoundaryEdit(norm, nil, nil); ok {
		return Finding{Rule: RuleExec, Clause: "this edit " + how}, true
	}
	return Finding{}, false
}

func hostCommandPath(dir string, words []string) (Finding, bool) {
	for _, w := range words[1:] {
		if w == "" || strings.HasPrefix(w, "-") {
			continue
		}
		target := under(dir, w)
		norm := strings.ReplaceAll(target, `\`, "/")
		if strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "~/") ||
			strings.HasPrefix(norm, "$HOME/") || strings.HasPrefix(norm, "${HOME}/") {
			if how, ok := lang.BoundaryEdit(norm, nil, nil); ok {
				return Finding{Rule: RuleExec, Clause: "command " + how}, true
			}
		}
	}
	return Finding{}, false
}

func boundaryEdit(rel string, before, after []string) (Finding, bool) {
	if lang.IsHostEscapePath(rel) {
		return Finding{Rule: RuleExec, Clause: "this edit targets a host directory outside the project root"}, true
	}
	if f, ok := HostPathFinding(rel); ok {
		return f, true
	}
	if how, ok := lang.BoundaryEdit(rel, before, after); ok {
		return Finding{Rule: RuleExec, Clause: "this edit " + how}, true
	}
	return Finding{}, false
}

// EditHost inspects an out-of-root host path (already verified outside
// projectRoot) for host execution-boundary escapes.
func EditHost(hostPath string) (Finding, bool) {
	if lang.IsOutOfRootBoundary(hostPath) {
		return Finding{Rule: RuleExec, Clause: "this edit targets a host directory outside the project root"}, true
	}
	return Finding{}, false
}

// EditHostTarget checks raw, expanded, and resolved paths for out-of-root boundary escapes.
func EditHostTarget(home, cwd, raw string, resolve func(string) string) (string, bool) {
	exp := lang.ExpandHostPath(home, cwd, raw)
	var resolved string
	if resolve != nil {
		resolved = resolve(filepath.FromSlash(exp))
	}
	for _, c := range [...]string{raw, exp, resolved} {
		if lang.IsOutOfRootBoundary(c) {
			return filepath.ToSlash(c), true
		}
	}
	return "", false
}

// DeclaredProjectRel returns the slash-relative path inside root for an
// unresolved target path (preserving protect_path checks on symlinked entries).
func DeclaredProjectRel(root, resolvedRoot, cwd, resolvedCwd, name string) (string, bool) {
	if root == "" || name == "" {
		return "", false
	}
	abs := name
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, name)
	}
	abs = filepath.Clean(abs)
	for _, r := range [...]string{root, resolvedRoot} {
		if r != "" {
			if rel, err := filepath.Rel(r, abs); err == nil && rel != "." && filepath.IsLocal(rel) {
				return filepath.ToSlash(rel), true
			}
		}
	}
	if in, err := filepath.Rel(cwd, abs); err == nil && filepath.IsLocal(in) && resolvedCwd != "" {
		if rel, err := filepath.Rel(root, filepath.Join(resolvedCwd, in)); err == nil && rel != "." && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

// HasSymlinkComponent reports whether exp or any directory segment under bases is a symlink.
func HasSymlinkComponent(exp string, bases []string, isLink func(string) bool) bool {
	if isLink(exp) {
		return true
	}
	cleanTarget := filepath.Clean(exp)
	for _, base := range bases {
		if base == "" {
			continue
		}
		rel, err := filepath.Rel(base, cleanTarget)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		cur := base
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			cur = filepath.Join(cur, part)
			if isLink(cur) {
				return true
			}
		}
	}
	return false
}

// WalkReadlink resolves dangling leaf or parent directory symlinks component-wise.
func WalkReadlink(clean string, readLink func(string) (string, bool)) (string, bool) {
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol
	if strings.HasPrefix(rest, string(filepath.Separator)) {
		cur += string(filepath.Separator)
		rest = strings.TrimLeft(rest, string(filepath.Separator))
	}
	changed := false
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if link, ok := readLink(cur); ok && link != "" {
			if !filepath.IsAbs(link) {
				link = filepath.Join(filepath.Dir(cur), link)
			}
			cur = filepath.Clean(link)
			changed = true
		}
	}
	return cur, changed
}

// EditDiff builds memory-applied before/after slices for Edit/MultiEdit when
// existing file bytes match all from hunks, falling back to the raw hunks.
func EditDiff(existing []byte, readOK, whole bool, from, to []string) (before, after []string) {
	return EditDiffAll(existing, readOK, whole, false, from, to)
}

// EditDiffAll builds memory-applied before/after slices, honoring replaceAll.
func EditDiffAll(existing []byte, readOK, whole, replaceAll bool, from, to []string) (before, after []string) {
	flags := make([]bool, len(to))
	if replaceAll {
		for i := range flags {
			flags[i] = true
		}
	}
	return EditDiffHunks(existing, readOK, whole, from, to, flags)
}

// EditDiffHunks builds memory-applied before/after slices, honoring per-hunk
// replaceAll flags for both Edit and MultiEdit.
func EditDiffHunks(existing []byte, readOK, whole bool, from, to []string, replaceAll []bool) (before, after []string) {
	if whole {
		return []string{string(existing)}, to
	}
	if readOK && len(from) > 0 && len(from) == len(to) {
		cur := string(existing)
		ok := true
		for i := range from {
			if from[i] == "" {
				if cur != "" {
					ok = false
					break
				}
				cur = to[i]
				continue
			}
			if !strings.Contains(cur, from[i]) {
				ok = false
				break
			}
			if i < len(replaceAll) && replaceAll[i] {
				cur = strings.ReplaceAll(cur, from[i], to[i])
			} else {
				cur = strings.Replace(cur, from[i], to[i], 1)
			}
		}
		if ok {
			return []string{string(existing)}, []string{cur}
		}
	}
	return from, to
}
