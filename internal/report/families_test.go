package report

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// decl builds a declaration with a program and the hosts it named.
func decl(program string, hosts ...string) store.Declaration {
	p := program
	return store.Declaration{
		ToolUseID: "t-" + program,
		ToolName:  "Bash",
		SessionID: "sess-1",
		Shape:     shape.Shape{Program: &p},
		Hosts:     hosts,
	}
}

func familyByName(fc FamilyCoverage, name string) (Family, bool) {
	for _, f := range fc.Families {
		if f.Name == name {
			return f, true
		}
	}
	return Family{}, false
}

// TestFamilies_UnexercisedFamiliesAreListedNotOmitted. A reader shown only the
// families that ran cannot tell an unused family from one that was not checked.
func TestFamilies_UnexercisedFamiliesAreListedNotOmitted(t *testing.T) {
	run := &store.Run{Declarations: []store.Declaration{decl("curl", "pypi.org")}}

	fc := buildFamilies(run, nil)

	if len(fc.NotExercised) == 0 {
		t.Fatal("no families listed as unexercised, although only curl ran")
	}
	for _, name := range fc.NotExercised {
		if name == "curl" {
			t.Error("curl is listed as unexercised although it ran")
		}
	}
	var sawGo bool
	for _, name := range fc.NotExercised {
		if name == "go" {
			sawGo = true
		}
	}
	if !sawGo {
		t.Errorf("not_exercised = %v, want it to include go", fc.NotExercised)
	}
}

// TestFamilies_GroupedByTool: pip and python3 are one story, and a report that
// split them would ask the reader to reassemble it.
func TestFamilies_GroupedByTool(t *testing.T) {
	run := &store.Run{Declarations: []store.Declaration{
		decl("pip", "pypi.org"),
		decl("python3", "files.pythonhosted.org"),
	}}

	fc := buildFamilies(run, nil)

	f, ok := familyByName(fc, "python")
	if !ok {
		t.Fatal("no python family")
	}
	if f.Calls != 2 {
		t.Errorf("calls = %d, want 2", f.Calls)
	}
	if len(f.Programs) != 2 {
		t.Errorf("programs = %v, want both pip and python3", f.Programs)
	}
	if f.HostsDeclared != 2 {
		t.Errorf("hosts_declared = %d, want 2: pypi.org and files.pythonhosted.org", f.HostsDeclared)
	}
}

// TestFamilies_UnknownProgramIsNotAFamily. The table is a named set; an
// unrecognised program would otherwise create a family per command a session
// happened to run.
func TestFamilies_UnknownProgramIsNotAFamily(t *testing.T) {
	run := &store.Run{Declarations: []store.Declaration{
		decl("some-internal-tool", "internal.example"),
	}}

	fc := buildFamilies(run, nil)

	for _, f := range fc.Families {
		if f.Name == "some-internal-tool" {
			t.Error("an unrecognised program became a family")
		}
	}
}

// TestFamilies_ARunnersFamilyIsCredited: a line that opens with a program of
// no family, or of another one, and then runs a runner has exercised the
// runner's family. One of its own family is counted once. Break: read the
// program alone, or count the runner beside a program of its family.
func TestFamilies_ARunnersFamilyIsCredited(t *testing.T) {
	ran := func(program, runner string) store.Execution {
		return store.Execution{ToolUseID: "t-" + program, RunnerName: &runner}
	}
	run := &store.Run{
		Declarations: []store.Declaration{decl("cat"), decl("git", "github.com"), decl("python3.12"), decl("sbt")},
		Executions: []store.Execution{ran("cat", "python3 -m unittest"), ran("git", "pytest"),
			ran("python3.12", "python3 -m unittest"), ran("sbt", "sbt test")},
	}
	fc := buildFamilies(run, nil)
	for name, want := range map[string][2]int{"python": {3, 0}, "git": {1, 1}, "jvm": {1, 0}} {
		if f, _ := familyByName(fc, name); f.Calls != want[0] || f.HostsDeclared != want[1] {
			t.Errorf("%s = %+v, want %d calls and %d hosts", name, f, want[0], want[1])
		}
	}
	for _, program := range []string{"python3.8", "python3.15", "ruff", "mypy"} {
		if families()[program] != "python" {
			t.Errorf("%s is of family %q, want python", program, families()[program])
		}
	}
}

// declSSH builds a declaration with a program and the ssh hosts it named.
func declSSH(program string, sshHosts ...string) store.Declaration {
	p := program
	return store.Declaration{
		ToolUseID: "t-" + program,
		ToolName:  "Bash",
		SessionID: "sess-1",
		Shape:     shape.Shape{Program: &p},
		SSHHosts:  sshHosts,
	}
}

// TestFamilies_SSHHostsCountToo: `git clone git@github.com:a/b` names an ssh
// host and no https one. The proxy-era exclusion of ssh hosts from the family
// count existed because the proxy could not see ssh traffic; nothing here
// still observes anything, so a family whose only calls named ssh hosts must
// not read as having declared none.
func TestFamilies_SSHHostsCountToo(t *testing.T) {
	run := &store.Run{Declarations: []store.Declaration{
		declSSH("git", "github.com"),
	}}

	fc := buildFamilies(run, nil)

	f, ok := familyByName(fc, "git")
	if !ok {
		t.Fatal("no git family, although git ran")
	}
	if f.HostsDeclared != 1 {
		t.Errorf("hosts_declared = %d, want 1: the ssh host git named", f.HostsDeclared)
	}
}
