package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/spend"
	"github.com/altrace-ai/rashomon/v2/internal/spotlight"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
	"github.com/altrace-ai/rashomon/v2/internal/trace/claudecode"
	"github.com/altrace-ai/rashomon/v2/internal/trace/readers"
	"github.com/altrace-ai/rashomon/v2/internal/xray"
)

// mineOptions is what `learn mine` was asked for.
type mineOptions struct {
	days   int
	budget time.Duration
	// agent is whose sessions are read: a reader's name (readers.All), or
	// mineAll.
	agent string
	// mode is the delivery mode proposed lessons get: preventive or corrective.
	mode      string
	spotlight string
	asJSON    bool
}

// cmdLearnMine is `rashomon learn mine [--days N] [--budget DURATION]
// [--agent NAME]` (docs/autosteer/LEARNING.md, section 5.1): the mistakes in
// this project's transcripts of the last N days, Claude Code's unless --agent
// names another agent or all of them, kept in the project's learning state,
// and the lessons they make candidates of, added at proposed. Each
// transcript is read from where the last run stopped, and only read: no model
// and no connection. It keeps text drawn from the person's sessions, so an
// agent session is refused; the lessons it adds reach an agent only once a
// person approves them at a terminal, as any lesson does. --budget stops the
// reading after that long (a Go duration, "2s"); none is no limit.
func cmdLearnMine(args []string, stdout io.Writer) error {
	if s := selfguard.AgentSignal(os.Getenv); s != "" {
		return selfguard.Refusal(s, "the miner keeps text drawn from your sessions", "learn mine", "written")
	}
	if err := refuseRecent("the miner keeps text drawn from your sessions", "learn mine", "written"); err != nil {
		return err
	}
	o, err := mineArgs(args)
	if err != nil {
		return err
	}
	if err := refuseLearnOff(); err != nil {
		return err
	}
	// The sessions are this checkout's (baseline.Key), so a run from a
	// subdirectory reads all of them. The ledger they are kept in is the
	// repository's (learn.ProjectDir): a run in each clone adds to one.
	root, spelled, err := mineRoot()
	if err != nil {
		return err
	}
	l, err := openLedgerSaying(stdout)
	if errors.Is(err, store.ErrNoStore) {
		_, err = fmt.Fprintln(stdout, "nothing has been recorded here, so there is nothing to mine into")
		return err
	}
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir() // "" still refuses a filesystem root
	found, err := findMined(time.Now(), o, xray.Repository(home, root), root, spelled)
	if err != nil {
		return err
	}
	res, err := learn.Mine(l, found.sources(), learn.MineOptions{Budget: o.budget, Read: claudecode.ReadContent, Mode: o.mode})
	if err != nil {
		return err
	}
	var spotRes *spotlight.DemuxResult
	if o.spotlight != "" {
		sr, err := runMineSpotlight(root, o.spotlight)
		if err != nil {
			return err
		}
		spotRes = &sr
	}
	if o.asJSON {
		doc := struct {
			learn.MineResult
			Spotlight *spotlight.DemuxResult `json:"spotlight,omitempty"`
		}{MineResult: res, Spotlight: spotRes}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if err := res.Write(stdout); err != nil {
		return err
	}
	if spotRes != nil {
		if err := spotlight.FormatFlowCards(stdout, *spotRes); err != nil {
			return err
		}
	}
	found.writeLeftOut(stdout)
	return nil
}

func runMineSpotlight(root, logPath string) (spotlight.DemuxResult, error) {
	anchors, err := spotlight.ExtractDir(root)
	if err != nil {
		return spotlight.DemuxResult{}, err
	}
	f, err := regfile.Open(logPath)
	if err != nil {
		return spotlight.DemuxResult{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	return spotlight.DemuxLog(f, anchors)
}

// mineRoot is the project the working directory is in, refused where it is too
// wide to be one (baseline.WideRoot, with the home folder's links resolved and
// as it is spelled): a home folder kept in git for its dotfiles is the checkout
// of every directory below it that has none, and with no git a run there would
// still take in, of the other agents' sessions, those of every project. It is
// returned with its links resolved and as the working directory spells it: an
// agent names its folder for a directory by the spelling it was started with.
func mineRoot() (root, spelled string, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	root = baseline.Key(cwd)
	home, _ := os.UserHomeDir() // "" still refuses a filesystem root
	for _, h := range []string{home, baseline.Resolve(home)} {
		if why := baseline.WideRoot(root, h); why != "" {
			return "", "", fmt.Errorf("learn mine: %s %s, so the sessions under it are not one project's; run it in the project's own directory", root, why)
		}
	}
	return root, xray.Spelled(cwd, root), nil
}

// minedFile is one transcript to mine and when it was last written.
type minedFile struct {
	learn.MineSource
	mtime time.Time
}

// minedFiles is the transcripts of a run, and what it passed over: those
// begun outside this project, those older than the window, the files and
// folders that could not be read, and why an agent's folder could not be
// looked in.
type minedFiles struct {
	files                 []minedFile
	others, stale, unread int
	unlisted              error
}

// sources is the transcripts oldest first, whichever agent wrote them, so that
// each is read against the passing outputs of the sessions before it.
func (m minedFiles) sources() []learn.MineSource {
	files := slices.Clone(m.files)
	slices.SortStableFunc(files, func(a, b minedFile) int { return a.mtime.Compare(b.mtime) })
	out := make([]learn.MineSource, len(files))
	for i, f := range files {
		out[i] = f.MineSource
	}
	return out
}

func (m minedFiles) writeLeftOut(w io.Writer) {
	if m.others > 0 {
		fmt.Fprintf(w, "%d transcripts begun elsewhere were not mined: any work here in them is not counted\n", m.others)
	}
	if m.stale > 0 {
		fmt.Fprintf(w, "%d transcripts older than that were not read\n", m.stale)
	}
	if m.unread > 0 {
		fmt.Fprintf(w, "%d files or folders could not be read and are not counted\n", m.unread)
	}
	if m.unlisted != nil {
		fmt.Fprintf(w, "some sessions could not be looked for: %v\n", m.unlisted)
	}
}

// findMined lists the transcripts of root's sessions the run is asked for.
// Claude Code's alone, the default, are looked for in its own config directory
// (settings.ConfigDir). Every other agent's, and Claude Code's beside them, are
// the X-Ray's: under the home folder, tied to root by the directory or the
// files each session records. CLAUDE_CONFIG_DIR says Claude Code's are
// elsewhere, which the X-Ray does not follow, so where it is set they are
// looked for there as the default run does. A run for every agent goes on past
// a directory there it cannot list, and says so (unlisted); a run for Claude
// Code alone has nothing else to read and fails. root is the project with its
// links resolved, and spelled as the person spells it (mineRoot). repo is the
// repository root is a checkout of: a session begun in any of its checkouts is
// the project's, and of a session only the steps recorded in one are mined.
func findMined(now time.Time, o mineOptions, repo xray.Repo, root, spelled string) (minedFiles, error) {
	var m minedFiles
	own := o.agent == mineClaude || o.agent == mineAll && os.Getenv("CLAUDE_CONFIG_DIR") != ""
	if own {
		files, stale, unread, err := mainTranscripts(now, o.days)
		if err != nil && o.agent != mineAll {
			return m, err
		}
		m.unlisted = err
		m.stale, m.unread = stale, unread
		may := map[string]bool{} // by folder: mayBegin asks the disk
		for _, f := range files {
			folder := filepath.Base(filepath.Dir(f.Path))
			if _, asked := may[folder]; !asked {
				may[folder] = mayBegin(repo.Checkouts, folder)
			}
			if !may[folder] {
				m.others++
				continue
			}
			mine, err := claudeSessionOf(repo, root, f.Path)
			if err != nil {
				m.unread++
				continue
			}
			if mine == "" {
				m.others++
				continue
			}
			m.files = append(m.files, minedFile{learn.MineSource{Path: f.Path, Session: f.Session, Root: mine, Holds: repo.Holds}, f.mtime})
		}
	}
	if o.agent == mineClaude {
		return m, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return m, err
	}
	// Discover takes in the linked worktrees from the main checkout alone.
	if !xray.SameDir(repo.Main, root) {
		spelled = repo.Main
	}
	found, err := xray.Discover(home, spelled, xray.Query{Since: spend.WindowStart(now, o.days), Skip: func(agent string) bool {
		return o.agent != mineAll && agent != o.agent || own && agent == mineClaude
	}})
	m.unlisted = errors.Join(m.unlisted, err)
	m.others, m.stale, m.unread = m.others+found.Others, m.stale+found.Stale, m.unread+found.Unread
	for _, f := range found.Files {
		info, err := os.Stat(f.Path)
		if err != nil {
			m.unread++
			continue
		}
		src := sourceOf(f)
		src.Holds = repo.Holds
		m.files = append(m.files, minedFile{src, info.ModTime()})
	}
	return m, nil
}

// errNoHead is a transcript whose first record is longer than mineHead, so the
// directory it records was not read.
var errNoHead = errors.New("the first record is too long to say whose session it is")

// claudeSessionOf is the checkout the session of the Claude Code transcript at
// path began in, as the session spells it, "" where it began in none of the
// repository's. Its folder is named for the directory it began in, which says
// only that it may be the project's (mayBegin, which the caller asks first: a
// transcript whose folder cannot be is not opened). The directory the session
// records says which. In a repository it is any directory of a checkout but one
// inside a submodule or a clone there, which is a project of its own; with no
// git, root alone is (baseline.KeyOf). A session that records none is the
// project's where the folder has a checkout's very name. The error is of a file
// that could not be read to tell.
func claudeSessionOf(repo xray.Repo, root, path string) (string, error) {
	f, err := regfile.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	cwd, steps := "", 0
	named := func() bool { return cwd != "" }
	if _, err := claudecode.ReadContent(untilReader{io.LimitReader(f, mineHead), named}, func(s trace.Step) { cwd, steps = cmp.Or(cwd, s.Cwd), steps+1 }); err != nil {
		return "", err
	}
	if cwd != "" {
		if baseline.IsCheckout(repo.Main) || xray.SameDir(baseline.KeyOf(baseline.Resolve(cwd)), root) {
			return repo.Holds(cwd), nil
		}
		return "", nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if steps == 0 && info.Size() > mineHead {
		return "", errNoHead
	}
	name := folderNames(repo.Checkouts)
	for _, c := range repo.Checkouts {
		if name(filepath.Base(filepath.Dir(path))) == name(c) {
			return c, nil
		}
	}
	return "", nil
}

// folderNames is claudeProjectDir for the directories checkouts are among. On a
// disk that does not tell the case of letters apart, /w/App and /w/app are one
// directory whose sessions are kept under two names, so there the names are
// compared in one case. A name so made is made again unchanged, so a folder's
// own is given the same way.
func folderNames(checkouts []string) func(dir string) string {
	for _, c := range checkouts {
		other := strings.ToUpper(c)
		if other == c {
			other = strings.ToLower(c)
		}
		if other != c && xray.SameDir(c, other) {
			return func(dir string) string { return strings.ToLower(claudeProjectDir(dir)) }
		}
	}
	return claudeProjectDir
}

// mayBegin says whether folder, one under Claude Code's projects/, may hold
// sessions begun in one of checkouts, so that no other is opened to find out.
// A folder is named for a directory with a dash for each character that is no
// letter or digit, so one name can be of several directories: my_app, my-app
// and my/app. The answer is by the first of these that holds:
//
//   - The folder has a checkout's very name: it may.
//   - It does not even go on after one with a dash: it may not.
//   - It goes on after one, so it is of a directory below the checkout or of
//     one beside it (app/2 and app-2), and the disk is asked which there is.
//     One below: it may.
//   - The name is of a directory beside a checkout, or of a repository inside
//     one: it may not, for the transcript may be another project's.
//   - No directory there has the name; it is gone, which says nothing: it may.
func mayBegin(checkouts []string, folder string) bool {
	name := folderNames(checkouts)
	folder = name(folder)
	if slices.ContainsFunc(checkouts, func(c string) bool { return folder == name(c) }) {
		return true
	}
	named, below, outside := false, false, false
	for _, c := range checkouts {
		rest, ok := strings.CutPrefix(folder, name(c))
		if !ok || !strings.HasPrefix(rest, "-") {
			continue
		}
		in, out := namedBelow(c, rest, checkouts, name)
		named, below, outside = true, below || in, outside || out || namedBeside(c, folder, checkouts, name)
	}
	return named && (below || !outside)
}

// isOneOf is whether dir is one of checkouts, however it is spelled.
func isOneOf(dir string, checkouts []string) bool {
	return slices.ContainsFunc(checkouts, func(c string) bool { return xray.SameDir(c, dir) })
}

// namedBelow walks the directories below dir that rest names, a folder's name
// after dir's own: in is true where one of them is the whole of it, and out
// where the way to it enters a repository that is not one of checkouts.
func namedBelow(dir, rest string, checkouts []string, name func(string) string) (in, out bool) {
	entries, _ := os.ReadDir(dir) // a directory that does not list names nothing
	for _, e := range entries {
		after, ok := strings.CutPrefix(rest, "-"+name(e.Name()))
		if !e.IsDir() || !ok || after != "" && after[0] != '-' {
			continue
		}
		child := filepath.Join(dir, e.Name())
		switch {
		case baseline.IsCheckout(child) && !isOneOf(child, checkouts):
			out = true
		case after == "":
			in = true
		default:
			i, o := namedBelow(child, after, checkouts, name)
			in, out = in || i, out || o
		}
	}
	return in, out
}

// namedBeside says that folder is named for a directory beside the checkout c,
// or for one below such a directory.
func namedBeside(c, folder string, checkouts []string, name func(string) string) bool {
	entries, _ := os.ReadDir(filepath.Dir(c))
	for _, e := range entries {
		d := filepath.Join(filepath.Dir(c), e.Name())
		of := name(d)
		if e.IsDir() && strings.HasPrefix(of, name(c)+"-") && (folder == of || strings.HasPrefix(folder, of+"-")) && !isOneOf(d, checkouts) {
			return true
		}
	}
	return false
}

// untilReader is r up to the read after done is true, so a reader with no way to
// stop early stops there.
type untilReader struct {
	r    io.Reader
	done func() bool
}

func (u untilReader) Read(p []byte) (int, error) {
	if u.done() {
		return 0, io.EOF
	}
	return u.r.Read(p)
}

// mineHead is how much of a file is read for the session and the directory it
// names: a Codex file names both on its first line, which holds the agent's
// instructions too.
const mineHead = 256 << 10

// sourceOf is f to mine, by its agent's reader. The miner reads a file in
// parts, from its mark on, and a part need not hold the line that names the
// session and the directory; Cursor's and Antigravity's files name neither. A
// step that lacks one is given the file's own, so that an episode has the same
// id and the same key whichever part it is read from.
func sourceOf(f xray.File) learn.MineSource {
	named := sync.OnceValues(func() (session, cwd string) {
		session, cwd = pathSession(f.Path), f.Root
		file, err := regfile.Open(f.Path)
		if err != nil {
			return session, cwd
		}
		defer file.Close() //nolint:errcheck // read only
		first := true
		f.Reader.Read(io.LimitReader(file, mineHead), func(s trace.Step) { //nolint:errcheck // a head that does not read names nothing
			if first {
				first, session, cwd = false, cmp.Or(s.Session, session), cmp.Or(s.Cwd, cwd)
			}
		})
		return session, cwd
	})
	return learn.MineSource{Path: f.Path, Session: pathSession(f.Path), Read: func(r io.Reader, fn func(trace.Step)) (int, error) {
		session, cwd := named()
		return f.Reader.Read(r, func(s trace.Step) {
			s.Session, s.Cwd = cmp.Or(s.Session, session), cmp.Or(s.Cwd, cwd)
			fn(s)
		})
	}}
}

// pathSession is the session a transcript's path names: the file's own name,
// or, for a client that keeps each conversation in a folder of its own and
// calls every transcript the same, that folder's.
func pathSession(path string) string {
	if dir, _, ok := strings.Cut(filepath.ToSlash(path), "/.system_generated/"); ok {
		return filepath.Base(dir)
	}
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

// The agents --agent takes beside those there is a reader for: every one, and
// the default.
const (
	mineAll    = "all"
	mineClaude = "claude-code"
)

// mineAgent is v if --agent takes it. The names are the reader table's, so an
// agent added there is one a run can be asked for.
func mineAgent(v string) (string, error) {
	var names []string
	for _, r := range readers.All() {
		names = append(names, r.Agent)
	}
	if v == mineAll || slices.Contains(names, v) {
		return v, nil
	}
	return "", fmt.Errorf("--agent takes %s or %s, got %q", strings.Join(names, ", "), mineAll, v)
}

// mineArgs reads --days N (replay's rule), --budget DURATION, --agent NAME,
// --mode MODE, --spotlight FILE and --json.
func mineArgs(args []string) (mineOptions, error) {
	o := mineOptions{days: auditDays, agent: mineClaude, mode: learn.ModePreventive}
	for i := 0; i < len(args); i++ {
		if args[i] == "--json" {
			o.asJSON = true
			continue
		}
		if args[i] != "--days" && args[i] != "--budget" && args[i] != "--agent" && args[i] != "--mode" && args[i] != "--spotlight" {
			return o, fmt.Errorf("unknown argument %q", args[i])
		}
		if i+1 >= len(args) {
			return o, fmt.Errorf("%s needs a value", args[i])
		}
		v := args[i+1]
		switch args[i] {
		case "--mode":
			if v != learn.ModePreventive && v != learn.ModeCorrective {
				return o, fmt.Errorf("--mode takes %s or %s, got %q", learn.ModePreventive, learn.ModeCorrective, v)
			}
			o.mode = v
		case "--agent":
			var err error
			if o.agent, err = mineAgent(v); err != nil {
				return o, err
			}
		case "--budget":
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				return o, fmt.Errorf("--budget needs a duration such as 2s, got %q", v)
			}
			o.budget = d
		case "--spotlight":
			if v == "" {
				return o, errors.New("--spotlight needs a log file path")
			}
			o.spotlight = v
		case "--days":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > spend.MaxDays {
				return o, fmt.Errorf("--days needs a whole number of days from 1 to %d, got %q", spend.MaxDays, v)
			}
			o.days = n
		}
		i++
	}
	return o, nil
}

// claudeProjectDir is the name of the folder under projects/ Claude Code keeps
// the sessions of a working directory in: the path with every character that
// is not a letter or a digit made a dash.
func claudeProjectDir(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, cwd)
}
