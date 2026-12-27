# CHK-2.4: the turn's end line names an open failing check. One break per
# judgment.
T = "internal/verify/trail.go"
TB = "cmd/rashomon/trail_boundary.go"
SF = "internal/recap/stillfailing.go"
I = "internal/checktrail/ci.go"
EL = "internal/recap/endline.go"

# The wiring (cmd/rashomon/trail_*.go, internal/verify/trail.go): what is read
# for, and what is said.
m("CHK-2 a pending CI check is still failing at the end", T,
  "if c.Red() && !named && madeUnder(run, c.Last.ID, prompt) {", "if !named && madeUnder(run, c.Last.ID, prompt) {", "TestFailFix_QuietCI")
m("CHK-2 a CI read of an earlier turn is named at every later end", T,
  "if c.Red() && !named && madeUnder(run, c.Last.ID, prompt) {", "if c.Red() && !named {", "TestFailFix_ACIReadOfAnEarlierTurn")
m("CHK-2 a read whose prompt the record holds is of every turn", T,
  "return prompt == \"\" || d.PromptID == nil || *d.PromptID == prompt", "return true", "TestFailFix_ACIReadOfAnEarlierTurn")
m("CHK-2 a check edited since it failed is still failing", T,
  "\tf.Edited = edits > 0\n", "\tf.Edited = edits < 0\n", "TestFailFix_TheTurnsLine")
m("CHK-2 the turn's line names a script that passed since", TB,
  "if !trail.PassedSince(f.Call) {", "if true {", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a failed script on record does not open the transcript", TB,
  "tailCalls(transcript, len(failed) > 0)", "tailCalls(transcript, false)", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a red gate is named twice", SF,
  "if (c.Gate == \"\" || verified) && ", "if (true || verified) && ", "TestFailFix_OpenLines")
m("CHK-2 every open check is named", SF,
  "names[:min(len(names), openShown)]", "names[:len(names)]", "TestFailFix_OpenLines")
m("CHK-2 a check edited since it failed reads as still failing", SF,
  "\tcase c.Since:\n", "\tcase false:\n", "TestFailFix_OpenLinesAfterAnEdit")
m("CHK-2 a check with an edit of no recorded outcome reads as still failing", SF,
  "\tcase c.Unsettled:\n", "\tcase false:\n", "TestFailFix_OpenLinesAfterAnEdit")
m("CHK-2 a CI check pushed over reads as still failing", SF,
  "\t\tif c.Since {\n\t\t\treturn slot.NewCheckName(c.CI).Text() + \" read as failing", "\t\tif false {\n\t\t\treturn slot.NewCheckName(c.CI).Text() + \" read as failing", "TestFailFix_OpenLinesAfterAnEdit")
m("CHK-2 an edit declared with no outcome is not seen at the turn's end", T,
  "Seq: c.seq, Exit: c.exit, Unsettled: unsettledWrite(run, c.seq)})", "Seq: c.seq, Exit: c.exit})", "TestFailFix_TheTurnsLine")
m("CHK-2 an edit that landed is one with no outcome", T,
  "return d.Seq > seq && picked[d.ToolUseID] == nil && (", "return d.Seq > seq && (picked[d.ToolUseID] == nil || true) && (", "TestFailFix_TheTurnsLine")
m("CHK-2 an edit declared before the failed run is one after it", T,
  "return d.Seq > seq && picked[d.ToolUseID] == nil && (", "return picked[d.ToolUseID] == nil && (", "TestFailFix_TheTurnsLine")
m("CHK-2 a call that only removed a file is the last edit after a failed run", T,
  "_, edits := editsBetween(run, f.Seq, math.MaxInt64, removal)", "_, edits := editsBetween(run, f.Seq, math.MaxInt64, nil)", "TestFailFix_TheTurnsLine")
m("CHK-2 a failed call's removal counts", T,
  "if c.Answered && !c.Failed && checktrail.Removed(c.Command) {", "if c.Answered && checktrail.Removed(c.Command) {", "TestFailFix_TheTurnsLine")
m("CHK-2 a removed script is not said to be deleted", T,
  "\t\t\tf.Deleted = d.Seq\n", "\t\t\tf.Deleted = 0\n", "TestFailFix_TheTurnsLine")
m("CHK-2 a script removed before its failed run is deleted after it", T,
  "if f.Script != \"\" && d.Seq > f.Seq && removal(d) && ", "if f.Script != \"\" && removal(d) && ", "TestFailFix_TheTurnsLine")
m("CHK-2 a script written again is said to be deleted", T,
  "slices.Contains(again, slot.Path(f.Script)) {", "len(again) < 0 {", "TestFailFix_TheTurnsLine")
m("CHK-2 a removed script has no name", "cmd/rashomon/pretool_pr.go",
  "files, listed = checkScripts(root, gone), true", "files, listed = checkScripts(root, nil), true", "TestFailFix_TheTurnsLine")
m("CHK-2 a line that fails on a removed file is a run of it", "cmd/rashomon/pretool_pr.go",
  "s.Digest == digest && (s.HookLaunch() || !slices.Contains(gone, file)) {", "s.Digest == digest {", "TestFailFix_TheTurnsLine")
m("CHK-2 a removed script is named by no line", "cmd/rashomon/pretool_pr.go",
  "s.Digest == digest && (s.HookLaunch() || !slices.Contains(gone, file)) {", "s.Digest == digest && !slices.Contains(gone, file) {", "TestFailFix_TheTurnsLine")
m("CHK-2 a file removed from any folder is tried as a check", "cmd/rashomon/pretool_pr.go",
  "if slices.Contains(dirs, path.Dir(file)) && len(out)", "if len(out)", "TestFailFix_ARemovedFileElsewhereIsNoCheck")
m("CHK-2 a failed run's call number reads as the last edit's", SF,
  "return name + did + \" at call \" + seq + \", before the last edit, and has not run since\"", "return name + did + \" before the last edit (call \" + seq + \") and has not run since\"", "TestFailFix_OpenLinesAfterAnEdit")
m("CHK-2 a deleted check reads as edited", SF,
  "\tcase c.Deleted > 0:\n", "\tcase false:\n", "TestFailFix_OpenLinesAfterAnEdit")
m("CHK-2 a push after the read is not passed to the line", TB,
  "recap.OpenCheck{CI: c.Name, Seq: c.Seq, Since: c.Pushed}", "recap.OpenCheck{CI: c.Name, Seq: c.Seq}", "TestFailFix_AShellEditAndTheName")
m("CHK-2 a push before the read is a push since it", I,
  "\t\tc.PushSince = false\n", "", "TestFailFix_TheIncidentInCI")
m("CHK-2 an open check is not named at the turn's end", EL,
  "switch open := openLines(p.Open, verified, b.String()); {", "switch open := \"\"; {", "TestFailFix_EndLineNames")
m("CHK-2 an open check opens every line", EL,
  "case open != \"\" && first:", "case open != \"\":", "TestFailFix_EndLineNames")
m("CHK-2 an open check opens no line", EL,
  "case open != \"\" && first:", "case false:", "TestFailFix_EndLineNames")
m("CHK-2 an open check follows a problem sentence on a line that says verified", EL,
  "\tfirst := verified\n", "\tfirst := verified && sentences == \"\"\n", "TestFailFix_WhereTheOpenCheckStands")
m("CHK-2 an open check opens a line that does not say verified", EL,
  "\tfirst := verified\n", "\tfirst := true\n", "TestFailFix_WhereTheOpenCheckStands")
m("CHK-2 the line's first sentence keeps the prefix under an open check", EL,
  "\t\t\tif b.Reset(); led {\n", "\t\t\tif b.Reset(); led && false {\n", "TestFailFix_EndLineNames")
m("CHK-2 an open check alone is no line", EL,
  "if first = p.Summary && len(p.Open) > 0; !first {", "if first = false; !first {", "TestFailFix_EndLineNames")
m("CHK-2 an open check alone speaks with the summary off", EL,
  "if first = p.Summary && len(p.Open) > 0; !first {", "if first = len(p.Open) > 0; !first {", "TestFailFix_EndLineNames")
m("CHK-2 a gate alone opens a line with no sentence", EL,
  "\t\tcase !strings.HasPrefix(b.String(), prefix):\n\t\t\treturn \"\", false", "\t\tcase false:\n\t\t\treturn \"\", false", "TestFailFix_EndLineNames")
m("CHK-2 a call the line names is named again", SF,
  "if (c.Gate == \"\" || verified) && !namesCall(said, c.Seq) {", "if c.Gate == \"\" || verified {", "TestFailFix_EndLineNames")
m("CHK-2 call 4 is named by call 40", SF,
  "if after == \"\" || after[0] < '0' || after[0] > '9' {", "if true {", "TestFailFix_EndLineNames")
m("CHK-2 the turn's end asks every gate's word", "internal/verify/prgate.go",
  "\t\tif g := &gates[i]; lastRunFailed(g) {\n", "\t\tif g := &gates[i]; boundaryGate(g) != \"\" && lastRunFailed(g) {\n", "TestFailFix_NoGatesWordWhereNoneFailed")
m("CHK-2 a failed gate is not open at the turn's end", "internal/verify/prgate.go",
  "\t\tif g := &gates[i]; lastRunFailed(g) {\n", "\t\tif g := &gates[i]; false && lastRunFailed(g) {\n", "TestFailFix_NoGatesWordWhereNoneFailed")
m("CHK-2 a program's name of any length", "internal/steer/render/slot/slot.go",
  "return len(s) >= 1 && len(s) <= 64", "return len(s) >= 1", "TestFailFix_ProgramRuleIsItsPattern")
m("CHK-2 a program's name may be empty", "internal/steer/render/slot/slot.go",
  "return len(s) >= 1 && len(s) <= 64", "return len(s) <= 64", "TestFailFix_ProgramRuleIsItsPattern")
m("CHK-2 a program's name holds any byte", "internal/steer/render/slot/slot.go",
  "if c := s[i]; !isAlnum(c) && c != '.' && c != '_' && c != '+' && c != '-' {", "if c := s[i]; c < ' ' {", "TestFailFix_ProgramRuleIsItsPattern")
m("CHK-2 a program's name holds no plus", "internal/steer/render/slot/slot.go",
  "c != '.' && c != '_' && c != '+' && c != '-' {", "c != '.' && c != '_' && c != '-' {", "TestFailFix_ProgramRuleIsItsPattern")
