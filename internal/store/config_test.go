package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// TestSTC1_ConfigKeepsWhatItDoesNotName: UpdateConfig puts back a key a later
// build wrote, and every switch it names round-trips.
func TestSTC1_ConfigKeepsWhatItDoesNotName(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, FileConfig), []byte(`{"later":{"a":1},"summary":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateConfig(root, func(c *Config) {
		c.SteerUser = SwitchOff
		c.SteerProjects = map[string]string{"/p": SwitchOff}
		c.SummaryProjects = map[string]string{"/q": SwitchOff}
	}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, FileConfig))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"later", "summary", "steer_user", "steer_projects", "summary_projects"} {
		if _, ok := got[k]; !ok {
			t.Errorf("config.json lost key %q: %s", k, b)
		}
	}
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if !c.SteerOffFor("/p") || !c.SteerOffFor("/anywhere") || c.SummaryOnFor("/q") || c.SummaryOn() {
		t.Errorf("round trip: %+v", c)
	}
}

// TestSTC1n_OnlyExactlyOnIsOn: a steer switch that is set and is not exactly
// "on" reads off, in either scope, so a hand's "Off" or "disabled" clamps the
// notes; an absent switch is the default, on.
func TestSTC1n_OnlyExactlyOnIsOn(t *testing.T) {
	for v, off := range map[string]bool{"": false, "on": false, "off": true, "Off": true, "OFF": true, "disabled": true, "false": true, "On": true, " on": true} {
		if got := (Config{SteerUser: v}).SteerOffUser(); got != off {
			t.Errorf("steer_user %q: off = %v, want %v", v, got, off)
		}
		if got := (Config{SteerProjects: map[string]string{"/p": v}}).SteerOffFor("/p"); got != off {
			t.Errorf("steer_projects %q: off = %v, want %v", v, got, off)
		}
	}
	if (Config{SteerProjects: map[string]string{"/p": "off"}}).SteerOffFor("/other") {
		t.Error("a project's value silenced another project")
	}
}

// TestSTC1_ScopesAreEachOwn: the project's key silences that project and no
// other, the user's silences all, and an unset or other value silences none.
func TestSTC1_ScopesAreEachOwn(t *testing.T) {
	c := Config{SteerProjects: map[string]string{"/p": SwitchOff, "/on": "on"}}
	for proj, want := range map[string]bool{"/p": true, "/other": false, "/on": false, "": false} {
		if got := c.SteerOffFor(proj); got != want {
			t.Errorf("project %q: off = %v, want %v", proj, got, want)
		}
	}
	if !(Config{SteerUser: SwitchOff}).SteerOffFor("/any") {
		t.Error("the user's key did not silence a project")
	}
	if (Config{SteerUser: "on"}).SteerOffUser() {
		t.Error("steer_user on read as off")
	}
	s := Config{SummaryProjects: map[string]string{"/p": SwitchOff}}
	if s.SummaryOnFor("/p") || !s.SummaryOnFor("/q") {
		t.Error("summary_projects is not that project's alone")
	}
}

// TestSTC1_ConcurrentSwitchesBothLand: the lock UpdateConfig takes is what
// keeps two switches set at once from costing the earlier one (the last
// write wins without it).
func TestSTC1_ConcurrentSwitchesBothLand(t *testing.T) {
	root := t.TempDir()
	const n = 16
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := string(rune('a' + i))
			if _, err := UpdateConfig(root, func(c *Config) {
				if c.SteerProjects == nil {
					c.SteerProjects = map[string]string{}
				}
				c.SteerProjects[key] = SwitchOff
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	c, err := ReadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.SteerProjects) != n {
		t.Errorf("%d of %d concurrent switches landed: %v", len(c.SteerProjects), n, c.SteerProjects)
	}
}

// TestSTC1_UnparsableConfigIsNotReplaced: a file that does not parse is an
// error from UpdateConfig and is left as it was.
func TestSTC1_UnparsableConfigIsNotReplaced(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, FileConfig)
	if err := os.WriteFile(path, []byte(`{"steer_user":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateConfig(root, func(c *Config) { c.SteerUser = SwitchOff }); err == nil {
		t.Error("UpdateConfig replaced a file that does not parse")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"steer_user":` {
		t.Errorf("config.json is now %q", b)
	}
}

// TestSTC1_UnopenableConfigIsUnreadable: a config.json that is there but
// cannot be opened (mode 000) is ErrConfigUnreadable from ReadConfig, as one
// that does not parse is, so the hook's clamp and the steer verb's repair
// agree on what is unreadable.
func TestSTC1_UnopenableConfigIsUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a mode 000 file opens on Windows and as root")
	}
	root := t.TempDir()
	path := filepath.Join(root, FileConfig)
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadConfig(root); !errors.Is(err, ErrConfigUnreadable) {
		t.Errorf("ReadConfig of a file that cannot be opened = %v, want ErrConfigUnreadable", err)
	}
}

// TestSTC1_AbsentConfigIsOneLstat: with no file the read is the zero Config
// and no error, and creates nothing.
func TestSTC1_AbsentConfigIsOneLstat(t *testing.T) {
	root := t.TempDir()
	c, err := ReadConfig(root)
	if err != nil || c.SteerOffFor("/p") || !c.SummaryOn() {
		t.Errorf("absent config = %+v, %v", c, err)
	}
	if es, _ := os.ReadDir(root); len(es) != 0 {
		t.Errorf("a read created %d entries", len(es))
	}
}

// TestStopContinue_TheSwitchIsOnUntilAPersonSetsItOff: continue_untested is on
// where config.json has no such key, off at false, and is kept by a write that
// changes another switch. Break: read an absent key as off, or leave the key
// out of Config's names so a write keeps its old value beside the new one.
func TestStopContinue_TheSwitchIsOnUntilAPersonSetsItOff(t *testing.T) {
	root := t.TempDir()
	c, err := ReadConfig(root)
	if err != nil || !c.ContinueUntestedOn() {
		t.Fatalf("no config.json: on = %v, err %v; want on", c.ContinueUntestedOn(), err)
	}
	if err := os.WriteFile(filepath.Join(root, FileConfig), []byte(`{"continue_untested":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateConfig(root, func(c *Config) { c.SteerUser = SwitchOff }); err != nil {
		t.Fatal(err)
	}
	if c, err = ReadConfig(root); err != nil || c.ContinueUntestedOn() {
		t.Errorf("continue_untested false: on = %v, err %v; want off", c.ContinueUntestedOn(), err)
	}
	if len(c.extra) != 0 {
		t.Errorf("extra keys %v; want continue_untested read as a key of its own", c.extra)
	}
}

func writeRawConfig(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, FileConfig), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestHeadless_TheSwitchIsOnUntilAPersonSetsItOff: steer_headless is on where
// config.json has no such key, and continue_headless is off; each takes a
// boolean or a word, and is kept by a write that changes another switch.
// Break: read an absent key the other way, or leave a key out of Config's names.
func TestHeadless_TheSwitchIsOnUntilAPersonSetsItOff(t *testing.T) {
	root := t.TempDir()
	if c, err := ReadConfig(root); err != nil || !c.SteerHeadlessOn() || c.ContinueHeadlessOn() {
		t.Fatalf("no config.json: %+v, err %v; want the notes on and the continue off", c, err)
	}
	for body, want := range map[string][2]bool{
		`{}`:                           {true, false},
		`{"steer_headless":false}`:     {false, false},
		`{"steer_headless":true}`:      {true, false},
		`{"steer_headless":"off"}`:     {false, false},
		`{"steer_headless":"FALSE"}`:   {false, false},
		`{"steer_headless":"On"}`:      {true, false},
		`{"steer_headless":""}`:        {true, false},
		`{"steer_headless":null}`:      {true, false},
		`{"continue_headless":true}`:   {true, true},
		`{"continue_headless":"True"}`: {true, true},
		`{"continue_headless":false}`:  {true, false},
		`{"Continue_Headless":"on"}`:   {true, true},
	} {
		writeRawConfig(t, root, body)
		if _, err := UpdateConfig(root, func(c *Config) { c.SteerUser = SwitchOff }); err != nil {
			t.Fatal(err)
		}
		c, err := ReadConfig(root)
		if got := [2]bool{c.SteerHeadlessOn(), c.ContinueHeadlessOn()}; err != nil || got != want {
			t.Errorf("%s: headless, continue = %v, err %v; want %v", body, got, err, want)
		}
		if len(c.extra) != 0 {
			t.Errorf("%s: extra keys %v; want each switch read as a key of its own", body, c.extra)
		}
	}
}

// TestHeadless_AWordSwitchTakesABooleanAndKeepsItsWord: an unquoted true or
// false is on or off, and a quoted word stays the word that was written.
func TestHeadless_AWordSwitchTakesABooleanAndKeepsItsWord(t *testing.T) {
	root := t.TempDir()
	for value, want := range map[string]string{
		`true`: "on", `false`: "off", `null`: "", `""`: "",
		`"on"`: "on", `"On"`: "On", `"true"`: "true", `"disabled"`: "disabled",
	} {
		writeRawConfig(t, root, `{"edit_marks":`+value+`,"shield":`+value+`,"steer_user":`+value+`,"learn_user":`+value+
			`,"summary_projects":{"/p":`+value+`},"steer_projects":{"/p":`+value+`},"learn_projects":{"/p":`+value+`}}`)
		c, err := ReadConfig(root)
		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		for key, got := range map[string]string{
			"edit_marks": c.EditMarks, "shield": c.Shield, "steer_user": c.SteerUser, "learn_user": c.LearnUser,
			"summary_projects": c.SummaryProjects["/p"], "steer_projects": c.SteerProjects["/p"], "learn_projects": c.LearnProjects["/p"],
		} {
			if got != want {
				t.Errorf("%s %s = %q, want %q", key, value, got, want)
			}
		}
	}
}

// TestHeadless_AWrongValueKeepsTheOtherSwitches: a value of the wrong kind turns
// its own switch off and is named in Warnings, the keys around it still read,
// and a write puts back the off switch and not the bad value. A file that is no
// JSON object is unreadable and UpdateConfig refuses it. Break: return the zero
// Config, and a shield set on lifts; or leave the bad key at its default, and a
// person's half-written "off" reads as on.
func TestHeadless_AWrongValueKeepsTheOtherSwitches(t *testing.T) {
	for _, c := range []struct {
		bad string
		off func(Config) bool
	}{
		{`"edit_marks":1`, func(c Config) bool { return !c.EditMarksOn() && c.EditMarksSwitchedOff() }},
		{`"steer_user":[]`, Config.SteerOffUser},
		{`"learn_user":{}`, Config.LearnOffUser},
		{`"steer_headless":2`, func(c Config) bool { return !c.SteerHeadlessOn() }},
		{`"steer_headless":"maybe"`, func(c Config) bool { return !c.SteerHeadlessOn() }},
		{`"continue_headless":2`, func(c Config) bool { return !c.ContinueHeadlessOn() }},
		{`"continue_untested":[]`, func(c Config) bool { return !c.ContinueUntestedOn() }},
		{`"summary":{}`, func(c Config) bool { return !c.SummaryOn() }},
		{`"steer_projects":"off"`, func(c Config) bool { return c.SteerProjects == nil && c.SteerOffUser() }},
		{`"learn_projects":"off"`, Config.LearnOffUser},
		{`"summary_projects":"off"`, func(c Config) bool { return c.SummaryProjects == nil && !c.SummaryOn() }},
		{`"steer_projects":{"/p":1,"/r":"on"}`, func(c Config) bool { return c.SteerOffFor("/p") && !c.SteerOffFor("/r") }},
		{`"mcp_baselines":{"a":1,"b":"x"}`, func(c Config) bool { return c.MCPBaselines == nil }},
	} {
		root := t.TempDir()
		writeRawConfig(t, root, `{`+c.bad+`,"shield":"on","learn_projects":{"/q":false},"later":7}`)
		got, err := ReadConfig(root)
		if err != nil || len(got.Warnings) != 1 || !c.off(got) {
			t.Errorf("%s: %+v, err %v; want it read, the key off and one warning", c.bad, got, err)
		}
		if _, later := got.extra["later"]; !got.ShieldOn() || !got.LearnOffFor("/q") || !later {
			t.Errorf("%s: %+v; want the shield on, /q's learner off and the later key kept", c.bad, got)
		}
		if _, err := UpdateConfig(root, func(*Config) {}); err != nil {
			t.Errorf("%s: UpdateConfig = %v, want it written", c.bad, err)
		}
		if got, err := ReadConfig(root); err != nil || len(got.Warnings) != 0 || !c.off(got) || !got.ShieldOn() || len(got.extra) != 1 {
			t.Errorf("%s: after a write %+v, err %v; want no warning, the key off still, the shield on and the later key kept", c.bad, got, err)
		}
	}
	for _, c := range []struct {
		raw string
		off func(Config) bool
	}{
		{`{"steer_projects":"off","steer_user":"on","shield":"on"}`, Config.SteerOffUser},
		{`{"learn_projects":"off","learn_user":"on","shield":"on"}`, Config.LearnOffUser},
		{`{"summary_projects":"off","summary":true,"shield":"on"}`, func(c Config) bool { return !c.SummaryOn() }},
	} {
		root := t.TempDir()
		writeRawConfig(t, root, c.raw)
		got, err := ReadConfig(root)
		if err != nil || len(got.Warnings) != 1 || !c.off(got) || !got.ShieldOn() {
			t.Errorf("%s: got %+v, err %v; want parent clamped off regardless of JSON key order and shield on", c.raw, got, err)
		}
	}
	for _, broken := range []string{`{`, `[]`, `7`} {
		root := t.TempDir()
		writeRawConfig(t, root, broken)
		if _, err := ReadConfig(root); !errors.Is(err, ErrConfigUnreadable) {
			t.Errorf("%s: ReadConfig = %v, want ErrConfigUnreadable", broken, err)
		}
		if _, err := UpdateConfig(root, func(*Config) {}); !errors.Is(err, ErrConfigUnreadable) {
			t.Errorf("%s: UpdateConfig = %v, want it refused", broken, err)
		}
		if _, err := RepairConfig(root, func(*Config) {}); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadConfig(root); err != nil {
			t.Errorf("%s: after a repair ReadConfig = %v", broken, err)
		}
	}
}

// TestHeadless_TheLastOfAKeyWrittenTwiceWins, whichever case each is in.
func TestHeadless_TheLastOfAKeyWrittenTwiceWins(t *testing.T) {
	root := t.TempDir()
	writeRawConfig(t, root, `{"Shield":"off","shield":"on"}`)
	for range 20 {
		if c, err := ReadConfig(root); err != nil || !c.ShieldOn() {
			t.Fatalf("shield = %q, err %v; want the last one, on", c.Shield, err)
		}
	}
}
