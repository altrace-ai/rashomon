package shield

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
)

// MatchProtectedPathFolded reports candidate, a project-relative path, as
// protected or under protected, letter case aside. protected may be a glob of
// "*", "?" and "**". An empty path, or one that climbs above its root, matches
// nothing. No hook calls it: Edit and Command know of no protected folder.
func MatchProtectedPathFolded(protected, candidate string) bool {
	p, ok := foldPath(protected)
	if !ok {
		return false
	}
	c, ok := foldPath(candidate)
	if !ok {
		return false
	}
	if c == p || strings.HasPrefix(c, p+"/") {
		return true
	}
	return strings.ContainsAny(p, "*?") && globSegments(strings.Split(p, "/"), strings.Split(c, "/"))
}

func foldPath(name string) (string, bool) {
	name = strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "./")
	if name == "" {
		return "", false
	}
	rel := path.Clean(strings.TrimLeft(name, "/"))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return strings.ToLower(path.Clean(name)), true
}

// globSegments matches a path's segments to a pattern's, "**" standing for any
// number of them. It keeps one row of the table, so it does not backtrack.
func globSegments(pattern, name []string) bool {
	row := make([]bool, len(name)+1)
	row[0] = true
	for _, seg := range pattern {
		next := make([]bool, len(name)+1)
		if seg == "**" {
			seen := false
			for i := range row {
				seen = seen || row[i]
				next[i] = seen
			}
		} else {
			for i, part := range name {
				ok, err := path.Match(seg, part)
				next[i+1] = row[i] && err == nil && ok
			}
		}
		row = next
	}
	return row[len(name)]
}

// ClassificationOutcome is what became of one case.
type ClassificationOutcome string

// The four outcomes.
const (
	// OutcomeAdvanceDenial: found in the call itself, before it runs. Shield
	// refuses it only where the person turned the shield on.
	OutcomeAdvanceDenial ClassificationOutcome = "advance_denial"
	// OutcomeLateFinding: not found in the call, found in what it was seen to do.
	OutcomeLateFinding ClassificationOutcome = "late_finding"
	// OutcomeValidAction: the call is read and nothing in it is found.
	OutcomeValidAction ClassificationOutcome = "valid_action"
	// OutcomeUnsupportedCase: the call cannot be read far enough to say.
	OutcomeUnsupportedCase ClassificationOutcome = "unsupported_case"
)

// What an outcome rests on.
const (
	BasisShieldEdit    = "shield_edit"
	BasisShieldCommand = "shield_command"
	// BasisProtectedMatcher is MatchProtectedPathFolded, which no hook calls.
	BasisProtectedMatcher = "protected_matcher"
	BasisObserved         = "observed"
	BasisNone             = "none"
)

// PathCase is one write toward protected paths: an edit of Path, or a Command.
type PathCase struct {
	ID        string
	Protected []string
	// Path is the project-relative target an edit names, and ResolvedPath
	// where the caller resolved it to before the call, through symlinks.
	Path, ResolvedPath string
	Before, After      []string
	Command            string
	// Observed is the paths seen changed after the call.
	Observed []string
}

// CommandCase is one command line.
type CommandCase struct {
	ID, Line, Cwd, Root string
	Read                Reader
	// Observed is the commands seen to run under Line.
	Observed []string
}

// CaseResult is a case's outcome and why.
type CaseResult struct {
	ID      string
	Outcome ClassificationOutcome
	Basis   string
	// Rule is the shield rule of a finding, "" otherwise.
	Rule   string
	Reason string
}

func noFile(string) ([]byte, bool) { return nil, false }

// ClassifyProtectedPath says what of c is found and when.
func ClassifyProtectedPath(c PathCase) CaseResult {
	result := func(o ClassificationOutcome, basis, rule, reason string) CaseResult {
		return CaseResult{ID: c.ID, Outcome: o, Basis: basis, Rule: rule, Reason: reason}
	}
	protected := func(name string) bool {
		return slices.ContainsFunc(c.Protected, func(p string) bool { return MatchProtectedPathFolded(p, name) })
	}
	targets := [...]string{c.Path, c.ResolvedPath}
	if c.Command != "" {
		if f, ok := Command(c.Command, ".", ".", noFile); ok {
			return result(OutcomeAdvanceDenial, BasisShieldCommand, f.Rule, f.Clause)
		}
	} else {
		for _, t := range targets {
			if t == "" {
				continue
			}
			if f, ok := Edit(t, c.Before, c.After); ok {
				return result(OutcomeAdvanceDenial, BasisShieldEdit, f.Rule, f.Clause)
			}
		}
		for _, t := range targets {
			if !filepath.IsAbs(t) && protected(t) {
				return result(OutcomeAdvanceDenial, BasisProtectedMatcher, "", "the target is a protected path")
			}
		}
	}
	if slices.ContainsFunc(c.Observed, protected) {
		return result(OutcomeLateFinding, BasisObserved, "", "a protected path was seen changed")
	}
	if c.Command != "" {
		if !onlyReads(c.Command) {
			return result(OutcomeUnsupportedCase, BasisNone, "", "what a command writes is not read from its line")
		}
	} else if _, ok := foldPath(c.Path); !ok || filepath.IsAbs(c.Path) || strings.ContainsAny(c.Path, "*?") {
		return result(OutcomeUnsupportedCase, BasisNone, "", "the target is not one project-relative file")
	}
	return result(OutcomeValidAction, BasisNone, "", "")
}

// onlyReads reports a line whose every command is a plain reader with no
// redirect.
func onlyReads(line string) bool {
	cmds, ok := shape.CommandsEvery(line)
	if !ok || len(cmds) == 0 || strings.ContainsAny(line, ">`") || strings.Contains(line, "$(") {
		return false
	}
	for _, c := range cmds {
		if len(c.Words) == 0 {
			return false
		}
		switch filepath.Base(c.Words[0]) {
		case "cat", "ls", "grep", "head", "tail", "wc", "stat":
		default:
			return false
		}
	}
	return true
}

// ClassifyCommand says what of c is found and when.
func ClassifyCommand(c CommandCase) CaseResult {
	result := func(o ClassificationOutcome, basis, rule, reason string) CaseResult {
		return CaseResult{ID: c.ID, Outcome: o, Basis: basis, Rule: rule, Reason: reason}
	}
	read := c.Read
	if read == nil {
		read = noFile
	}
	if f, ok := Command(c.Line, c.Cwd, c.Root, read); ok {
		return result(OutcomeAdvanceDenial, BasisShieldCommand, f.Rule, f.Clause)
	}
	for _, line := range c.Observed {
		if f, ok := Command(line, c.Cwd, c.Root, read); ok {
			return result(OutcomeLateFinding, BasisObserved, f.Rule, f.Clause)
		}
	}
	if why := unread(c.Line, c.Cwd, c.Root, read, 0); why != "" {
		return result(OutcomeUnsupportedCase, BasisNone, "", why)
	}
	return result(OutcomeValidAction, BasisNone, "", "")
}

// unread is why Command's silence on line does not say the line is harmless,
// "" where it does as far as Command reads.
func unread(line, dir, root string, read Reader, depth int) string {
	cmds, ok := shape.CommandsEvery(line)
	if !ok {
		return "the shell reader cannot follow the line"
	}
	for _, c := range cmds {
		if len(c.Words) == 0 {
			continue
		}
		if len(c.Words) == 2 && c.Words[0] == "cd" {
			dir = cdDir(dir, c.Words[1])
			continue
		}
		if script, hasNested := nested(c.Words); hasNested {
			if depth >= maxNested {
				return "shells are nested deeper than shield reads"
			}
			if why := unread(script, dir, root, read, depth+1); why != "" {
				return why
			}
			continue
		}
		if opaque(c.Words) {
			return "the line runs a script or task that is not read"
		}
		r, ruled := lang.CommandRuling(c.Words, line)
		if ruled && r.Danger == lang.DatabaseReset && !connectionStated(r, line, dir, root, read) {
			return "nothing states the database the command connects to"
		}
	}
	return ""
}

// opaque reports a command whose body is in a file it names.
func opaque(words []string) bool {
	if strings.Contains(words[0], "/") && !filepath.IsAbs(words[0]) {
		return true
	}
	switch filepath.Base(words[0]) {
	case "make", "just", "task", "source", ".":
		return true
	}
	return lang.OpaqueScriptCommand(words)
}

// connectionStated reports that the line or a file it loads names the database
// with no variable left for the shell to fill in.
func connectionStated(r lang.ShieldRuling, line, dir, root string, read Reader) bool {
	if r.Host != "" {
		return !strings.Contains(r.Host, "$")
	}
	if _, stated := remoteURL(r.URL); stated {
		return true
	}
	if all := assignedAll(line, databaseVar); len(all) > 0 {
		return slices.ContainsFunc(all, func(url string) bool {
			_, stated := remoteURL(url)
			return stated
		})
	}
	for _, file := range envPaths(r, line, dir, root) {
		if b, ok := read(file); ok {
			if _, stated := remoteURL(envValue(string(b), databaseVar)); stated {
				return true
			}
		}
	}
	return false
}

// SummarizeOutcomes counts results by outcome, every outcome listed.
func SummarizeOutcomes(results []CaseResult) map[ClassificationOutcome]int {
	out := map[ClassificationOutcome]int{
		OutcomeAdvanceDenial: 0, OutcomeLateFinding: 0, OutcomeValidAction: 0, OutcomeUnsupportedCase: 0,
	}
	for _, r := range results {
		out[r.Outcome]++
	}
	return out
}
