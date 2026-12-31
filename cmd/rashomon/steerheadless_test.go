package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/consent"
	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// headlessVar is the variable that once stood for steer_headless. Nothing reads
// it, and the rows that set it say so.
const headlessVar = "RASHOMON_STEER_HEADLESS"

// headlessRoot is a store root whose config.json holds body, or has none.
func headlessRoot(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(root, store.FileConfig), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestHeadless_TheEnvReadsTheOptIn: the steer port carries steer_headless where
// the session is one nobody watches, on unless config.json sets it off, and
// with it the mirror of claude -p and of a surface that could not be read
// counts as read. RASHOMON_STEER_HEADLESS is no switch: a repository's
// committed settings can set a variable for every session opened in it, so it
// does not turn back on what the person turned off. A session at a prompt
// carries nothing, whatever is set, and a harness rashomon does not speak to
// gets nothing. Break: open the mirror with the switch off, read a config that
// does not parse as a yes, or read the variable again.
func TestHeadless_TheEnvReadsTheOptIn(t *testing.T) {
	const on, off = `{"steer_headless":true}`, `{"steer_headless":false}`
	for _, tc := range []struct {
		name             string
		id               harness.ID
		surface          harness.Surface
		ci, env, config  string
		headless, mirror bool
	}{
		{"claude -p, nothing set", harness.ClaudeCode, harness.SurfaceSDK, "", "", "", true, true},
		{"claude -p, the config", harness.ClaudeCode, harness.SurfaceSDK, "", "", on, true, true},
		{"claude -p under CI, nothing set", harness.ClaudeCode, harness.SurfaceSDK, "true", "", "", true, true},
		{"claude -p, the config says false", harness.ClaudeCode, harness.SurfaceSDK, "", "", off, false, false},
		{"claude -p, the config says false, the variable 1", harness.ClaudeCode, harness.SurfaceSDK, "", "1", off, false, false},
		{"claude -p under CI, the config says false, the variable 1", harness.ClaudeCode, harness.SurfaceSDK, "true", "1", off, false, false},
		{"claude -p, a config that does not parse", harness.ClaudeCode, harness.SurfaceSDK, "", "", `{"steer_headless":true`, false, false},
		{"claude -p, another switch has a wrong value", harness.ClaudeCode, harness.SurfaceSDK, "", "", `{"edit_marks":1}`, true, true},
		{"claude -p, steer_headless has a wrong value", harness.ClaudeCode, harness.SurfaceSDK, "", "", `{"steer_headless":1}`, false, false},
		{"claude -p, broken outer config JSON", harness.ClaudeCode, harness.SurfaceSDK, "", "", `{`, false, false},
		{"CI at a prompt, nothing set", harness.ClaudeCode, harness.SurfaceCLI, "true", "", "", true, true},
		{"CI at a prompt, the config says false", harness.ClaudeCode, harness.SurfaceCLI, "true", "", off, false, true},
		{"a session at a prompt, both", harness.ClaudeCode, harness.SurfaceCLI, "", "1", on, false, true},
		{"an unread surface under CI, nothing set", harness.ClaudeCodePresumed, harness.SurfaceUnknown, "true", "", "", true, true},
		{"an unread surface under CI, the config says false", harness.ClaudeCodePresumed, harness.SurfaceUnknown, "true", "1", off, false, false},
		{"another harness, both", harness.Codex, harness.SurfaceSDK, "", "1", on, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CI", tc.ci)
			t.Setenv(headlessVar, tc.env)
			got := steerEnv(harness.Identity{ID: tc.id, Surface: tc.surface}, time.Unix(0, 0), headlessRoot(t, tc.config))
			if got.Headless != tc.headless || got.MirrorInBand != tc.mirror {
				t.Errorf("headless %v, mirror %v; want %v, %v", got.Headless, got.MirrorInBand, tc.headless, tc.mirror)
			}
		})
	}
}

// TestHeadless_TheStopIsRoutedUnderTheOptIn: under CI the Stop's continue is
// routed as unattended, and carries steer_headless as the person has it, so the
// router keeps or sends it. claude -p's Stop, and one under CI whose surface could
// not be read, routes none unless
// continue_headless is on, since the turn it adds is billed to a run nobody is
// at. Break: build the Stop's context without the port's switch, or let
// steer_headless alone continue claude -p.
func TestHeadless_TheStopIsRoutedUnderTheOptIn(t *testing.T) {
	for _, c := range []struct {
		name, entrypoint, ci, config string
		routed                       int
		headless                     bool
	}{
		{"CI, nothing set", "cli", "true", "", 1, true},
		{"CI, steer_headless false", "cli", "true", `{"steer_headless":false}`, 1, false},
		{"CI, an unread surface, nothing set", "", "true", "", 0, false},
		{"CI, an unread surface, continue_headless", "", "true", `{"continue_headless":true}`, 1, true},
		{"claude -p, nothing set", "sdk-cli", "", "", 0, false},
		{"claude -p under CI, nothing set", "sdk-cli", "true", "", 0, false},
		{"claude -p, steer_headless true", "sdk-cli", "", `{"steer_headless":true}`, 0, false},
		{"claude -p, continue_headless", "sdk-cli", "", `{"continue_headless":true}`, 1, true},
		{"claude -p, continue_headless, continue_untested false", "sdk-cli", "", `{"continue_headless":true,"continue_untested":false}`, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newContinueEnv(t)
			t.Setenv("CLAUDE_CODE_ENTRYPOINT", c.entrypoint)
			t.Setenv("CI", c.ci)
			t.Setenv(headlessVar, "1")
			if c.config != "" {
				lswConfig(t, e.root, c.config)
			}
			e.edit("p1", "t1")
			e.stop("p1", "Done.", false)
			if len(e.routed) != c.routed {
				t.Fatalf("routed %d calls, want %d", len(e.routed), c.routed)
			}
			if c.routed == 1 && (e.routed[0].Attendance != steer.AttendanceUnattended || e.routed[0].Headless != c.headless) {
				t.Errorf("routed %+v, want it unattended, headless %v", e.routed[0], c.headless)
			}
		})
	}
}

// TestHeadless_TheFirstRunIsRecordedOnce: the first SessionStart of a claude -p
// run whose hook no install wrote appends one first_run_notice record of this
// build's scope and steer disclosure, which is no accept, and the next appends
// none. A session at a prompt, another phase, an entry of watch's, and a store
// that has a consent.json, one no reader counts a line of included, append
// nothing. Break: record it over a person's withdrawal.
func TestHeadless_TheFirstRunIsRecordedOnce(t *testing.T) {
	sdk := harness.Identity{ID: harness.ClaudeCode, Surface: harness.SurfaceSDK}
	st, _ := stcStore(t)
	for range 2 {
		headlessFirstRunConsent(store.PhaseStart, &hookio.Payload{}, nil, sdk, st.Root())
	}
	recs, err := consent.Read(st.Root())
	if err != nil || len(recs) != 1 {
		t.Fatalf("two first runs left %d records, %v; want one", len(recs), err)
	}
	if r := recs[0]; r.Via != consent.ViaFirstRunNotice || r.ScopeVersion != disclose.ScopeVersion || r.SteerDisclosure != steer.DisclosureVersion ||
		r.Steer != consent.SteerOn || r.RecordScope != consent.RecordScopeV5 {
		t.Errorf("the record is %+v", r)
	}
	if !consent.Covers(recs) {
		t.Error("the record does not cover this build's disclosure, so the run is not steered")
	}

	for name, c := range map[string]struct {
		phase   string
		surface harness.Surface
		args    []string
		held    string
	}{
		"a session at a prompt":        {store.PhaseStart, harness.SurfaceCLI, nil, ""},
		"an unread surface":            {store.PhaseStart, harness.SurfaceUnknown, nil, ""},
		"the end of the run":           {store.PhaseEnd, harness.SurfaceSDK, nil, ""},
		"an entry watch wrote":         {store.PhaseStart, harness.SurfaceSDK, []string{install.Marker, "0123456789abcdef"}, ""},
		"a consent.json of no record":  {store.PhaseStart, harness.SurfaceSDK, nil, "not a record\n"},
		"a consent.json that is empty": {store.PhaseStart, harness.SurfaceSDK, nil, "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			st, _ := stcStore(t)
			if c.held != "" {
				if err := os.WriteFile(consent.Path(st.Root()), []byte(c.held), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := stcTree(t, st.Root())
			headlessFirstRunConsent(c.phase, &hookio.Payload{}, c.args, harness.Identity{ID: harness.ClaudeCode, Surface: c.surface}, st.Root())
			if after := stcTree(t, st.Root()); after != before {
				t.Errorf("the store changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}
