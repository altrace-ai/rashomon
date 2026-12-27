# CHK-2.2: the third, fifth and ninth failure of a local check with no pass
# between, and the note window it passes. One break per judgment.
T = "internal/verify/trail.go"
F = "internal/verify/failedloop.go"
D = "internal/steer/decide.go"
M = "internal/measure/record.go"
C = "internal/checktrail/command.go"
SC = "internal/steer/render/slot/check.go"

# The wiring (cmd/rashomon/trail_*.go, internal/verify/trail.go): what is read
# for, what is said, and when a note passes the window.
m("CHK-2 a pass with another argument is counted through", T,
  "\t\tif t.PassedSince(ids[i]) {", "\t\tif false {", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 an edit of the same file is the same edit", T,
  "e.File == c.File && slices.Equal(e.Edits, c.Edits) {", "e.File == c.File {", "TestFailFix_AnEditMadeTwice")
m("CHK-2 an edit before the first failure is one made between the runs", T,
  "for j := i - 1; landed(c) && j > since; j-- {", "for j := i - 1; landed(c) && j >= 0; j-- {", "TestFailFix_AnEditMadeTwice")
m("CHK-2 the third failure is only the loop again", F,
  "if !told(len(chain), !near.Empty(), !again.Empty()) {", "if true {", "TestFailFix_TheLocalIncident")
m("CHK-2 a third failure is told by its count", F,
  "n == 5 && (near || again) || n == 3 && near", "n == 5 && (near || again) || n == 3", "TestFailFix_LaterRounds")
m("CHK-2 a fifth failure is told by its count", F,
  "n == 5 && (near || again) || n == 3 && near", "n == 5 || n == 3 && near", "TestFailFix_AnEditMadeTwice")
m("CHK-2 an edit made twice does not tell the fifth failure", F,
  "n == 5 && (near || again) || n == 3 && near", "n == 5 && near || n == 3 && near", "TestFailFix_AnEditMadeTwice")
m("CHK-2 the ninth failure is not told by its count", F,
  "return n == 9 || n == 5", "return n == 5", "TestFailFix_LaterRounds")
m("CHK-2 a re-run with no edit counts", F,
  "edits == 0 {\n\t\t\tbreak", "edits < 0 {\n\t\t\tbreak", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 a pass does not restart the count", F,
  "\t\tif !runs[i].failed() {\n\t\t\tbreak", "\t\tif !runs[i].failed() {\n\t\t\tcontinue", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 a third failure is starved by the window", D,
  " || p == pattern.DeclaredFact && kind == KindFailedAgain", "", "TestFailFix_TheLocalIncident")
m("CHK-2 measure refuses a note the window never withholds", M,
  "if steer.PassesWindow(pattern.ID(l.Pattern), steer.Kind(l.Kind)) {", "if false {", "TestFailFix_MeasureReadsTheWindow")
m("CHK-2 a file removed is a file written before a re-run", F,
  "runs[at].d.Seq, removal); edits == 0 {", "runs[at].d.Seq, nil); edits == 0 {", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 a line that removes and writes only removed", C,
  "return whole && n > 0 && len(targets) == n", "return whole && n > 0 && len(targets) >= n", "TestCheckTrail_Removed")
m("CHK-2 rm's option is a file it removes", C,
  "\t\t\t\tif !strings.HasPrefix(w, \"-\") {\n\t\t\t\t\tn++", "\t\t\t\tif !strings.HasPrefix(w, \"--\") {\n\t\t\t\t\tn++", "TestCheckTrail_Removed")
m("CHK-2 a line that removes nothing only removed", C,
  "return whole && n > 0 && len(targets) == n", "return whole && len(targets) == n", "TestCheckTrail_Removed")
m("CHK-2 an edit is said to repeat itself", SC,
  "if e.Of <= 0 || e.Of >= e.Call {", "if e.Of <= 0 {", "TestFailFix_CallsAndShortened")
