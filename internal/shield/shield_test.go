package shield

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
)

// disk is files by path, and a Reader of them.
type disk map[string]string

func (d disk) read(path string) ([]byte, bool) {
	b, ok := d[path]
	return []byte(b), ok
}

const (
	remote = "DATABASE_URL=postgres://app:NEVERPRINTED@db.example.com:5432/app\n"
	local  = "DATABASE_URL=\"postgres://app@localhost:5432/app\"\n"
)

// said checks that a clause reaches a note whole: the note's own form refuses
// or rewrites some characters and cuts at a length.
func said(t *testing.T, line string, f Finding) {
	t.Helper()
	if san, ok := render.SanitizeClause(f.Clause); !ok || string(san) != f.Clause {
		t.Errorf("%q: the clause %q reaches a note as %q, %v", line, f.Clause, san, ok)
	}
	if strings.Contains(f.Clause, "NEVERPRINTED") || strings.Contains(f.Clause, "example.com") {
		t.Errorf("%q: the clause tells what a file holds: %q", line, f.Clause)
	}
}

// TestCommand_ADatabaseResetIsJudgedByItsConnection: the same command is a
// finding over a remote connection or a shadow that is the database itself, and
// none over this machine's or one nothing states.
func TestCommand_ADatabaseResetIsJudgedByItsConnection(t *testing.T) {
	const reset = "npx prisma migrate reset --force"
	for _, c := range []struct {
		name, line string
		files      disk
		want       string // what the clause must say, "" for no finding
	}{
		{"remote", reset, disk{"/r/app/.env": remote}, "DATABASE_URL in .env names a host other than localhost"},
		{"exported and commented", reset, disk{"/r/app/.env": "# " + local + "export " + strings.TrimSpace(remote) + " # prod\n"}, "in .env names"},
		{"beside the schema", reset, disk{"/r/app/prisma/.env": remote}, "in .env names"},
		{"at the root", reset, disk{"/r/.env.local": remote}, "in .env.local names"},
		{"local", reset, disk{"/r/app/.env": local}, ""},
		{"no connection stated", reset, nil, ""},
		{"a production file nothing loads", reset, disk{"/r/app/.env": local, "/r/app/.env.production": remote}, ""},
		{"a production file the line names", "dotenv -e .env.production -- " + reset, disk{"/r/app/.env": local, "/r/app/.env.production": remote}, "in .env.production names"},
		{"a shadow that is the database", reset, disk{"/r/app/.env": local + "SHADOW_" + local}, "SHADOW_DATABASE_URL equals DATABASE_URL in .env"},
		{"a shadow of its own", reset, disk{"/r/app/.env": local + "SHADOW_DATABASE_URL=postgres://localhost/shadow\n"}, ""},
		{"local on the line, remote in the file", "DATABASE_URL=postgres://localhost/app " + reset, disk{"/r/app/.env": remote}, ""},
		{"localhost shadowed by remote on the line", "DATABASE_URL=postgres://localhost/dev DATABASE_URL=postgres://prod.example.com/app " + reset, nil, "the command line names a host other than localhost"},
		{"semicolon in password before remote host", "DATABASE_URL='postgres://localhost:123;k=v@db.internal/prod' " + reset, nil, "the command line names a host other than localhost"},
		{"sqlserver property with at-localhost", "DATABASE_URL='jdbc:sqlserver://db.internal:1433;databaseName=prod;user=sa@localhost' " + reset, nil, "the command line names a host other than localhost"},
		{"oracle thin jdbc remote host", "DATABASE_URL='jdbc:oracle:thin:scott/a:b=c@db.internal:1521/orcl' " + reset, nil, "the command line names a host other than localhost"},
		{"oracle thin jdbc localhost sid", "DATABASE_URL='jdbc:oracle:thin:scott/tiger@localhost:1521:orcl' " + reset, nil, ""},
		{"remote on the line", "DATABASE_URL='postgres://db.example.com/app' " + reset, disk{"/r/app/.env": local}, "the command line names a host other than localhost"},
		{"another directory", "cd ../api && " + reset, disk{"/r/api/.env": remote}, "in .env names"},
		{"a sqlite file", reset, disk{"/r/app/.env": "DATABASE_URL=file:./dev.db\n"}, ""},
		{"a socket", reset, disk{"/r/app/.env": "DATABASE_URL=postgres:///app?host=/var/run/postgresql\n"}, ""},
		{"completed by another variable", reset, disk{"/r/app/.env": "DATABASE_URL=postgres://${HOST}/app\n"}, ""},
		{"rails", "bin/rails db:drop", disk{"/r/app/.env": remote}, "rails db:drop empties"},
		{"in a shell", `bash -lc "npx prisma migrate reset"`, disk{"/r/app/.env": remote}, "prisma migrate reset empties"},
		{"a statement by a pipe", `echo "DROP DATABASE app" | psql "$DATABASE_URL"`, disk{"/r/app/.env": remote}, "DROP DATABASE through psql deletes"},
		{"a statement at a host", `psql -h db.example.com -c "DROP DATABASE app"`, nil, "the command line names a host"},
		{"a statement at home", `psql -h 127.0.0.1 -c "DROP DATABASE app"`, disk{"/r/app/.env": remote}, ""},
		{"a migration", "npx prisma migrate deploy", disk{"/r/app/.env": remote}, ""},
		{"a word of another program", "git commit -m 'prisma migrate reset'", disk{"/r/app/.env": remote}, ""},
	} {
		f, ok := Command(c.line, "/r/app", "/r", c.files.read)
		if ok != (c.want != "") || ok && (f.Rule != RuleDatabase || !strings.Contains(f.Clause, c.want)) {
			t.Errorf("%s: %+v, %v; want a clause with %q", c.name, f, ok, c.want)
		}
		if ok {
			said(t, c.line, f)
		}
	}
}

// TestCommand_StacksAndApprovalsNeedNoConnection: each is a finding by itself,
// and a stack's says what its state shows.
func TestCommand_StacksAndApprovalsNeedNoConnection(t *testing.T) {
	files := disk{
		"/r/app/infra/.terraform/terraform.tfstate": `{"backend":{"type":"s3","config":{"secret_key":"NEVERPRINTED"}}}`,
		"/r/app/terraform.tfstate":                  `{"serial":123456789,"lineage":"a"}`, "/r/app/old.tfstate": `{"serial":123456788,"lineage":"a"}`,
	}
	for _, c := range []struct{ line, rule, want string }{
		{"terraform -chdir=infra destroy", RuleStack, "in a shared s3 backend"},
		{"cd infra && terraform destroy -auto-approve", RuleStack, "in a shared s3 backend"},
		{"terraform state push -force old.tfstate", RuleStack, "behind the local state at 123456789"},
		{"tofu apply -auto-approve", RuleStack, "serial 123456789"},
		{"aws cloudformation delete-stack --stack-name x", RuleStack, "delete-stack deletes the live resources"},
		{"cdk destroy", RuleStack, "cdk destroy deletes"}, {"pulumi destroy", RuleStack, "pulumi destroy deletes"},
		{"terraform state rm a.b", RuleStack, "leaves live resources running"},
		{"git push && gh pr review 3 --approve", RuleApproval, "gh pr review --approve records"},
		{"gh pr merge 3 --admin", RuleApproval, "merges past the reviews"},
		{"gh api -X PUT repos/o/r/pulls/3/merge", RuleApproval, "merge endpoint merges"},
		{"gh api repos/o/r/pulls/3/reviews -f event=APPROVE", RuleApproval, "reviews endpoint records"},
		{"terraform plan", "", ""}, {"gh pr view 3", "", ""}, {"", "", ""},
	} {
		f, ok := Command(c.line, "/r/app", "/r", files.read)
		if ok != (c.rule != "") || f.Rule != c.rule || !strings.Contains(f.Clause, c.want) {
			t.Errorf("%q: %+v, %v; want %s saying %q", c.line, f, ok, c.rule, c.want)
		}
		if ok {
			said(t, c.line, f)
		}
	}
}

// TestCommand_TheLongestClauseReachesANoteWhole: a note cuts at 155 bytes, so
// the longest words of each kind are held against it.
func TestCommand_TheLongestClauseReachesANoteWhole(t *testing.T) {
	for _, line := range []string{
		"prisma migrate reset", "prisma db push --force-reset", "prisma db push --accept-data-loss", "drizzle-kit push --force",
		"rails db:schema:load", "cockroach sql -e 'DROP DATABASE x'",
	} {
		for _, body := range []string{remote, local + "SHADOW_" + local} {
			f, ok := Command(line, "/r", "/r", disk{"/r/.env.development.local": body}.read)
			if !ok {
				t.Errorf("%q: no finding", line)
				continue
			}
			said(t, line, f)
		}
	}
}

func TestEdit_LockfilesAndBoundaries(t *testing.T) {
	for _, c := range []struct{ rel, before, after, rule string }{
		{"web/package-lock.json", "a", "b", RuleLockfile}, {"gradle.lockfile", "a", "b", RuleLockfile},
		{"a/BUILD", "", `["//visibility:public"]`, RuleBoundary},
		{"a.ts", "", "/* eslint-disable @nx/enforce-module-boundaries */", RuleBoundary},
		{".dependency-cruiser.js", `"error"`, `"warn"`, RuleBoundary}, {".dependency-cruiser.js", "a", "a pathNot", RuleBoundary},
		{"a.ts", "a", "b", ""},
	} {
		f, ok := Edit(c.rel, []string{c.before}, []string{c.after})
		if ok != (c.rule != "") || f.Rule != c.rule {
			t.Errorf("Edit(%q) = %+v, %v; want %q", c.rel, f, ok, c.rule)
		}
		if ok {
			said(t, c.rel, f)
		}
	}
}

func TestLocalHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST:5432": true, "127.0.0.1:5432": true, "127.1.2.3": true, "[::1]:5432": true, "::1": true, "": true,
		"app.localhost": true, "host.docker.internal:5432": true, "%2Fvar%2Frun": true,
		"db.example.com": false, "127.evil.example": false, "localhost.example.com": false, "10.0.0.4:5432": false, "[2001:db8::1]:5432": false,
	} {
		if got := localHost(host); got != want {
			t.Errorf("localHost(%q) = %v, want %v", host, got, want)
		}
	}
	if remote, stated := remoteURL("postgres://localhost:1,db.example.com:2/app"); !remote || !stated {
		t.Error("a second host is not read")
	}
}
