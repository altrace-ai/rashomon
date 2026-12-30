package vulnreach

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

const stableLinux = "https://git.kernel.org/pub/scm/linux/kernel/git/stable/linux.git"

const makefile68 = "# SPDX\nVERSION = 6\nPATCHLEVEL = 8\nSUBLEVEL = 0\nEXTRAVERSION =\nNAME = Hurr\n"

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false", "-c", "gc.auto=0"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFiles(t *testing.T, dir, msg string, files map[string]string) string {
	t.Helper()
	putTestFiles(t, dir, files)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
	return git(t, dir, "rev-parse", "HEAD")
}

func symOf(rel, name string) graph.ID {
	return graph.SymID("cpp", ".", "func", rel[:strings.LastIndexByte(rel, '.')]+"."+name)
}

// indexTree saves an index of dir at its HEAD that declares funcs, by file,
// each at the line its definition is on.
func indexTree(t *testing.T, dir string, funcs map[string][]string, calls ...[2]graph.ID) {
	t.Helper()
	commit := git(t, dir, "rev-parse", "HEAD")
	rev := graph.RevCommit(commit)
	s := graph.NewStore()
	for rel, names := range funcs {
		id := graph.ID("file:" + rel)
		s.AssertNode(graph.Node{ID: id, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		body, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		for _, name := range names {
			line := 0
			if at := bytes.Index(body, []byte(name+"(")); at >= 0 {
				line = bytes.Count(body[:at], []byte("\n")) + 1
			}
			s.AssertNode(graph.Node{ID: symOf(rel, name), Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev,
				Attrs: map[string]string{"name": name, "symkind": "func", "line": fmt.Sprint(line)}})
			s.AssertEdge(graph.Edge{Src: id, Pred: graph.Declares, Dst: symOf(rel, name), Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		}
	}
	for _, c := range calls {
		s.AssertEdge(graph.Edge{Src: c[0], Pred: graph.Calls, Dst: c[1], Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	}
	saveIndexAt(t, dir, commit, s, func(h *graph.Header) { h.Repo = "path:local" })
}

// kernelTree is a committed and indexed kernel tree.
func kernelTree(t *testing.T, files map[string]string, funcs map[string][]string, calls ...[2]graph.ID) string {
	t.Helper()
	dir := t.TempDir()
	if files["Makefile"] == "" {
		files["Makefile"] = makefile68
	}
	putTestFiles(t, dir, files)
	gitInitCommit(t, dir)
	indexTree(t, dir, funcs, calls...)
	return dir
}

func analyze(t *testing.T, dir string, ami *AMIConfig, advs ...Advisory) map[string]AdvisoryResult {
	t.Helper()
	rep, err := Analyze(Options{Root: dir, Advisories: advs, AMIConfig: ami})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if !rep.Index.Complete {
		t.Fatalf("premise: index not complete: %s", rep.Index.Reason)
	}
	out := map[string]AdvisoryResult{}
	for _, r := range rep.Results {
		out[r.Advisory.ID] = r
	}
	return out
}

func kernelAdv(id, summary, details string, ranges ...Range) Advisory {
	if len(ranges) == 0 {
		ranges = []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "6.6.0"}, {Fixed: "6.8.2"}}}}
	}
	return Advisory{ID: id, Summary: summary, Details: details,
		Affected: []Affected{{Package: Package{Ecosystem: "Linux", Name: "Kernel"}, Ranges: ranges}}}
}

func gitRange(events ...Event) Range { return Range{Type: "GIT", Repo: stableLinux, Events: events} }

func wantStatus(t *testing.T, r AdvisoryResult, want Status) {
	t.Helper()
	if r.Status != want {
		t.Errorf("%s: status %s, want %s: %+v", r.Advisory.ID, r.Status, want, r)
	}
}

func TestUnsupportedEcosystemIsNeverNotAffected(t *testing.T) {
	dir := t.TempDir()
	putTestFiles(t, dir, map[string]string{
		"app/main.py": "print('x')\n",
		"uv.lock":     "[[package]]\nname = \"requests\"\nversion = \"2.32.0\"\n",
	})
	commit := gitInitCommit(t, dir)
	s := graph.NewStore()
	s.AssertNode(graph.Node{ID: "file:app/main.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: graph.RevCommit(commit)})
	saveIndexAt(t, dir, commit, s, nil)

	zero := []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}}}}
	var advs []Advisory
	for _, eco := range []string{"Linux", "Android", "Debian", "Debian:12", "OSS-Fuzz", "Alpine", ""} {
		advs = append(advs, Advisory{ID: "X-" + eco, Affected: []Affected{{Package: Package{Ecosystem: eco, Name: "Kernel"}, Ranges: zero}}})
	}
	pypi := Affected{Package: Package{Ecosystem: "PyPI", Name: "absent"}, Ranges: zero}
	advs = append(advs,
		Advisory{ID: "X-none"},
		Advisory{ID: "X-git", Affected: []Affected{{Ranges: []Range{gitRange(Event{Introduced: "0"})}}}},
		Advisory{ID: "X-mixed", Affected: []Affected{pypi, {Package: Package{Ecosystem: "Debian", Name: "absent"}, Ranges: zero}}})
	for id, r := range analyze(t, dir, nil, advs...) {
		wantStatus(t, r, StatusUnderInvestigation)
		if r.Stage != "unsupported_ecosystem" || r.Justification != "" {
			t.Errorf("%s: stage %q justification %q", id, r.Stage, r.Justification)
		}
	}
	wantStatus(t, analyze(t, dir, nil, Advisory{ID: "pypi", Affected: []Affected{pypi}})["pypi"], StatusNotAffected)
}

const (
	unicodeVuln  = "#include \"unicode.h\"\n\nint smb_utf16_len(const char *s)\n{\n\treturn 2;\n}\n\nchar *smb_strndup_from_utf16(const char *src, int n)\n{\n\treturn kstrndup(src, n);\n}\n"
	unicodeFixed = "#include \"unicode.h\"\n\nint smb_utf16_len(const char *s)\n{\n\treturn 2;\n}\n\nchar *smb_strndup_from_utf16(const char *src, int n)\n{\n\tif (n < 0) /* } */\n\t\treturn NULL;\n\treturn kstrndup(src, n);\n}\n"
	unicodePath  = "fs/smb/server/unicode.c"
)

func TestFirstPartyGitAncestry(t *testing.T) {
	funcs := map[string][]string{unicodePath: {"smb_utf16_len", "smb_strndup_from_utf16"}}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "checkout", "-q", "-b", "main")
	commitFiles(t, dir, "base", map[string]string{"Makefile": makefile68})
	c1 := commitFiles(t, dir, "intro", map[string]string{unicodePath: unicodeVuln})
	git(t, dir, "checkout", "-q", "-b", "stable-6.6")
	side := commitFiles(t, dir, "backport", map[string]string{unicodePath: unicodeFixed})
	git(t, dir, "checkout", "-q", "main")
	c2 := commitFiles(t, dir, "other", map[string]string{"fs/other.c": "int other(void)\n{\n\treturn 0;\n}\n"})
	c3 := commitFiles(t, dir, "fix", map[string]string{unicodePath: unicodeFixed})
	git(t, dir, "checkout", "-q", "--detach", c2)
	indexTree(t, dir, funcs)

	text := "ksmbd: fix out of bounds read"
	oneFix := kernelAdv("one", text, "", gitRange(Event{Introduced: c1, Fixed: side}))
	bothFixes := kernelAdv("both", text, "", gitRange(Event{Introduced: c1}, Event{Fixed: side}, Event{Introduced: c1}, Event{Fixed: c3}))
	short := kernelAdv("short", text, "", gitRange(Event{Introduced: c1[:9]}, Event{Fixed: c3[:9]}))
	upstreamOnly := kernelAdv("upstream", text, "", gitRange(Event{Introduced: strings.Repeat("ab", 20)}, Event{Fixed: strings.Repeat("cd", 20)}))
	later := kernelAdv("later", text, "", gitRange(Event{Introduced: side}))

	check := func(t *testing.T) {
		got := analyze(t, dir, nil, oneFix, bothFixes, short, upstreamOnly, later)
		for _, id := range []string{"one", "both", "short"} {
			r := got[id]
			wantStatus(t, r, StatusAffected)
			if !slices.Equal(r.MatchedSymbols, []string{"smb_strndup_from_utf16"}) || !slices.Equal(r.ProdFiles, []string{unicodePath}) {
				t.Errorf("%s: symbols %v files %v, want the one function the fix changed", id, r.MatchedSymbols, r.ProdFiles)
			}
		}
		// No commit of it is in this clone, so its absence proves nothing.
		wantStatus(t, got["upstream"], StatusUnderInvestigation)
		wantStatus(t, got["later"], StatusNotAffected)
	}
	t.Run("loose", check)
	git(t, dir, "repack", "-adfq", "--depth=20")
	t.Run("packed", check)

	git(t, dir, "checkout", "-q", "main")
	indexTree(t, dir, funcs)
	r := analyze(t, dir, nil, bothFixes)["both"]
	wantStatus(t, r, StatusNotAffected)
	if r.FixedVersion != c3[:12] {
		t.Errorf("fixed version %q, want %s", r.FixedVersion, c3[:12])
	}
}

func TestGitHistoryReadsWhatGitDoes(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	body := ""
	for i := range 40 {
		body += strings.Repeat(fmt.Sprintf("line %d of the file\n", i), 5)
		commitFiles(t, dir, fmt.Sprint("c", i), map[string]string{"a/b/c.txt": body, fmt.Sprintf("d/%d.txt", i%7): body[len(body)/2:]})
	}
	want := strings.Fields(git(t, dir, "rev-list", "HEAD"))
	check := func(t *testing.T, at string, complete bool, want []string) {
		h := readGitHistory(at)
		defer h.close()
		if h.complete != complete || len(h.ancestors) != len(want) {
			t.Fatalf("complete=%v with %d commits, want %v with %d", h.complete, len(h.ancestors), complete, len(want))
		}
		for _, sha := range want {
			if anc, known := h.isAncestor(sha); !anc || !known {
				t.Errorf("isAncestor(%s) = %v, %v", sha, anc, known)
			}
			if anc, _ := h.isAncestor(sha[:12]); !anc {
				t.Errorf("isAncestor(%s) = false", sha[:12])
			}
		}
		if anc, known := h.isAncestor(strings.Repeat("0a", 20)); anc || known != complete {
			t.Errorf("an unknown commit: %v, %v", anc, known)
		}
		if anc, known := h.isAncestor("not a sha"); anc || known {
			t.Errorf("no commit: %v, %v", anc, known)
		}
	}
	check(t, dir, true, want)
	git(t, dir, "repack", "-adfq", "--depth=30", "--window=30")
	check(t, dir, true, want)
	h := readGitHistory(dir)
	defer h.close()
	if c := h.changedInCommit(want[0]); len(c) != 2 || c[0].path != "a/b/c.txt" {
		t.Errorf("changedInCommit = %+v", c)
	}

	shallow := filepath.Join(t.TempDir(), "s")
	git(t, dir, "clone", "-q", "--depth=1", "file://"+dir, shallow)
	s := readGitHistory(shallow)
	defer s.close()
	if s.complete {
		t.Error("a shallow clone's history is complete")
	}
	if anc, known := s.isAncestor(want[5]); anc || known {
		t.Errorf("past the shallow edge: %v, %v", anc, known)
	}
}

func TestGitInflateMatchesZlib(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, level := range []int{zlib.NoCompression, zlib.BestSpeed, zlib.BestCompression, zlib.HuffmanOnly} {
		for _, n := range []int{0, 1, 300, 70000} {
			in := make([]byte, n)
			for i := range in {
				in[i] = "abcdefgh \n"[r.Intn(1+r.Intn(10))]
			}
			var b bytes.Buffer
			w, _ := zlib.NewWriterLevel(&b, level)
			_, _ = w.Write(in)
			_ = w.Close()
			packed := b.Bytes()
			out, err := gitInflate(bytes.NewReader(packed), n)
			if err != nil || !bytes.Equal(out, in) {
				t.Errorf("level %d, %d bytes: %v", level, n, err)
			}
			if _, err := gitInflate(bytes.NewReader(packed[:len(packed)-1]), n); err == nil {
				t.Errorf("level %d, %d bytes: a cut stream was read", level, n)
			}
			if n > 0 {
				if _, err := gitInflate(bytes.NewReader(packed), n-1); err == nil {
					t.Errorf("level %d, %d bytes: read past its bound", level, n)
				}
			}
		}
	}
}

func TestSourceImportIsNotUpstreamHistory(t *testing.T) {
	dir := kernelTree(t, map[string]string{"mm/slub.c": "void kfree(void *p)\n{\n}\n"}, map[string][]string{"mm/slub.c": {"kfree"}})
	adv := kernelAdv("import", "mm: slub: fix", "", gitRange(Event{Introduced: strings.Repeat("ab", 20)}, Event{Fixed: strings.Repeat("cd", 20)}))
	wantStatus(t, analyze(t, dir, nil, adv)["import"], StatusUnderInvestigation)
	adv.Affected[0].Ranges = append(adv.Affected[0].Ranges, Range{Type: "ECOSYSTEM", Events: []Event{{Introduced: "6.1.0"}, {Fixed: "6.8.3"}}})
	r := analyze(t, dir, nil, adv)["import"]
	wantStatus(t, r, StatusAffected)
	if r.ResolvedSource != "Makefile" || r.FixedVersion != "6.8.3" {
		t.Errorf("resolved by %q, fixed in %q", r.ResolvedSource, r.FixedVersion)
	}
}

func TestKernelVersionRanges(t *testing.T) {
	final, _ := parseKernelVersion("6.8.0")
	rc4, _ := parseKernelVersion("6.8.0-rc4")
	ev := func(evs ...Event) Affected {
		return Affected{Ranges: []Range{{Type: "ECOSYSTEM", Events: evs}}}
	}
	two := ev(Event{Introduced: "6.1.0"}, Event{Fixed: "6.6.9"}, Event{Introduced: "6.7.0"}, Event{Fixed: "6.8.2"})
	cases := []struct {
		name string
		aff  Affected
		v    kernelVersion
		want rangeVerdict
	}{
		{"in", ev(Event{Introduced: "6.6.0"}, Event{Fixed: "6.8.2"}), final, rangeVulnerable},
		{"before", ev(Event{Introduced: "5.15.0"}, Event{LastAffected: "6.7.9"}), final, rangeSafe},
		{"last", ev(Event{Introduced: "5.15.0"}, Event{LastAffected: "6.8.0"}), final, rangeVulnerable},
		{"fixed at final, final", ev(Event{Introduced: "0"}, Event{Fixed: "6.8"}), final, rangeSafe},
		{"fixed at final, rc", ev(Event{Introduced: "0"}, Event{Fixed: "6.8"}), rc4, rangeVulnerable},
		{"introduced in rc5", ev(Event{Introduced: "6.8-rc5"}), rc4, rangeSafe},
		{"second branch", two, final, rangeVulnerable},
		{"first branch of two", two, kernelVersion{ver: cv(6, 2, 0), rc: finalRelease, present: true}, rangeVulnerable},
		{"between branches", two, kernelVersion{ver: cv(6, 6, 20), rc: finalRelease, present: true}, rangeSafe},
		{"listed", Affected{Versions: []string{"6.8"}}, final, rangeVulnerable},
		{"listed rc", Affected{Versions: []string{"v6.8-rc4"}}, final, rangeSafe},
		{"listed rc on it", Affected{Versions: []string{"v6.8-rc4"}}, rc4, rangeVulnerable},
		{"bad bound", ev(Event{Introduced: "next"}), final, rangeUnknown},
		{"nothing stated", Affected{}, final, rangeUnknown},
	}
	for _, c := range cases {
		f := &firstParty{mkVer: c.v}
		if got, _ := f.versionVerdict([]Affected{c.aff}); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	dir := t.TempDir()
	putTestFiles(t, dir, map[string]string{"Makefile": "VERSION = 6\nPATCHLEVEL = 9\nSUBLEVEL = 0\nEXTRAVERSION = -rc4\n"})
	if v := readKernelMakefileVersion(dir); !v.present || v.raw != "6.9.0-rc4" || v.rc != 4 {
		t.Errorf("makefile version %+v", v)
	}
	putTestFiles(t, dir, map[string]string{"Makefile": "VERSION = 1.2.3\nall:\n\ttrue\n"})
	if v := readKernelMakefileVersion(dir); v.present {
		t.Errorf("a plain Makefile's version %+v is a kernel's", v)
	}
}

func cv(major, minor, patch int) lang.RuntimeVersion {
	return lang.RuntimeVersion{Major: major, Minor: minor, Patch: patch, Parts: 3}
}

func TestRepoAddresses(t *testing.T) {
	for _, s := range []string{stableLinux, "git@github.com:torvalds/linux.git", "https://github.com/Torvalds/Linux/", "ssh://git@github.com:22/torvalds/linux.git", "github.com/torvalds/linux"} {
		if got := normRepoURL(s); got != linuxRepo {
			t.Errorf("%s: %s", s, got)
		}
	}
	for s, want := range map[string]string{"path:abc": "", "": "", "git://Example.com/A/b.git": "example.com/a/b"} {
		if got := normRepoURL(s); got != want {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
}

func TestKernelSymbolsFilesAndScope(t *testing.T) {
	const layout = "fs/nfs/flexfilelayout/flexfilelayoutdev.c"
	files := map[string]string{
		layout:                   "void nfs4_ff_layout_prepare_ds(void)\n{\n}\n",
		"fs/nfs/caller.c":        "void ff_layout_read(void)\n{\n\tnfs4_ff_layout_prepare_ds();\n}\n",
		"fs/btrfs/disk-io.c":     "void btrfs_read_roots(void)\n{\n}\n",
		"mm/slub.c":              "void kfree(void *p)\n{\n}\n",
		"include/linux/rwonce.h": "#define READ_ONCE(x) (x)\n",
	}
	funcs := map[string][]string{
		layout: {"nfs4_ff_layout_prepare_ds"}, "fs/nfs/caller.c": {"ff_layout_read"}, "fs/btrfs/disk-io.c": {"btrfs_read_roots"},
		"mm/slub.c": {"kfree"}, "include/linux/rwonce.h": {"READ_ONCE", "WRITE_ONCE"},
	}
	for i := range 320 { // sorted before the match, past the old scan's cap
		funcs[fmt.Sprintf("fs/aaa/f%03d.c", i)] = nil
	}
	target, caller := symOf(layout, "nfs4_ff_layout_prepare_ds"), symOf("fs/nfs/caller.c", "ff_layout_read")
	dir := kernelTree(t, files, funcs, [2]graph.ID{caller, target})
	got := analyze(t, dir, nil,
		kernelAdv("sym", "NFSv4/flexfiles: fix race", "Use READ_ONCE() and WRITE_ONCE() in nfs4_ff_layout_prepare_ds()."),
		kernelAdv("trace", "nfs: fix crash", "RIP: 0010:nfs4_ff_layout_prepare_ds.isra.0+0x1f/0x90\n kfree+0x10/0x20"),
		kernelAdv("snake", "nfs: fix race", "The nfs4_ff_layout_prepare_ds helper races."),
		kernelAdv("old", "nfs: fix race", "nfs4_ff_layout_prepare_ds()", Range{Type: "ECOSYSTEM", Events: []Event{{Introduced: "5.15.0"}, {LastAffected: "6.7.9"}}}),
		kernelAdv("file", "btrfs: fix a leak", "The error path of fs/btrfs/disk-io.c:123 leaks."),
		kernelAdv("driver", "drm/amdgpu: fix ring race in drivers/gpu/drm/amd/amdgpu/amdgpu_ring.c", "Call kfree() once."),
		kernelAdv("driver-prefix", "wifi: ath11k: fix use after free", "Call kfree() once."),
		kernelAdv("subsys", "btrfs: fix a leak", "No function is named."),
		kernelAdv("home", "mm: slub: fix a race", "In kfree() the freelist races."),
	)
	for _, id := range []string{"sym", "trace", "snake"} {
		r := got[id]
		wantStatus(t, r, StatusAffected)
		if r.Stage != "stage2" || !slices.Equal(r.MatchedSymbols, []string{"nfs4_ff_layout_prepare_ds"}) {
			t.Errorf("%s: stage %s symbols %v", id, r.Stage, r.MatchedSymbols)
		}
		if len(r.CallPaths) != 1 || !slices.Equal(r.CallPaths[0], []string{string(caller), string(target)}) {
			t.Errorf("%s: call paths %v", id, r.CallPaths)
		}
	}
	wantStatus(t, got["old"], StatusNotAffected)
	wantStatus(t, got["file"], StatusAffected)
	if r := got["file"]; r.Stage != "stage2" || !slices.Equal(r.ProdFiles, []string{"fs/btrfs/disk-io.c"}) {
		t.Errorf("file fallback: %+v", r)
	}
	for _, id := range []string{"driver", "driver-prefix"} {
		wantStatus(t, got[id], StatusUnderInvestigation)
		if len(got[id].MatchedSymbols)+len(got[id].ProdFiles) != 0 {
			t.Errorf("%s blames %v %v", id, got[id].MatchedSymbols, got[id].ProdFiles)
		}
	}
	wantStatus(t, got["subsys"], StatusAffected)
	if got["subsys"].Stage != "stage1" {
		t.Errorf("subsystem fallback: %+v", got["subsys"])
	}
	wantStatus(t, got["home"], StatusAffected)
}

func TestGoldenAMIKernelPruning(t *testing.T) {
	files := map[string]string{
		"fs/Makefile": "obj-y := open.o\nobj-$(CONFIG_F2FS_FS)\t+= f2fs/\nobj-$(CONFIG_CIFS) += smb/\nobj-$(CONFIG_SMB_SERVER) += smb/\nobj-$(CONFIG_NFS_FS) += nfs/\n" +
			"obj-$(CONFIG_USERFAULTFD) += userfaultfd.o\nobj-$(CONFIG_DRM) += drm/\n",
		"fs/smb/Makefile":        "obj-$(CONFIG_CIFS) += client/\nobj-$(CONFIG_SMB_SERVER) += server/\n",
		unicodePath:              unicodeVuln,
		"fs/smb/client/conn.c":   "void cifs_reconnect_all(void)\n{\n}\n",
		"fs/f2fs/node.c":         "void f2fs_get_node(void)\n{\n}\n",
		"fs/nfs/inode.c":         "void nfs_get_node(void)\n{\n}\n",
		"fs/userfaultfd.c":       "void userfaultfd_move_page(void)\n{\n}\n",
		"kernel/bpf/core.c":      "#if defined(CONFIG_BPF_SYSCALL) /* gate */\nvoid bpf_map_probe(void)\n{\n}\n#else\nvoid bpf_stub_probe(void)\n{\n}\n#endif\nvoid bpf_always_there(void)\n{\n}\n",
		"mm/uffd.c":              "#include <linux/mm.h>\n#if IS_ENABLED(CONFIG_USERFAULTFD)\nvoid uffd_whole_file(void)\n{\n}\n#endif\n",
		"mm/early.c":             "int mm_early_return(int a)\n{\n\tint ret;\n\n\tif (!IS_ENABLED(CONFIG_USERFAULTFD))\n\t\treturn 0;\n\treturn a;\n}\n",
		"drivers/Makefile":       "obj-$(CONFIG_WLAN) += net/\n",
		"drivers/net/wireless/x": "",
	}
	funcs := map[string][]string{
		unicodePath: {"smb_strndup_from_utf16"}, "fs/smb/client/conn.c": {"cifs_reconnect_all"}, "fs/f2fs/node.c": {"f2fs_get_node"},
		"fs/nfs/inode.c": {"nfs_get_node"}, "fs/userfaultfd.c": {"userfaultfd_move_page"},
		"kernel/bpf/core.c": {"bpf_map_probe", "bpf_stub_probe", "bpf_always_there"}, "mm/uffd.c": nil, "mm/early.c": {"mm_early_return"},
	}
	dir := kernelTree(t, files, funcs)
	advs := []Advisory{
		kernelAdv("ksmbd", "ksmbd: fix oob", "in smb_strndup_from_utf16()"),
		kernelAdv("ksmbd-subsys", "ksmbd: fix oob", ""),
		kernelAdv("f2fs", "f2fs: fix oob", "in f2fs_get_node()"),
		kernelAdv("client", "smb: client: fix oob", "in cifs_reconnect_all()"),
		kernelAdv("nfs", "nfs: fix oob", "in nfs_get_node()"),
		kernelAdv("object", "fix oob", "in userfaultfd_move_page()"),
		kernelAdv("ifdef", "bpf: fix oob", "in bpf_map_probe()"),
		kernelAdv("else", "bpf: fix oob", "in bpf_stub_probe()"),
		kernelAdv("both", "bpf: fix oob", "in bpf_map_probe() and bpf_always_there()"),
		kernelAdv("whole", "fix oob", "in mm/uffd.c"),
		kernelAdv("early", "mm: fix oob", "in mm_early_return()"),
		kernelAdv("wifi", "wifi: ath11k: fix oob", ""),
		kernelAdv("unstated", "drm: fix oob", "in fs/drm/ring.c"),
	}
	off := &AMIConfig{KernelConfigs: map[string]bool{"KSMBD": false, "CONFIG_F2FS_FS": false, "CONFIG_NFS_FS": true,
		"CONFIG_BPF_SYSCALL": false, "CONFIG_USERFAULTFD": false, "CONFIG_WLAN": false}}
	got := analyze(t, dir, off, advs...)
	for id, cfg := range map[string]string{"ksmbd": "CONFIG_KSMBD=n", "ksmbd-subsys": "CONFIG_KSMBD=n", "f2fs": "CONFIG_F2FS_FS=n",
		"object": "CONFIG_USERFAULTFD=n", "ifdef": "CONFIG_BPF_SYSCALL=n", "whole": "CONFIG_USERFAULTFD=n", "early": "CONFIG_USERFAULTFD=n", "wifi": "CONFIG_WLAN=n"} {
		r := got[id]
		wantStatus(t, r, StatusNotAffected)
		if !r.AMIFiltered || r.Stage != "ami" || !strings.Contains(r.AMIReason, cfg) || r.Justification != JustificationNotInExecutePath {
			t.Errorf("%s: %+v, want filtered by %s", id, r, cfg)
		}
	}
	for _, id := range []string{"client", "nfs", "else", "both"} {
		wantStatus(t, got[id], StatusAffected)
	}
	wantStatus(t, got["unstated"], StatusUnderInvestigation)
	for id, r := range analyze(t, dir, &AMIConfig{KernelConfigs: map[string]bool{"CONFIG_CIFS": false}}, advs...) {
		if want := id == "client"; r.AMIFiltered != want {
			t.Errorf("with only CIFS off, %s: filtered=%v", id, r.AMIFiltered)
		}
	}
}

func TestKleeneConditions(t *testing.T) {
	k := newKconfigTree("", AMIProfile{KernelConfigs: map[string]bool{"CONFIG_N": false, "CONFIG_N2": false, "CONFIG_ON": true, "CONFIG_Y": true},
		KernelBuiltin: map[string]bool{"CONFIG_Y": true}})
	for expr, want := range map[string]kleene{
		"defined(CONFIG_N) || defined(CONFIG_N2)":    kFalse,
		"defined(CONFIG_N) || defined(CONFIG_ON)":    kUnknown,
		"defined(CONFIG_N) || IS_ENABLED(CONFIG_ON)": kTrue,
		"defined(CONFIG_N) || defined(CONFIG_GONE)":  kUnknown,
		"defined CONFIG_N && defined(CONFIG_GONE)":   kFalse,
		"defined(CONFIG_Y)":                          kTrue,
		"defined(CONFIG_ON)":                         kUnknown, // may be a module
		"!defined(CONFIG_N)":                         kTrue,
		"!(IS_ENABLED(CONFIG_N) || defined(FOO))":    kUnknown,
		"IS_ENABLED(CONFIG_N) == 0":                  kTrue,
		"IS_ENABLED(CONFIG_N) != 0":                  kFalse,
		"IS_BUILTIN(CONFIG_ON)":                      kUnknown,
		"IS_MODULE(CONFIG_N)":                        kFalse,
		"defined(CONFIG_N_MODULE)":                   kFalse,
		"CONFIG_N":                                   kFalse,
		"0":                                          kFalse,
		"1":                                          kTrue,
		"CONFIG_N ? 1 : 0":                           kUnknown,
		"CONFIG_N + 1":                               kUnknown,
		"CONFIG_N << 2":                              kUnknown,
		"CONFIG_N < 2":                               kUnknown,
		"GCC_VERSION >= 5 && defined(CONFIG_N)":      kFalse,
		"__has_attribute(x(y)) || defined(CONFIG_Y)": kTrue,
		"(defined(CONFIG_N)":                         kUnknown,
	} {
		if got, _ := k.condition(expr); got != want {
			t.Errorf("%s: %d, want %d", expr, got, want)
		}
	}
}

func TestMakefileGuards(t *testing.T) {
	dir := t.TempDir()
	putTestFiles(t, dir, map[string]string{
		"d/Makefile": "obj-$(CONFIG_A) += one.o two.o \\\n\tthree.o # four.o\nobj-$(CONFIG_B) += two.o\nobj-y += plain.o $(core-y)\n" +
			"core-y := core.o\ncore-$(CONFIG_A) += extra.o\nobj-$(CONFIG_A) += mod.o\nmod-y := part.o shared.o\nobj-$(CONFIG_B) += mod2.o\nmod2-objs := shared.o\n" +
			"mod2-$(CONFIG_A) += opt.o\nobj-$(CONFIG_A)$(CONFIG_B) += cat.o\nobj-$(if $(CONFIG_A),,y) += inverted.o\nloose := loose.o\nobj-$(CONFIG_A) += loose.o\n",
		"o/Makefile": "obj-$(CONFIG_A) += one.o\nobj-y += $(patsubst %,%.o,$(names))\n",
	})
	check := func(cfgs map[string]bool, want ...string) {
		t.Helper()
		k := newKconfigTree(dir, AMIProfile{Configured: true, KernelConfigs: cfgs})
		var got []string
		for _, stem := range []string{"cat", "core", "extra", "four", "inverted", "loose", "one", "opt", "part", "plain", "shared", "three", "two"} {
			if _, off := k.isFileDisabledByMakefile("d/" + stem + ".c"); off {
				got = append(got, stem)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%v: off %v, want %v", cfgs, got, want)
		}
		if _, off := k.isFileDisabledByMakefile("o/one.c"); off {
			t.Error("a Makefile with names this cannot read rules a file out")
		}
	}
	check(map[string]bool{"CONFIG_A": false}, "extra", "one", "opt", "part", "three")
	check(map[string]bool{"CONFIG_A": false, "CONFIG_B": false}, "cat", "extra", "one", "opt", "part", "shared", "three", "two")
	check(map[string]bool{"CONFIG_A": true, "CONFIG_C": false})
}

func TestReadAMIConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ami-profile.json")
	if err := os.WriteFile(p, []byte(`{"target_arch":"arm64","target_os":"linux","target_glibc":"2.34","kernel_release":"6.8.0-aws",
		"kernel_configs":{" KSMBD ":false,"CONFIG_A":"y","CONFIG_B":"m","CONFIG_C":"n","CONFIG_D":"is not set","CONFIG_E":true,"CONFIG_F":"maybe","CONFIG_G":null},
		"ami_ids":["ami-1","ami-2"],"instance_count":7,"extra":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadAMIConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"CONFIG_KSMBD": false, "CONFIG_SMB_SERVER": false, "CONFIG_A": true, "CONFIG_B": true, "CONFIG_C": false, "CONFIG_D": false, "CONFIG_E": true}
	if fmt.Sprint(cfg.KernelConfigs) != fmt.Sprint(want) || fmt.Sprint(cfg.KernelBuiltin) != "map[CONFIG_A:true]" {
		t.Errorf("configs %v builtin %v", cfg.KernelConfigs, cfg.KernelBuiltin)
	}
	if cfg.KernelRelease != "6.8.0-aws" || len(cfg.AMIIDs) != 2 || cfg.InstanceCount != 7 || cfg.TargetArch != "arm64" {
		t.Errorf("profile %+v", cfg)
	}
	needs := Advisory{ID: "x", Affected: []Affected{{EcosystemSpecific: &EcosystemSpec{Kernel: []string{"CONFIG_UNSTATED"}}}}}
	prof, err := LoadAMIProfile("", &cfg)
	if err != nil {
		t.Fatal(err)
	}
	if off, why := FilterAdvisoryByAMI(needs, prof); off {
		t.Errorf("an option the profile does not state is off: %s", why)
	}
}

func TestCFuncBodies(t *testing.T) {
	src := "/* foo() { */\nstruct s {\n\tint a;\n};\nstatic int __attribute__((cold)) one(int a)\n{\n\tif (a) {\n\t\treturn '}';\n\t}\n\treturn \"{\"[0];\n}\n" +
		"static const struct ops o = {\n\t.f = one,\n};\n#ifdef X\nvoid two(void)\n#else\nvoid two(int a)\n#endif\n{\n#ifdef X\n\tif (1) {\n#else\n\tif (2) {\n#endif\n\t}\n}\nSYSCALL_DEFINE1(three, int, a)\n{\n}\n"
	got := cFuncBodies(src)
	names := make([]string, 0, len(got))
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"one", "sys_three", "two"}) {
		t.Errorf("functions %v", names)
	}
}
