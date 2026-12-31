package main

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/gateinfer"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// refinePolyglotInferredGate prevents an undeclared repo-root convention
// manifest (such as a root pom.xml in a polyglot monorepo) from demanding its
// ecosystem's test runner when 100% of the session's edited source files belong
// to a different language ecosystem (for example, pure-Python edits under
// python/pyspark). It reads the gate the touched files already named
// (inferredFor), for a session whose files name no command of their own.
// Declared root gates (CI workflows, Makefile test targets,
// package.json scripts.test, pytest.ini) are never overridden.
func refinePolyglotInferredGate(root string, run *store.Run, g *verify.InferredGate) *verify.InferredGate {
	if g == nil || g.Declared || root == "" || run == nil || g.From == "" {
		return g
	}
	rootEcos := lang.PinningEcosystems(g.From)
	if len(rootEcos) == 0 {
		return g
	}
	rels := sessionEditedRels(run, root)
	if len(rels) == 0 {
		return g
	}
	own := lang.EcosystemOfPath(g.From)
	var editedEcos []lang.Ecosystem
	for _, rel := range rels {
		if own != "" && lang.EcosystemOfPath(rel) == own {
			return g // Scala under a pom.xml, which pins only Java's toolchain
		}
		for _, eco := range lang.PinningEcosystems(rel) {
			if slices.Contains(rootEcos, eco) {
				return g
			}
		}
		eco := lang.EcosystemOf(rel)
		if eco == 0 {
			continue
		}
		if slices.Contains(rootEcos, eco) {
			return g
		}
		if !slices.Contains(editedEcos, eco) {
			editedEcos = append(editedEcos, eco)
		}
	}
	if len(editedEcos) == 0 {
		return g
	}
	// Try inferring a subproject gate from common ancestor directories of the edited files.
	for _, dir := range candidateSubprojectDirs(rels) {
		in, ok := gateinfer.Infer(filepath.Join(root, filepath.FromSlash(dir)), index.Wire().TestNames()...)
		if ok {
			return &verify.InferredGate{
				Argv:     in.Argv,
				Dir:      path.Join(dir, in.Dir),
				Pending:  in.FromNames,
				From:     path.Join(dir, in.From),
				Declared: in.Declared,
				Learned:  g.Learned,
			}
		}
	}
	// If the session already executed a recognized test runner in that ecosystem
	// (such as python -m unittest via a multiline shell script), or no manifest
	// exists for the edited language, do not demand the unrelated root manifest's
	// convention runner.
	if argv := ranEcosystemTestArgv(run); len(argv) > 0 {
		return &verify.InferredGate{Argv: argv, Pending: true, From: rels[0], Learned: g.Learned}
	}
	return nil
}

func candidateSubprojectDirs(rels []string) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, rel := range rels {
		for d := path.Dir(rel); d != "." && d != "/" && d != ""; d = path.Dir(d) {
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	// Prefer shallower subproject roots (e.g. "python") before deeper packages ("python/pyspark/sql").
	slices.SortFunc(dirs, func(a, b string) int {
		da, db := strings.Count(a, "/"), strings.Count(b, "/")
		if da != db {
			return da - db
		}
		return strings.Compare(a, b)
	})
	if len(dirs) > 8 {
		dirs = dirs[:8]
	}
	return dirs
}

func ranEcosystemTestArgv(run *store.Run) []string {
	for i := len(run.Executions) - 1; i >= 0; i-- {
		e := &run.Executions[i]
		parser := ""
		if e.GateOutput != nil {
			parser = e.GateOutput.Parser
		}
		if parser == "" && e.RunnerName != nil {
			parser = *e.RunnerName
		}
		if argv := lang.TestRunnerArgv(parser); len(argv) > 0 {
			return argv
		}
	}
	return nil
}
