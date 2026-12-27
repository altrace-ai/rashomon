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

// TestCheckTrail_Removed: a line removed files and names no other write where
// rm's operands are every file it names as written.
func TestCheckTrail_Removed(t *testing.T) {
	for command, want := range map[string]bool{
		"rm reproduce.py":                 true,
		"rm -f a.py b.py":                 true,
		"rm -rf build && git status":      true,
		"cd api && rm tmp.txt":            true,
		"rm a.txt; rm b.txt":              true,
		"/bin/rm a.txt":                   true,
		"rm a.txt && python3 gen.py":      true,
		"rm a.txt 2>/dev/null || true":    true,
		"rm a.txt && echo x > b.txt":      false,
		"rm a.txt > log.txt":              false,
		"rm -f a.txt && touch a.txt":      false,
		"rm a.txt && sed -i s/x/y/ b.txt": false,
		"env A=1 rm a.txt":                false, // the line names no write, and the record counts none
		"mv a.txt b.txt":                  false,
		"rm $F":                           false,
		"rm *.pyc":                        false,
		"git rm a.txt":                    false,
		"echo rm a.txt":                   false,
		"X=$(pwd); rm a.txt":              false,
		"ls":                              false,
		"":                                false,
	} {
		if got := Removed(command); got != want {
			t.Errorf("Removed(%q) = %v, want %v", command, got, want)
		}
	}
}
