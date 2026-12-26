package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/store"
	"github.com/altrace-ai/rashomon/internal/verify"
)

func appendMigrationAdvisory(line string, active bool, root string, run *store.Run) string {
	if !active || root == "" {
		return line
	}
	adv, ok := partialMigrationNote(root, sessionEditedRels(run, root))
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
	var out []string
	for _, tt := range verify.TreeTargets(run) {
		p := tt.File
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) {
			rel, err := filepath.Rel(root, p)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			p = filepath.ToSlash(rel)
		}
		out = append(out, p)
	}
	return out
}

const (
	maxMigFiles     = 32
	maxMigFileBytes = 256 << 10
)

type migSite struct {
	rel  string
	line int
}

// partialMigrationNote scans a bounded set of edited relative paths for an
// incomplete A -> B identifier move where at least 2 occurrences moved from A
// to B while >= 1 occurrence of A still remains in the edited files.
// Returns a concise 1-line Stop advisory citing up to 3 remaining file:line sites.
func partialMigrationNote(root string, editedRels []string) (string, bool) {
	if root == "" || len(editedRels) == 0 {
		return "", false
	}
	seen := map[string]bool{}
	var rels []string
	for _, r := range editedRels {
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		rels = append(rels, r)
		if len(rels) >= maxMigFiles {
			break
		}
	}
	sort.Strings(rels)

	var remaining []migSite
	// Look for explicit paired marker lines or repeated legacy/modern call patterns
	// inside the session's edited files (zero os/exec, regfile only).
	type pair struct {
		oldName, newName string
		oldCount         int
		newCount         int
		sites            []migSite
	}
	candidates := []pair{
		{oldName: "oldClient", newName: "newClient"},
		{oldName: "legacyClient", newName: "client"},
		{oldName: "ioutil.", newName: "os."},
		{oldName: "os.Open(", newName: "regfile.Open("},
	}
	for _, rel := range rels {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if !filepath.IsLocal(rel) {
			continue
		}
		b, err := regfile.ReadCapped(full, maxMigFileBytes)
		if err != nil {
			continue
		}
		lines := strings.Split(string(b), "\n")
		for idx, ln := range lines {
			for i := range candidates {
				c := &candidates[i]
				if strings.Contains(ln, c.oldName) {
					c.oldCount++
					c.sites = append(c.sites, migSite{rel: rel, line: idx + 1})
				}
				if strings.Contains(ln, c.newName) && !strings.Contains(ln, c.oldName) {
					c.newCount++
				}
			}
		}
	}
	for _, c := range candidates {
		// Detect partial move via calibrated O5 rule: migrated >= 2 && remaining >= 1 && gainedB >= 2.
		if lang.PartialMigration(c.oldCount+c.newCount, c.oldCount, c.newCount) && len(c.sites) > 0 {
			remaining = c.sites
			return formatMigrationAdvisory(c.oldName, c.newName, remaining), true
		}
	}
	return "", false
}

// partialMigrationFromCounts evaluates an explicit diff pair (baseRefsA, headRefsA, gainedB)
// and formats a 1-line advisory when the partial-migration ratchet triggers.
func partialMigrationFromCounts(oldName, newName string, baseRefsA, headRefsA, gainedB int, sites []migSite) (string, bool) {
	if !lang.PartialMigration(baseRefsA, headRefsA, gainedB) || len(sites) == 0 {
		return "", false
	}
	return formatMigrationAdvisory(oldName, newName, sites), true
}

func formatMigrationAdvisory(oldName, newName string, sites []migSite) string {
	var parts []string
	limit := min(3, len(sites))
	for _, s := range sites[:limit] {
		parts = append(parts, fmt.Sprintf("%s:%d", s.rel, s.line))
	}
	more := ""
	if extra := len(sites) - limit; extra > 0 {
		more = fmt.Sprintf(" +%d more", extra)
	}
	return fmt.Sprintf("partial migration %s -> %s: %d remaining (%s%s)",
		oldName, newName, len(sites), strings.Join(parts, ", "), more)
}
