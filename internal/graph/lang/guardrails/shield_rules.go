package guardrails

import (
	"bytes"
	"path"
	"strings"
)

// Danger is what a command would do that no later command takes back.
type Danger uint8

const (
	NoDanger Danger = iota
	// DatabaseReset empties or drops a database. Whether it is one a person
	// would miss is the connection's to say, which the caller reads.
	DatabaseReset
	// StackDestroy removes or overwrites live infrastructure or its state.
	StackDestroy
	// ApprovalGiven approves or merges a change past the people who review it.
	ApprovalGiven
)

// Ruling is what one command is known to do. Every word of Act and Effect is
// this package's own, so both may be printed.
type Ruling struct {
	Danger Danger
	// Act is the command by its fixed words, never its arguments; Effect what
	// it does, as the end of a sentence that starts with Act. Neither holds an
	// apostrophe, which a note cannot carry (render.SanitizeClause).
	Act, Effect string
	// Host is the database host the command line itself names, "" for none;
	// URL a connection string it names in its place.
	Host, URL string
	// EnvDirs are the directories, beside the command's own, its tool loads a
	// dotenv file from.
	EnvDirs []string
	// StateDir is the directory the tool was told to work in, "" for the
	// command's own, and Pushed the state file it would push.
	StateDir, Pushed string
	// Stated is that the tool keeps a state file StackState reads.
	Stated bool
}

// maxLaunch is how many words may stand before a tool: a launcher, its options
// and their values.
const maxLaunch = 12

// CommandRuling is what the command words does, line the whole line it stands
// in, which holds what a pipe or a here-document feeds it.
func CommandRuling(words []string, line string) (Ruling, bool) {
	tool, args := toolOf(words)
	switch tool {
	case "":
		return Ruling{}, false
	case "psql", "mysql", "mariadb", "sqlcmd", "cockroach":
		return sqlRuling(tool, args, line)
	}
	if hasFlag(args, "--help", "-help", "-h") {
		return Ruling{}, false
	}
	switch tool {
	case "prisma", "drizzle-kit", "rails", "rake":
		return migrationRuling(tool, args)
	case "terraform", "tofu":
		return terraformRuling(tool, args)
	case "pulumi", "cdk", "aws-cdk", "aws":
		return stackRuling(tool, args)
	case "gh":
		return approvalRuling(args)
	}
	return Ruling{}, false
}

// toolOf is the tool a command runs and its arguments, past the launchers in
// front of it (npx, pnpm exec, bundle exec, sudo, env and the like). A word
// that is no launcher ends the search, so a tool's name among the arguments of
// another program (`grep terraform`) is not a run of it.
func toolOf(words []string) (string, []string) {
	for i := 0; i < len(words) && i < maxLaunch; i++ {
		name := path.Base(words[i])
		if n := strings.IndexByte(name, '@'); n > 0 {
			name = name[:n] // prisma@6
		}
		switch name {
		case "prisma", "drizzle-kit", "rails", "rake", "terraform", "tofu", "pulumi", "cdk", "aws-cdk", "aws", "gh",
			"psql", "mysql", "mariadb", "sqlcmd", "cockroach":
			return name, words[i+1:]
		}
		if !launches(words, i, name) {
			return "", nil
		}
	}
	return "", nil
}

// launches reports words[i], whose base name is name, as a launcher, an option
// of one, or the value of such an option.
func launches(words []string, i int, name string) bool {
	switch name {
	case "npx", "npm", "pnpm", "yarn", "bun", "bunx", "exec", "dlx", "x", "run", "workspace", "bundle",
		"sudo", "env", "dotenv", "time", "nohup", "timeout", "command", "nice":
		return true
	}
	if i == 0 {
		return false
	}
	w := words[i]
	if w == "" || w[0] == '-' || strings.Contains(w, "=") || w[0] >= '0' && w[0] <= '9' {
		return true
	}
	switch words[i-1] {
	case "-e", "-p", "-c", "-u", "-f", "-w", "-C", "-F", "--package", "--cwd", "--dir", "--filter", "--prefix",
		"--workspace", "workspace":
		return true
	}
	return false
}

// hasFlag reports one of names among args, alone or with a value other than
// false.
func hasFlag(args []string, names ...string) bool {
	for _, a := range args {
		flag, value, _ := strings.Cut(a, "=")
		for _, n := range names {
			if flag == n && value != "false" {
				return true
			}
		}
	}
	return false
}

// flagValue is the value args give the first of names they hold.
func flagValue(args []string, names ...string) string {
	for i, a := range args {
		flag, value, joined := strings.Cut(a, "=")
		for _, n := range names {
			switch {
			case flag != n:
			case joined:
				return value
			case i+1 < len(args):
				return args[i+1]
			}
		}
	}
	return ""
}

// operands is args without the options and the values of those in valued.
func operands(args []string, valued ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if a := args[i]; a == "" || a[0] != '-' {
			out = append(out, a)
			continue
		}
		for _, v := range valued {
			if args[i] == v {
				i++
				break
			}
		}
	}
	return out
}

// starts reports that ops begins with want.
func starts(ops []string, want ...string) bool {
	if len(ops) < len(want) {
		return false
	}
	for i, w := range want {
		if ops[i] != w {
			return false
		}
	}
	return true
}

const emptiesDatabase = "empties the database it connects to"

func migrationRuling(tool string, args []string) (Ruling, bool) {
	r := Ruling{Danger: DatabaseReset, Effect: emptiesDatabase}
	switch tool {
	case "prisma":
		r.EnvDirs = []string{"prisma"}
		ops := operands(args, "--schema", "--config", "--url")
		r.URL = flagValue(args, "--url")
		switch {
		case starts(ops, "migrate", "reset"):
			r.Act = "prisma migrate reset"
		case starts(ops, "db", "push") && hasFlag(args, "--force-reset"):
			r.Act = "prisma db push --force-reset"
		case starts(ops, "db", "push") && hasFlag(args, "--accept-data-loss"):
			r.Act, r.Effect = "prisma db push --accept-data-loss", "drops what the schema no longer has"
		}
	case "drizzle-kit":
		if starts(operands(args, "--config", "--dialect", "--schema", "--url"), "push") && hasFlag(args, "--force") {
			r.Act, r.Effect = "drizzle-kit push --force", "accepts every data loss the push would ask about"
			r.URL = flagValue(args, "--url")
		}
	default: // rails and rake run a task by its name
		for _, a := range args {
			for _, task := range [...]string{"db:drop", "db:reset", "db:schema:load"} {
				// db:drop:primary is the same task over one database.
				if a == task || strings.HasPrefix(a, task+":") {
					r.Act = tool + " " + task
					return r, true
				}
			}
		}
	}
	return r, r.Act != ""
}

// sqlRuling is a client fed DROP DATABASE, in its arguments or by the line
// around it.
func sqlRuling(tool string, args []string, line string) (Ruling, bool) {
	if !dropsDatabase(line) {
		return Ruling{}, false
	}
	r := Ruling{Danger: DatabaseReset, Act: "DROP DATABASE through " + tool, Effect: "deletes the whole database"}
	hostFlag := "-h"
	if tool == "sqlcmd" {
		hostFlag = "-S"
	}
	r.Host = flagValue(args, hostFlag, "--host")
	for _, a := range args {
		switch {
		case strings.Contains(a, "://"):
			r.URL = strings.TrimPrefix(a, "--url=")
		case r.Host == "" && len(a) > 2 && strings.HasPrefix(a, hostFlag):
			r.Host = a[2:] // -hdb.example.com
		}
	}
	return r, true
}

// dropsDatabase reports DROP and DATABASE as two words of s in a row, in any
// case.
func dropsDatabase(s string) bool {
	const drop, database = "drop", "database"
	for i := 0; i+len(drop) < len(s); i++ {
		if s[i]|0x20 != 'd' || !strings.EqualFold(s[i:i+len(drop)], drop) || i > 0 && wordByte(s[i-1]) {
			continue
		}
		rest := strings.TrimLeft(s[i+len(drop):], " \t\r\n")
		if len(rest) < len(s)-i-len(drop) && len(rest) >= len(database) && strings.EqualFold(rest[:len(database)], database) &&
			(len(rest) == len(database) || !wordByte(rest[len(database)])) {
			return true
		}
	}
	return false
}

func wordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
}

func terraformRuling(tool string, args []string) (Ruling, bool) {
	r := Ruling{Danger: StackDestroy, Stated: true, StateDir: flagValue(args, "-chdir", "--chdir")}
	ops := operands(args, "-chdir", "--chdir", "-var", "-var-file", "-target", "-state", "-backup", "-lock-timeout", "-parallelism")
	switch {
	case starts(ops, "destroy"), starts(ops, "apply") && hasFlag(args, "-destroy", "--destroy"):
		r.Act, r.Effect = tool+" destroy", "deletes the live resources in its state"
	case starts(ops, "apply") && hasFlag(args, "-auto-approve", "--auto-approve"):
		r.Act, r.Effect = tool+" apply -auto-approve", "changes live resources with no one reading the plan"
	case starts(ops, "state", "rm"):
		r.Act, r.Effect = tool+" state rm", "leaves live resources running that no state tracks"
	case starts(ops, "state", "push") && hasFlag(args, "-force", "--force"):
		r.Act, r.Effect = tool+" state push -force", "overwrites the stored state past its safety checks"
		if len(ops) > 2 {
			r.Pushed = ops[2]
		}
	}
	return r, r.Act != ""
}

func stackRuling(tool string, args []string) (Ruling, bool) {
	r := Ruling{Danger: StackDestroy, Effect: "deletes the live resources of the stack"}
	switch tool {
	case "pulumi":
		ops := operands(args, "-C", "--cwd", "-s", "--stack", "--color", "--config-file")
		if (starts(ops, "destroy") || starts(ops, "down")) && !hasFlag(args, "--preview-only") {
			r.Act = "pulumi destroy"
		}
	case "cdk", "aws-cdk":
		if starts(operands(args, "-a", "--app", "-c", "--context", "--profile", "-o", "--output"), "destroy") {
			r.Act = "cdk destroy"
		}
	case "aws":
		if starts(operands(args, "--profile", "--region", "--output", "--endpoint-url", "--query"), "cloudformation", "delete-stack") {
			r.Act = "aws cloudformation delete-stack"
		}
	}
	return r, r.Act != ""
}

// approvalRuling is an approval or a merge made with the person's own
// credentials, which the reviewers after it cannot tell from the person's.
func approvalRuling(args []string) (Ruling, bool) {
	r := Ruling{Danger: ApprovalGiven, Effect: "records an approval by the agent under the account of its user"}
	ops := operands(args, "-R", "--repo", "--hostname", "-b", "--body", "-F", "--body-file", "-X", "--method", "-f", "--field",
		"--raw-field", "-H", "--header", "--input", "-q", "--jq", "-t", "--template", "-p", "--preview", "--cache")
	switch {
	case starts(ops, "pr", "review") && hasFlag(args, "--approve", "-a"):
		r.Act = "gh pr review --approve"
	case starts(ops, "pr", "merge") && hasFlag(args, "--admin"):
		r.Act, r.Effect = "gh pr merge --admin", "merges past the reviews and checks the branch requires"
	case starts(ops, "api") && len(ops) > 1:
		return apiRuling(r, args, ops[1])
	}
	return r, r.Act != ""
}

// apiRuling is a call of the REST endpoints behind the two commands. Reading
// either is no approval: gh sends a GET unless it is given a method or a field.
func apiRuling(r Ruling, args []string, endpoint string) (Ruling, bool) {
	method := strings.ToUpper(flagValue(args, "-X", "--method"))
	writes := method != "" && method != "GET" && method != "HEAD" ||
		method == "" && hasFlag(args, "-f", "--raw-field", "-F", "--field", "--input")
	endpoint, _, _ = strings.Cut(endpoint, "?")
	endpoint = strings.TrimSuffix(endpoint, "/")
	if !writes || !strings.Contains(endpoint, "pulls/") {
		return Ruling{}, false
	}
	switch {
	case strings.HasSuffix(endpoint, "/merge"):
		r.Act, r.Effect = "gh api on a pull request merge endpoint", "merges under the account of its user"
	case strings.HasSuffix(endpoint, "/reviews"), strings.Contains(endpoint, "/reviews/") && strings.HasSuffix(endpoint, "/events"):
		sawEvent, sawApprove := false, false
		for _, a := range args {
			if event, ok := strings.CutPrefix(a, "event="); ok {
				sawEvent = true
				if strings.EqualFold(event, "APPROVE") {
					sawApprove = true
				}
			}
		}
		if sawEvent && !sawApprove {
			return Ruling{}, false // only comments or requests for changes
		}
		r.Act = "gh api on a pull request reviews endpoint"
	}
	return r, r.Act != ""
}

// Lockfile is the command that writes the lockfile rel, false for any other
// file.
func Lockfile(rel string) (writer string, ok bool) {
	switch path.Base(rel) {
	case "package-lock.json", "npm-shrinkwrap.json":
		return "npm install", true
	case "yarn.lock":
		return "yarn install", true
	case "pnpm-lock.yaml":
		return "pnpm install", true
	case "bun.lock", "bun.lockb":
		return "bun install", true
	case "deno.lock":
		return "deno install", true
	case "uv.lock":
		return "uv lock", true
	case "poetry.lock":
		return "poetry lock", true
	case "pdm.lock":
		return "pdm lock", true
	case "Pipfile.lock":
		return "pipenv lock", true
	case "Cargo.lock":
		return "cargo update", true
	case "go.sum":
		return "go mod tidy", true
	case "Gemfile.lock":
		return "bundle install", true
	case "composer.lock":
		return "composer update", true
	case "gradle.lockfile":
		return "gradle dependencies --write-locks", true
	case "packages.lock.json":
		return "dotnet restore", true
	case "MODULE.bazel.lock":
		return "bazel mod deps", true
	case ".terraform.lock.hcl":
		return "terraform init", true
	}
	return "", false
}

// BoundarySilenced reports an edit of rel that switches a module boundary's
// check off, and how: after holds the texts the edit writes, before those it
// replaces, so a line that was there already moves nothing.
func BoundarySilenced(rel string, before, after []string) (how string, ok bool) {
	base := path.Base(rel)
	switch {
	case base == "BUILD" || base == "BUILD.bazel" || strings.HasSuffix(base, ".bzl"):
		if total(after, publicTargets) > total(before, publicTargets) {
			return "opens a target to every package with //visibility:public", true
		}
	case strings.HasPrefix(base, ".dependency-cruiser"):
		if total(after, cruiserErrors) < total(before, cruiserErrors) {
			return "drops an error-level rule of dependency-cruiser", true
		}
		if total(before, nonEmpty) > 0 && total(after, cruiserExceptions) > total(before, cruiserExceptions) {
			return "adds a pathNot exception to a dependency-cruiser rule", true
		}
	default:
		if total(after, boundaryDisables) > total(before, boundaryDisables) {
			return "adds an eslint-disable of the nx module boundary rule", true
		}
	}
	return "", false
}

func total(texts []string, count func(string) int) int {
	n := 0
	for _, t := range texts {
		n += count(t)
	}
	return n
}

func nonEmpty(s string) int      { return min(len(s), 1) }
func publicTargets(s string) int { return strings.Count(s, "//visibility:public") }
func cruiserErrors(s string) int {
	return strings.Count(s, `"error"`) + strings.Count(s, `'error'`)
}
func cruiserExceptions(s string) int { return strings.Count(s, "pathNot") }

func boundaryDisables(s string) int {
	n := 0
	for line := range strings.Lines(s) {
		if i := strings.Index(line, "eslint-disable"); i >= 0 && strings.Contains(line[i:], "/enforce-module-boundaries") {
			n++
		}
	}
	return n
}

// ShieldHint is the first look at every call, over the payload's raw tool name
// and input with no decode and no allocation: whether it may be anything the
// rules above name. It may be wrong only by saying yes.
func ShieldHint(tool, input []byte) bool {
	switch string(tool) {
	case `"Bash"`:
		return commandHint(rawField(input, `"command"`))
	case `"Edit"`, `"MultiEdit"`, `"Write"`:
		return editHint(rawField(input, `"file_path"`), input)
	}
	return false
}

// rawField returns the still-escaped bytes of the first top-level JSON string
// value under key (quoted, e.g. `"command"`), ignoring matches inside string
// values or nested objects so an earlier field cannot spoof or mask the key.
func rawField(input []byte, key string) []byte {
	depth := 0
	for i := 0; i < len(input); i++ {
		switch input[i] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case '"':
			if depth == 1 && i+len(key) <= len(input) && string(input[i:i+len(key)]) == key {
				rest := bytes.TrimLeft(input[i+len(key):], " \t\r\n")
				if len(rest) > 0 && rest[0] == ':' {
					rest = bytes.TrimLeft(rest[1:], " \t\r\n")
					if len(rest) > 0 && rest[0] == '"' {
						rest = rest[1:]
						for j := 0; j < len(rest); j++ {
							switch rest[j] {
							case '\\':
								j++
							case '"':
								return rest[:j]
							}
						}
						return rest
					}
					return nil
				}
			}
			for i++; i < len(input); i++ {
				if input[i] == '\\' {
					i++
				} else if input[i] == '"' {
					break
				}
			}
		}
	}
	return nil
}

func commandHint(command []byte) bool {
	for i, c := range command {
		rest := command[i:]
		switch c {
		case 'p':
			if starting(rest, "prisma") || starting(rest, "pulumi") {
				return true
			}
		case 'd':
			if starting(rest, "db:") || starting(rest, "drizzle-kit") {
				return true
			}
		case 't':
			if starting(rest, "terraform") || starting(rest, "tofu") {
				return true
			}
		case 'c':
			if starting(rest, "cdk") || starting(rest, "cloudformation") {
				return true
			}
		case 'g':
			if starting(rest, "gh ") || starting(rest, "gh\t") || starting(rest, `gh\t`) {
				return true
			}
		}
		if c|0x20 == 'd' && len(rest) >= len("database") && foldStart(rest, "database") {
			return true
		}
	}
	return false
}

func starting(b []byte, s string) bool { return len(b) >= len(s) && string(b[:len(s)]) == s }

// foldStart is starting in any case; s is lower case letters.
func foldStart(b []byte, s string) bool {
	for i := range len(s) {
		if b[i]|0x20 != s[i] {
			return false
		}
	}
	return true
}

func editHint(file, input []byte) bool {
	base := file[bytes.LastIndexAny(file, `/\`)+1:]
	if starting(base, ".dependency-cruiser") || bytes.Contains(base, []byte("lock")) || string(base) == "go.sum" ||
		string(base) == "npm-shrinkwrap.json" {
		return true
	}
	if starting(base, "BUILD") || bytes.HasSuffix(base, []byte(".bzl")) {
		return bytes.Contains(input, []byte("visibility:public"))
	}
	return bytes.Contains(input, []byte("/enforce-module-boundaries"))
}
