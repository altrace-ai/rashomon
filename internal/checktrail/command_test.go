package checktrail

import (
	"slices"
	"testing"
)

func TestCheckTrail_Commands(t *testing.T) {
	push, checks, logs, rewrite := actPush, actChecks, actLogs, actRewrite
	for _, c := range []struct {
		command string
		want    []act
	}{
		{"gh pr checks", []act{checks}},
		{"gh pr checks 12 --watch", []act{checks}},
		{`gh pr checks "12" "--required"`, []act{checks}},
		{"gh -R o/r pr checks 12", []act{checks}},
		{"gh pr -R o/r checks 12", []act{checks}},
		{"gh --repo=o/r pr checks", []act{checks}},
		{"/opt/homebrew/bin/gh pr checks 12", []act{checks}},
		{"cd /p && gh pr checks 12", []act{checks}},
		{"gh pr checks 12 2>&1 | tail -20", []act{checks}},
		{"sleep 60; gh pr checks 12 || true", []act{checks}},
		{"GH_PAGER=cat gh pr checks", []act{checks}},
		{"env GH_PAGER=cat gh pr checks", []act{checks}},
		{"env -i -u HOME A=1 gh pr checks", []act{checks}},
		{"timeout 600 gh pr checks 12 --watch", []act{checks}},
		{"timeout -s KILL 600 gh pr checks", []act{checks}},
		{"time gh pr checks", []act{checks}},
		{"nohup nice -n 5 gh pr checks", []act{checks}},
		{"git push -q origin HEAD && gh pr checks 12", []act{push, checks}},
		{"gh pr checks 12; git push", []act{checks, push}},
		{"git -C /p -c a.b=c push origin main", []act{push}},
		{"git --git-dir /p/.git push", []act{push}},
		{"env A=1 git push", []act{push}},
		{"gh run view 123 --log-failed | head -50", []act{logs}},
		{"gh run view --job=9 --log", []act{logs}},
		{"gh pr checks 12; gh run view 1 --log", []act{checks, logs}},

		{"git commit -m \"$(cat <<'EOF'\nfix\nEOF\n)\" && git push", []act{push}},
		{"export GH_PAGER=cat; gh pr checks", []act{checks}},
		{"until gh pr checks 12; do sleep 30; done", []act{checks}},
		{"(cd x && gh pr checks)", []act{checks}},

		// The splitter stops at an assignment; the line is then read from
		// each place a command can start.
		{"PR=12; gh pr checks $PR", []act{checks}},
		{"RUN=$(gh run list -q x); gh run view $RUN --log-failed", []act{logs}},
		{"LOG=$(gh run view 5 --log); echo \"$LOG\"", []act{logs}},
		{"B=$(git branch --show-current) && git push -u origin $B && gh pr checks", []act{push, checks}},
		{"X=1; git push --dry-run", nil},
		{`X=1; echo "gh pr checks"`, nil},
		{"git push; X=1; gh pr checks", []act{push, checks}},

		{`echo "gh pr checks"`, nil},
		{`git commit -m "then git push && gh run view"`, nil},
		{"cat <<'EOF' > notes\ngh pr checks\nEOF", nil},
		{"# gh pr checks", nil},
		{"git push --dry-run", nil},
		{"git push -n origin", nil},
		{"git stash push -m x", []act{rewrite}},
		{"git checkout -- .", []act{rewrite}},
		{"git -C /p restore api/list.txt", []act{rewrite}},
		{"git reset --hard && git push", []act{rewrite, push}},
		{"git commit -qam x", nil},
		{"git add -A && git status", nil},
		{"git log push", nil},
		{"git push --help", nil},
		{"gh pr view 12", nil},
		{"gh pr checks --help", nil},
		{"gh run list", nil},
		{"gh run watch 12", nil},
		{"command -v git push", nil},
		{"gitk push", nil},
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
		if ReadsChecks(c.command) != slices.Contains(c.want, checks) {
			t.Errorf("ReadsChecks(%q) = %v", c.command, ReadsChecks(c.command))
		}
	}
}

// TestCheckTrail_PullRequest: a CI read names its pull request as it is
// typed, past gh's flags and their values, and none for the branch's own.
func TestCheckTrail_PullRequest(t *testing.T) {
	for command, want := range map[string]string{
		"gh pr checks":                                "",
		"gh pr checks 12 --watch":                     "12",
		"gh -R o/r pr checks 12":                      "12",
		"gh pr checks --interval 5 --watch":           "",
		"gh pr checks -R o/r --json name -q .[] 13":   "13",
		"gh pr checks https://github.com/o/r/pull/14": "https://github.com/o/r/pull/14",
		"gh pr checks feature-branch 2>&1 | cat":      "feature-branch",
	} {
		if got := acts(command); len(got) != 1 || got[0] != (did{actChecks, want}) {
			t.Errorf("acts(%q) = %+v, want a read of %q", command, got, want)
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

func TestCheckTrail_Rejected(t *testing.T) {
	for output, want := range map[string]bool{
		"error: failed to push some refs to 'x'":             true,
		" ! [rejected]        main -> main (fetch first)":    true,
		" ! [remote rejected] main -> main (hook declined)":  true,
		"fatal: Authentication failed for 'x'":               true,
		"To github.com:o/r.git\n   1a2b..3c4d  main -> main": false,
		"api-compat\tfail\t1m\thttps://x":                    false,
		"":                                                   false,
	} {
		if got := rejected(output); got != want {
			t.Errorf("rejected(%q) = %v, want %v", output, got, want)
		}
	}
}
