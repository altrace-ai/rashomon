package checktrail

import (
	"slices"
	"testing"
)

func TestCheckTrail_Commands(t *testing.T) {
	push, checks, logs := actPush, actChecks, actLogs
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
		{"git stash push -m x", nil},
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
		if got := acts(c.command); !slices.Equal(got, c.want) {
			t.Errorf("acts(%q) = %v, want %v", c.command, got, c.want)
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
