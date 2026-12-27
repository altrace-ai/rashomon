package checktrail

import (
	"slices"
	"testing"
)

// TestCheckTrail_Commands: a git command that writes the work tree is read
// from the line's commands.
func TestCheckTrail_Commands(t *testing.T) {
	rewrite := actRewrite
	for _, c := range []struct {
		command string
		want    []act
	}{
		{"git stash push -m x", []act{rewrite}},
		{"git checkout -- .", []act{rewrite}},
		{"git -C /p restore api/list.txt", []act{rewrite}},
		{"git commit -qam x", nil},
		{"git add -A && git status", nil},
		{"ls", nil},
		{"", nil},
	} {
		var got []act
		for _, d := range acts(c.command) {
			got = append(got, d.act)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("acts(%q) = %v, want %v", c.command, got, c.want)
		}
	}
}

// TestCheckTrail_Script: two lines that run one script file under one
// program have one Script, whatever their other words.
func TestCheckTrail_Script(t *testing.T) {
	for command, want := range map[string]string{
		"python3 scripts/check.py":                     "python3 scripts/check.py",
		"python3 scripts/check.py -v --strict":         "python3 scripts/check.py",
		"env CI=1 timeout 60 python3 scripts/check.py": "python3 scripts/check.py",
		"python3 scripts/check.py | tail -5":           "python3 scripts/check.py",
		"python3.12 scripts/check.py":                  "python3.12 scripts/check.py",
		"python3 scripts/other.py":                     "python3 scripts/other.py",
		"bash scripts/check.sh -x":                     "bash scripts/check.sh",
		"./scripts/check.sh --ci":                      "./scripts/check.sh",
		"cd api && ./check.sh":                         "cd api; ./check.sh",
		"/usr/bin/python3 scripts/check.py":            "/usr/bin/python3 scripts/check.py",
		"python3 -m pytest -q":                         "",
		"/usr/bin/python3 -c 'print(1)'":               "",
		"bash -c 'scripts/check.sh'":                   "",
		"python3 $SCRIPT":                              "",
		"pytest -q":                                    "",
		"cd api && ls":                                 "",
		"X=$(pwd); python3 scripts/check.py":           "",
		"":                                             "",
	} {
		if got := Script(command); got != want {
			t.Errorf("Script(%q) = %q, want %q", command, got, want)
		}
	}
}
