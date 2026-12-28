package episode

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

func TestCommandSig(t *testing.T) {
	for cmd, want := range map[string][2]string{
		"pytest tests/test_api.py":           {"pytest", ""},
		"python -m pytest -q tests/":         {"python", "pytest"},
		"cd web && npx jest src/a.test.ts":   {"npx", "jest"},
		"npm run build":                      {"npm", "run build"},
		"FOO=1 CI=true go test ./...":        {"go", "test"},
		"timeout 30 cargo test --release":    {"cargo", "test"},
		"terraform plan -out=plan.bin":       {"terraform", "plan"},
		"/usr/local/bin/bazel build //app:x": {"bazel", "build"},
		"export X=1; make check | tail -20":  {"make", "check"},
		"sudo -E env PATH=/x mvn -q verify":  {"mvn", "verify"},
		`bash -c "echo hi"`:                  {"bash", ""},
		"tool one two three":                 {"tool", "one two"},
		"sudo -u deploy make install":        {"make", "install"},
		"timeout 30 ssh host make":           {"ssh", "host make"},
		"timeout -s KILL 2m tool run":        {"tool", "run"},
		"sudo --user deploy make install":    {"make", "install"},
		"(cd web && npm test)":               {"npm", "test"},
		"( make check )":                     {"make", "check"},
		"for f in *.py; do pytest $f; done":  {"pytest", ""},
		"if make check; then echo ok; fi":    {"make", "check"},
		"":                                   {"", ""},
		// A flag after a verb word ends the verb: its value is no verb.
		"go test -run TestFoo ./pkg/a":    {"go", "test"},
		"cargo test --package core_lib":   {"cargo", "test"},
		"docker run --rm -it ubuntu bash": {"docker", "run"},
		// A number after a flag in front of the verb is the flag's value.
		"make -j 8 test": {"make", "test"},
		// Known imperfect: a leading flag's word value reads as a verb word.
		"kubectl -n prod get pods": {"kubectl", "prod get"},
		"pytest -k login tests/":   {"pytest", "login"},
	} {
		p, v := commandSig(cmd)
		if p != want[0] || v != want[1] {
			t.Errorf("commandSig(%q) = %q, %q; want %q, %q", cmd, p, v, want[0], want[1])
		}
	}
}

func TestIsNumber(t *testing.T) {
	for w, want := range map[string]bool{
		"30": true, "1.5": true, "10s": true, "2m": true,
		"ssh": false, "s": false, ".": false, "host": false, "10sm": false, "": false,
	} {
		if got := isNumber(w); got != want {
			t.Errorf("isNumber(%q) = %v, want %v", w, got, want)
		}
	}
}

func TestScopeOf(t *testing.T) {
	for _, c := range []struct {
		paths []string
		want  Scope
	}{
		{nil, Scope{}},
		{[]string{"a.go"}, Scope{Ext: ".go"}},
		{[]string{"src/api/client.ts", "src/api/client.test.ts"}, Scope{Dir: "src/api", Ext: ".ts"}},
		{[]string{"a/b/c/d/e/f.py"}, Scope{Dir: "a/b/c", Ext: ".py"}},
		{[]string{"a/b/c/d/f.py"}, Scope{Dir: "a/b/c", Ext: ".py"}},
		{[]string{"src/x.ts", "lib/y.ts"}, Scope{Ext: ".ts"}},
		{[]string{"tests"}, Scope{Dir: "tests"}},
	} {
		if got := scopeOf(c.paths); got != c.want {
			t.Errorf("scopeOf(%q) = %+v, want %+v", c.paths, got, c.want)
		}
	}
}

// TestPathWords: words with a path's shape that name no file are passed over
// (a URL, an address, a redirection's target, a here-document's body), and a
// cd moves the directory the later words are read in.
func TestPathWords(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		want []cmdPath
	}{
		{"curl -s https://api.example.com/v1/users", nil},
		{"npm install @types/node", nil},
		{"ssh deploy@build.example.com uptime", nil},
		{"make test > out/build.log", nil},
		{"make test >out/build.log", nil},
		{"make test 2> out/err.log", nil},
		{"sort < in/data.txt", nil},
		{"python3 - <<'EOF'\nimport os.path\nprint(cfg.value)\nEOF\nls src/a.py", nil},
		{"cat <<< note.txt", nil},
		{"pytest tests/a.py", []cmdPath{{"tests/a.py", "/w"}}},
		{"cd web && npx jest src/a.test.ts", []cmdPath{{"src/a.test.ts", "/w/web"}}},
		{"pushd web && npx jest src/a.test.ts", []cmdPath{{"src/a.test.ts", "/w/web"}}},
		{"cd /w/api; go test ./x/...", []cmdPath{{"./x", "/w/api"}}},
		{"cd -P web/app && ls a/b", []cmdPath{{"a/b", "/w/web/app"}}},
		{"cd ~ && ls src/a.py", nil},
		{"ls a/b; cd $DIR && ls src/a.py", []cmdPath{{"a/b", "/w"}}},
		// Known gap: a cd inside parentheses moves the directory for the
		// segments after them, though the subshell ended.
		{"(cd web && npm test) && pytest tests/a.py", []cmdPath{{"tests/a.py", "/w/web"}}},
		// Known gap: a word holding @ is passed over even when it is a path
		// (a package scope below node_modules, an image at 2x).
		{"cat node_modules/@types/node/index.d.ts", nil},
		{"cat Assets/icon@2x.png", nil},
	} {
		if got := pathWords(c.cmd, "/w"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("pathWords(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}

// TestCommandPaths: a command word is a path when it is anchored or the
// session names its first directory (or, for a bare file name, the file)
// elsewhere; a relative path is read where the step ran and where a cd
// before it went.
func TestCommandPaths(t *testing.T) {
	type step struct {
		cwd  string
		read string // a read of this path, or
		cmd  string // this command
	}
	for _, c := range []struct {
		steps []step
		want  []string // the paths of the last act
	}{
		{[]step{{cmd: "git push origin feature/login-fix"}}, nil},
		{[]step{{cmd: "git diff origin/main"}}, nil},
		{[]step{{cmd: "java -cp build com.example.Main"}}, nil},
		{[]step{{read: "/w/config.yaml"}, {cmd: "sed -i s/foo/bar/ config.yaml"}}, []string{"config.yaml"}},
		{[]step{{read: "/w/a/config.yaml"}, {cmd: "cat config.yaml"}}, nil},
		{[]step{{read: "/w/tests/a.py"}, {cmd: "pytest tests/b.py"}}, []string{"tests/b.py"}},
		{[]step{{cmd: "pytest ./tests/a.py"}}, []string{"tests/a.py"}},
		{[]step{{cmd: "pytest ./tests/a.py"}, {cmd: "pytest tests/b.py"}}, []string{"tests/b.py"}},
		{[]step{{read: "/w/web/src/a.ts"}, {cmd: "cd web && npx jest src/a.test.ts"}}, []string{"web/src/a.test.ts"}},
		{[]step{{read: "/w/web/src/a.ts"}, {cwd: "/w/web", cmd: "npx jest src/a.test.ts"}}, []string{"web/src/a.test.ts"}},
		{[]step{{cwd: "/w/web", read: "src/a.ts"}}, []string{"web/src/a.ts"}},
		{[]step{{read: "/w/src/a.ts"}, {cmd: "cd /elsewhere && ls src/a.ts"}}, nil},
		{[]step{{cmd: "make test 2>&1 | tee build.log"}}, nil},
		{[]step{{read: "/w"}, {cmd: "ls ./"}}, nil}, // the root itself is no scope
		// Known gap: a file the session names is a path wherever it is
		// written, the output file of a tee included.
		{[]step{{read: "/w/build.log"}, {cmd: "make test 2>&1 | tee build.log"}}, []string{"build.log"}},
		// Known gap: the same holds for a cd inside parentheses, whose
		// directory still applies after them: tests/a.py is read under web.
		{[]step{{read: "/w/web/tests/a.py"}, {cmd: "(cd web && npm test) && pytest tests/a.py"}}, []string{"web/tests/a.py"}},
		// Known gap: a branch whose first segment is a directory the session
		// names is a path too.
		{[]step{{read: "/w/docs/a.md"}, {cmd: "git checkout -b docs/update"}}, []string{"docs/update"}},
	} {
		s := newSession("/w")
		var label []string
		for _, st := range c.steps {
			if st.read != "" {
				s.read(st.read)
				label = append(label, "read "+st.read)
			} else {
				s.exec(st.cmd, "ok", true)
				label = append(label, st.cmd)
			}
			s.steps[len(s.steps)-2].Cwd = st.cwd
		}
		v := view(s.steps, "")
		if got := v.acts[len(v.acts)-1].paths; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: paths %q, want %q", label, got, c.want)
		}
	}
}

// TestRel: a path is outside the root only when it climbs out of it; a name
// that starts with two dots is inside.
func TestRel(t *testing.T) {
	for _, c := range []struct {
		p, want string
		ok      bool
	}{
		{"/w/..env", "..env", true},
		{"..env", "..env", true},
		{"/w/a/../b", "b", true},
		{"/x/a", "", false},
		{"../a", "../a", false},
		{"..", "..", false},
	} {
		if got, ok := rel("/w", c.p); got != c.want || ok != c.ok {
			t.Errorf("rel(%q) = %q, %v; want %q, %v", c.p, got, ok, c.want, c.ok)
		}
	}
}

// TestW8A4_ADrivePathIsAbsolute (W8-A4 M4): a Windows drive path is from a
// filesystem's root, as a POSIX path is. path.IsAbs knows the POSIX form
// alone, so C:/Users/<name>/proj/a.go read as a relative path inside the
// root and went whole into scopes and lesson keys, the user's name with it.
// One helper answers for all five readers: rel and under place a drive path
// by the root or leave it out, a cd to one goes there, and a change that
// names one holds on one machine. Break: answer with path.IsAbs at any of
// them.
func TestW8A4_ADrivePathIsAbsolute(t *testing.T) {
	for p, want := range map[string]bool{
		"/a": true, "//server/share/a": true, "C:/a": true, "c:/a": true, `C:\a`: true, `\\server\share\a`: true,
		"": false, "a": false, "a/b": false, "./a": false, "../a": false, "C:": false, "C:a": false,
		"ab:/c": false, "1:/a": false, "~/a": false, `\a`: false, "a:b/c": false,
	} {
		if got := isAbsPath(p); got != want {
			t.Errorf("isAbsPath(%q) = %v, want %v", p, got, want)
		}
	}

	const root = "C:/Users/k/proj"
	for _, c := range []struct {
		root, p, want string
		ok            bool
	}{
		{root, "C:/Users/k/proj/a.go", "a.go", true},
		{root, "C:/Users/k/proj/sub/../b.go", "b.go", true},
		{root, "C:/Users/k/other/a.go", "", false},
		{root, "sub/a.go", "sub/a.go", true},
		{"/w", "C:/Users/k/proj/a.go", "", false},
		{"", "C:/Users/k/proj/a.go", "", false},
	} {
		if got, ok := rel(c.root, c.p); got != c.want || ok != c.ok {
			t.Errorf("rel(%q, %q) = %q, %v; want %q, %v", c.root, c.p, got, ok, c.want, c.ok)
		}
	}
	// A backslashed drive path is only turned where the program runs on
	// Windows; elsewhere it is left out, never kept whole as a relative one.
	if got, ok := rel(root, `C:\Users\k\proj\a.go`); ok && got != "a.go" {
		t.Errorf(`rel of a backslashed drive path = %q, true; want it placed or left out`, got)
	}

	s := &session{root: root}
	if got, ok := s.under("sub", "C:/Users/k/proj/a.go"); got != "a.go" || !ok {
		t.Errorf("under(sub, a drive path) = %q, %v; want a.go, true: the directory is not joined before it", got, ok)
	}
	if got := moved("sub", []string{"C:/Users/k/proj"}); got != root {
		t.Errorf("moved(sub, cd to a drive path) = %q, want %q", got, root)
	}
	if got := pathWords("cd sub && cd C:/Users/k/proj && tool x/y.txt", ""); len(got) != 1 || got[0] != (cmdPath{word: "x/y.txt", dir: root}) {
		t.Errorf("a cd to a drive path after a relative one: %+v, want x/y.txt read in %q", got, root)
	}
	if !host(change{kind: changeArg, value: "C:/Users/k/data"}) {
		t.Error("a change to a drive path is not read as holding on one machine")
	}
	if host(change{kind: changeArg, value: "pkg/data"}) {
		t.Error("premise: a change to a relative path is read as holding on one machine")
	}
}

// TestFingerprint_StableAcrossWhatVaries: the same failure with other
// numbers, paths, quoted names and ids keys alike; another failure does not;
// the digest is pinned, so a change to the rule shows here and needs a new
// FingerprintVersion.
func TestFingerprint_StableAcrossWhatVaries(t *testing.T) {
	fp := func(out string) string {
		f, _ := Fingerprint(&trace.ResultStep{Failed: true, Output: out})
		return f
	}
	a := fp("ERROR at /src/a/b.py:12: cannot open 'config.yaml' (id deadbeefcafe)")
	b := fp("ERROR at /lib/zz.py:340: cannot open 'other.yml' (id facefeedbead)")
	c := fp("ERROR at /src/a/b.py:12: permission denied for 'config.yaml'")
	if a != b || a == c || a == "" {
		t.Errorf("fingerprints %q %q %q", a, b, c)
	}
	if a != "cc940b76a3c82825" {
		t.Errorf("pinned digest moved: %q; bump FingerprintVersion if the rule changed", a)
	}
}

// TestFingerprint_MaskInvarianceForDualSaltV2V3 (one-fp1): what varies between
// two occurrences of a failure (paths, line numbers, quoted text, hex digests,
// and the tags a transcript wraps a refused call's text in) leaves one masked
// line, whose digest under the rule of version 2 and of version 3 is pinned: a
// lesson keyed by a build before the salt moved is told by the first. A change
// to the mask moves both, and strands every lesson of either.
func TestFingerprint_MaskInvarianceForDualSaltV2V3(t *testing.T) {
	for _, c := range []struct {
		name, a, b, tmpl, v2, v3 string
	}{
		{"paths", "ERROR at /src/a/b.py:12: cannot open 'config.yaml' (id deadbeefcafe)", "ERROR at /lib/zz.py:340: cannot open 'other.yml' (id facefeedbead)",
			"ERROR at <*> cannot open <*> id <*>", "ef6dac778ea7c5fa", "cc940b76a3c82825"},
		{"line numbers", "TypeError on line 42 of the handler", "TypeError on line 7 of the handler",
			"TypeError on line <*> of the handler", "5efac4ac3482acc3", "b4032e409674c803"},
		{"quotes", "Error: Cannot find module 'left-pad'", "Error: Cannot find module \"right-pad\"",
			"Error Cannot find module <*>", "6eb927e3f9caf23d", "82733896fce9a235"},
		{"hex digests", "object deadbeefcafe is missing from the store", "object 0123abcd4567ef is missing from the store",
			"object <*> is missing from the store", "c22794267e8de532", "9d87e1903d255d46"},
		{"tool_use_error tags", "<tool_use_error>File does not exist here.</tool_use_error>", "File does not exist here.",
			"File does not exist here", "d0883f6dad3a8ab0", "f795c9d70a0254e9"},
	} {
		for _, out := range []string{c.a, c.b} {
			fp, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Output: out})
			v2, ok2 := DigestFor(2, tmpl)
			v3, ok3 := DigestFor(3, tmpl)
			if tmpl != c.tmpl || !ok2 || v2 != c.v2 || !ok3 || v3 != c.v3 || fp != v3 {
				t.Errorf("%s: %q: template %q, version 2 %q, version 3 %q, fingerprint %q; want %q, %q, %q", c.name, out, tmpl, v2, v3, fp, c.tmpl, c.v2, c.v3)
			}
		}
	}
	for _, v := range []int{0, 1, FingerprintVersion + 1} {
		if d, ok := DigestFor(v, "any line at all"); ok || d != "" {
			t.Errorf("DigestFor(%d) = %q, %v; this build does not know that rule", v, d, ok)
		}
	}
}

// TestFingerprint_TheTagsOfARefusedCall: only the tags that wrap the whole
// text go; an output that quotes them inside is read as it was printed.
func TestFingerprint_TheTagsOfARefusedCall(t *testing.T) {
	for out, want := range map[string]string{
		"<tool_use_error>first bad thing</tool_use_error>":     "first bad thing",
		"\n<tool_use_error>first bad thing</tool_use_error>\n": "first bad thing",
		"<tool_use_error>cut short by the cap":                 "cut short by the cap",
		"saw <tool_use_error>x</tool_use_error> in the log":    "saw <tool_use_error>x</tool_use_error> in the log",
		"plain bad thing": "plain bad thing",
	} {
		if got := stripToolUseError(out); got != want {
			t.Errorf("stripToolUseError(%q) = %q, want %q", out, got, want)
		}
	}
}

// TestNames_AKeyOfAnotherRuleIsToldByItsOwnDigest (one-fp1): a key of version
// 2 names an episode whose line has its digest, one of a rule this build does
// not know names none, and one with no fingerprint names only its like.
func TestNames_AKeyOfAnotherRuleIsToldByItsOwnDigest(t *testing.T) {
	const line = "no such widget in the registry"
	now := Key{V: KeyVersion, Kind: ActFailure, Act: ActSig{Class: trace.ActExec, Program: "tool"}, FPV: FingerprintVersion}
	now.FP, _ = DigestFor(FingerprintVersion, line)
	two, dead, bare, scoped := now, now, now, now
	two.FPV, dead.FPV = 2, 1
	two.FP, _ = DigestFor(2, line)
	bare.FP, bare.FPV = "", 0
	scoped.Scope.Dir = "tests"
	for name, c := range map[string]struct {
		k          Key
		template   string
		names      bool
		old, noFit bool
	}{
		"this rule":          {now, "", true, false, false},
		"version 2":          {two, line, true, true, false},
		"version 2, no line": {two, "", false, true, false},
		"another line":       {two, "another bad line", false, true, false},
		"version 1":          {dead, line, false, true, true},
		"no fingerprint":     {bare, line, false, false, false},
		"another scope":      {scoped, line, false, false, false},
	} {
		if got := c.k.Names(now, c.template); got != c.names || c.k.OldRule() != c.old || c.k.DeadRule() != c.noFit {
			t.Errorf("%s: names %v old %v dead %v, want %v %v %v", name, got, c.k.OldRule(), c.k.DeadRule(), c.names, c.old, c.noFit)
		}
	}
	if !bare.Names(bare, "") {
		t.Error("a key with no fingerprint does not name its like")
	}
}

// TestOneFP_VersionTwoMatchesBehindAPassingBannerLine (one-fp1): version 2
// could key a failure on any of its lines, so its key is the failure's by each,
// at the hook and in a session read later. This rule's key is by its one line,
// one of a version this build does not know by none, and a failure without the
// line is another. Break: digest the line Fingerprint picks alone.
func TestOneFP_VersionTwoMatchesBehindAPassingBannerLine(t *testing.T) {
	const banner, cause = "running all the checks in suite", "assertion failed expected balance"
	s, other := newSession("/w"), newSession("/w")
	s.exec("tool run widgets", banner+"\n"+cause, false)
	s.exec("tool run widgets", "all widgets ran", true)
	other.exec("tool run widgets", banner+"\nanother bad thing", false)
	other.exec("tool run widgets", "all widgets ran", true)
	now := only(t, Detect(s.steps, Options{}), ActFailure)[0].Key
	fires := func(k Key, steps []trace.Step) bool {
		return slices.ContainsFunc(Views(steps, "/w"), func(v StepView) bool { return FailureMatch(k, v) })
	}
	for _, c := range []struct {
		fpv   int
		line  string
		named bool
	}{{2, banner, true}, {2, cause, true}, {2, "no such line", false}, {3, banner, true}, {3, cause, false}, {1, cause, false}} {
		k := now
		k.FPV = c.fpv
		if k.FP, _ = DigestFor(c.fpv, c.line); k.FP == "" {
			k.FP = "0011223344556677"
		}
		if _, again := Recurred(k, s.steps, -1, Options{}); fires(k, s.steps) != c.named || again != c.named {
			t.Errorf("version %d of %q: fires %v, recurs %v, want %v", c.fpv, c.line, fires(k, s.steps), again, c.named)
		}
		if _, again := Recurred(k, other.steps, -1, Options{}); c.line == cause && (fires(k, other.steps) || again) {
			t.Errorf("version %d of %q: another failure is taken for it", c.fpv, c.line)
		}
	}
	r := &trace.ResultStep{Failed: true, Output: "a tie one\nFAIL\n" + banner + "\na tie two\na tie one"}
	if got, want := Templates(r), []string{banner, "a tie one", "a tie two"}; !slices.Equal(got, want) {
		t.Errorf("templates %q, want %q", got, want)
	}
}

// TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines (one-fp1, #191): a
// version 2 key of a line that opens every failure names a failure with no
// other line to tell it by, at the hook and in a session read later, and none
// that has one, though it be the line this rule picks. Break: digest every line.
func TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines(t *testing.T) {
	const exit, trail = "Exit code <*>", "Traceback most recent call last"
	for _, c := range []struct {
		out, line string
		named     bool
	}{
		{"Exit code 1", exit, true},
		{"Exit code 2\n\n42", exit, true},
		{"Exit code 1\nFAIL: timeout talking to db", exit, false},
		{"Exit code 1\nFAIL: timeout talking to db", "FAIL timeout talking to db", true},
		{"Traceback (most recent call last):\nKeyError: 'x'", trail, true},
		{"Exit code 1\nTraceback (most recent call last):\nKeyError: 'x'", exit, true},
		{"Exit code 1\nTraceback (most recent call last):\nKeyError: no such account", trail, false},
		{"Exit code 1\nTraceback (most recent call last):\nKeyError: no such account", exit, false},
		{"Exit code 1\nTraceback (most recent call last):\nKeyError: no such account", "KeyError no such account", true},
	} {
		s := newSession("/w")
		s.exec("tool run widgets", c.out, false)
		s.exec("tool run widgets", "all widgets ran", true)
		k := only(t, Detect(s.steps, Options{}), ActFailure)[0].Key
		k.FPV = 2
		k.FP, _ = DigestFor(2, c.line)
		fires := slices.ContainsFunc(Views(s.steps, "/w"), func(v StepView) bool { return FailureMatch(k, v) })
		if _, again := Recurred(k, s.steps, -1, Options{}); fires != c.named || again != c.named {
			t.Errorf("a key of %q on %q: fires %v, recurs %v, want %v", c.line, c.out, fires, again, c.named)
		}
	}
}

// TestFingerprintV2_PicksOneLineAgainstTheHistory (one-fp1, #191): the line
// version 2 keyed a failure on is the best one passing runs had not printed,
// the best of all where they had printed each, and a named tool error's name.
// The miner's episode holds that one.
func TestFingerprintV2_PicksOneLineAgainstTheHistory(t *testing.T) {
	const banner, cause = "running all the checks in suite", "assertion failed expected balance"
	set := func(ts ...string) map[string]struct{} {
		m := map[string]struct{}{}
		for _, s := range ts {
			m[s] = struct{}{}
		}
		return m
	}
	out := "Exit code 1\n" + banner + "\n" + cause
	for name, c := range map[string]struct {
		r      trace.ResultStep
		common map[string]struct{}
		want   string
	}{
		"no history":        {trace.ResultStep{Output: out}, nil, banner},
		"a banner":          {trace.ResultStep{Output: out}, set(banner), cause},
		"all but the first": {trace.ResultStep{Output: out}, set(banner, cause), "Exit code <*>"},
		"every line":        {trace.ResultStep{Output: out}, set(banner, cause, "Exit code <*>"), banner},
		"a tie":             {trace.ResultStep{Output: "first bad thing\nsecond bad thing"}, nil, "second bad thing"},
		"no candidate":      {trace.ResultStep{Output: "FAIL\n42"}, nil, ""},
		"a tool error":      {trace.ResultStep{Error: trace.ErrorStaleWrite, Output: out}, set("tool error stale-write"), "tool error stale-write"},
	} {
		want := ""
		if c.want != "" {
			want, _ = DigestFor(2, c.want)
		}
		if fp, line := FingerprintV2(&c.r, c.common); line != c.want || fp != want {
			t.Errorf("%s: %q (%s), want %q (%s)", name, line, fp, c.want, want)
		}
	}
	s := newSession("/w")
	s.exec("tool run widgets", out, false)
	s.exec("tool run widgets", "all widgets ran", true)
	b := Baseline{}
	b.AddPassing(only(t, Detect(s.steps, Options{}), ActFailure)[0].Key.Act, banner)
	want, _ := DigestFor(2, cause)
	if e := only(t, Detect(s.steps, Options{Baseline: b}), ActFailure)[0]; e.OldFP != want {
		t.Errorf("the episode's version 2 fingerprint is %q, want %q", e.OldFP, want)
	}
}

// TestFingerprint_Ties: the most fixed words wins, ties to the later line; a
// named tool error is keyed by its name; an output with no candidate line has
// no fingerprint.
func TestFingerprint_Ties(t *testing.T) {
	_, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Output: "running all the checks now\nfirst bad thing\nsecond bad thing"})
	if tmpl != "running all the checks now" {
		t.Errorf("template %q", tmpl)
	}
	if _, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Output: "first bad thing\nsecond bad thing"}); tmpl != "second bad thing" {
		t.Errorf("a tie: template %q", tmpl)
	}
	if fp, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Error: trace.ErrorStaleWrite, Output: "anything"}); fp == "" || tmpl != "tool error stale-write" {
		t.Errorf("tool error %q %q", fp, tmpl)
	}
	if _, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Output: "FAIL\nbad thing\n42"}); tmpl != "bad thing" {
		t.Errorf("a two-word line is a candidate: template %q", tmpl)
	}
	if fp, _ := Fingerprint(&trace.ResultStep{Failed: true, Output: "FAIL\n42\n"}); fp != "" {
		t.Errorf("fingerprint of no candidate %q", fp)
	}
}

// TestDetect_ALinePassingRunsPrintKeysAlikeAndIsMarked (one-fp1): what a
// reader saw pass before changes no key, so two readers with different
// history agree; it marks the episode Common, which makes no lesson.
// Break: drop the mark, or key on the baseline.
func TestDetect_ALinePassingRunsPrintKeysAlikeAndIsMarked(t *testing.T) {
	s := newSession("/w")
	s.exec("tool run widgets", "running all the checks now\nfirst bad thing", false)
	s.exec("tool run widgets", "all widgets ran", true)
	plain := only(t, Detect(s.steps, Options{}), ActFailure)[0]
	sig := plain.Key.Act
	seen := Baseline{}
	seen.AddPassing(sig, "running all the checks now")
	other := Baseline{}
	other.AddPassing(sig, "some other banner line")
	for name, c := range map[string]struct {
		b      Baseline
		common bool
	}{"seen passing": {seen, true}, "another line seen": {other, false}} {
		e := only(t, Detect(s.steps, Options{Baseline: c.b}), ActFailure)[0]
		if e.Key != plain.Key || e.Common != c.common {
			t.Errorf("%s: key %+v common %v, want key %+v common %v", name, e.Key, e.Common, plain.Key, c.common)
		}
	}
}

// TestFingerprint_AsTheTerminalShowsIt: escape sequences are dropped, so a
// coloured line keys as the plain one; a line redrawn with carriage returns
// is its last drawing; a line ending in \r\n is kept; past rankCap words a
// longer line ranks no higher, so an error's sentence after a traceback's
// echoed source line is picked.
func TestFingerprint_AsTheTerminalShowsIt(t *testing.T) {
	fp := func(out string) (string, string) {
		return Fingerprint(&trace.ResultStep{Failed: true, Output: out})
	}
	plain, tmpl := fp("Error: Cannot find module 'left-pad'")
	if tmpl != "Error Cannot find module <*>" {
		t.Errorf("plain template %q", tmpl)
	}
	for _, out := range []string{
		"\x1b[31mError:\x1b[39m Cannot find module 'left-pad'",
		"\x1b]0;build 42\x07Error: Cannot find module 'left-pad'",
		"\x1b]0;build 42\x1b\\Error: Cannot find module 'left-pad'",
	} {
		if f, tmpl := fp(out); f != plain {
			t.Errorf("%q: template %q, want the plain line's", out, tmpl)
		}
	}
	for out, want := range map[string]string{
		"error: linker failed with exit code 1\nDownloading deps 10%\rDownloading deps 20%\rDownloading deps 30%\rDownloading deps 40%\rDownloading deps 100%":                                                                                             "error linker failed with exit code <*>",
		"Traceback (most recent call last):\r\nerror: linker failed with exit code 1\r\n":                                                                                                                                                                  "error linker failed with exit code <*>",
		"Traceback (most recent call last):\n  File \"/app/main.py\", line 12, in <module>\n    result = compute_total(orders, taxes, shipping, discounts, coupons, region, currency)\nTypeError: unsupported operand type(s) for +: 'int' and 'NoneType'": "TypeError unsupported operand type(s for <*> and <*>",
		// Known gap: an error's sentence shorter than the cap loses to a
		// longer line before it.
		"Traceback (most recent call last):\n  File \"app.py\", line 3, in <module>\n    result = compute_total(orders, taxes, shipping, discounts)\nTypeError: unsupported operand type": "result compute_total(orders taxes shipping discounts",
		// Known gap: a long notice after the error, at the cap, is picked.
		"FAILED tests/test_a.py::test_x - assert left == right\nnpm notice New major version of npm available! 10.2.4 -> 11.0.0": "npm notice New major version of npm available <*>",
		// Known gap: the closing line of a wrapper (a package manager's own
		// notice after the script it ran) ranks at the cap like the error's
		// sentence, and as the later line it wins. A passing run never
		// prints it, so no baseline excludes it. The text is written as yarn
		// 1 and tsc print it, not captured from a run.
		"yarn run v1.22.19\n$ tsc\nsrc/index.ts(1,20): error TS2307: Cannot find module 'left-pad' or its corresponding type declarations.\nerror Command failed with exit code 2.\ninfo Visit https://yarnpkg.com/en/docs/cli/run for documentation about this command.\n": "info Visit <*> for documentation about this command",
	} {
		if _, tmpl := fp(out); tmpl != want {
			t.Errorf("%q: template %q, want %q", out, tmpl, want)
		}
	}
}

// pytestCollectionError is a collection error as pytest prints it (pytest
// 9.0.3 with no plugins, run on a test module that imports a module that
// does not exist; the project's directory is shown as /w): the Hint line sits
// between the ImportError line and the traceback.
const pytestCollectionError = `============================= test session starts ==============================
platform darwin -- Python 3.12.8, pytest-9.0.3, pluggy-1.6.0
rootdir: /w
collected 0 items / 1 error

==================================== ERRORS ====================================
______________________ ERROR collecting tests/test_app.py ______________________
ImportError while importing test module '/w/tests/test_app.py'.
Hint: make sure your test modules/packages have valid Python names.
Traceback:
/Library/Frameworks/Python.framework/Versions/3.12/lib/python3.12/importlib/__init__.py:90: in import_module
    return _bootstrap._gcd_import(name[level:], package, level)
           ^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^^
tests/test_app.py:1: in <module>
    from app import main
E   ModuleNotFoundError: No module named 'app'
=========================== short test summary info ============================
ERROR tests/test_app.py
!!!!!!!!!!!!!!!!!!!! Interrupted: 1 error during collection !!!!!!!!!!!!!!!!!!!!
=============================== 1 error in 0.04s ===============================
`

// pytestPass is the same project's passing run, as pytest prints it.
const pytestPass = `============================= test session starts ==============================
platform darwin -- Python 3.12.8, pytest-9.0.3, pluggy-1.6.0
rootdir: /w
collected 1 item

tests/test_app.py .                                                      [100%]

============================== 1 passed in 0.00s ===============================
`

// TestFingerprint_APytestCollectionError: known gap. The Hint line has nine
// fixed words, ranked at the cap of six, and the line that names the cause
// ("E   ModuleNotFoundError: No module named 'app'") has five, so the Hint
// line is picked for a missing module, whatever its name. A cause line of
// six fixed words or more ties the Hint line at the cap and, as the later
// line, replaces it: "E   ImportError: cannot import name 'foo' from 'app'
// (/w/app.py)" keeps six by mask's rule. pytest 9.0.3 prints the Hint line
// only for a collection error that is an import error, so a collection
// error of another kind has none. A passing run never prints it, so a
// baseline does not mark it.
func TestFingerprint_APytestCollectionError(t *testing.T) {
	sig := ActSig{Class: trace.ActExec, Program: "pytest"}
	b := Baseline{}
	b.AddPassing(sig, pytestPass)
	const hint = "Hint make sure your test <*> have valid Python names"
	_, tmpl := Fingerprint(&trace.ResultStep{Failed: true, Output: pytestCollectionError})
	if _, common := b[sig][tmpl]; tmpl != hint || common {
		t.Errorf("template %q (printed by a passing run: %v), want %q", tmpl, common, hint)
	}
}

// ecosystemWords are tools and languages this package must never name
// outside its tests: what it matches is read from the session.
var ecosystemWords = []string{"pytest", "jest", "terraform", "npm", "cargo", "go test", "python", "node", "mvn",
	"gradle", "bazel", "make", "rspec", "phpunit", "dotnet", ".py", ".go", ".ts", ".tf", "Claude", "Bash"}

// TestNoEcosystemWords: no string in the package's non-test source holds a
// tool's, a language's or an agent's name.
func TestNoEcosystemWords(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			v, _ := strconv.Unquote(lit.Value)
			for _, w := range ecosystemWords {
				if strings.Contains(strings.ToLower(v), strings.ToLower(w)) {
					t.Errorf("%s:%d names %q in %s", name, fset.Position(lit.Pos()).Line, w, lit.Value)
				}
			}
			return true
		})
	}
	if checked < 4 {
		t.Fatalf("checked %d files", checked)
	}
}

// replayImporters are the only packages whose non-test code imports this one:
// the replay benchmark's pure core and its command (learning PR 3), and what
// reads a finished session for a page a person asked for, `rashomon xray` and
// the join under `rashomon report` and `rashomon wrap`. internal/seed takes
// the pushback lexicon alone (DefaultPushback, StartsNo). The brief links seed
// into a hook, but calls neither there, and this package builds nothing at
// start-up, so the link costs a hook process nothing.
var replayImporters = []string{"internal/learn", "internal/spec/compile", "cmd/rashomon", "internal/gad/join", "internal/xray", "internal/seed"}

// TestNothingImportsEpisode: no package's non-test code imports this one but
// replayImporters, so no hook comes to run a detector unseen.
func TestNothingImportsEpisode(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "testdata" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		for _, im := range f.Imports {
			if path, _ := strconv.Unquote(im.Path.Value); strings.HasSuffix(path, "/internal/episode") {
				rel, _ := filepath.Rel(root, p)
				if dir := filepath.ToSlash(filepath.Dir(rel)); !slices.Contains(replayImporters, dir) {
					t.Errorf("%s imports %s", rel, path)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
