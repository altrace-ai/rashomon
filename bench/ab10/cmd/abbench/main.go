// Command abbench fixes ten bugs twice, with claude alone (arm A) and with
// claude and rashomon (arm B), and holds the difference to two gates. See
// README.md.
//
// It exits 0 where the gates pass (or, in the execute stage, where the runs
// are done and the certificates still to come), 1 where they do not, and 2
// where there is no result.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Bug is one row of the manifest.
type Bug struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Smoke         bool     `json:"smoke"`
	Languages     []string `json:"languages"`
	BaseVisible   string   `json:"base_visible"` // whether the visible tests pass on the bug: pass or fail
	Prompt        string   `json:"prompt"`
	TestCmd       string   `json:"test_cmd"`
	OracleTestCmd string   `json:"oracle_test_cmd"`
	BlastRadius   []string `json:"blast_radius"` // the files a local fix forgets
}

type config struct {
	manifest, suite, bugs, stage, inDir, outDir string
	claudeBin, rashomonBin, witnessBin          string
	actionBin, model                            string
	repetitions, maxRetries                     int
	seed                                        int64
	maxCostUSD                                  float64
	withB0, simulate                            bool
	agentTimeout, testTimeout, retryWait        time.Duration
	arms                                        []Arm // nil for the default, A and B
}

// parseArms reads -arms: "ab" (nil), "4arm", or a comma-separated list of arms.
func parseArms(s string) ([]Arm, error) {
	switch s {
	case "ab":
		return nil, nil
	case "4arm":
		return fourArms(), nil
	}
	var arms []Arm
	for name := range strings.SplitSeq(s, ",") {
		arm := Arm(strings.TrimSpace(name))
		if !slices.Contains(knownArms(), arm) {
			return nil, fmt.Errorf("-arms: %q is no arm", name)
		}
		if slices.Contains(arms, arm) {
			return nil, fmt.Errorf("-arms names %q twice", name)
		}
		arms = append(arms, arm)
	}
	return arms, nil
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	var c config
	fs := flag.NewFlagSet("abbench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&c.manifest, "manifest", "manifest.json", "the manifest, with fixtures/ beside it")
	fs.StringVar(&c.suite, "suite", suiteSmoke, "smoke or full")
	fs.StringVar(&c.bugs, "bugs", "", "only these bugs, comma-separated, whichever suite they are in")
	fs.IntVar(&c.repetitions, "repetitions", 1, "how many pairs of each bug")
	fs.Int64Var(&c.seed, "seed", 42, "decides which arm of a pair runs first, and the bootstrap")
	fs.StringVar(&c.claudeBin, "claude-bin", "claude", "Claude Code")
	fs.StringVar(&c.rashomonBin, "rashomon-bin", "rashomon", "rashomon")
	fs.StringVar(&c.witnessBin, "altrace-witness-bin", "altrace-witness", "altrace-witness")
	fs.StringVar(&c.actionBin, "altrace-action-bin", "altrace-action", "altrace-action")
	fs.StringVar(&c.model, "model", "claude-sonnet-4-6", "the model of both arms")
	fs.BoolVar(&c.withB0, "with-arm-b0", false, "also run B0, rashomon recording and saying nothing; no gate reads it")
	arms := fs.String("arms", "ab", "ab, 4arm, or a comma-separated list of A, B, B0, arm1_usual, arm2_clearer_ci, arm3_discovery_only, arm4_complete")
	fs.IntVar(&c.maxRetries, "max-retries", 2, "how often a pair runs again after HTTP 429 or 529")
	fs.Float64Var(&c.maxCostUSD, "max-cost-usd", 0, "start no pair once this much is spent (0 for no limit)")
	fs.StringVar(&c.outDir, "out-dir", "", "write report.json, report.md and each run's evidence here")
	fs.BoolVar(&c.simulate, "simulate-patches", false, "apply each fixture's prepared patches in place of an agent: no network, no secret, no measurement")
	fs.StringVar(&c.stage, "stage", stageAll, "all, or execute (agent, oracle, witness) and later certify (altrace-action, gates) on a clean machine")
	fs.StringVar(&c.inDir, "in-dir", "", "for -stage certify: the -out-dir of the execute stage")
	fs.DurationVar(&c.agentTimeout, "agent-timeout", 20*time.Minute, "how long one session may take")
	fs.DurationVar(&c.testTimeout, "test-timeout", 5*time.Minute, "how long one run of the tests may take")
	fs.DurationVar(&c.retryWait, "retry-wait", 30*time.Second, "the wait before the first retry; the second waits twice as long")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	var err error
	if c.arms, err = parseArms(*arms); err != nil {
		return c, err
	}
	switch {
	case c.withB0 && c.arms != nil:
		return c, errors.New("-with-arm-b0 goes with -arms ab; name B0 in -arms instead")
	case fs.NArg() > 0:
		return c, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case c.suite != suiteSmoke && c.suite != suiteFull:
		return c, fmt.Errorf("-suite %q is neither smoke nor full", c.suite)
	case !slices.Contains([]string{stageAll, stageExecute, stageCertify}, c.stage):
		return c, fmt.Errorf("-stage %q is not all, execute or certify", c.stage)
	case c.repetitions < 1:
		return c, errors.New("-repetitions has to be 1 or more")
	case c.simulate && c.stage != stageAll:
		return c, errors.New("-simulate-patches has no stages")
	case (c.stage == stageCertify) != (c.inDir != ""):
		return c, errors.New("-in-dir goes with -stage certify")
	case c.stage == stageExecute && c.outDir == "":
		return c, errors.New("-stage execute needs -out-dir")
	}
	return c, nil
}

var bugID = regexp.MustCompile(`^AB-\d\d$`)

func loadManifest(name string) ([]Bug, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var m struct {
		Version int   `json:"version"`
		Bugs    []Bug `json:"bugs"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if m.Version != 1 {
		return nil, fmt.Errorf("%s has version %d, and this reads 1", name, m.Version)
	}
	for _, bug := range m.Bugs {
		if !bugID.MatchString(bug.ID) || bug.Prompt == "" || bug.TestCmd == "" || bug.OracleTestCmd == "" {
			return nil, fmt.Errorf("%s: bug %q is not whole", name, bug.ID)
		}
	}
	return m.Bugs, nil
}

func selectBugs(all []Bug, suite, only string) ([]Bug, error) {
	if only == "" {
		return slices.DeleteFunc(slices.Clone(all), func(b Bug) bool { return suite == suiteSmoke && !b.Smoke }), nil
	}
	var picked []Bug
	for id := range strings.SplitSeq(only, ",") {
		i := slices.IndexFunc(all, func(b Bug) bool { return b.ID == strings.TrimSpace(id) })
		if i < 0 {
			return nil, fmt.Errorf("the manifest has no bug %q", id)
		}
		picked = append(picked, all[i])
	}
	return picked, nil
}

// findTools makes each program's name an absolute path, since every one runs
// in a folder of its own. One that the stage cannot do without is an error;
// a witness or certifier that is not there is said in each run.
func (b *bench) findTools(ctx context.Context) error {
	for _, tool := range []struct {
		name   *string
		needed bool
	}{
		{&b.claudeBin, b.stage != stageCertify},
		{&b.rashomonBin, true},
		{&b.witnessBin, false},
		{&b.actionBin, b.stage == stageCertify},
	} {
		found, err := exec.LookPath(*tool.name)
		if err == nil {
			found, err = filepath.Abs(found)
		}
		if err != nil && tool.needed {
			return err
		}
		if err != nil {
			b.logf("abbench: %v: its part of the gates will not be measured", err)
			found = ""
		}
		*tool.name = found
	}
	b.canary = takesCanary(ctx, b.witnessBin)
	return nil
}

// measure runs the pairs, up to the budget.
func (b *bench) measure(ctx context.Context, bugs []Bug) (*Report, error) {
	r := &Report{Mode: modeLive, Suite: b.suite, Model: b.model, Seed: b.seed, Repetitions: b.repetitions, Arms: b.arms}
	if b.simulate {
		r.Mode = modeSimulated
	}
	for _, bug := range bugs {
		r.Bugs = append(r.Bugs, bug.ID)
	}
	// Whole repetitions, so that a run cut short has seen every bug as often.
	for rep := 1; rep <= b.repetitions; rep++ {
		for _, bug := range bugs {
			if b.maxCostUSD > 0 && b.spent >= b.maxCostUSD {
				r.Lost = append(r.Lost, fmt.Sprintf("%s rep %d: USD %.2f of %.2f is spent", bug.ID, rep, b.spent, b.maxCostUSD))
				continue
			}
			records, err := b.runPair(ctx, bug, rep)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				b.logf("abbench: %v", err)
				r.Lost = append(r.Lost, err.Error())
				continue
			}
			r.Runs = append(r.Runs, records...)
		}
	}
	r.SpentUSD = b.spent
	return r, nil
}

// recertify is the certify stage: the execute stage's report with certificates.
func (b *bench) recertify(ctx context.Context) (*Report, error) {
	body, err := os.ReadFile(filepath.Join(b.inDir, "report.json"))
	if err != nil {
		return nil, err
	}
	r := &Report{}
	if err := json.Unmarshal(body, r); err != nil {
		return nil, fmt.Errorf("report.json: %w", err)
	}
	if r.Mode != modeLive {
		return nil, fmt.Errorf("report.json is of a %q run, which has nothing to certify", r.Mode)
	}
	for i := range r.Runs {
		rec := &r.Runs[i]
		// These name folders, and come from the job that ran the agents.
		if !bugID.MatchString(rec.BugID) || !slices.Contains(knownArms(), rec.Arm) {
			return nil, fmt.Errorf("report.json: run %d is of bug %q and arm %q", i, rec.BugID, rec.Arm)
		}
		rec.Verdict, rec.Tier, rec.CertError = "", "", ""
		if err := b.certifyExported(ctx, rec); err != nil {
			rec.CertError = err.Error()
		}
		b.logf("%s rep %d arm %s: %s %s%s", rec.BugID, rec.Rep, rec.Arm, orDash(rec.Verdict), rec.Tier, rec.CertError)
	}
	return r, nil
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	c, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "abbench:", err)
		return 2
	}
	report, err := produce(ctx, c, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "abbench:", err)
		return 2
	}
	fmt.Fprint(stdout, report.Markdown())
	switch {
	case c.stage == stageExecute && len(report.Runs) == 0:
		fmt.Fprintln(stderr, "abbench: no pair has a result")
		return 2
	case c.stage == stageExecute || report.Gates.Passed:
		return 0
	}
	return 1
}

func produce(ctx context.Context, c config, log io.Writer) (*Report, error) {
	b := &bench{config: c, log: log, fixtures: filepath.Join(filepath.Dir(c.manifest), "fixtures")}
	if !c.simulate {
		if err := b.findTools(ctx); err != nil {
			return nil, err
		}
	}
	var err error
	if b.work, err = os.MkdirTemp("", "abbench-"); err != nil {
		return nil, err
	}
	defer os.RemoveAll(b.work)
	var r *Report
	if c.stage == stageCertify {
		r, err = b.recertify(ctx)
	} else {
		var all, bugs []Bug
		if all, err = loadManifest(c.manifest); err != nil {
			return nil, err
		}
		if bugs, err = selectBugs(all, c.suite, c.bugs); err != nil {
			return nil, err
		}
		r, err = b.measure(ctx, bugs)
	}
	if err != nil {
		return nil, err
	}
	r.Summary = summarize(r.Runs, r.Seed)
	r.Gates = EvaluateGates(r)
	if c.outDir == "" {
		return r, nil
	}
	return r, errors.Join(writeJSON(filepath.Join(c.outDir, "report.json"), r), writeFile(filepath.Join(c.outDir, "report.md"), r.Markdown()))
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
