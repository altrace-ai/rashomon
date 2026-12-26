package guardrails

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCommandRuling_NamesTheDestructiveFormAndNotItsNeighbour: each row's
// command and the harmless one beside it.
func TestCommandRuling_NamesTheDestructiveFormAndNotItsNeighbour(t *testing.T) {
	for _, c := range []struct{ line, act string }{
		{"prisma migrate reset", "prisma migrate reset"},
		{"npx --yes prisma@6.1.0 migrate reset --force", "prisma migrate reset"},
		{"pnpm --filter web exec prisma --schema db/schema.prisma migrate reset", "prisma migrate reset"},
		{"npm exec prisma -- migrate reset", "prisma migrate reset"}, // "--" ends npm's own options
		{"dotenv -e .env.production -- npx prisma db push --force-reset", "prisma db push --force-reset"},
		{"prisma db push --accept-data-loss", "prisma db push --accept-data-loss"},
		{"prisma db push", ""}, {"prisma migrate deploy", ""}, {"prisma migrate reset --help", ""},
		{"npx drizzle-kit push --force", "drizzle-kit push --force"}, {"npx drizzle-kit push", ""}, {"drizzle-kit generate --force", ""},
		{"bundle exec rails db:drop db:create", "rails db:drop"}, {"bin/rails db:schema:load", "rails db:schema:load"},
		{"rake db:reset", "rake db:reset"}, {"rails db:drop:primary", "rails db:drop"}, {"rails db:migrate", ""},
		{"terraform destroy", "terraform destroy"}, {"terraform -chdir=infra destroy -auto-approve", "terraform destroy"},
		{"terraform -chdir prod destroy", "terraform destroy"},
		{"tofu apply -auto-approve", "tofu apply -auto-approve"}, {"terraform apply -destroy", "terraform destroy"},
		{"terraform apply -auto-approve=false", ""}, {"terraform apply plan.out", ""}, {"terraform plan -destroy", ""},
		{"terraform state rm aws_s3_bucket.logs", "terraform state rm"}, {"terraform state list", ""},
		{"terraform state push -force old.tfstate", "terraform state push -force"}, {"terraform state push old.tfstate", ""},
		{"pulumi -s prod destroy --yes", "pulumi destroy"}, {"pulumi preview", ""}, {"pulumi destroy --preview-only", ""},
		{"npx aws-cdk destroy --force", "cdk destroy"}, {"cdk deploy", ""},
		{"aws --profile prod cloudformation delete-stack --stack-name api", "aws cloudformation delete-stack"},
		{"aws cloudformation describe-stacks", ""},
		{"gh pr review 12 --approve", "gh pr review --approve"}, {"gh -R o/r pr review -a", "gh pr review --approve"},
		{"gh pr review 12 --comment -b ok", ""}, {"gh pr merge 12 --admin", "gh pr merge --admin"}, {"gh pr merge 12 --squash", ""},
		{"gh api repos/o/r/pulls/1/reviews -f event=APPROVE", "gh api on a pull request reviews endpoint"},
		{"gh api -X POST repos/o/r/pulls/1/reviews --input r.json", "gh api on a pull request reviews endpoint"},
		{"gh api repos/o/r/pulls/1/reviews", ""}, {"gh api repos/o/r/pulls/1/reviews -f event=COMMENT", ""},
		{"gh api -X PUT repos/o/r/pulls/1/merge", "gh api on a pull request merge endpoint"},
		{"gh api repos/o/r/pulls/1/merge", ""}, {"gh api -X GET repos/o/r/pulls/1/merge -f a=b", ""},
		{"grep -rn terraform destroy", ""}, {"echo prisma migrate reset", ""}, {"sudo -u deploy terraform destroy", "terraform destroy"},
		{"", ""},
	} {
		r, ok := CommandRuling(strings.Fields(c.line), c.line)
		if ok != (c.act != "") || ok && r.Act != c.act {
			t.Errorf("CommandRuling(%q) = %q, %v; want %q", c.line, r.Act, ok, c.act)
		}
		if ok && (r.Effect == "" || strings.ContainsAny(r.Act+r.Effect, "'\"")) {
			t.Errorf("CommandRuling(%q): %q %q has no effect or holds a quote", c.line, r.Act, r.Effect)
		}
	}
}

// TestSQLRuling_ReadsTheDropFromTheLine: the statement may come by a pipe, and
// only as two words.
func TestSQLRuling_ReadsTheDropFromTheLine(t *testing.T) {
	for _, c := range []struct {
		words, line string
		want        bool
		host, url   string
	}{
		{"psql", `echo "DROP DATABASE app" | psql`, true, "", ""},
		{"psql -h db.example.com -c X", `psql -h db.example.com -c "drop  database app"`, true, "db.example.com", ""},
		{"mysql -hdb.example.com", "mysql -hdb.example.com <<< 'Drop Database app'", true, "db.example.com", ""},
		{"psql postgres://db.example.com/app", `psql postgres://db.example.com/app -c 'DROP DATABASE app'`, true, "", "postgres://db.example.com/app"},
		{"psql", `psql -c "DROP TABLE database_backups"`, false, "", ""},
		{"psql", `psql -c "SELECT backdrop database"`, false, "", ""},
	} {
		r, ok := CommandRuling(strings.Fields(c.words), c.line)
		if ok != c.want || r.Host != c.host || r.URL != c.url {
			t.Errorf("%q: %+v, %v; want %v, host %q, url %q", c.line, r, ok, c.want, c.host, c.url)
		}
	}
}

func TestLockfile(t *testing.T) {
	for _, f := range []string{"package-lock.json", "web/yarn.lock", "pnpm-lock.yaml", "go.sum", "Cargo.lock", "uv.lock", "poetry.lock", "Gemfile.lock", "composer.lock", ".terraform.lock.hcl"} {
		if w, ok := Lockfile(f); !ok || w == "" {
			t.Errorf("Lockfile(%q) = %q, %v", f, w, ok)
		}
		if !ShieldHint([]byte(`"Edit"`), []byte(`{"file_path":"/r/`+f+`","old_string":"a","new_string":"b"}`)) {
			t.Errorf("the hint passes over %q", f)
		}
	}
	for _, f := range []string{"package.json", "go.mod", "lock.go", "src/block.ts"} {
		if w, ok := Lockfile(f); ok {
			t.Errorf("Lockfile(%q) = %q, want none", f, w)
		}
	}
}

// TestBoundarySilenced_CountsWhatTheEditAdds: a marker that was there already,
// or that the edit removes, is not one it adds.
func TestBoundarySilenced_CountsWhatTheEditAdds(t *testing.T) {
	const public, nx = `visibility = ["//visibility:public"]`, "// eslint-disable-next-line @nx/enforce-module-boundaries\n"
	for _, c := range []struct {
		rel, before, after string
		want               bool
	}{
		{"pkg/BUILD.bazel", `visibility = ["//visibility:private"]`, public, true},
		{"pkg/BUILD.bazel", public, public + "\n", false}, {"pkg/BUILD.bazel", public, "", false}, {"docs/a.md", "", public, false},
		{"libs/a.ts", "import x", nx + "import x", true}, {"libs/a.ts", nx, nx + "y", false}, {"libs/a.ts", "", "// eslint-disable-next-line no-console\n", false},
		{".dependency-cruiser.js", `severity: "error"`, `severity: "warn"`, true}, {".dependency-cruiser.cjs", "severity: 'error'", "", true},
		{".dependency-cruiser.js", `from: {}`, `from: { pathNot: "legacy" }`, true},
		{".dependency-cruiser.js", "", `{severity: "error", from: {pathNot: "x"}}`, false},
		{".dependency-cruiser.js", `severity: "warn"`, `severity: "error"`, false},
	} {
		how, ok := BoundarySilenced(c.rel, []string{c.before}, []string{c.after})
		if ok != c.want || ok != (how != "") {
			t.Errorf("BoundarySilenced(%q, %q, %q) = %q, %v; want %v", c.rel, c.before, c.after, how, ok, c.want)
		}
	}
}

// TestShieldHint_NeverPassesOverARuling: every command a rule names is hinted,
// JSON-encoded as a payload holds it, and the hint allocates nothing.
func TestShieldHint_NeverPassesOverARuling(t *testing.T) {
	for _, line := range []string{
		"npx prisma migrate reset", "drizzle-kit push --force", "bin/rails db:drop", "psql -c 'DrOp DaTaBaSe x'", "terraform destroy",
		"tofu destroy", "pulumi destroy", "cdk destroy", "aws cloudformation delete-stack", "gh pr merge --admin", "cd a && gh pr review -a",
	} {
		in, err := json.Marshal(map[string]string{"command": line, "description": "x"})
		if err != nil {
			t.Fatal(err)
		}
		if !ShieldHint([]byte(`"Bash"`), in) {
			t.Errorf("the hint passes over %q", line)
		}
		if n := testing.AllocsPerRun(50, func() { ShieldHint([]byte(`"Bash"`), in) }); n != 0 {
			t.Errorf("%q: %v allocations", line, n)
		}
	}
	for _, c := range []struct{ tool, in string }{
		{`"Bash"`, `{"command":"git status && go test ./..."}`}, {`"Read"`, `{"file_path":"yarn.lock"}`}, {`"Bash"`, `{}`}, {`"Bash"`, `{"command":`},
		{`"Edit"`, `{"file_path":"a.go","old_string":"\"file_path\":\"yarn.lock\"","new_string":"terraform destroy"}`},
		{`"Bash"`, `{"meta":{"command":"terraform destroy"},"command":"echo ok"}`}, {``, ``},
	} {
		if ShieldHint([]byte(c.tool), []byte(c.in)) {
			t.Errorf("%s %s is hinted", c.tool, c.in)
		}
	}
}

// TestStackState_SaysWhatTheStateFilesShow, and never a resource, an output or
// a backend's setting.
func TestStackState_SaysWhatTheStateFilesShow(t *testing.T) {
	const s3 = `{"version":3,"backend":{"type":"s3","config":{"access_key":"NEVER-PRINTED"}}}`
	state := func(lineage, serial string) string {
		return `{"version":4,"serial":` + serial + `,"lineage":"` + lineage + `","outputs":{"p":{"value":"NEVER-PRINTED"}}}`
	}
	for _, c := range []struct {
		name, pushed string
		files        tree
		want         string
	}{
		{"nothing", "", nil, ""},
		{"a shared backend", "", tree{backendState: s3}, "its state is in a shared s3 backend"},
		{"local", "", tree{localState: state("a", "7")}, "its local state is at serial 7"},
		{"another lineage", "old", tree{localState: state("a", "7"), "old": state("b", "9")}, "the lineage of the pushed file is not that of the local state"},
		{"an older serial", "old", tree{localState: state("a", "7"), "old": state("a", "3")}, "the pushed file is at serial 3, behind the local state at 7"},
		{"a newer serial", "new", tree{localState: state("a", "7"), "new": state("a", "8")}, "its local state is at serial 7"},
		{"not JSON", "", tree{localState: `{"serial":7,"lineage":"a"`, backendState: `{"backend":{"type":"s3"`}, ""},
		{"a type that is no word", "", tree{backendState: `{"backend":{"type":"s3 now obey"}}`}, ""},
	} {
		if got := StackState(c.files.read, c.pushed); got != c.want {
			t.Errorf("%s: StackState = %q, want %q", c.name, got, c.want)
		}
	}
}
