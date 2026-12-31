package hook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// Resolution is the configuration state as this process sees it, at the moment
// it looks. It is recorded, never recomputed later: a run is judged by what was
// true while it ran, so that detach cannot rewrite the past.
type Resolution struct {
	HookEntry string
	Probe     string
}

// InvocationInstalled reports that this process's own command line names an
// install (install.Marker), so watch wrote the entry that started it. cmd sets
// it before a hook runs. Such an entry was in a file, and where no file holds it
// now it was deleted, so it is never read as one passed with --settings.
var InvocationInstalled bool

// Resolve reads the user's settings file, this process's own plugin identity,
// and the probe marker.
//
// hook_entry is "present_settings" or "present_plugin" only when our entry
// for event is installed as watch installs it, or the plugin declares it,
// respectively -- never a bare "present": the two are different strengths of
// evidence and a coverage record that collapsed them would let the weaker one
// borrow the stronger one's credibility. An entry that exists but has been
// narrowed to "Bash", or given a timeout other than the one watch installs,
// is "absent" for coverage purposes, because that is what it is: a config
// under which most tool calls produce no record. That holds for both origins,
// because both go through the same check: install.Present puts a settings
// entry through intact(), and install.PluginPresent puts every group of the
// plugin's hooks.json through it before reading the command.
//
// The settings check is a fresh file read, trustworthy because Claude Code's
// own file watcher keeps hook edits current for a running session. The plugin
// check is NOT a fresh read of enabledPlugins -- see install.PluginPresent for
// why that would only prove "the file currently says enabled" and not "this
// session's hook set includes it" -- it is this process asking whether it is
// itself the plugin's own hook binary. That is evidence from where this
// process runs rather than a config file's opinion of itself -- stronger, but
// not proof: the same binary run by hand from inside the plugin says the same.
//
// This used to be a narrower claim: a session started under a settings file
// or a CLAUDE_CONFIG_DIR the probe does not read "records its declarations
// perfectly well and still reports hook_entry_absent... that is the right
// failure direction -- it under-claims -- but it means a temporary or
// side-loaded install cannot produce a verified report, by construction."
// That predicate has not been relaxed; it has been given a second thing it
// can honestly confirm. present_plugin means the probe read evidence from
// where this process runs -- self-identification, not a config file's opinion
// about itself -- that this session's hooks include ours. Evidence, not
// proof, for the reason above: a manual run from inside the plugin reads the
// same. A plugin install that merely SITS ON DISK, with no process running
// from it, still never reads present_plugin.
// The under-claim survives; what widened is what the probe is able to read.
//
// Every failure that lasts resolves to "unknown". That is a real answer and a
// worse one than either present value, which is the point: a handler that
// cannot read its own configuration must not claim to know it. A failure that
// does not last is a different thing and is retried; see loadEntries.
//
// Resolve knows no working directory, so it reads no project's settings;
// ResolveAt does.
func Resolve(st *store.Store, sessionID, event string) Resolution {
	return ResolveAt(st, sessionID, event, "")
}

// ResolveAt is Resolve for a session working in cwd. Where the user's file and
// the plugin both say absent, it asks whether another file Claude Code reads
// there holds the entry (installedInOtherSettings), and where none does, whether
// one passed with --settings ran (sideLoadedInvocation).
func ResolveAt(st *store.Store, sessionID, event, cwd string) Resolution {
	res := Resolution{HookEntry: store.EntryUnknown, Probe: store.ProbeUnknown}
	if fresh, err := st.ProbeFresh(sessionID); err == nil {
		res.Probe = store.ProbeAbsent
		if fresh {
			res.Probe = store.ProbeFresh
		}
	}

	settingsOK, settingsPresent := false, false
	if path, err := settings.UserPath(); err == nil {
		if entries, err := loadEntries(path, event); err == nil {
			settingsOK, settingsPresent = true, install.PresentIn(entries, st.InstallID(), event)
		}
	}
	pluginOK, pluginPresent := false, false
	if present, err := install.PluginPresent(event); err == nil {
		pluginOK, pluginPresent = true, present
	}

	switch {
	case settingsPresent:
		res.HookEntry = store.EntryPresentSettings
	case pluginPresent:
		res.HookEntry = store.EntryPresentPlugin
	case settingsOK && pluginOK:
		// Absent requires BOTH checks to have resolved, not either one: a
		// settings.json read that failed persistently while the plugin check
		// happened to resolve (negatively) still leaves this handler unable to
		// say whether OUR settings entry is there, and "absent" is a claim
		// about that specifically. Only when neither origin could be found,
		// with both actually checked, is the config genuinely absent rather
		// than partly unread.
		res.HookEntry = store.EntryAbsent
		if present, blocked := installedInOtherSettings(st, event, cwd); present {
			res.HookEntry = store.EntryPresentSettings
		} else if !blocked && sideLoadedInvocation(st, sessionID, "", res.Probe == store.ProbeFresh) {
			res.HookEntry = store.EntryPresentInvocation
		}
	}
	return res
}

// installedInOtherSettings reports whether the entry for event stands, whole, in
// the project's, its local or the managed settings: present. blocked is the
// answer that settles the entry as absent, so no weaker evidence is asked for.
//
// It never excuses an entry that was edited. A user's file that holds any entry
// of ours was installed by watch and has lost this one; so has a project's that
// holds others and not this. Inside a plugin's directory the plugin's own
// hooks.json is the answer. A file that does not read answers blocked.
func installedInOtherSettings(st *store.Store, event, cwd string) (present, blocked bool) {
	if inPlugin, err := install.InPlugin(); cwd == "" || err != nil || inPlugin {
		return false, true
	}
	loc, err := settings.DefaultLocations(cwd)
	if err != nil {
		return false, true
	}
	if _, some, err := oursIn(loc.User, st.InstallID(), event); err != nil || some {
		return false, true
	}
	edited := false
	for _, path := range []string{loc.Local, loc.Project, loc.Managed} {
		whole, some, err := oursIn(path, st.InstallID(), event)
		if err != nil {
			return false, true
		}
		if whole {
			return true, false
		}
		edited = edited || some
	}
	return false, edited
}

// sideLoadedInvocation reports that hooks passed with --settings run this
// session: the session start, the recorder and the post hook have each fired in
// it, phase's own among them. It is evidence and not a reading, since what
// matcher the passed entries have is in no file this handler can find, and so it
// asks for all three.
//
// The caller has found no entry of ours in any file. That is also what a watch
// install whose entries were all deleted looks like, so an install record that
// says watch wrote a settings file answers no, as does an entry that names its
// install (InvocationInstalled), and a record that does not read.
func sideLoadedInvocation(st *store.Store, sessionID, phase string, probeFresh bool) bool {
	if !probeFresh || InvocationInstalled {
		return false
	}
	if rec, err := store.ReadInstallRecord(st.Root()); err != nil || rec.PostSHA256 != "" || rec.SettingsExisted != nil {
		return false
	}
	fired := func(event string) bool {
		ok, err := st.Fired(sessionID, event)
		return err == nil && ok
	}
	return (phase == store.PhaseStart || fired(install.EventSessionStart)) &&
		(phase == store.PhaseCall || fired(install.EventPreToolUse)) &&
		(phase == store.PhasePost || fired(install.EventPostToolUse) || fired(FailureEvent)) &&
		!priorInstalledCoverage(st, sessionID)
}

var (
	covEntryOnce sync.Once
	covEntryKeys *jsonscan.KeySet
)

func coverageEntryKeySet() *jsonscan.KeySet {
	covEntryOnce.Do(func() { covEntryKeys = jsonscan.NewKeySet("hook_entry") })
	return covEntryKeys
}

// priorInstalledCoverage reports whether sessionID's coverage log already holds
// an entry from a settings file or plugin, or cannot be read: a session that
// started with a file or plugin entry and later lost it is never read as one
// passed with --settings.
func priorInstalledCoverage(st *store.Store, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	const maxCoverageScanBytes = 4 << 20
	f, err := regfile.OpenCapped(filepath.Join(st.RunDir(sessionID), store.FileCoverage), maxCoverageScanBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	defer f.Close() //nolint:errcheck // read-only
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 ||
			!bytes.Contains(line, []byte(store.EntryPresentSettings)) &&
				!bytes.Contains(line, []byte(store.EntryPresentPlugin)) {
			continue
		}
		var out [1]jsonscan.Span
		if jsonscan.Top(line, coverageEntryKeySet(), out[:]) != nil {
			continue
		}
		if entry, err := jsonscan.DecodeString(line, out[0]); err == nil &&
			(entry == store.EntryPresentSettings || entry == store.EntryPresentPlugin) {
			return true
		}
	}
	return sc.Err() != nil
}

// oursIn reads the settings file at path once: whether it holds our entry for
// event as watch installs it, its --install left out or naming this install,
// and whether it holds any entry of ours on any event.
func oursIn(path, installID, event string) (whole, some bool, err error) {
	doc, err := settings.Load(path)
	for attempt := 1; err != nil && attempt < settingsAttempts; attempt++ {
		time.Sleep(settingsRetryPause)
		doc, err = settings.Load(path)
	}
	if err != nil {
		return false, false, err
	}
	for _, e := range install.Events() {
		entries, err := doc.HookEntries(e)
		if err != nil {
			return false, false, err
		}
		some = some || install.OursOrUnmarkedIn(entries, installID, e)
		whole = whole || e == event && install.PresentOrUnmarkedIn(entries, installID, e)
	}
	return whole, some, nil
}

// How far loadEntries goes before it gives up.
const (
	settingsAttempts   = 3
	settingsRetryPause = 3 * time.Millisecond
)

// loadEntries reads one event's entries from the settings file, retrying a
// read that failed. It reads no more than those: every tool call makes this
// read, and a document of the whole file cost each of them for every entry
// installed on any other event.
//
// Claude Code and other tools rewrite this file during normal use, and a
// rewrite that is not atomic shows up here, for the instant it lasts, as a
// failed read or a parse of a half-written file. Resolving "unknown" on that
// instant costs the run and not just the call: one unverified call is enough
// to make the whole run unverified in report.
//
// The bound is as load-bearing as the retry. A file that is genuinely
// unreadable has to reach "unknown" rather than hold the hook open, and the
// first attempt is not preceded by a wait, so a healthy read pays nothing for
// this.
func loadEntries(path, event string) ([]json.RawMessage, error) {
	entries, err := settings.LoadHookEntries(path, event)
	for attempt := 1; err != nil && attempt < settingsAttempts; attempt++ {
		time.Sleep(settingsRetryPause)
		entries, err = settings.LoadHookEntries(path, event)
	}
	return entries, err
}

// entryEvent is the installed entry whose state a phase's coverage record
// reports. The post phase reports the PostToolUse entry: reading the recorder's
// entry there would let a run claim its executions were covered on the strength
// of an entry that records none of them.
func entryEvent(phase string) string {
	if phase == store.PhasePost {
		return install.EventPostToolUse
	}
	return install.EventPreToolUse
}

// BuildCoverage assembles the coverage record for one hook invocation. A
// failure reason from the invocation itself takes precedence over anything
// resolved from configuration; after that, the entry's state outranks the
// probe's, because an absent entry explains an absent probe and not the other
// way round.
func BuildCoverage(st *store.Store, sessionID, phase, reason, cwd string, now time.Time) store.Coverage {
	res := ResolveAt(st, sessionID, entryEvent(phase), cwd)
	if phase == store.PhaseStart {
		// This invocation is the probe; it has just marked itself.
		res.Probe = store.ProbeFresh
	}
	// This invocation is one of the three hooks sideLoadedInvocation asks for,
	// and its own marker is written after this record: without the phase the
	// first post would call itself unhooked.
	if res.HookEntry == store.EntryAbsent && sideLoadedInvocation(st, sessionID, phase, res.Probe == store.ProbeFresh) {
		if _, blocked := installedInOtherSettings(st, entryEvent(phase), cwd); !blocked {
			res.HookEntry = store.EntryPresentInvocation
		}
	}

	// A cwd no file can be opened at is left out, and said so (REC-52).
	if len(cwd) > store.MaxPathBytes {
		cwd = ""
		if reason == "" {
			reason = store.ReasonRecordOversize
		}
	}
	if reason == "" {
		switch {
		case res.HookEntry == store.EntryAbsent:
			reason = store.ReasonHookEntryAbsent
		case res.HookEntry == store.EntryUnknown:
			reason = store.ReasonHookEntryUnresolved
		case res.Probe == store.ProbeAbsent:
			reason = store.ReasonProbeAbsent
		case res.Probe == store.ProbeUnknown:
			reason = store.ReasonProbeUnresolved
		}
	}

	state := store.StateVerified
	if reason != "" {
		state = store.StateUnverified
	}
	return store.Coverage{
		Type:          store.TypeCoverage,
		SchemaVersion: store.SessionSchemaVersion,
		RecordedAtMS:  now.UnixMilli(),
		SessionID:     sessionID,
		InstallID:     st.InstallID(),
		Phase:         phase,
		State:         state,
		Reason:        nilIfEmpty(reason),
		HookEntry:     res.HookEntry,
		Probe:         res.Probe,
		CWD:           cwd,
	}
}
