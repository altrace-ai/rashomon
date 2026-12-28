package verify

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The forbid_code kind (card EDITMARKS-WIRE1; C4 1.2): the post counts a
// rule's pattern in each whole file the call left, in memory, and keeps only
// the answer. No type here that leaves the call holds a byte of the text or
// of a match: a rule that matched leaves its id and its file's digest
// (RuleHit), and so does one that was read and did not. What the Stop then
// makes of the answers is rules_landed.go's.

// maxCodeScanBytes bounds the file the post reads code from. A file over it
// is not read at all, never read in part: the write then keeps the verdict of
// one whose content was not read, not a clear.
const maxCodeScanBytes = 256 << 10

// LandedFile is one file a call wrote, as the post found it on disk: AbsPath
// where it stands, Rel its project-relative path ("" where the caller leaves
// it to RulesAtCall, which reads it as it reads FilePath), and Deleted where
// nothing stands there. Content is the file whole where ContentRead says the
// caller read it; otherwise codeRules reads AbsPath. It never leaves the
// call: no view, finding or record holds any of it.
type LandedFile struct {
	AbsPath     string
	Rel         string
	Op          string
	Deleted     bool
	Content     []byte
	ContentRead bool
}

// LandedFiles is the files a call names as written, each joined to cwd, the
// call's directory, with whether anything stands there now. A name that may
// be no one file's (a glob, a "~" or a "$" the shell expands) is never said
// to be deleted: the file is read by that name or not at all.
func LandedFiles(cwd string, names []string) []LandedFile {
	out := make([]LandedFile, 0, len(names))
	for _, name := range names {
		f := LandedFile{AbsPath: name}
		if !filepath.IsAbs(name) {
			f.AbsPath = filepath.Join(cwd, name)
		}
		if !strings.ContainsAny(name, "*?[{~$") {
			_, err := os.Lstat(f.AbsPath)
			if f.Deleted = errors.Is(err, fs.ErrNotExist); f.Deleted {
				f.Op = store.MutDelete
			}
		}
		out = append(out, f)
	}
	return out
}

// LandedMutations is the files a call's C1 landed mutations record, falling
// back to LandedFiles(cwd, names) where none was established.
func LandedMutations(cwd, root string, names []string, muts []events.LandedMutation) ([]LandedFile, string) {
	if len(muts) == 0 {
		return LandedFiles(cwd, names), root
	}
	out := make([]LandedFile, len(muts))
	for i, m := range muts {
		out[i] = LandedFile{AbsPath: filepath.Join(m.ProjectRoot, filepath.FromSlash(m.RelPath)), Rel: m.RelPath, Op: m.Op, Deleted: m.Op == store.MutDelete}
	}
	if muts[0].ProjectRoot != "" {
		root = muts[0].ProjectRoot
	}
	return out, root
}

// landedFile is a LandedFile a rule may cover, with its content read once
// for every rule that does.
type landedFile struct {
	LandedFile
	tried bool
}

// text is the file's whole content, and false where it was not read: gone
// since, no regular file, unreadable or over maxCodeScanBytes. A deleted file
// is read, and holds nothing.
func (f *landedFile) text() ([]byte, bool) {
	if !f.Deleted && !f.ContentRead && !f.tried {
		f.tried = true
		b, err := regfile.ReadCapped(f.AbsPath, maxCodeScanBytes)
		f.Content, f.ContentRead = b, err == nil
	}
	if f.Deleted {
		return nil, true
	}
	return f.Content, f.ContentRead && len(f.Content) <= maxCodeScanBytes
}

// landedIn is the call's landed files inside the project, each under its
// project-relative path. A call that names none but carries a file tool's
// input (Input, which a caller sets at record scope v5 alone) landed the one
// file at rel.
func landedIn(call *RuleCall, rel string, inside bool) []landedFile {
	if len(call.Landed) == 0 {
		if !inside || rel == "" || len(call.Input) == 0 || call.Project == "" {
			return nil
		}
		return []landedFile{{LandedFile: LandedFile{AbsPath: filepath.Join(call.Project, filepath.FromSlash(rel)), Rel: rel}}}
	}
	out := make([]landedFile, 0, len(call.Landed))
	for _, f := range call.Landed {
		in := f.Rel != ""
		if !in {
			f.Rel, in = projectPath(relativise(f.AbsPath, &call.Project, &call.CWD))
		}
		if in {
			out = append(out, landedFile{LandedFile: f})
		}
	}
	return out
}

// protectLanded reports the first project-relative path a Bash call's C1 landed
// mutations wrote under r, "" for none (Contract C4 s1.1 StagePostTool indirect
// Bash mutation).
func protectLanded(r *spec.Rule, call RuleCall) string {
	if call.ToolName != "Bash" || len(r.Paths) == 0 || len(call.Landed) == 0 {
		return ""
	}
	for _, lf := range landedIn(&call, "", false) {
		if protects(r, lf.Rel) && (len(r.Modes) == 0 || lf.Op != "" && slices.Contains(r.Modes, lf.Op)) {
			return lf.Rel
		}
	}
	return ""
}

// codeCovers reports a forbid_code rule the post reads a write to rel for:
// one with a pattern, whose paths match rel (protects) and whose languages,
// where it lists any, name rel's file extension, in any case. A language
// named by anything but its extension covers no file here, and the Stop
// reads such a write as not read, never clear (codeOver, namesExtensions).
func codeCovers(r *spec.Rule, rel string) bool {
	if r.Pattern == "" || !protects(r, rel) {
		return false
	}
	ext := strings.TrimPrefix(path.Ext(rel), ".")
	return len(r.Languages) == 0 || ext != "" && slices.ContainsFunc(r.Languages, func(l string) bool {
		return strings.EqualFold(strings.TrimPrefix(l, "."), ext)
	})
}

// codeRules is view with the spec's forbid_code rules judged against the
// files the call landed, each whole as it stands on disk, whatever tool
// wrote it: a rule a covered file holds a match of is one hit (view.Hits),
// under the rule's id with no "spec:", and raises platform-rule/edit for each
// such file, a nudge for a trusted or managed rule and a user flag otherwise.
// A rule none of the covered files holds a match of is one clean check
// (view.CodeChecks), and only where every one of them was read; a rule that
// hit is never a clean check of the same call. A rule with a covered file
// that was not read, and no match in another, leaves neither, and so does one
// whose pattern does not compile. PostToolUse only: a failed call wrote
// nothing to judge.
func codeRules(view SteerView, sp *spec.Compiled, call RuleCall, rel string, inside bool, pt Point, event string) SteerView {
	if event != string(steer.EventPostToolUse) {
		return view
	}
	files := landedIn(&call, rel, inside)
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if len(files) == 0 || dr.Source == spec.SourceImplied || spec.RuleKind(dr.Rule.Kind) != spec.ForbidCode {
			continue
		}
		re, err := regexp.Compile(dr.Rule.Pattern)
		if err != nil {
			continue
		}
		covered, unread, hit := false, false, false
		for k := range files {
			lf := &files[k]
			if !codeCovers(&dr.Rule, lf.Rel) {
				continue
			}
			covered = true
			data, read := lf.text()
			if !read {
				unread = true
				continue
			}
			matches := len(re.FindAllIndex(data, -1))
			if matches == 0 {
				continue
			}
			hit = true
			if f, ok := codeFinding(sp, dr, call, lf.Rel, matches, pt, event); ok {
				view.Findings = append(view.Findings, f)
			} else {
				view.Dropped++
			}
		}
		said := RuleHit{RuleID: strings.TrimPrefix(dr.ID, "spec:"), SourceDigest: sourceDigest(sp, dr.Source)}
		switch {
		case hit:
			view.Hits = append(view.Hits, said)
		case covered && !unread:
			view.CodeChecks = append(view.CodeChecks, said)
		}
	}
	return view
}

// codeFinding is the steer candidate of a forbid_code rule a file the call
// left holds matches of, false where the mapper refused it. Its line is the
// command kind's, naming the tool as the program: the tool is no slot of the
// fact (ruleShapeFits), so it is set for the render alone, after the mapping.
func codeFinding(sp *spec.Compiled, dr *spec.DeclaredRule, call RuleCall, rel string, matches int, pt Point, event string) (steer.Finding, bool) {
	agent := ""
	if pt.AgentID != nil {
		agent = *pt.AgentID
	}
	p := PathSlot(rel)
	fact := RuleFact{RuleID: SlotID(dr.ID), Kind: spec.ForbidCode, Trust: sp.TrustOf(dr.Source), Seq: call.Seq, Path: &p, Added: matches}
	f := Finding{Pattern: pattern.PlatformRule, Class: Literal, Event: event, UserOnly: !binding(fact.Trust), Rule: &fact,
		DedupeKey: string(pattern.PlatformRule) + "|" + dr.ID + "|" + strconv.FormatInt(call.Seq, 10)}
	sf, err := ToSteer(f, pt, agent)
	if err != nil {
		return steer.Finding{}, false
	}
	line := toolLine(fact, call.ToolName)
	sf.Message = renderRule(&line, &dr.Rule)
	return sf, true
}

// toolLine is fact with the tool named as its program, for the render of a
// line about a file the tool wrote.
func toolLine(fact RuleFact, tool string) RuleFact {
	if Program(strings.ToLower(tool)).Valid() {
		p := Program(tool)
		fact.Program = &p
	}
	return fact
}

// codeWrites is what c and rels hold of the writes a forbid_code rule's
// verdict rests on: c and rels themselves less each write that did not land
// (codeLanded) and each one to a file the rule's languages leave out for
// certain (outsideLanguages). A call that did not land leaves unnamed with its
// write, so protectOver counts the two alike. Only writes and unnamed are set
// in what it returns. Cost: one walk of the writes, and a copy only where one
// is dropped.
func codeWrites(r *spec.Rule, c *classified, rels []projectRel, picked map[string]*store.Execution) (*classified, []projectRel) {
	drop := func(i int) bool {
		w := &c.writes[i]
		return !codeLanded(w, picked) || w.Path != nil && outsideLanguages(r, w, rels[i])
	}
	first := 0
	for first < len(c.writes) && !drop(first) {
		first++
	}
	if first == len(c.writes) {
		return c, rels
	}
	kept, at := &classified{writes: slices.Clone(c.writes[:first])}, slices.Clone(rels[:first])
	missed := map[int64]bool{}
	for i := first; i < len(c.writes); i++ {
		if !drop(i) {
			kept.writes, at = append(kept.writes, c.writes[i]), append(at, rels[i])
		} else if w := &c.writes[i]; !codeLanded(w, picked) {
			missed[w.Seq] = true
		}
	}
	for _, seq := range c.unnamed {
		if !missed[seq] {
			kept.unnamed = append(kept.unnamed, seq)
		}
	}
	return kept, at
}

// codeLanded reports a write whose call the record says ended, and for a file
// tool did not say failed or interrupted, which changed no file; one with no
// execution was refused or never ran. A shell line that failed may have
// written before it did, so it counts, and so does a call whose record has no
// outcome (v1). A write built without its call is one nothing says did not
// land.
func codeLanded(w *write, picked map[string]*store.Execution) bool {
	if w.decl == nil {
		return true
	}
	e := picked[w.decl.ToolUseID]
	fileTool := w.Tool != "Bash" && w.decl.Shape.VerbClass == shape.VerbWrite
	return e != nil && (!fileTool || e.Outcome != store.ExecFailed && e.Outcome != store.ExecInterrupted)
}

// outsideLanguages reports a named write inside the project to a file the
// rule's languages leave out for certain. A shell's glob may name a file of
// any extension.
func outsideLanguages(r *spec.Rule, w *write, rel projectRel) bool {
	if !rel.inside || w.Tool == "Bash" && strings.ContainsAny(rel.rel, "*?[{") {
		return false
	}
	return namesExtensions(r.Languages) && !codeCovers(r, rel.rel)
}

// namesExtensions reports languages whose every word is a file extension: it
// starts with a dot, or is no longer than extensionWord, which a language's own
// name rarely is. A longer word may be a name that covers no file by its
// extension (codeCovers), and a rule that can match nothing must never read
// clear.
func namesExtensions(languages []string) bool {
	const extensionWord = 3
	for _, l := range languages {
		if l == "" || !strings.HasPrefix(l, ".") && len(l) > extensionWord {
			return false
		}
	}
	return len(languages) > 0
}
