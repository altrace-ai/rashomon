package lang

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// What a test command covers, for a caller outside internal/graph/lang that
// may name no runner, flag or manifest (LANG-0; card GATE-BIND1's scope): the
// targets and flags of an argv, whether a run stands for a gate's, the argvs
// a run's keyed digest is compared with, and the graph index as plain edges.
// In doubt every answer here is the one that verifies less.

// The runner families whose words are read.
const (
	famGo       = "go test"
	famPytest   = "pytest"
	famUnittest = "python -m unittest"
	famCargo    = "cargo test"
	famNpm      = "npm test"
	famPnpm     = "pnpm test"
	famYarn     = "yarn test"
	famJest     = "jest"
	famVitest   = "vitest"
)

const (
	raceFlag      = "-race"
	workspaceFlag = "--workspace"
	repoTree      = "./..."
)

// TargetInfo is one test command's scope as its words state it.
type TargetInfo struct {
	Runner         string   // the family, "" for one not read
	Known          bool     // the runner's target and flag words are read
	RepoWide       bool     // the words run the whole suite
	Targets        []string // packages, folders or files, where not RepoWide
	RequiredFlags  []string // sorted flags a run must keep to stand for this one
	NarrowedFilter bool     // a flag or a word leaves tests of a target out

	launch   []string // the words that start the runner, as written
	required []string // RequiredFlags as the command wrote them
	options  []string // every flag as the command wrote it
	filters  []string // the narrowing words, for one compared with another
	topDir   string   // unittest discover's -t/--top-level-directory, where given
}

// TargetVerdict is what a run covers of a gate.
type TargetVerdict struct {
	Scope               string // full | blast_complete | partial | disjoint
	ImpactedUnitsTotal  int
	ImpactedUnitsTested int
	RequiredFlagsOK     bool
	NarrowedFilter      bool
	BlastConeComplete   bool
	UntestedUnits       []string
}

// runnerOf is the family argv starts and the count of the words that start
// it; a longer launcher stands before its own prefix.
func runnerOf(argv []string) (string, int) {
	for _, r := range [...][2]string{
		{"python3 -m pytest", famPytest}, {"python -m pytest", famPytest}, {"uv run pytest", famPytest},
		{"poetry run pytest", famPytest}, {"pipenv run pytest", famPytest}, {"pdm run pytest", famPytest},
		{"pytest", famPytest},
		{"python3 -m unittest", famUnittest}, {"python -m unittest", famUnittest},
		{"go test", famGo}, {"cargo test", famCargo},
		{"npm run test", famNpm}, {"npm test", famNpm}, {"npm t", famNpm}, {"bun test", famNpm},
		{"pnpm run test", famPnpm}, {"pnpm test", famPnpm}, {"yarn run test", famYarn}, {"yarn test", famYarn},
		{"npx jest", famJest}, {"jest", famJest},
		{"npx vitest run", famVitest}, {"npx vitest", famVitest}, {"vitest run", famVitest}, {"vitest", famVitest},
	} {
		if w := strings.Fields(r[0]); len(argv) >= len(w) && slices.Equal(argv[:len(w)], w) {
			return r[1], len(w)
		}
	}
	return "", 0
}

// oneOf reports f among words, which one space parts.
func oneOf(f, words string) bool { return slices.Contains(strings.Fields(words), f) }

// takesValue reports a flag whose value is the next word where it holds no =.
func takesValue(family, f string) bool {
	switch family {
	case famGo:
		return oneOf(f, "-run -skip -bench -benchtime -count -cpu -list -o -parallel -shuffle -timeout -tags -exec "+
			"-covermode -coverpkg -coverprofile -cpuprofile -memprofile -blockprofile -mutexprofile -trace -outputdir "+
			"-mod -modfile -overlay -p -vet -fuzz -fuzztime -ldflags -gcflags -C")
	case famPytest:
		return oneOf(f, "-k --keyword -m --markexpr -c --config-file -o --override-ini -p -n -r --tb --color --capture --basetemp --rootdir "+
			"--confcutdir --maxfail --durations --cov-report --cov-config --junitxml --log-cli-level --ignore "+
			"--ignore-glob --deselect -W")
	case famUnittest:
		return oneOf(f, "-s --start-directory -p --pattern -t --top-level-directory -k")
	case famCargo:
		return oneOf(f, "-p --package --manifest-path --target --target-dir --features -j --jobs --profile --bin "+
			"--test --bench --example --exclude --config -Z --color")
	}
	return oneOf(f, "-t --testNamePattern --grep -g --testPathPattern --testPathIgnorePatterns --changedSince "+
		"--config -c --maxWorkers -w --project --selectProjects --shard")
}

// narrows reports a flag with which some test of a target does not run, or
// none does (-c, --collect-only, --no-run), or another tree's do (-C).
func narrows(family, f string) bool {
	switch family {
	case famGo:
		return oneOf(f, "-run -skip -short -c -list -n -fuzz -C")
	case famPytest:
		return oneOf(f, "-k --keyword -m --markexpr -c --config-file -o --override-ini --lf --last-failed --sw --stepwise --nf --new-first --co "+
			"--collect-only --setup-only --setup-plan --ignore --ignore-glob --deselect --rootdir") ||
			!strings.HasPrefix(f, "--") && len(f) > 2 && (f[1] == 'k' || f[1] == 'm') // -kNAME
	case famUnittest:
		return f == "-k" || !strings.HasPrefix(f, "--") && len(f) > 2 && f[1] == 'k'
	case famCargo:
		return oneOf(f, "--exclude --bin --test --example --bench --lib --bins --tests --examples --benches --doc "+
			"--no-run --manifest-path")
	}
	return oneOf(f, "-t --testNamePattern --grep -g --testPathPattern --testPathIgnorePatterns --changedSince "+
		"--onlyChanged -o --related --changed --shard --onlyFailures -f --listTests")
}

// keeps reports a flag a run may not leave out and still stand for the
// command: it changes what is checked or built, never which tests run.
func keeps(family, f string) bool {
	switch family {
	case famGo:
		return oneOf(f, raceFlag+" -tags -buildvcs")
	case famPytest:
		return oneOf(f, "--strict-markers --strict-config --doctest-modules")
	case famCargo:
		return oneOf(f, workspaceFlag+" --locked --frozen --offline --all-features --no-default-features --features")
	}
	return false
}

// flagName is f in the one spelling the tables hold.
func flagName(family, f string) string {
	switch {
	case family == famGo:
		if strings.HasPrefix(f, "--") {
			f = f[1:]
		}
		return strings.Replace(f, "-test.", "-", 1)
	case family == famCargo && f == "--all":
		return workspaceFlag
	}
	return f
}

// ClassifyRunnerArgv reads argv, a command of the runner row runnerName (""
// where only argv says); Known is false for a runner or a start not read.
func ClassifyRunnerArgv(runnerName string, argv []string) TargetInfo {
	if len(argv) > 2 && argv[0] == "cargo" && strings.HasPrefix(argv[1], "+") {
		argv = slices.Concat(argv[:1], argv[2:]) // the toolchain names no target
	}
	family, n := runnerOf(argv)
	if named, _ := runnerOf(strings.Fields(runnerName)); family == "" || named != "" && named != family {
		return TargetInfo{}
	}
	t := TargetInfo{Runner: family, Known: true, launch: argv[:n]}
	var words []string
	args := argv[n:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--" && (family == famGo || family == famCargo), family == famGo && (a == "-args" || a == "--args"):
			t.pastDashes(args[i+1:])
			i = len(args)
			continue
		case a == "--":
			continue
		case !strings.HasPrefix(a, "-") || a == "-":
			words = append(words, a)
			continue
		}
		f, val, has := strings.Cut(a, "=")
		f = flagName(family, f)
		raw := args[i : i+1]
		if family == famCargo && strings.HasPrefix(f, "-p") && len(f) > 2 {
			f, val, has = "-p", f[2:], true
		}
		if !has && takesValue(family, f) && i+1 < len(args) {
			i++
			val, has, raw = args[i], true, args[i-1:i+1]
		}
		t.flag(f, val, has, raw)
	}
	t.place(words)
	slices.Sort(t.RequiredFlags)
	t.RequiredFlags = slices.Compact(t.RequiredFlags)
	return t
}

// flag reads one flag and its value; a boolean set to false is not given, and
// a flag that takes a value holds the word false as any other.
func (t *TargetInfo) flag(f, val string, has bool, raw []string) {
	if has && val == "false" && !takesValue(t.Runner, f) {
		return
	}
	full := f
	if has && val != "true" {
		full = f + "=" + val
	}
	if narrows(t.Runner, f) {
		t.NarrowedFilter, t.filters = true, append(t.filters, full)
	}
	if keeps(t.Runner, f) {
		t.RequiredFlags, t.required = append(t.RequiredFlags, full), append(t.required, raw...)
	}
	switch {
	case t.Runner == famUnittest && oneOf(f, "-p --pattern"):
		if has && val != "test*.py" && val != "test_*.py" {
			t.NarrowedFilter, t.filters = true, append(t.filters, full)
		}
		t.options = append(t.options, raw...)
	case t.Runner == famUnittest && oneOf(f, "-t --top-level-directory"):
		if has && val != "" {
			t.topDir = cleanUnit(val)
		}
		t.options = append(t.options, raw...)
	case t.Runner == famUnittest && oneOf(f, "-s --start-directory"):
		if has && val != "" {
			switch dir := cleanUnit(val); dir {
			case ".", "tests", "test":
				t.RepoWide = true
			default:
				t.Targets = append(t.Targets, dir)
			}
		}
		t.options = append(t.options, raw...)
	case t.Runner == famCargo && oneOf(f, "-p --package"),
		t.Runner != famCargo && oneOf(f, "--project --selectProjects"):
		t.Targets = append(t.Targets, val)
	default:
		t.options = append(t.options, raw...)
	}
}

// pastDashes reads the words a runner hands its test binary: go's -test.
// flags, and libtest's filters.
func (t *TargetInfo) pastDashes(rest []string) {
	for i := 0; i < len(rest); i++ {
		f, _, has := strings.Cut(rest[i], "=")
		narrow := false
		switch {
		case t.Runner == famGo:
			narrow = strings.Contains(f, "-test.") && narrows(famGo, flagName(famGo, f))
		case oneOf(f, "--test-threads --format --color --logfile -Z"):
			if !has {
				i++
			}
		default:
			narrow = !strings.HasPrefix(f, "-") || oneOf(f, "--exact --skip --ignored --list --bench")
		}
		if narrow {
			t.NarrowedFilter, t.filters = true, append(t.filters, rest[i:]...)
			return
		}
	}
}

// place reads the words that are no flag as the runner's targets.
func (t *TargetInfo) place(words []string) {
	for _, w := range words {
		if t.Runner == famUnittest && w == "discover" {
			continue
		}
		if t.Runner == famCargo { // a test-name filter
			t.NarrowedFilter, t.filters = true, append(t.filters, w)
			continue
		}
		if at := strings.Index(w, "::"); at >= 0 && t.Runner == famPytest {
			t.NarrowedFilter, t.filters = true, append(t.filters, w)
			w = w[:at]
		}
		w = cleanUnit(w)
		if t.Runner == famUnittest && (path.Ext(w) == ".py" || strings.Contains(w, ".") && !strings.Contains(w, "/") && w != "." && w != "..") {
			t.NarrowedFilter, t.filters = true, append(t.filters, w)
		}
		if t.Runner == famGo && path.Ext(w) == ".go" {
			t.NarrowedFilter, t.filters = true, append(t.filters, w)
		}
		if t.Runner == famGo && (w == "..." || w == "all") || t.Runner != famGo && w == "." {
			t.RepoWide = true
			continue
		}
		t.Targets = append(t.Targets, w)
	}
	if t.Runner == famUnittest && t.topDir != "" && t.topDir != "." {
		for i, s := range t.Targets {
			if s == path.Join(t.topDir, "tests") || s == path.Join(t.topDir, "test") {
				t.Targets[i] = t.topDir
			}
		}
	}
	switch {
	case t.Runner == famGo && len(t.Targets) == 0 && !t.RepoWide:
		t.Targets = []string{"."} // go test alone reads its own folder
	case len(t.Targets) == 0:
		t.RepoWide = true
	}
	if t.RepoWide {
		t.Targets = nil
	}
}

// cleanUnit is p as a relative slash path, "." for the root.
func cleanUnit(p string) string { return path.Clean(filepath.ToSlash(p)) }

// covered reports whether targets run every test of unit; all is the units
// asked about, in which a cargo package name must be one unit's alone.
func (t *TargetInfo) covered(unit string, all []string) bool {
	if t.RepoWide {
		return true
	}
	unit = cleanUnit(unit)
	return slices.ContainsFunc(t.Targets, func(w string) bool {
		if tree, ok := strings.CutSuffix(w, "/..."); ok && t.Runner == famGo {
			return unit == tree || strings.HasPrefix(unit, tree+"/")
		}
		switch t.Runner {
		case famGo:
			return w == unit
		case famCargo:
			return w == unit || path.Base(unit) == w && sameBase(all, w) == 1
		}
		return path.Ext(w) == "" && (w == unit || strings.HasPrefix(unit, w+"/"))
	})
}

func sameBase(units []string, base string) int {
	n := 0
	for _, u := range units {
		if path.Base(cleanUnit(u)) == base {
			n++
		}
	}
	return n
}

// CompareGateTargets is what the run covers of the gate, where the edits
// reach impactedUnits and coneWhole says those are all of them.
func CompareGateTargets(gateRunner string, gateArgv []string, runRunner string, runArgv, impactedUnits []string, coneWhole bool) TargetVerdict {
	g, r := ClassifyRunnerArgv(gateRunner, gateArgv), ClassifyRunnerArgv(runRunner, runArgv)
	v := TargetVerdict{Scope: "partial", ImpactedUnitsTotal: len(impactedUnits), BlastConeComplete: coneWhole}
	if !r.Known || !g.Known || r.Runner != g.Runner {
		v.UntestedUnits = slices.Clone(impactedUnits)
		return v
	}
	v.RequiredFlagsOK = !slices.ContainsFunc(g.RequiredFlags, func(f string) bool {
		// A run that names its packages is judged by the units it covers.
		return !slices.Contains(r.RequiredFlags, f) && (f != workspaceFlag || r.RepoWide)
	})
	// A filter the gate has too narrows nothing more; another one does.
	v.NarrowedFilter = r.NarrowedFilter && !slices.Equal(r.filters, g.filters)
	for _, u := range impactedUnits {
		if r.covered(u, impactedUnits) {
			v.ImpactedUnitsTested++
		} else {
			v.UntestedUnits = append(v.UntestedUnits, u)
		}
	}
	slices.Sort(v.UntestedUnits)
	sound := v.RequiredFlagsOK && !v.NarrowedFilter
	switch {
	case r.RepoWide && sound:
		v.Scope = "full"
	case !coneWhole || len(impactedUnits) == 0:
	case v.ImpactedUnitsTested == 0:
		v.Scope = "disjoint"
	case v.ImpactedUnitsTested == len(impactedUnits) && sound:
		v.Scope = "blast_complete"
	}
	return v
}

// GateRequiresFlags reports whether the gate's words hold a flag a run may
// leave out, or are words not read, which may.
func GateRequiresFlags(runnerName string, gateArgv []string) bool {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	return !t.Known || len(t.RequiredFlags) > 0
}

// argvs is at most most distinct commands: each launcher of rows that starts
// t's runner, then t's own, with each of keep's flags before and after each of
// tails' targets. The record holds no word of a run, only its keyed digest,
// so a run is read only as one of these.
func (t *TargetInfo) argvs(most int, keep, tails [][]string, rows []string) [][]string {
	var out [][]string
	for _, row := range append(slices.Clone(rows), strings.Join(t.launch, " ")) {
		l := strings.Fields(row)
		if f, _ := runnerOf(l); f != t.Runner {
			continue
		}
		for _, tail := range tails {
			for _, req := range keep {
				for _, argv := range [...][]string{slices.Concat(l, req, tail), slices.Concat(l, tail, req)} {
					if len(out) < most && !slices.ContainsFunc(out, func(o []string) bool { return slices.Equal(o, argv) }) {
						out = append(out, argv)
					}
				}
			}
		}
	}
	return out
}

// keepSets is the flags a run that keeps the gate's may carry: those it must,
// every one the gate has, and for go the race detector besides.
func (t *TargetInfo) keepSets() [][]string {
	var keep [][]string
	for _, words := range [...][]string{t.required, t.options} {
		keep = append(keep, slices.DeleteFunc(slices.Clone(words), func(w string) bool { return flagName(t.Runner, w) == workspaceFlag }))
	}
	if t.Runner == famGo && !slices.Contains(t.RequiredFlags, raceFlag) {
		keep = append(keep, append(slices.Clone(t.required), raceFlag))
	}
	return keep
}

// repoTails is the words that name the whole suite to the runner.
func (t *TargetInfo) repoTails() [][]string {
	switch {
	case t.Runner == famGo:
		return [][]string{{repoTree}}
	case t.Runner == famPytest:
		return [][]string{nil, {"."}}
	case t.Runner == famUnittest:
		return [][]string{nil, {"discover"}, {"discover", "-s", "tests"}, {"discover", "-s", "tests", "-t", "."}, {"discover", "-s", "."}}
	case t.Runner == famCargo && slices.Contains(t.RequiredFlags, workspaceFlag):
		return [][]string{{workspaceFlag}, {"--all"}}
	case t.Runner == famCargo:
		return [][]string{nil, {workspaceFlag}, {"--all"}}
	}
	return [][]string{nil}
}

// unitTails is the words that name each of units, in the two forms people
// write and, for a pair, in both orders; nil for a runner that names none.
func (t *TargetInfo) unitTails(units []string) (tails [][]string) {
	if t.Runner == famUnittest {
		if len(units) == 1 {
			u := cleanUnit(units[0])
			tails = append(tails, []string{"discover", "-s", u})
			if top := path.Dir(u); top != "." {
				tails = append(tails, []string{"discover", "-s", u, "-t", top})
			}
			return tails
		}
		top := ""
		for i, raw := range units {
			u := cleanUnit(raw)
			dir := u
			if slash := strings.IndexByte(u, '/'); slash > 0 {
				dir = u[:slash]
			}
			if dir == "." || i > 0 && dir != top {
				return nil
			}
			top = dir
		}
		if top != "" {
			for _, sub := range [...]string{"tests", "test"} {
				if slices.ContainsFunc(units, func(u string) bool { return cleanUnit(u) == path.Join(top, sub) }) {
					tails = append(tails, []string{"discover", "-s", path.Join(top, sub), "-t", top})
				}
			}
		}
		return tails
	}
	orders := [][]string{units}
	if len(units) == 2 {
		orders = append(orders, []string{units[1], units[0]})
	}
	for _, order := range orders {
		var short, long []string
		for _, u := range order {
			u = cleanUnit(u)
			dot := "./" + u
			if u == "." {
				dot = u
			}
			switch t.Runner {
			case famGo:
				short, long = append(short, dot), append(long, "./"+path.Join(u, "..."))
			case famPytest:
				short, long = append(short, u), append(long, dot)
			case famCargo:
				short, long = append(short, "-p", path.Base(u)), append(long, "--package", path.Base(u))
			}
		}
		if short != nil {
			tails = append(tails, short, long)
		}
	}
	return tails
}

// RepoWideEquivArgvs is the whole suite with every flag the gate requires.
func RepoWideEquivArgvs(runnerName string, gateArgv, sameWorkRows []string) [][]string {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	if !t.Known || t.NarrowedFilter {
		return nil
	}
	return t.argvs(16, t.keepSets(), t.repoTails(), sameWorkRows)
}

// RepoWideOmittedFlagsArgvs is the whole suite without them.
func RepoWideOmittedFlagsArgvs(runnerName string, gateArgv, sameWorkRows []string) [][]string {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	if len(t.RequiredFlags) == 0 {
		return nil
	}
	return t.argvs(8, [][]string{nil}, append(t.repoTails(), nil), sameWorkRows)
}

// BlastCompleteEquivArgvs is the argvs that cover each of one to six units
// with every flag the gate requires.
func BlastCompleteEquivArgvs(runnerName string, gateArgv, units, sameWorkRows []string) [][]string {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	if !t.Known || t.NarrowedFilter || len(units) == 0 || len(units) > 6 {
		return nil
	}
	return t.argvs(24, t.keepSets(), t.unitTails(units), sameWorkRows)
}

// BlastOmittedFlagsArgvs is the argvs that name each of them without the flags.
func BlastOmittedFlagsArgvs(runnerName string, gateArgv, units, sameWorkRows []string) [][]string {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	if len(t.RequiredFlags) == 0 || len(units) == 0 || len(units) > 6 {
		return nil
	}
	return t.argvs(12, [][]string{nil}, t.unitTails(units), sameWorkRows)
}

// SingleUnitProbeArgvs is the argvs that cover unit alone, with the flags the
// gate requires and without them.
func SingleUnitProbeArgvs(runnerName string, gateArgv []string, unit string, sameWorkRows []string) (withReq, omittedReq [][]string) {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	if len(t.RequiredFlags) > 0 {
		omittedReq = t.argvs(6, [][]string{nil}, t.unitTails([]string{unit}), sameWorkRows)
	}
	return t.argvs(6, t.keepSets(), t.unitTails([]string{unit}), sameWorkRows), omittedReq
}

// CommonNarrowProbeArgvs is the whole suite under the common flags that leave
// tests out and take no value.
func CommonNarrowProbeArgvs(runnerName string, gateArgv []string) [][]string {
	t := ClassifyRunnerArgv(runnerName, gateArgv)
	keep := [][]string{t.required, nil}
	switch t.Runner {
	case famGo:
		return t.argvs(16, keep, [][]string{{"-short", repoTree}, {repoTree, "-short"}}, nil)
	case famPytest:
		return t.argvs(16, keep, [][]string{{"--lf"}, {"--last-failed"}, {"--co"}, {"--collect-only"}, {"--sw"}, {"--nf"}}, nil)
	}
	return nil
}

// UnitRelFromID is the folder of a unit id, local or under a repository's.
func UnitRelFromID(id string) (string, bool) {
	_, rel, ok := unitParts(id)
	return rel, ok
}

func unitParts(id string) (of, rel string, ok bool) {
	if at := strings.Index(id, "#unit:"); at >= 0 {
		id = id[at+1:]
	}
	rest, isUnit := strings.CutPrefix(id, "unit:")
	of, rel, ok = strings.Cut(rest, ":")
	return of, cleanUnit(rel), isUnit && ok && of != ""
}

// RunnerTestsUnit reports whether the runner runs the tests of id's language:
// two languages may each hold a unit in one folder.
func RunnerTestsUnit(runnerName, id string) bool {
	family, _ := runnerOf(strings.Fields(runnerName))
	of, _, ok := unitParts(id)
	return ok && (family == famGo && of == "go" || (family == famPytest || family == famUnittest) && of == "py" || family == famCargo && of == "rust")
}

// IsGlobalGateConfig reports a file whose edit may move any unit's tests.
func IsGlobalGateConfig(rel string) bool {
	rel = cleanUnit(rel)
	return rel == ".claude/rashomon/spec.json" || oneOf(path.Base(rel), "go.mod go.sum go.work go.work.sum "+
		"pyproject.toml pytest.ini tox.ini setup.cfg conftest.py Cargo.toml Cargo.lock package.json tsconfig.json Makefile")
}

// ScopeEdges is the index at or above root as plain edges (source, predicate,
// destination), base the folder it stands in ("" for none), and whether it is
// whole: it left nothing it met out, and it was built by this build's readers
// at the commit the work tree is on (scope_fresh.go). A guess or a retracted
// edge is none.
func ScopeEdges(root string) (base string, edges [][3]string, whole bool) {
	if base = graph.FindIndex(root); base == "" {
		return "", nil, false
	}
	s, h, err := graph.LoadView(base)
	if err != nil {
		return base, nil, false
	}
	defer graph.CloseView(s) //nolint:errcheck // read only
	for _, e := range s.Edges(graph.RevCommit(h.Rev.Commit)) {
		if e.Status != graph.Retracted && e.Tier != graph.Inferred {
			edges = append(edges, [3]string{string(e.Src), string(e.Pred), string(e.Dst)})
		}
	}
	whole = WholeIndex(base, h)
	return base, edges, whole
}
