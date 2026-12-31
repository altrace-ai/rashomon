package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestPolyglotInferredGate_UndeclaredRootMavenYieldsToPurePythonSession(t *testing.T) {
	f := newLW(t)
	root := filepath.Dir(f.file("pom.xml", "<project/>\n"))
	pyFile := f.file("python/pkg/arrow_ops.py", "def select():\n    return 1\n")

	baseGate := inferredGate(root, nil, nil)
	if baseGate == nil || !slices.Equal(baseGate.Argv, []string{"mvn", "test"}) || baseGate.Declared {
		t.Fatalf("premise: root inferredGate = %+v, want undeclared mvn test", baseGate)
	}

	f.land("t-edit", "Edit", lwEdit(pyFile), nil)
	run, err := f.st.ReadRun("s")
	if err != nil {
		t.Fatal(err)
	}
	run.Executions = append(run.Executions, store.Execution{
		ToolUseID:   "t-test",
		SessionID:   "s",
		ExecutionV5: store.ExecutionV5{GateOutput: &store.GateOutput{Parser: "unittest"}},
	})

	refined := refinePolyglotInferredGate(root, run, baseGate)
	if refined == nil || !slices.Equal(refined.Argv, []string{"python3", "-m", "unittest"}) {
		t.Fatalf("refinePolyglotInferredGate = %+v, want python3 -m unittest", refined)
	}

	// A declared root gate (e.g. CI workflow or Makefile test target) is never overridden.
	declaredRoot := *baseGate
	declaredRoot.Declared = true
	if got := refinePolyglotInferredGate(root, run, &declaredRoot); got == nil || !slices.Equal(got.Argv, []string{"mvn", "test"}) {
		t.Errorf("declared root gate must stand, got %+v", got)
	}

	// Editing a Java file alongside Python keeps the root Maven gate.
	javaFile := f.file("sql/core/Row.java", "class Row {}\n")
	f.land("t-java", "Edit", lwEdit(javaFile), nil)
	mixedRun, err := f.st.ReadRun("s")
	if err != nil {
		t.Fatal(err)
	}
	if got := refinePolyglotInferredGate(root, mixedRun, baseGate); got == nil || !slices.Equal(got.Argv, []string{"mvn", "test"}) {
		t.Errorf("mixed Java+Python session must keep mvn test, got %+v", got)
	}
}
