package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/arm"
	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

// specTree is a temp tree for discovery: base with symlinks resolved, and
// link, a symlink to base beside it.
type specTree struct {
	t          *testing.T
	base, link string
}

func newSpecTree(t *testing.T) specTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	return specTree{t: t, base: base, link: link}
}

// mkdir makes dir under base and returns its path.
func (s specTree) mkdir(dir ...string) string {
	s.t.Helper()
	path := filepath.Join(append([]string{s.base}, dir...)...)
	if err := os.MkdirAll(path, 0o755); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// put writes doc as dir/.claude/rashomon/spec.json and returns its path.
func (s specTree) put(dir, doc string) string {
	s.t.Helper()
	path := filepath.Join(dir, ".claude", "rashomon", "spec.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// specOneGate and specOtherGate are two valid specs with one gate each.
const (
	specOneGate   = `{"rashomon_spec": 1, "gates": [{"id": "unit", "kind": "test", "argv": ["go", "test", "./..."]}]}`
	specOtherGate = `{"rashomon_spec": 1, "gates": [{"id": "lint", "kind": "lint", "argv": ["go", "vet", "./..."]}]}`
)

// oneSourceDigest is rule 4's digest of a Compiled whose one source is doc,
// computed here from Parse's digest rather than by Discover.
func oneSourceDigest(t *testing.T, doc string) string {
	t.Helper()
	_, d, err := spec.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(d))
	return spec.DigestPrefix + hex.EncodeToString(sum[:])
}

// TestSP15_HookDiscoversTheNearestSpec: the steer step discovers the spec
// for the payload's cwd and judges against it (card 3.1 R3, D119): a
// PostToolUseFailure through Post, whose view's spec is the nearest file's,
// at rule 4's digest. The rows move cwd and the two roots: a symlinked cwd
// and a symlinked CLAUDE_PROJECT_DIR resolve as baseline.Key resolves a cwd
// (macOS's /tmp is /private/tmp), a tree with no .git walks up to
// CLAUDE_PROJECT_DIR, and a managed spec the user owns is refused with its
// line.
func TestSP15_HookDiscoversTheNearestSpec(t *testing.T) {
	for _, tc := range []struct {
		name string
		// tree builds the tree and returns the payload's cwd and the env's
		// ProjectDir and ManagedDir.
		tree   func(s specTree) (cwd, projectDir, managedDir string)
		path   func(s specTree) string
		doc    string
		errors func(s specTree, managedDir string) []string
	}{
		{"the nearer of two under the .git root", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			s.put(s.base, specOtherGate)
			s.put(s.mkdir("a"), specOneGate)
			return s.mkdir("a", "b"), "", ""
		}, func(s specTree) string { return filepath.Join(s.base, "a", ".claude", "rashomon", "spec.json") }, specOneGate, nil},
		{"a symlinked cwd", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			s.put(s.base, specOneGate)
			s.mkdir("a", "b")
			return filepath.Join(s.link, "a", "b"), "", ""
		}, func(s specTree) string { return filepath.Join(s.base, ".claude", "rashomon", "spec.json") }, specOneGate, nil},
		{"no .git, up to CLAUDE_PROJECT_DIR", func(s specTree) (string, string, string) {
			s.put(s.base, specOneGate)
			return s.mkdir("a", "b"), s.base, ""
		}, func(s specTree) string { return filepath.Join(s.base, ".claude", "rashomon", "spec.json") }, specOneGate, nil},
		{"a symlinked CLAUDE_PROJECT_DIR", func(s specTree) (string, string, string) {
			s.put(s.base, specOneGate)
			return s.mkdir("a", "b"), s.link, ""
		}, func(s specTree) string { return filepath.Join(s.base, ".claude", "rashomon", "spec.json") }, specOneGate, nil},
		{"a managed spec the user owns", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			s.put(s.base, specOneGate)
			managed := filepath.Join(s.mkdir("managed"), "rashomon", "spec.json")
			if err := os.MkdirAll(filepath.Dir(managed), 0o755); err != nil {
				s.t.Fatal(err)
			}
			if err := os.WriteFile(managed, []byte(specOtherGate), 0o644); err != nil {
				s.t.Fatal(err)
			}
			// Group-writable, so not admin-owned whoever runs the test.
			if err := os.Chmod(managed, 0o664); err != nil {
				s.t.Fatal(err)
			}
			return s.mkdir("a"), "", filepath.Join(s.base, "managed")
		}, func(s specTree) string { return filepath.Join(s.base, ".claude", "rashomon", "spec.json") }, specOneGate,
			func(s specTree, managedDir string) []string {
				return []string{filepath.Join(managedDir, "rashomon", "spec.json") + ": managed spec ignored: not admin-owned"}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSpecTree(t)
			cwd, projectDir, managedDir := tc.tree(s)
			f := newST(t)
			f.cwd = cwd
			env := stEnv(0)
			env.ProjectDir, env.ManagedDir = projectDir, managedDir
			_, view, ok := f.red("toolu_r").judge(env)
			if !ok || view.Spec == nil {
				t.Fatalf("judge: ok %v, spec %+v; want a spec", ok, view.Spec)
			}
			want := []string{}
			if tc.errors != nil {
				want = tc.errors(s, managedDir)
			}
			if view.Spec.Path != tc.path(s) || view.Spec.Digest != oneSourceDigest(t, tc.doc) || !slices.Equal(view.Spec.Errors, want) {
				t.Errorf("the view's spec %+v; want path %s, digest %s, errors %q", view.Spec, tc.path(s), oneSourceDigest(t, tc.doc), want)
			}
		})
	}
}

// TestSP16_BrokenSpecIsOneFlagNotAStop: a spec Parse refuses, a spec.json
// that is a directory, a managed spec whose path cannot be read (an I/O error
// to Discover) and a payload with no cwd each give the view a spec with no
// path and one Errors line, the user's one flag, and the step still answers:
// the note the run raises prints as it does with no spec (card 3.1 R3; README
// 3.1 rule 5). Since W7-Audit-3 H1 the directory is Discover's own line and
// no error to it, so the managed row is the one that reaches the hook's
// spec.Unreadable: a managed directory that is a file, which lstat refuses
// as not a directory.
func TestSP16_BrokenSpecIsOneFlagNotAStop(t *testing.T) {
	for _, tc := range []struct {
		name string
		tree func(s specTree) (cwd, managedDir, line string)
	}{
		{"a refused spec", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			return s.base, "", s.put(s.base, `{"rashomon_spec": 2}`) + ": spec: "
		}},
		{"a directory at spec.json", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			at := s.mkdir(".claude", "rashomon", "spec.json")
			return s.base, "", at + ": repository spec not read: spec: " + at + " is not a regular file"
		}},
		{"a managed directory that is a file", func(s specTree) (string, string, string) {
			s.mkdir(".git")
			managedDir := filepath.Join(s.base, "managed")
			if err := os.WriteFile(managedDir, nil, 0o644); err != nil {
				s.t.Fatal(err)
			}
			return s.base, managedDir, "lstat " + filepath.Join(managedDir, "rashomon", "spec.json") + ": "
		}},
		{"no cwd", func(specTree) (string, string, string) { return "", "", errNoCWD }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd, managedDir, line := tc.tree(newSpecTree(t))
			if managedDir != "" && runtime.GOOS == "windows" {
				t.Skip("a path through a file is a missing path there, not an I/O error")
			}
			f := newST(t)
			if cwd != "" {
				f.cwd = cwd
			}
			p := f.red("toolu_r")
			// The no-cwd row's red names none; the calls before it keep
			// the fixture's, so the regression is the one the others see.
			p.cwd = cwd
			env := stEnv(0)
			env.ManagedDir = managedDir
			_, view, ok := p.judge(env)
			if !ok || view.Spec == nil || view.Spec.Path != "" || len(view.Spec.Errors) != 1 || !strings.HasPrefix(view.Spec.Errors[0], line) {
				t.Fatalf("judge: ok %v, spec %+v; want no path and one line starting %q", ok, view.Spec, line)
			}
			if b := p.Steer(env); !printsFlag(t, b) {
				t.Errorf("Steer printed %q; want the regression's flag", b)
			}
		})
	}
}

// TestMS5h_HeldOutReadsTheSpec: the hook's draw reads the discovered, trusted
// spec's holdout object (card 3.1 R3, 5.6): with "off" no session is held
// out, the one MS5e's search holds at the default share among them; at
// rate_bp 2000 a session arm holds at 2,000 basis points and treats at 1,000
// is held out.
func TestMS5h_HeldOutReadsTheSpec(t *testing.T) {
	st := mustOpen(t)
	held, _ := armSessions(t, st)
	a, err := arm.New(st.Key())
	if err != nil {
		t.Fatal(err)
	}
	at2000 := ""
	for i := 1; i <= 256 && at2000 == ""; i++ {
		s := "s" + strconv.Itoa(i)
		hi, err1 := a.Assign(holdoutFeature, s, 2000)
		lo, err2 := a.Assign(holdoutFeature, s, 1000)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if hi == arm.Holdout && lo == arm.Treatment {
			at2000 = s
		}
	}
	if at2000 == "" {
		t.Fatal("s1 to s256 found no session held at 2000 and treated at 1000")
	}
	drawn := func(doc, session string) bool {
		t.Helper()
		return drawnWithSpec(t, st, stEnv(steer.DisclosureVersion), doc, true, session)
	}
	if drawn(`{"rashomon_spec": 1, "holdout": {"off": true}}`, held) {
		t.Errorf("off: %s is held out; want no session held", held)
	}
	if !drawn(`{"rashomon_spec": 1, "holdout": {"rate_bp": 2000}}`, at2000) {
		t.Errorf("rate_bp 2000: %s is treated; want it held out", at2000)
	}
}

// TestC3_LocalSpecLocations: the local spec's directory is named by the
// repository's origin, and by the checkout where there is no origin or where
// only the checkout's directory is there; with no store root or no key there
// is none.
func TestC3_LocalSpecLocations(t *testing.T) {
	s := newSpecTree(t)
	s.mkdir(".git")
	root := t.TempDir()
	name := func(key string) string { return strings.TrimSuffix(baseline.FileName(key), baseline.FileExt) }
	want := func(step, project string) {
		t.Helper()
		path := spec.LocalPath(root, project)
		if got := LocalSpecLocations(root, s.base); !slices.Equal(got, []string{path}) {
			t.Errorf("%s: %v, want %s", step, got, path)
		}
		if got := LocalSpecPath(root, s.mkdir("a", "b")); got != path {
			t.Errorf("%s: LocalSpecPath = %s, want %s", step, got, path)
		}
	}
	want("no origin", name(s.base))
	config := "[remote \"origin\"]\n\turl = https://github.com/x/y.git\n"
	if err := os.WriteFile(filepath.Join(s.base, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	rid, ephemeral := baseline.RepoIDOfKey(s.base)
	if rid == "" || ephemeral {
		t.Fatalf("premise: the origin gives no id: %q, %v", rid, ephemeral)
	}
	want("an origin", name(rid))
	for _, step := range []struct{ name, dir string }{{"only the checkout's there", name(s.base)}, {"both there", name(rid)}} {
		if err := os.MkdirAll(filepath.Join(root, spec.DirRules, step.dir), 0o700); err != nil {
			t.Fatal(err)
		}
		want(step.name, step.dir)
	}
	if LocalSpecLocations("", s.base) != nil || LocalSpecLocations(root, "") != nil || LocalSpecPath("", s.base) != "" || LocalSpecPath(root, "") != "" {
		t.Error("a missing root or project names a local spec")
	}
}

// TestC3_DiscoverReadsTheLocalSpec: discovery reads the project's local spec
// beside the repository's, from any directory of the project, trusted by a
// binding that names its directory or the project's key, untrusted by none, by
// another digest or once edited, and not at all with no store root.
func TestC3_DiscoverReadsTheLocalSpec(t *testing.T) {
	s := newSpecTree(t)
	s.mkdir(".git")
	repo, cwd := s.put(s.base, specOneGate), s.mkdir("a")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, spec.DirRules), 0o700); err != nil {
		t.Fatal(err)
	}
	local := LocalSpecPath(root, s.base)
	if sp := DiscoverSpec(cwd, "", "", NoRun(root)); sp == nil || len(sp.Sources) != 1 {
		t.Fatalf("premise: before the local spec: %+v", sp)
	}
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(specOtherGate), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := func(doc string) string {
		_, d, err := spec.Parse([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if SpecProject(local) != filepath.Base(filepath.Dir(local)) || SpecProject(repo) != s.base {
		t.Errorf("projects %q and %q", SpecProject(local), SpecProject(repo))
	}
	for name, c := range map[string]struct {
		project, digest string
		want            spec.Trust
	}{
		"bound by its directory":     {SpecProject(local), digest(specOtherGate), spec.Trusted},
		"bound by the project's key": {s.base, digest(specOtherGate), spec.Trusted},
		"bound for another project":  {"/elsewhere", digest(specOtherGate), spec.Untrusted},
		"edited since":               {SpecProject(local), digest(specOneGate), spec.Untrusted},
	} {
		if err := WriteSpecBindings(root, &spec.Bindings{Bindings: []spec.Binding{{ProjectRoot: c.project, SpecPath: local, SpecDigest: c.digest, BoundAtMS: 1}}}); err != nil {
			t.Fatal(err)
		}
		sp := DiscoverSpec(cwd, "", "", NoRun(root))
		if sp == nil || len(sp.Sources) != 2 || sp.Sources[0].Path != repo || sp.Sources[1].Path != local {
			t.Fatalf("%s: %+v, want the repository's and then the local spec", name, sp)
		}
		if sp.Sources[1].Trust != c.want || sp.Sources[0].Trust != spec.Untrusted {
			t.Errorf("%s: trust %s and %s, want %s for the local one alone", name, sp.Sources[0].Trust, sp.Sources[1].Trust, c.want)
		}
	}
	if sp := DiscoverSpec(cwd, "", "", NoRun("")); sp == nil || len(sp.Sources) != 1 {
		t.Errorf("with no store root: %+v, want the repository's alone", sp)
	}
	if err := os.Remove(repo); err != nil {
		t.Fatal(err)
	}
	if specFileAt(cwd, s.base, "", "") || !specFileIn(cwd, s.base, "", "", root) {
		t.Error("the local spec alone is not where a spec file is looked for")
	}
}

// TestSR1ab_NoSpecDiscoveryIsLean: the rules step discovers the spec at every
// Bash and file-tool post (ruled), so a project with no spec pays for little
// (D210). With no .git above the cwd and no CLAUDE_PROJECT_DIR no spec
// candidate can exist: the walk has no root, so the cwd's and the project's
// symlinks are not evaluated and no candidate path is built. The call is one
// Lstat for the git root and nothing else. A cwd under a git root with no
// spec still finds none, and one with a spec still finds it. Break: resolve
// the cwd before asking whether a root exists.
func TestSR1ab_NoSpecDiscoveryIsLean(t *testing.T) {
	cwd := t.TempDir()
	if sp := DiscoverSpec(cwd, "", "", NoRun("")); sp != nil {
		t.Fatalf("an empty directory has a spec: %+v", sp)
	}
	key := cwd
	if n := testing.AllocsPerRun(50, func() { discoverSpecAt(cwd, key, "", "", NoRun("")) }); n > 6 {
		t.Errorf("a no-spec discovery under no root allocates %v times, want at most 6", n)
	}
	if err := os.Mkdir(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if sp := DiscoverSpec(cwd, "", "", NoRun("")); sp != nil {
		t.Errorf("a git root with no spec has one: %+v", sp)
	}
	dir := filepath.Join(cwd, ".claude", "rashomon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spec.json"), []byte(`{"rashomon_spec": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if sp := DiscoverSpec(cwd, "", "", NoRun("")); sp == nil {
		t.Error("a git root with a spec found none")
	}
}

// TestC3_TwoPhaseLocalSpecDiscovery: rules-only PostToolUse and PreToolUse
// sites discover under TrustedRoot{} before paying for a run read; with only a
// local spec on disk, DiscoverSpecIn loads it as Untrusted, BoundSource sees
// bindings keyed by either SpecProject(local) or baseline.Key(cwd), and
// re-discovery under NoRun/TrustRoot promotes it to Trusted.
func TestC3_TwoPhaseLocalSpecDiscovery(t *testing.T) {
	s := newSpecTree(t)
	s.mkdir(".git")
	cwd := s.mkdir("sub")
	key := baseline.Key(cwd)
	root := t.TempDir()
	local := LocalSpecPath(root, key)
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(specOneGate), 0o600); err != nil {
		t.Fatal(err)
	}
	if !SpecFileIn(cwd, key, "", "", root) {
		t.Fatal("SpecFileIn missed local-only spec")
	}
	untrusted := DiscoverSpecIn(cwd, key, "", "", root, TrustedRoot{})
	if untrusted == nil || untrusted.Trust != spec.Untrusted || len(untrusted.Sources) != 1 || untrusted.Sources[0].Path != local {
		t.Fatalf("untrusted phase: %+v", untrusted)
	}
	if BoundSource(untrusted, root, key) {
		t.Fatal("BoundSource true with no bindings")
	}
	_, digest, err := spec.Parse([]byte(specOneGate))
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{key, SpecProject(local)} {
		if err := WriteSpecBindings(root, &spec.Bindings{Bindings: []spec.Binding{{ProjectRoot: project, SpecPath: local, SpecDigest: digest, BoundAtMS: 1}}}); err != nil {
			t.Fatal(err)
		}
		if !BoundSource(untrusted, root, key) {
			t.Errorf("BoundSource missed binding under %q", project)
		}
		trusted := DiscoverSpecIn(cwd, key, "", "", root, NoRun(root))
		if trusted == nil || trusted.Trust != spec.Trusted {
			t.Errorf("trusted phase under %q: %+v", project, trusted)
		}
	}
}
