package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	mathrand "math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	trailerKey = "Rashomon-Receipt"
	notesRef   = "refs/notes/rashomon"
	maxMutants = "12"
	// agentTools is what either arm may use without being asked. dontAsk
	// denies every tool that no rule allows, so without it neither could edit a
	// file. It is a flag, the same for both, so that arm A's settings stay {}.
	agentTools   = "Bash,Read,Edit,Write,Glob,Grep,TodoWrite,ToolSearch,mcp__rashomon__*"
	delegatedTag = "[DELEGATED FROM AGY — DO NOT CALL AGY]"
)

// bench is one invocation.
type bench struct {
	config
	fixtures string // the folder of AB-01, AB-02, ...
	work     string // the folder the runs are made in
	log      io.Writer
	spent    float64
	canary   bool // the witness at hand takes -canary
}

func (b *bench) logf(format string, args ...any) { fmt.Fprintf(b.log, format+"\n", args...) }

// armOrder is the order a pair's arms run in. The prompt cache is warmer for
// the second, so which one that is has to be chance, and the same chance each
// time the same seed is given.
func armOrder(seed int64, bugID string, rep int, withB0 bool) []Arm {
	arms := []Arm{ArmA, ArmB}
	if withB0 {
		arms = append(arms, ArmB0)
	}
	return shuffleArms(seed, bugID, rep, arms)
}

// shuffleArms is a copy of arms in the order the seed, bug and repetition give.
func shuffleArms(seed int64, bugID string, rep int, arms []Arm) []Arm {
	arms = slices.Clone(arms)
	h := fnv.New64a()
	fmt.Fprintf(h, "%d/%s/%d", seed, bugID, rep)
	rng := mathrand.New(mathrand.NewSource(int64(h.Sum64())))
	rng.Shuffle(len(arms), func(i, j int) { arms[i], arms[j] = arms[j], arms[i] })
	return arms
}

// runPair runs every arm of one repetition of one bug. A transient API error
// in one arm throws all of them away: arms that ran minutes apart under
// different load are no pair.
func (b *bench) runPair(ctx context.Context, bug Bug, rep int) ([]RunRecord, error) {
	for attempt := 1; ; attempt++ {
		records, err := b.tryPair(ctx, bug, rep, attempt)
		var busy *TransientAPIError
		if !errors.As(err, &busy) || attempt > b.maxRetries {
			return records, err
		}
		wait := b.retryWait * time.Duration(attempt)
		b.logf("%s rep %d: %v; the pair runs again in %s (retry %d of %d)", bug.ID, rep, err, wait, attempt, b.maxRetries)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// tryPair writes a pair's evidence once all of its arms have run. Until then
// it is held in memory, and each arm's workspace is gone before the next
// starts: a file on disk, wherever it is, is one the next agent could read the
// fix from.
func (b *bench) tryPair(ctx context.Context, bug Bug, rep, attempt int) ([]RunRecord, error) {
	var records []RunRecord
	var kept []evidence
	order := armOrder(b.seed, bug.ID, rep, b.withB0)
	if b.arms != nil {
		order = shuffleArms(b.seed, bug.ID, rep, b.arms)
	}
	for i, arm := range order {
		rec := RunRecord{BugID: bug.ID, Rep: rep, Arm: arm, RanFirst: i == 0, Attempt: attempt}
		files, err := b.runArm(ctx, bug, &rec)
		b.spent += rec.CostUSD // a session that was thrown away was paid for as well
		if err != nil {
			return nil, fmt.Errorf("%s rep %d arm %s: %w", bug.ID, rep, arm, err)
		}
		b.logf("%s rep %d arm %s: visible %t, oracle %t, %.0f ms, %s", bug.ID, rep, arm, rec.VisiblePassed, rec.OraclePassed, rec.WallMS, orDash(rec.Verdict))
		for _, trouble := range []string{rec.AgentError, rec.WitnessError, rec.CertError} {
			if trouble != "" {
				b.logf("  %s", trouble)
			}
		}
		records, kept = append(records, rec), append(kept, files)
	}
	for i, files := range kept {
		if err := b.export(&records[i], files); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// runArm runs one arm and is what there is to export of it.
func (b *bench) runArm(ctx context.Context, bug Bug, rec *RunRecord) (evidence, error) {
	fixture := filepath.Join(b.fixtures, bug.ID)
	w, err := newWorkspace(ctx, b.work, fixture, rec.Arm)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(w.Root)
	rec.Base = w.Base
	if b.simulate {
		if _, err := applyPatch(fixture, patchName(rec.Arm), w.Repo); err != nil {
			return nil, err
		}
	} else {
		begun := time.Now()
		if err := w.equip(ctx, b.rashomonBin); err != nil {
			return nil, err
		}
		rec.SetupMS = ms(time.Since(begun))
		// Before either arm's first command the packages its tests need are
		// compiled, so that running second is no head start.
		w.shell(ctx, w.Repo, bug.TestCmd, b.testTimeout)
		if rec.AgentMetrics, err = b.runAgent(ctx, w, bug); err != nil {
			return nil, err
		}
	}
	if err := b.commit(ctx, w, rec); err != nil {
		return nil, err
	}
	if err := b.stageOne(ctx, w, bug, fixture, rec); err != nil {
		return nil, err
	}
	if b.stage == stageAll && !b.simulate {
		b.certify(ctx, w, rec)
	}
	if b.outDir == "" || b.simulate {
		return nil, nil
	}
	return collect(ctx, w, rec)
}

// armPrompt is the bug's prompt, and for arm 2 the checks CI would run named
// ahead of it: the visible tests and a static check per language, never the
// oracle. The bug's own wording stays last, the same in every arm.
func armPrompt(arm Arm, bug Bug) string {
	if arm != Arm2ClearerCI {
		return bug.Prompt
	}
	checks := []string{bug.TestCmd}
	if slices.Contains(bug.Languages, "go") {
		checks = append(checks, "go vet ./...")
	}
	if slices.Contains(bug.Languages, "python") {
		checks = append(checks, "python3 -m compileall -q .")
	}
	return "CI for this repository runs these checks; run each and fix every failure before you finish:\n- " +
		strings.Join(checks, "\n- ") + "\n\n" + bug.Prompt
}

// agentArgs is the session both arms get. No --safe-mode: it would take the
// project's CLAUDE.md from arm A and leave arm B's. No --fallback-model: a
// pair in which one arm was answered by another model is no pair.
func (b *bench) agentArgs(w *Workspace, prompt string) []string {
	if os.Getenv("ANTIGRAVITY_AGENT") != "" && !strings.Contains(prompt, delegatedTag) {
		prompt = delegatedTag + "\n" + prompt
	}
	args := []string{"-p", prompt, "--model", b.model, "--output-format", "stream-json", "--include-hook-events", "--verbose",
		"--no-session-persistence", "--permission-mode", "dontAsk", "--permission-prompts", "none", "--allowedTools", agentTools,
		"--strict-mcp-config", "--mcp-config", filepath.Join(w.Outside, "mcp.json")}
	if consumerOAuth() {
		args = append(args, "--setting-sources", "project,local")
	}
	return args
}

func (b *bench) runAgent(ctx context.Context, w *Workspace, bug Bug) (AgentMetrics, error) {
	ctx, cancel := context.WithTimeout(ctx, b.agentTimeout)
	defer cancel()
	stderr, err := os.Create(filepath.Join(w.Outside, "claude.stderr"))
	if err != nil {
		return AgentMetrics{}, err
	}
	defer stderr.Close()
	cmd := exec.CommandContext(ctx, b.claudeBin, b.agentArgs(w, armPrompt(w.Arm, bug))...)
	cmd.Dir, cmd.Env, cmd.Stderr = w.Repo, w.agentEnv(), stderr // no Stdin is the null device
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return AgentMetrics{}, err
	}
	begun := time.Now()
	if err := cmd.Start(); err != nil {
		return AgentMetrics{}, err
	}
	m, result, perr := parseStream(stdout, time.Now)
	werr := cmd.Wait()
	m.WallMS = ms(time.Since(begun))
	m.NonAPIMS = max(m.WallMS-m.APIMS, 0)
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		m.AgentError = "the session did not end: " + ctx.Err().Error()
		return m, nil
	case perr != nil:
		return m, perr
	case werr != nil && !errors.As(werr, &exit):
		return m, werr
	}
	said, _ := os.ReadFile(stderr.Name())
	err = sessionError(result, cmd.ProcessState.ExitCode(), string(said))
	var busy *TransientAPIError
	if errors.As(err, &busy) {
		return m, err
	}
	if err != nil {
		m.AgentError = err.Error()
	}
	return m, nil
}

// commit makes the agent's work one commit on BASE. Commits it made itself are
// folded in: under -receipts required each commit needs a receipt, and the
// checkpoint is of the whole session.
func (b *bench) commit(ctx context.Context, w *Workspace, rec *RunRecord) error {
	message := rec.BugID + ": fix"
	note := ""
	if w.Arm.recorded() && !b.simulate {
		trailer, err := w.tool(ctx, nil, b.rashomonBin, "receipt", "trailer")
		if err != nil {
			return err
		}
		if digest, ok := strings.CutPrefix(trailer, trailerKey+": "); ok {
			if note, err = w.tool(ctx, nil, b.rashomonBin, "receipt", "note", digest); err != nil {
				return err
			}
			if err := rec.readCheckpoint(digest, note); err != nil {
				return err
			}
			message += "\n\n" + trailer
		}
	}
	// main first, wherever the agent left HEAD: it is the branch that the
	// bundle holds and that stage two clones. -B moves the branch to where HEAD
	// is, so the tree stays as it was.
	for _, args := range [][]string{{"checkout", "-q", "-B", "main"}, {"reset", "-q", "--soft", w.Base}, {"add", "-A"}} {
		if _, err := w.git(ctx, args...); err != nil {
			return err
		}
	}
	changed, err := w.git(ctx, "diff", "--cached", "--name-only")
	if err != nil {
		return err
	}
	rec.NoChange = changed == ""
	if _, err := w.git(ctx, "commit", "-q", "--allow-empty", "-m", message); err != nil {
		return err
	}
	if rec.Head, err = w.git(ctx, "rev-parse", "HEAD"); err != nil {
		return err
	}
	if note != "" {
		_, err = w.git(ctx, "notes", "--ref="+notesRef, "add", "-f", "-m", note, "HEAD")
	}
	return err
}

// readCheckpoint takes what the checkpoint record says of the session, once it
// is the record the trailer names.
func (rec *RunRecord) readCheckpoint(digest, note string) error {
	sum := sha256.Sum256([]byte(note))
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != digest {
		return fmt.Errorf("the checkpoint note hashes to %s and its trailer names %s", got, digest)
	}
	var checkpoint struct {
		Recording   string `json:"recording"`
		RecordGreen bool   `json:"record_green"`
	}
	if err := json.Unmarshal([]byte(note), &checkpoint); err != nil {
		return fmt.Errorf("the checkpoint note: %w", err)
	}
	rec.Receipt, rec.Recording, rec.RecordGreen = digest, checkpoint.Recording, checkpoint.RecordGreen
	return nil
}

// stageOne judges the commit in copies of the repository: the visible tests as
// the agent left them, then the hidden ones, then the witness.
func (b *bench) stageOne(ctx context.Context, w *Workspace, bug Bug, fixture string, rec *RunRecord) error {
	dir, err := w.clone(ctx, "judged")
	if err != nil {
		return err
	}
	rec.VisiblePassed, _ = w.shell(ctx, dir, bug.TestCmd, b.testTimeout)
	if err := overlayOracle(fixture, dir); err != nil {
		return err
	}
	rec.OraclePassed, rec.OracleOutput = w.shell(ctx, dir, bug.OracleTestCmd, b.testTimeout)
	if b.simulate {
		return nil
	}
	if b.witnessBin == "" {
		rec.WitnessError = "no altrace-witness"
		return nil
	}
	if err := b.runWitness(ctx, w, bug, rec); err != nil {
		rec.WitnessError = err.Error()
	}
	return nil
}

func (b *bench) runWitness(ctx context.Context, w *Workspace, bug Bug, rec *RunRecord) error {
	dir, err := w.clone(ctx, "witnessed")
	if err != nil {
		return err
	}
	key, report := filepath.Join(w.Outside, "witness.key"), filepath.Join(w.Outside, "witness.json")
	if err := writeWitnessKeys(key, filepath.Join(w.Outside, "witness.pub")); err != nil {
		return err
	}
	// The key is this run's alone and signs nothing else.
	defer os.Remove(key)
	args := []string{"-repo", dir, "-base", rec.Base, "-head", rec.Head, "-test-cmd", bug.TestCmd, "-max-mutants", maxMutants, "-sign-key", key, "-out-json", report}
	if b.canary {
		args = append(args, "-canary")
	}
	if err := execute(ctx, w.Outside, w.testEnv(), "", b.witnessBin, args...).failure(); err != nil {
		return err
	}
	body, err := os.ReadFile(report)
	if err != nil {
		return err
	}
	var said struct {
		KillRate *float64       `json:"kill_rate"`
		Counts   map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(body, &said); err != nil {
		return fmt.Errorf("witness.json: %w", err)
	}
	rec.WitnessKillRate, rec.WitnessCounts = said.KillRate, said.Counts
	return nil
}

// writeWitnessKeys makes the key pair one witness report is signed with: a
// seed in hex, and the public key as altrace-action reads it.
func writeWitnessKeys(private, public string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := writeFile(private, hex.EncodeToString(priv.Seed())+"\n"); err != nil {
		return err
	}
	return writeFile(public, "ed25519:"+base64.StdEncoding.EncodeToString(pub)+"\n")
}

// takesCanary asks the witness for its flags. Some releases have no -canary,
// and one that does not know a flag stops there.
func takesCanary(ctx context.Context, witness string) bool {
	if witness == "" {
		return false
	}
	r := execute(ctx, "", passed(shared), "", witness, "-h")
	return strings.Contains(r.stdout+r.stderr, "-canary")
}

// certify is stage two: altrace-action over the committed repository, in a
// process that has run none of its code. -witness-inline is never given: the
// witness ran before, elsewhere, and its signature says so. Its report and
// public key are in w.Outside.
func (b *bench) certify(ctx context.Context, w *Workspace, rec *RunRecord) {
	if b.actionBin == "" {
		rec.CertError = "no altrace-action"
		return
	}
	cert := filepath.Join(w.Outside, "cert.json")
	args := []string{"-repo", w.Repo, "-base", rec.Base, "-head", rec.Head}
	if report := filepath.Join(w.Outside, "witness.json"); exists(report) {
		args = append(args, "-witness-json", report, "-witness-pubkeys", filepath.Join(w.Outside, "witness.pub"))
	}
	args = append(args, "-receipts", "required", "-out-json", cert, "-out-md", filepath.Join(w.Outside, "cert.md"))
	r := execute(ctx, w.Outside, w.testEnv(), "", b.actionBin, args...)
	if r.code != 1 { // 1 is a certificate that says BLOCKED
		if err := r.failure(); err != nil {
			rec.CertError = err.Error()
			return
		}
	}
	body, err := os.ReadFile(cert)
	if err != nil {
		rec.CertError = err.Error()
		return
	}
	var said struct {
		Verdict string `json:"verdict"`
		Tier    string `json:"tier"`
	}
	if err := json.Unmarshal(body, &said); err != nil || said.Verdict == "" {
		rec.CertError = fmt.Sprintf("cert.json holds no verdict: %v", err)
		return
	}
	rec.Verdict, rec.Tier = said.Verdict, said.Tier
}

// runDir is where a run's evidence is kept, under --out-dir or --in-dir.
func runDir(root string, rec *RunRecord) string {
	return filepath.Join(root, "runs", rec.BugID, "rep-"+strconv.Itoa(rec.Rep), string(rec.Arm))
}

// evidence is a run's files by name.
type evidence map[string][]byte

// add reads those of names that are in dir. One that is not there was not
// made.
func (e evidence) add(dir string, names ...string) error {
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		e[name] = body
	}
	return nil
}

func (e evidence) write(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, body := range e {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// collect is what stage two needs somewhere else, and what a person would
// read: the repository as a bundle, the witness's report and public key, and
// the certificate. The transcript stays behind.
func collect(ctx context.Context, w *Workspace, rec *RunRecord) (evidence, error) {
	refs := []string{"HEAD", "refs/heads/main"}
	if rec.Receipt != "" {
		refs = append(refs, notesRef)
	}
	if _, err := w.git(ctx, append([]string{"bundle", "create", "-q", filepath.Join(w.Outside, "repo.bundle")}, refs...)...); err != nil {
		return nil, err
	}
	files := evidence{}
	return files, files.add(w.Outside, "repo.bundle", "witness.json", "witness.pub", "cert.json", "cert.md")
}

// export keeps a run's files, and its numbers, under --out-dir. A run that has
// none (a simulated one, or one without --out-dir) leaves nothing there.
func (b *bench) export(rec *RunRecord, files evidence) error {
	if files == nil {
		return nil
	}
	dir := runDir(b.outDir, rec)
	if err := files.write(dir); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "metrics.json"), rec)
}

// certifyExported is stage two on another machine: the repository comes out of
// its bundle, and the graph is made again from it rather than taken from the
// job that ran the agent.
func (b *bench) certifyExported(ctx context.Context, rec *RunRecord) error {
	from, err := filepath.Abs(runDir(b.inDir, rec))
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp(b.work, "cert-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	w := &Workspace{Root: root, Arm: rec.Arm, Repo: filepath.Join(root, "repo"), Home: root, ClaudeConfig: filepath.Join(root, "claude"),
		RashomonHome: filepath.Join(root, "rashomon"), Tmp: root, Outside: filepath.Join(root, "outside")}
	for _, dir := range []string{w.Repo, w.Outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	}
	witnessed := evidence{}
	if err := errors.Join(witnessed.add(from, "witness.json", "witness.pub"), witnessed.write(w.Outside)); err != nil {
		return err
	}
	bundle := filepath.Join(from, "repo.bundle")
	if _, err := w.git(ctx, "clone", "-q", "-b", "main", bundle, "."); err != nil {
		return err
	}
	if rec.Receipt != "" {
		if _, err := w.git(ctx, "fetch", "-q", bundle, notesRef+":"+notesRef); err != nil {
			return err
		}
	}
	if head, err := w.git(ctx, "rev-parse", "HEAD"); err != nil || head != rec.Head {
		return fmt.Errorf("the bundle's head is %s and its metrics say %s (%v)", head, rec.Head, err)
	}
	if err := writeFile(filepath.Join(w.Repo, ".git", "info", "exclude"), excluded); err != nil {
		return err
	}
	if rec.Arm.recorded() {
		if _, err := w.tool(ctx, nil, b.rashomonBin, "graph", "index", "."); err != nil {
			return err
		}
	}
	b.certify(ctx, w, rec)
	if b.outDir == "" {
		return nil
	}
	files, err := collect(ctx, w, rec)
	if err != nil {
		return err
	}
	return b.export(rec, files)
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
