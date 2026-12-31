package main

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

const (
	maxMigFiles     = 32
	maxMigFileBytes = 256 << 10
)

func appendMigrationAdvisory(line string, active bool, root string, run *store.Run, st *store.Store) string {
	if !active || root == "" {
		return line
	}
	scopeV5 := st != nil && hook.PromptRecordScope(st) == store.RecordScopeV5
	adv, ok := partialMigrationNote(root, sessionEditedRels(run, root), scopeV5)
	if !ok {
		return line
	}
	if line == "" {
		return "rashomon: " + adv
	}
	return line + " | " + adv
}

func sessionEditedRels(run *store.Run, root string) []string {
	if run == nil || root == "" {
		return nil
	}
	cleanRoot := resolveFilePath(root)
	var out []string
	for _, tt := range verify.TreeTargets(run) {
		if (tt.Key.Project == "" || tt.Key.Project == root || tt.Key.Project == cleanRoot) && tt.Key.Path != "" &&
			!filepath.IsAbs(tt.Key.Path) && filepath.IsLocal(filepath.FromSlash(tt.Key.Path)) {
			out = append(out, filepath.ToSlash(tt.Key.Path))
			continue
		}
		p := tt.File
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) {
			p = resolveFilePath(p)
			rel, err := filepath.Rel(cleanRoot, p)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			p = filepath.ToSlash(rel)
		}
		out = append(out, p)
	}
	return out
}

// partialMigrationNote compares committed base files (via zero-exec
// lang.LastCommit) against current files on disk across editedRels, reporting
// an incomplete move only when an identifier lost >=2 refs while keeping >=1
// and another identifier gained >=2 refs in the same diff.
func partialMigrationNote(root string, editedRels []string, scopeV5 bool) (string, bool) {
	if root == "" || len(editedRels) == 0 {
		return "", false
	}
	gitDir, common, ok := baseline.GitDirs(root)
	if !ok {
		return "", false
	}
	readBase, done := lang.LastCommit(gitDir, common)
	defer done()
	seen := map[string]bool{}
	var rels []string
	for _, r := range editedRels {
		if r == "" || seen[r] || !filepath.IsLocal(filepath.FromSlash(r)) {
			continue
		}
		seen[r] = true
		rels = append(rels, r)
		if len(rels) >= maxMigFiles {
			break
		}
	}
	sort.Strings(rels)
	var baseTexts, headTexts []string
	for _, rel := range rels {
		base, hasBase := readBase(rel)
		if !hasBase {
			continue
		}
		head, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(rel)), maxMigFileBytes)
		if err != nil {
			continue
		}
		baseTexts = append(baseTexts, string(base))
		headTexts = append(headTexts, string(head))
	}
	if len(baseTexts) == 0 {
		return "", false
	}
	oldName, newName, _, headA, _, found := lang.BaseHeadMigrationDelta(baseTexts, headTexts)
	if !found {
		return "", false
	}
	if !scopeV5 {
		return fmt.Sprintf("partial migration in progress: %d remaining", headA), true
	}
	return fmt.Sprintf("partial migration %s -> %s: %d remaining", oldName, newName, headA), true
}
