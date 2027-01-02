package gateinfer

import (
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// The merge plan (PRD page 11): what a change has to get through to merge,
// read from the repository's own files and never from a fixed list of steps.
// It runs nothing. What it cannot read or decide is a gap, and a plan with a
// gap that hides a check claims no full CI.

// The kinds of a plan gap.
const (
	GapIncompleteSource = "incomplete_source"
	GapUnresolved       = "unresolved_codegen"
	GapUnknownChanges   = "unknown_changes"
	GapNoCI             = "no_ci"
)

// MergePlanOptions is the project and what changed in it, each path relative
// to Root and slash-separated.
type MergePlanOptions struct {
	Root         string
	ChangedFiles []string
}

// PlanStep is one thing to do: a command, or a review with none. Needs is the
// IDs of the steps before it.
type PlanStep struct {
	ID      string   `json:"id"`
	Command string   `json:"command,omitempty"`
	Reason  string   `json:"reason"`
	Source  string   `json:"source"`
	Needs   []string `json:"needs,omitempty"`
}

// CIJob is one workflow job the change triggers. ID is the workflow's file
// name and the job's key, Needs the IDs of the jobs it waits for.
type CIJob struct {
	ID       string              `json:"id"`
	Workflow string              `json:"workflow"`
	Job      string              `json:"job"`
	Needs    []string            `json:"needs,omitempty"`
	Matrix   map[string][]string `json:"matrix,omitempty"`
	Uses     string              `json:"uses,omitempty"`
	If       string              `json:"if,omitempty"`
}

// PlanGap is something the plan does not know. Blocks is that it may hide a
// CI check.
type PlanGap struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Source string `json:"source,omitempty"`
	Blocks bool   `json:"blocks_full_ci"`
}

// MergePlan is the phases in the order they run.
type MergePlan struct {
	Prepare       []PlanStep `json:"prepare,omitempty"`
	Build         []PlanStep `json:"build,omitempty"`
	AffectedTests []PlanStep `json:"affected_tests,omitempty"`
	// CIJobs is in an order that puts each job after those it needs.
	CIJobs []CIJob    `json:"ci_jobs,omitempty"`
	Review []PlanStep `json:"review,omitempty"`
	Gaps   []PlanGap  `json:"gaps,omitempty"`
	// FullCIClaim is that CIJobs is every CI job the change triggers.
	FullCIClaim bool `json:"full_ci_claim"`
}

// maxChanged is the most changed files a plan reads.
const maxChanged = 2000

type planner struct {
	root    string
	changed []string
	code    []string // changed files that are not documentation
	plan    MergePlan
}

// BuildMergePlan is the merge plan of opts.
func BuildMergePlan(opts MergePlanOptions) MergePlan {
	p := &planner{root: opts.Root}
	for _, f := range opts.ChangedFiles {
		f = path.Clean(strings.ReplaceAll(f, `\`, "/"))
		if f == "." || path.IsAbs(f) || f == ".." || strings.HasPrefix(f, "../") {
			continue
		}
		p.changed = append(p.changed, f)
	}
	slices.Sort(p.changed)
	p.changed = slices.Compact(p.changed)
	if len(p.changed) == 0 {
		p.gap(GapUnknownChanges, "no changed file was given, so every workflow is listed and no step is chosen", "", true)
	}
	if len(p.changed) > maxChanged {
		p.gap(GapIncompleteSource, "more files changed than are read", "", true)
		p.changed = p.changed[:maxChanged]
	}
	for _, f := range p.changed {
		if !lang.GatePlanIsDoc(f) {
			p.code = append(p.code, f)
		}
	}
	cb := p.callbacks()
	p.plan.Prepare = fromLangSteps(lang.GatePlanPrepareSteps(cb, p.changed))
	buildSteps, unresolvedSrc, unresolvedDetail := lang.GatePlanBuildSteps(cb, p.code, ids(p.plan.Prepare))
	p.plan.Build = fromLangSteps(buildSteps)
	if unresolvedSrc != "" {
		p.gap(GapUnresolved, unresolvedDetail, unresolvedSrc, false)
	}
	p.plan.AffectedTests = fromLangSteps(lang.GatePlanTestSteps(cb, p.code, ids(p.plan.Prepare, p.plan.Build)))
	p.ci()
	p.review()
	p.plan.FullCIClaim = !slices.ContainsFunc(p.plan.Gaps, func(g PlanGap) bool { return g.Blocks })
	return p.plan
}

func fromLangSteps(in []lang.GatePlanStep) []PlanStep {
	if len(in) == 0 {
		return nil
	}
	out := make([]PlanStep, len(in))
	for i, s := range in {
		out[i] = PlanStep{ID: s.ID, Command: s.Command, Reason: s.Reason, Source: s.Source, Needs: s.Needs}
	}
	return out
}

func (p *planner) callbacks() lang.GatePlanCallbacks {
	return lang.GatePlanCallbacks{
		Regular:     func(rel string) bool { return regular(p.root, rel) },
		ReadJSON:    func(rel string) ([]byte, bool) { return readJSON(p.root, rel) },
		MakeTargets: p.makeTargets,
		ScriptNames: p.scriptNames,
		ScriptsTest: scriptsTest,
		InferProjectTest: func() ([]string, string, string, bool) {
			got, ok := Infer(p.root)
			if !ok {
				return nil, "", "", false
			}
			return got.Argv, got.Dir, got.From, true
		},
	}
}

func (p *planner) gap(kind, detail, source string, blocks bool) {
	g := PlanGap{Kind: kind, Detail: detail, Source: source, Blocks: blocks}
	if !slices.Contains(p.plan.Gaps, g) {
		p.plan.Gaps = append(p.plan.Gaps, g)
	}
}

// add appends a step once for each command.
func add(steps *[]PlanStep, s PlanStep) {
	if !slices.ContainsFunc(*steps, func(x PlanStep) bool { return x.ID == s.ID || s.Command != "" && x.Command == s.Command }) {
		*steps = append(*steps, s)
	}
}

func ids(groups ...[]PlanStep) []string {
	var out []string
	for _, g := range groups {
		for _, s := range g {
			out = append(out, s.ID)
		}
	}
	return out
}

// makeTargets is the targets of the Makefile at the root among want.
func (p *planner) makeTargets(want ...string) []string {
	var out []string
	scan(p.root, "Makefile", func(line string) bool {
		name, rest, ok := strings.Cut(line, ":")
		if ok && slices.Contains(want, name) && !strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, ":=") {
			out = append(out, name)
		}
		return true
	})
	return out
}

// scriptNames is which of want the manifest in dir has as scripts.
func (p *planner) scriptNames(dir string, want ...string) []string {
	body, ok := readJSON(p.root, path.Join(dir, lang.GatePlanPackageManifestName()))
	if !ok {
		return nil
	}
	doc, _ := parseYAML(string(body))
	scripts := doc.get("scripts")
	return slices.DeleteFunc(slices.Clone(want), func(n string) bool { return scripts.get(n) == nil })
}

// ci reads the GitHub workflows.
func (p *planner) ci() {
	for _, other := range []string{".gitlab-ci.yml", "Jenkinsfile", ".circleci/config.yml", "azure-pipelines.yml", ".buildkite/pipeline.yml"} {
		if regular(p.root, other) {
			p.gap(GapIncompleteSource, "a CI system whose jobs are not read", other, true)
		}
	}
	es, over, ok := readDir(p.root, ".github/workflows", MaxWalk)
	if over {
		p.gap(GapIncompleteSource, "more workflow entries than are listed", ".github/workflows", true)
	}
	var files []string
	if ok {
		for _, e := range es {
			if n := e.Name(); strings.HasSuffix(n, ".yml") || strings.HasSuffix(n, ".yaml") {
				files = append(files, path.Join(".github/workflows", n))
			}
		}
	}
	if len(files) == 0 {
		p.gap(GapNoCI, "no GitHub workflow is in the repository", ".github/workflows", true)
		return
	}
	if len(files) > MaxWorkflows {
		p.gap(GapIncompleteSource, "more workflows than are read", ".github/workflows", true)
		files = files[:MaxWorkflows]
	}
	var jobs []CIJob
	for _, f := range files {
		doc, ok := p.workflow(f)
		if !ok || !p.triggered(f, doc) {
			continue
		}
		jobs = append(jobs, p.jobs(f, strings.TrimSuffix(path.Base(f), path.Ext(f)), doc, nil, 0)...)
	}
	p.plan.CIJobs = p.ordered(jobs)
}

// workflow is the file f parsed.
func (p *planner) workflow(f string) (*node, bool) {
	file, ok := open(p.root, f)
	if !ok {
		p.gap(GapIncompleteSource, "the workflow does not read", f, true)
		return nil, false
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, MaxRead+1))
	if err != nil || len(b) > MaxRead {
		p.gap(GapIncompleteSource, "the workflow is larger than is read", f, true)
		return nil, false
	}
	doc, whole := parseYAML(string(b))
	if !whole || doc.get("jobs") == nil {
		p.gap(GapIncompleteSource, "the workflow uses YAML that is not read in full", f, true)
	}
	return doc, true
}

// mergeEvents are the events a change fires on its way to a merge.
var mergeEvents = []string{"pull_request", "pull_request_target", "push", "merge_group"}

// triggered reports whether the changed files fire doc on a merge event. Its
// branch filters are not read, so one that would exclude the change is listed.
func (p *planner) triggered(f string, doc *node) bool {
	on := doc.get("on")
	if on == nil {
		p.gap(GapIncompleteSource, "the workflow's triggers do not read", f, true)
		return false
	}
	for _, event := range mergeEvents {
		var filter *node
		switch {
		case on.value == event || slices.Contains(on.strings(), event):
		case on.get(event) != nil:
			filter = on.get(event)
		default:
			continue
		}
		paths, ignore := filter.get("paths").strings(), filter.get("paths-ignore").strings()
		if len(p.changed) == 0 || len(paths) == 0 && len(ignore) == 0 {
			return true
		}
		for _, c := range p.changed {
			if len(paths) > 0 && pathsMatch(paths, c) || len(paths) == 0 && !pathsMatch(ignore, c) {
				return true
			}
		}
	}
	return false
}

// pathsMatch reads a workflow's path patterns in order: the last one that
// matches f decides, and a ! pattern takes it out.
func pathsMatch(patterns []string, f string) bool {
	in := false
	for _, pat := range patterns {
		pat, not := strings.CutPrefix(pat, "!")
		if glob(pat, f) {
			in = !not
		}
	}
	return in
}

// glob matches a GitHub path pattern: * stops at a slash and ** does not.
func glob(pattern, name string) bool {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; c {
		case '*':
			switch {
			case strings.HasPrefix(pattern[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 2
			case strings.HasPrefix(pattern[i:], "**"):
				b.WriteString(".*")
				i++
			default:
				b.WriteString("[^/]*")
			}
		case '?', '+':
			b.WriteByte(c)
		case '[', ']':
			b.WriteByte(c)
		default:
			b.WriteString(regexp.QuoteMeta(string([]byte{c})))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	// A pattern that is none matches: the workflow is listed and not lost.
	return err != nil || re.MatchString(name)
}

// jobs is the jobs of the workflow doc under the ID prefix, a local reusable
// workflow's own jobs included; after is what each of them waits for too.
func (p *planner) jobs(f, prefix string, doc *node, after []string, depth int) []CIJob {
	all := doc.get("jobs")
	if all == nil {
		return nil
	}
	called := map[string][]string{} // a caller job's key to its called jobs
	var out []CIJob
	for _, key := range all.keys {
		j := all.get(key)
		job := CIJob{ID: prefix + ":" + key, Workflow: f, Job: key, Uses: j.get("uses").text(), If: j.get("if").text()}
		for _, n := range j.get("needs").strings() {
			job.Needs = append(job.Needs, prefix+":"+n)
		}
		job.Needs = append(job.Needs, after...)
		if m := j.get("strategy").get("matrix"); m != nil {
			job.Matrix = map[string][]string{}
			for _, k := range m.keys {
				job.Matrix[k] = m.get(k).strings()
			}
			if strings.Contains(m.value, "${{") || slices.ContainsFunc(m.keys, func(k string) bool { return strings.Contains(m.get(k).value, "${{") }) {
				p.gap(GapIncompleteSource, "job "+job.ID+" builds its matrix at run time", f, true)
			}
		}
		out = append(out, job)
		local, isLocal := strings.CutPrefix(job.Uses, "./")
		switch {
		case job.Uses == "":
		case !isLocal:
			p.gap(GapIncompleteSource, "job "+job.ID+" calls a reusable workflow outside this repository, which may be private: "+job.Uses, f, true)
		case depth >= 3:
			p.gap(GapIncompleteSource, "reusable workflows are nested deeper than is read", f, true)
		default:
			if sub, ok := p.workflow(path.Clean(local)); ok {
				inner := p.jobs(path.Clean(local), job.ID, sub, job.Needs, depth+1)
				for _, x := range inner {
					called[job.ID] = append(called[job.ID], x.ID)
				}
				out = append(out, inner...)
			}
		}
	}
	// Who needs a caller waits for what it called.
	for i := range out {
		for _, n := range slices.Clone(out[i].Needs) {
			if !strings.HasPrefix(out[i].ID, n+":") {
				out[i].Needs = append(out[i].Needs, called[n]...)
			}
		}
	}
	return out
}

// ordered puts each job after the jobs it needs. A need of no job, or a cycle,
// is a gap, and the jobs of a cycle keep their order at the end.
func (p *planner) ordered(jobs []CIJob) []CIJob {
	known := map[string]bool{}
	for _, j := range jobs {
		known[j.ID] = true
	}
	done := map[string]bool{}
	var out []CIJob
	for len(out) < len(jobs) {
		moved := false
		for _, j := range jobs {
			waits := slices.ContainsFunc(j.Needs, func(n string) bool { return known[n] && !done[n] })
			if !done[j.ID] && !waits {
				out, done[j.ID], moved = append(out, j), true, true
			}
		}
		if !moved {
			for _, j := range jobs {
				if !done[j.ID] {
					p.gap(GapIncompleteSource, "job "+j.ID+" is in a cycle of needs", j.Workflow, true)
					out, done[j.ID] = append(out, j), true
				}
			}
		}
	}
	for _, j := range out {
		for _, n := range j.Needs {
			if !known[n] {
				p.gap(GapIncompleteSource, "job "+j.ID+" needs "+n+", which is no job here", j.Workflow, true)
			}
		}
	}
	return out
}

// review is the owners of the changed files and the pull request template's
// checklist.
func (p *planner) review() {
	before := ids(p.plan.Prepare, p.plan.Build, p.plan.AffectedTests)
	for _, f := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
		if !regular(p.root, f) {
			continue
		}
		type rule struct {
			pattern string
			owners  []string
		}
		var rules []rule
		scan(p.root, f, func(line string) bool {
			line, _, _ = strings.Cut(line, "#")
			if w := strings.Fields(line); len(w) > 0 {
				rules = append(rules, rule{w[0], w[1:]})
			}
			return true
		})
		files := map[string][]string{}
		var owners []string
		for _, c := range p.changed {
			for i := len(rules) - 1; i >= 0; i-- {
				if !owns(rules[i].pattern, c) {
					continue
				}
				for _, o := range rules[i].owners {
					if files[o] == nil {
						owners = append(owners, o)
					}
					files[o] = append(files[o], c)
				}
				break
			}
		}
		slices.Sort(owners)
		for _, o := range owners {
			add(&p.plan.Review, PlanStep{ID: "review:" + o, Reason: "owner " + o + " of " + strings.Join(files[o], ", "), Source: f, Needs: before})
		}
		break // GitHub reads the first it finds
	}
	for _, f := range []string{".github/PULL_REQUEST_TEMPLATE.md", ".github/pull_request_template.md", "PULL_REQUEST_TEMPLATE.md", "pull_request_template.md", "docs/pull_request_template.md"} {
		if !regular(p.root, f) {
			continue
		}
		n := 0
		scan(p.root, f, func(line string) bool {
			if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- [ ]"); ok {
				n++
				add(&p.plan.Review, PlanStep{ID: "checklist:" + f + ":" + strings.TrimSpace(item), Reason: strings.TrimSpace(item), Source: f, Needs: before})
			}
			return true
		})
		if n == 0 {
			add(&p.plan.Review, PlanStep{ID: "template:" + f, Reason: "fill in the pull request template", Source: f, Needs: before})
		}
		break
	}
}

// owns matches a CODEOWNERS pattern. One with no slash but a trailing one
// matches at any depth; one that names a directory owns what is under it,
// where its last part is no wildcard.
func owns(pattern, f string) bool {
	dirOnly := strings.HasSuffix(pattern, "/")
	pattern = strings.TrimSuffix(pattern, "/")
	anchored := strings.Contains(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if !anchored {
		pattern = "**/" + pattern
	}
	if !dirOnly && glob(pattern, f) {
		return true
	}
	last := path.Base(pattern)
	return (dirOnly || !strings.Contains(last, "*")) && glob(pattern+"/**", f)
}
