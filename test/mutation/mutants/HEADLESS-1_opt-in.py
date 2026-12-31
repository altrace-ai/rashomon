# HEADLESS-1: config.json's steer_headless (and no variable), on unless a person
# sets it off, gives the agent of a session nobody watches the notes an attended
# one gets. It waives ED-9's clamp and the unread mirror of the SDK surface and of
# one that could not be read, and nothing else; continue_headless, off by default,
# is claude -p's Stop. Each row widens one or drops a half.
S = "internal/store/config.go"
H = "internal/hook/steerstep.go"
D = "internal/steer/decide.go"
C = "cmd/rashomon/steerenv.go"
ENV = "TestHeadless_TheEnvReadsTheOptIn"
SWITCH = "TestHeadless_TheSwitchIsOnUntilAPersonSetsItOff"
SENT = "TestHeadless_AnUnattendedNoteIsSentUnderTheOptIn"
STOP = "TestHeadless_TheStopIsRoutedUnderTheOptIn"

# The switch.
m("HEADLESS-1 an absent steer_headless reads as off", S,
  "return c.SteerHeadless == nil || *c.SteerHeadless }", "return c.SteerHeadless != nil && *c.SteerHeadless }", SWITCH)
m("HEADLESS-1 steer_headless is kept as an unknown key", S,
  '"continue_untested", "steer_headless", "continue_headless"}', '"continue_untested", "continue_headless"}', SWITCH)

# The port.
m("HEADLESS-1 a session at a prompt takes the opt-in", C,
  'if id.Surface != harness.SurfaceSDK && os.Getenv("CI") == "" {', "if false {", ENV)
m("HEADLESS-1 a run under CI cannot opt in", C, 'id.Surface != harness.SurfaceSDK && os.Getenv("CI") == ""', "id.Surface != harness.SurfaceSDK", ENV)
m("HEADLESS-1 claude -p cannot opt in outside CI", C, 'id.Surface != harness.SurfaceSDK && os.Getenv("CI") == ""', 'os.Getenv("CI") == ""', ENV)
m("HEADLESS-1 a variable is the opt-in again", C, "return err == nil && c.SteerHeadlessOn()", 'return os.Getenv("RASHOMON_STEER_HEADLESS") == "1" || err == nil && c.SteerHeadlessOn()', ENV)
m("HEADLESS-1 the config is not read", C, "return err == nil && c.SteerHeadlessOn()", "return err == nil && c.SteerHeadlessOn() && false", ENV)
m("HEADLESS-1 a config that does not read is an opt-in", C, "return err == nil && c.SteerHeadlessOn()", "return err != nil || c.SteerHeadlessOn()", ENV)
MIRROR = "return headless && (id.Surface == harness.SurfaceSDK || id.Surface == harness.SurfaceUnknown)"
m("HEADLESS-1 the mirror opens with the notes off", C, MIRROR, "return id.Surface == harness.SurfaceSDK || id.Surface == harness.SurfaceUnknown", ENV)
m("HEADLESS-1 the SDK surface's mirror stays shut", C, MIRROR, "return headless && id.Surface == harness.SurfaceUnknown", ENV)
m("HEADLESS-1 an unread surface's mirror stays shut", C, MIRROR, "return headless && id.Surface == harness.SurfaceSDK", ENV)
m("HEADLESS-1 another harness's mirror opens", C, "\tcase harness.Unverified:\n", "\tcase harness.Unverified, harness.No:\n", ENV)

# claude -p's Stop.
m("HEADLESS-1 an absent continue_headless reads as on", S,
  "return c.ContinueHeadless != nil && *c.ContinueHeadless }", "return c.ContinueHeadless == nil || *c.ContinueHeadless }", STOP)
m("HEADLESS-1 claude -p's Stop continues with continue_headless off", "cmd/rashomon/stop_continue.go",
  '(id.Surface == harness.SurfaceSDK || (id.Surface == harness.SurfaceUnknown && os.Getenv("CI") != "")) && !c.ContinueHeadlessOn()', 'false && (id.Surface == harness.SurfaceSDK || (id.Surface == harness.SurfaceUnknown && os.Getenv("CI") != "")) && !c.ContinueHeadlessOn()', STOP)
m("HEADLESS-1 a CI run of an unread surface continues with continue_headless off", "cmd/rashomon/stop_continue.go",
  '(id.Surface == harness.SurfaceUnknown && os.Getenv("CI") != "")', '(id.Surface == harness.SurfaceUnknown && os.Getenv("CI") == "")', STOP)

# The first run.
m("HEADLESS-1 a first run records over an answer no reader counts", "cmd/rashomon/plugin_consent.go",
  "!errors.Is(err, fs.ErrNotExist)", "false && !errors.Is(err, fs.ErrNotExist)", "TestHeadless_TheFirstRunIsRecordedOnce")

# The clamp.
m("HEADLESS-1 the context drops the opt-in", H, "\t\tHeadless:         env.Headless,\n", "", "TestST_SteerEnvBecomesTheContext")
m("HEADLESS-1 the clamp ignores the opt-in", D, "attendance == AttendanceUnattended && !ctx.Headless:", "attendance == AttendanceUnattended:", SENT)
# That an unattended note with no opt-in is kept is ST-2.2's row.
