package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// Where `rashomon spec compile` with no --out and `rashomon learn corrections
// --apply` put their rules: into a spec file discovery reads, beside what it
// holds. A file so written is one no trust covers yet, so the rules bind
// nothing until a person trusts it as it now is.

// defaultSpecTarget is the spec file of the project at repoRoot: its
// repository spec, or with local the project's own under the store root
// (hook.LocalSpecPath), which no clone of the repository is given.
func defaultSpecTarget(repoRoot string, local bool) (string, error) {
	if !local {
		return filepath.Join(repoRoot, ".claude", "rashomon", "spec.json"), nil
	}
	root, err := store.DefaultRoot()
	if err != nil {
		return "", err
	}
	path := hook.LocalSpecPath(root, repoRoot)
	if path == "" {
		return "", errors.New("this directory names no project, so nothing was written")
	}
	return path, nil
}

// specTargetHere is defaultSpecTarget for the working directory's project.
// Discovery reads the nearest repository spec and no farther one, so where a
// spec applies here already it is that one.
func specTargetHere(local bool) (string, error) {
	if !local {
		if path, err := specPath(nil); err == nil {
			return path, nil
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return defaultSpecTarget(baseline.Key(cwd), local)
}

// upsertSpecFile puts in's gates and rules into the spec at path, each in the
// place of the one of its id or after the others; what else the file holds
// stays, and a file that does not read is left as it is. The file is read and
// written under the store's lock, so two writers each keep what the other
// added; a repository spec with no store here is written without one, since
// making a store is not this verb's to do.
func upsertSpecFile(path string, in spec.File) error {
	root, err := store.DefaultRoot()
	if err != nil {
		return err
	}
	if spec.IsLocalPath(path) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
	}
	if _, err := os.Stat(root); err == nil {
		release, err := store.LockSettings(root)
		if err != nil {
			return err
		}
		defer release()
	}
	f := &spec.File{RashomonSpec: 1}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		if f, err = readSpecFile(path); err != nil {
			return fmt.Errorf("the spec that is there does not read, so nothing was written: %w", err)
		}
	}
	f.Gates = mergedByID(f.Gates, in.Gates, func(g spec.Gate) string { return g.ID })
	f.Rules = mergedByID(f.Rules, in.Rules, func(r spec.Rule) string { return r.ID })
	return writeSpecFile(path, *f)
}

// trustSpecAt is `rashomon spec trust` of path, asked as that verb asks it: the
// whole spec on the terminal, and the digest's first 8 characters typed back.
func trustSpecAt(path string, stdout io.Writer) error {
	return cmdSpec([]string{"trust", path}, stdout)
}

// applyCorrections writes the rules ps drafts into the project's spec, each
// with a correction as its origin.
func applyCorrections(ps []learn.CorrectionProposal, local bool, stdout io.Writer) error {
	var drafts []compile.Candidate
	for _, p := range ps {
		if p.DraftRule != nil {
			r := *p.DraftRule
			r.Origin = &spec.RuleOrigin{SourceKind: spec.OriginCorrection}
			drafts = append(drafts, compile.Candidate{Rule: &r})
		}
	}
	f, err := compile.BuildSpec(drafts)
	if err != nil {
		return err
	}
	if len(f.Rules) == 0 {
		_, err := fmt.Fprintf(stdout, "no rule is drafted, so nothing was written: a rule needs one act corrected in %d sessions on %d days, "+
			"in the sessions `rashomon learn mine` has read\n", learn.CorrectionSessions, learn.CorrectionDays)
		return err
	}
	path, err := specTargetHere(local)
	if err != nil {
		return err
	}
	if err := upsertSpecFile(path, f); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %d drafted rules to %s:\n", len(f.Rules), shown(path))
	for _, r := range f.Rules {
		fmt.Fprintf(stdout, "    %s (%s): %s\n", r.ID, r.Kind, r.Why)
	}
	return sayTrustNext(path, stdout)
}

// sayTrustNext says what makes the spec at path count.
func sayTrustNext(path string, stdout io.Writer) error {
	_, err := fmt.Fprintf(stdout, "run rashomon spec trust %s to activate it\n", shellWord(path))
	return err
}
