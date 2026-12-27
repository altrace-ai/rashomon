# CHK-2: what the transcript's tail says of a failing check. The bounded tail
# read, the push, CI read and log read a command line runs, the rows and their
# rounds, and the shortened copy of a printed line. One break per judgment.
R = "internal/checktrail/read.go"
P = "internal/checktrail/parse.go"
C = "internal/checktrail/command.go"
I = "internal/checktrail/ci.go"
L = "internal/checktrail/lines.go"
Y = "internal/checktrail/copy.go"

# The tail.
m("CHK-2 the whole transcript is read", R,
  "from := max(size-TailBytes-1, 0)", "from := int64(0)", "TestCheckTrail_Bound")
m("CHK-2 a line beginning where the tail does is dropped", R,
  "from := max(size-TailBytes-1, 0)", "from := max(size-TailBytes, 0)", "TestCheckTrail_Cut")
m("CHK-2 the line the tail cuts is read", R,
  "if more && from == 0 && len(carry) > 0 {", "if more && len(carry) > 0 {", "TestCheckTrail_Cut")
m("CHK-2 a torn record is passed over", R,
  "\tif s.torn {", "\tif false && s.torn {", "TestCheckTrail_Torn")
m("CHK-2 a line still being written is torn", R,
  "whole, more := false, true", "whole, more := true, true", "TestCheckTrail_Torn")
m("CHK-2 a short read is believed", R,
  "n != len(buf)", "n < 0", "TestCheckTrail_Torn")
m("CHK-2 the calls come newest first", R,
  "slices.Reverse(s.calls)", "slices.Reverse(s.calls[:0])", "TestCheckTrail_Calls")
m("CHK-2 the current call is held twice", R,
  "\t\tif calls[i].ID == now.ID {", "\t\tif false && calls[i].ID == now.ID {", "TestCheckTrail_With")
m("CHK-2 an answered question reads on", P,
  "return s.done == nil || !s.done(c)", "return true", "TestCheckTrail_StopsWhenAnswered")

# The records.
m("CHK-2 a subagent's call is the session's", P,
  "rec[recSidechain].Kind == jsonscan.True ||", "false && rec[recSidechain].Kind == jsonscan.True ||", "TestCheckTrail_Calls")
m("CHK-2 a call in the person's record counts", P,
  "case t == \"tool_use\" && kind == \"assistant\":", "case t == \"tool_use\":", "TestCheckTrail_Calls")
m("CHK-2 a result in the agent's record counts", P,
  "case t == \"tool_result\" && kind == \"user\":", "case t == \"tool_result\":", "TestCheckTrail_Calls")
m("CHK-2 a replayed call is held twice", P,
  "if id == \"\" || s.seen[id] {", "if id == \"\" {", "TestCheckTrail_Calls")
m("CHK-2 a failed result reads as a success", P,
  "failed: b[blockError].Kind == jsonscan.True", "failed: false", "TestCheckTrail_Calls")
m("CHK-2 another tool's command is a shell line", P,
  "if c.Tool == \"Bash\" {", "if true {", "TestCheckTrail_Calls")
m("CHK-2 a notebook has no file", P,
  "c.File = str(line, in[inputNotebook], maxFile)", "c.File = \"\"", "TestCheckTrail_Calls")
m("CHK-2 a block that is no text is output", P,
  "str(line, t[0], maxID) == \"text\" &&", "str(line, t[0], maxID) != \"\" &&", "TestCheckTrail_Calls")
m("CHK-2 a command of any length is read", P,
  "c.Command = str(line, in[inputCommand], maxCommand)", "c.Command = str(line, in[inputCommand], 1<<30)", "TestCheckTrail_OutputCap")
m("CHK-2 a long output is dropped", P,
  "if int(sp.Len) <= maxOutput {", "if true {", "TestCheckTrail_OutputCap")
m("CHK-2 a long output keeps a cut line at its head", P,
  "head = head[:bytes.LastIndexByte(head, '\\n')+1]", "head = head[:len(head)]", "TestCheckTrail_OutputCap")
m("CHK-2 a long output keeps a cut line at its tail", P,
  "tail = tail[i+1:]", "tail = tail[i*0:]", "TestCheckTrail_OutputCap")

# The command line.
m("CHK-2 a line the splitter stops in runs nothing", C,
  "\tif !whole {", "\tif false && !whole {", "TestCheckTrail_Commands")
m("CHK-2 env hides its command", C,
  "case \"env\", \"command\", \"nohup\"", "case \"command\", \"nohup\"", "TestCheckTrail_Commands")
m("CHK-2 command -v runs its word", C,
  "case \"command -v\", \"command -V\":", "case \"command -V\":", "TestCheckTrail_Commands")
m("CHK-2 timeout's duration is its command", C,
  "\t\t\ti++ // the duration\n", "", "TestCheckTrail_Commands")
m("CHK-2 a prefix's flag value is its command", C,
  "case \"env -u\", \"env -C\",", "case \"env -C\",", "TestCheckTrail_Commands")
m("CHK-2 env's assignment is its command", C,
  "for prefix == \"env\" && i < len(words)", "for false && i < len(words)", "TestCheckTrail_Commands")
m("CHK-2 git's own options hide its push", C,
  "case \"-C\", \"-c\", \"--git-dir\"", "case \"-c\", \"--git-dir\"", "TestCheckTrail_Commands")
m("CHK-2 a long dry run is a push", C,
  "w == \"--dry-run\" || ", "", "TestCheckTrail_Commands")
m("CHK-2 a short dry run is a push", C,
  " || w == \"-n\"", "", "TestCheckTrail_Commands")
m("CHK-2 git push's help is a push", C,
  " || w == \"--help\" })", " })", "TestCheckTrail_Commands")
m("CHK-2 gh's help is a read", C,
  "case w == \"--help\" || w == \"-h\":", "case w == \"-h\":", "TestCheckTrail_Commands")
m("CHK-2 gh's repository is its subcommand", C,
  "case w == \"-R\" || w == \"--repo\":", "case w == \"--repo\":", "TestCheckTrail_Commands")
m("CHK-2 git's fatal line lets a push count", C,
  " || strings.HasPrefix(line, \"fatal: \")", "", "TestCheckTrail_Rejected")

# Pushes, reads and log reads.
m("CHK-2 a failed push is a push", I,
  "(!c.Failed || len(table)", "(true || len(table)", "TestCheckTrail_State")
m("CHK-2 a red read's exit undoes the push before it", I,
  "len(table) > 0 && slices.Contains", "false && slices.Contains", "TestCheckTrail_State")
m("CHK-2 a read before a failed push vouches for it", I,
  "slices.Contains(did[i:], actChecks)", "slices.Contains(did[i*0:], actChecks)", "TestCheckTrail_State")
m("CHK-2 a rejected push is a push", I,
  "!rejected(c.Output) && ", "", "TestCheckTrail_State")
m("CHK-2 a log read that printed nothing read the log", I,
  "\t\t\tif hasPrinted(c.Output) {", "\t\t\tif true {", "TestCheckTrail_State")
m("CHK-2 another tool's call is a shell call", I,
  "calls[i].Tool == \"Bash\" && calls[i].Answered", "calls[i].Answered", "TestCheckTrail_State")
m("CHK-2 a call with no result counts", I,
  "calls[i].Tool == \"Bash\" && calls[i].Answered", "calls[i].Tool == \"Bash\"", "TestCheckTrail_State")

# The rounds.
m("CHK-2 a push is not seen between reads", I,
  "\t\tt.ci.Checks[i].push = m\n", "\t\tt.ci.Checks[i].push = Mark{At: i + m.At*0}\n", "TestCheckTrail_State")
m("CHK-2 a log read is not seen between reads", I,
  ".logged, t.ci.Checks[i].LogSince = true, true", ".logged, t.ci.Checks[i].LogSince = false, true", "TestCheckTrail_State")
m("CHK-2 a log read is not seen since the newest read", I,
  ".logged, t.ci.Checks[i].LogSince = true, true", ".logged, t.ci.Checks[i].LogSince = true, false", "TestCheckTrail_LogSince")
m("CHK-2 a log read stands for every later read", I,
  "c.Last, c.State, c.LogSince = m, r.state, false", "c.Last, c.State = m, r.state", "TestCheckTrail_LogSince")
m("CHK-2 a log read while nothing was red counts", I,
  "\t\tif t.ci.Checks[i].Red() {", "\t\tif true {", "TestCheckTrail_State")
m("CHK-2 a pass clears nothing", I,
  "c.Rounds, c.urls, c.passed = nil, nil, m.At", "c.passed = m.At", "TestCheckTrail_State")
m("CHK-2 a log read before a pass is about a red check", I,
  "c.Rounds, c.urls, c.passed = nil, nil, m.At", "c.Rounds, c.urls = nil, nil", "TestCheckTrail_State")
m("CHK-2 a red needs no push to be a new run", I,
  "(c.push.ID == \"\" || c.urls[url])", "(c.urls[url])", "TestCheckTrail_State")
m("CHK-2 one run read twice is two", I,
  "(c.push.ID == \"\" || c.urls[url])", "(c.push.ID == \"\")", "TestCheckTrail_State")
m("CHK-2 a job's URL is forgotten", I,
  "c.urls[url] = true", "c.urls[url] = false", "TestCheckTrail_State")
m("CHK-2 one push serves every later run", I,
  "c.push, c.logged = Mark{}, false", "c.logged = false", "TestCheckTrail_State")
m("CHK-2 one log read serves every later run", I,
  "c.push, c.logged = Mark{}, false", "c.push = Mark{}", "TestCheckTrail_State")
m("CHK-2 the first run has a push before it", I,
  "\t\tif n > 0 {\n\t\t\tr.Push", "\t\tif n >= 0 {\n\t\t\tr.Push", "TestCheckTrail_State")
m("CHK-2 the read's failing checks are not counted", I,
  "\t\t\tfailing++\n", "\t\t\tfailing = 1\n", "TestCheckTrail_Counts")
m("CHK-2 the names held are unbounded", I,
  "if len(t.ci.Checks) == maxChecks {", "if false && len(t.ci.Checks) == maxChecks {", "TestCheckTrail_Counts")

# The rows.
m("CHK-2 two columns are a row", I,
  "len(f) < 3 || ", "len(f) < 2 || ", "TestCheckTrail_Rows")
m("CHK-2 any word is a state", I,
  "rank(f[1]) < 0 || ", "", "TestCheckTrail_Rows")
m("CHK-2 a row needs no name", I,
  " || strings.TrimSpace(f[0]) == \"\"", "", "TestCheckTrail_Rows")
m("CHK-2 a log line is a row", I,
  "; stamped {\n\t\t\tcontinue", "; false && stamped {\n\t\t\tcontinue", "TestCheckTrail_Rows")
m("CHK-2 a passed job hides a failed one of its name", I,
  "\t\treturn 4\n", "\t\treturn 1\n", "TestCheckTrail_Merged")
m("CHK-2 a passed job clears a pending one of its name", I,
  "\t\treturn 3\n", "\t\treturn 1\n", "TestCheckTrail_Merged")
m("CHK-2 a watched job keeps its first row", I,
  "\t\t\tjobs[i] = r\n", "\t\t\tjobs[i] = jobs[i]\n", "TestCheckTrail_Merged")
m("CHK-2 a name's last job says all", I,
  "rank(r.state) > rank(out[i].state)", "rank(r.state) >= 0", "TestCheckTrail_Merged")

# The printed line and the file's line.
m("CHK-2 the harness's exit line is printed output", L,
  "\tif strings.HasPrefix(output, exitPrefix) {", "\tif false && strings.HasPrefix(output, exitPrefix) {", "TestCheckTrail_State")
m("CHK-2 a colour code is part of the line", L,
  "\ts = uncoloured(s)\n", "", "TestCheckTrail_PrintedLine")
m("CHK-2 trailing spaces stay", L,
  "s = strings.TrimRight(s, \" \\t\\r\")", "s = strings.TrimRight(s, \"\\r\")", "TestCheckTrail_PrintedLine")
m("CHK-2 a log line keeps its columns", L,
  "text, ok := pastStamp(f[2]); ok {", "text, ok := pastStamp(f[2]); false && ok {", "TestCheckTrail_PrintedLine")
m("CHK-2 a step's byte order mark hides its stamp", L,
  "strings.TrimPrefix(s, \"\\ufeff\")", "s", "TestCheckTrail_PrintedLine")
m("CHK-2 leading spaces stay", L,
  "\ts = strings.TrimLeft(s, \" \\t\")\n", "", "TestCheckTrail_PrintedLine")
m("CHK-2 an error mark stays", L,
  "strings.TrimPrefix(s, \"##[error]\")", "s", "TestCheckTrail_PrintedLine")
m("CHK-2 the exit line is a line of the check", L,
  "\t\treturn \"\"\n\t}\n\treturn s", "\t\treturn s\n\t}\n\treturn s", "TestCheckTrail_PrintedLine")
m("CHK-2 a time with no Z is a log stamp", L,
  " || stamp[len(stamp)-1] != 'Z'", "", "TestCheckTrail_PrintedLine")
m("CHK-2 any word of the length is a stamp", L,
  "form[i] == '0' && !digit ||", "false && !digit ||", "TestCheckTrail_PrintedLine")
m("CHK-2 a comment is an entry", L,
  "\tif comment(s) {\n\t\treturn", "\tif false && comment(s) {\n\t\treturn", "TestCheckTrail_Entry")
m("CHK-2 a commented list item is an entry", L,
  "; comment(s) {", "; false && comment(s) {", "TestCheckTrail_Entry")
m("CHK-2 a slash comment is an entry", L,
  "\"#\", \"//\",", "\"#\",", "TestCheckTrail_Entry")
m("CHK-2 a list dash is part of the entry", L,
  "strings.CutPrefix(s, \"- \")", "strings.CutPrefix(s, \"-- \")", "TestCheckTrail_Entry")
m("CHK-2 a trailing comma is part of the entry", L,
  "strings.TrimSuffix(s, \",\")", "s", "TestCheckTrail_Entry")
m("CHK-2 two quoted words are one quoted line", L,
  "\t\tcase s[0]:\n", "\t\tcase 0:\n", "TestCheckTrail_Entry")
m("CHK-2 an escaped quote ends the wrapping", L,
  "\t\t\ti++\n", "", "TestCheckTrail_Entry")

# The shortened copy.
m("CHK-2 one word is a shortened entry at the edit", Y,
  "len(strings.Fields(e)) < 2", "len(strings.Fields(e)) < 1", "TestCheckTrail_AddedCopy")
m("CHK-2 a line the edit kept was added", Y,
  "\t\tdelete(held, e)\n", "\t\tdelete(held, e+\"\\n\")\n", "TestCheckTrail_AddedCopy")
m("CHK-2 a fragment no line of the file holds was added", Y,
  "return !held[e] || ", "return false && !held[e] || ", "TestCheckTrail_AddedCopy")
m("CHK-2 a short line is a copy", Y,
  "len(a) < minKept || ", "", "TestCheckTrail_AddedCopy")
m("CHK-2 a line also printed whole is a copy", Y,
  " || p.lines[a]", "", "TestCheckTrail_AddedCopy")
m("CHK-2 a byte more is enough", Y,
  ">= minRest && !whole[o]", ">= 1 && !whole[o]", "TestCheckTrail_AddedCopy")
m("CHK-2 spaces count as the rest", Y,
  "solid(o)-solid(p.text[start:end])", "len(o)-len(p.text[start:end])", "TestCheckTrail_AddedCopy")
m("CHK-2 a copy may end inside a word", Y,
  "boundaryAfter(p.text[end:closed]) &&", "", "TestCheckTrail_AddedCopy")
m("CHK-2 a copy may end inside a number", Y,
  "unicode.IsLetter(r) || unicode.IsDigit(r)", "unicode.IsLetter(r)", "TestCheckTrail_HeldCopy")
m("CHK-2 an underscore ends a word", Y,
  "r == '_' || ", "", "TestCheckTrail_HeldCopy")
m("CHK-2 a copy may start inside a word", Y,
  "(head || boundaryBefore(p.text[open:start])) && ", "", "TestCheckTrail_HeldCopy")
m("CHK-2 a line the file holds whole is a copy", Y,
  " && !whole[o]", "", "TestCheckTrail_AddedCopy")
m("CHK-2 the file's quoted whole line is not seen", Y,
  "\t\t\twhole[e] = true\n", "\t\t\twhole[e] = false\n", "TestCheckTrail_AddedCopy")
m("CHK-2 the edit's form reads inside a line", Y,
  "\t\tif !anywhere {", "\t\tif false && !anywhere {", "TestCheckTrail_AddedCopy")
m("CHK-2 the second failure's form reads beginnings alone", Y,
  "return find(entries(file), file, calls, key, true)", "return find(entries(file), file, calls, key, false)", "TestCheckTrail_HeldCopy")
m("CHK-2 a beginning is told as a run inside", Y,
  "\t\t\tcase head:\n", "\t\t\tcase head && false:\n", "TestCheckTrail_HeldCopy")
m("CHK-2 the oldest call that printed it is named", Y,
  "for i := len(calls) - 1; i >= 0; i-- {", "for i := range calls {", "TestCheckTrail_NewestCall")
m("CHK-2 the digest has no key", Y,
  "hmac.New(sha256.New, key)", "hmac.New(sha256.New, nil)", "TestCheckTrail_NewestCall")
m("CHK-2 the output compared is unbounded", Y,
  " || text.Len()+len(l) >= maxPrinted", "", "TestCheckTrail_CopyBounds")
m("CHK-2 the file lines compared are unbounded", Y,
  "return out[max(len(out)-maxEntries, 0):]", "return out", "TestCheckTrail_CopyBounds")
m("CHK-2 lengths are in bytes", Y,
  "Kept: utf8.RuneCountInString(a)", "Kept: len(a)", "TestCheckTrail_HeldCopy")

# The wiring (cmd/rashomon/trail_*.go, internal/verify/trail.go): what is read
# for, what is said, and when a note passes the window.
T = "internal/verify/trail.go"
F = "internal/verify/failedloop.go"
TP = "cmd/rashomon/trail_post.go"
TB = "cmd/rashomon/trail_boundary.go"
SF = "internal/recap/stillfailing.go"
SC = "internal/steer/render/slot/check.go"

m("CHK-2 a passed check still gives its lines", T,
  "c.failed() && !ranSince(runs[i+1:], c) &&", "c.failed() && len(runs[i+1:]) >= 0 &&", "TestFailFix_QuietEdits")
m("CHK-2 any failed line is a check", T,
  "if c.runner() != \"\" || c.d.Launch {", "if true {", "TestFailFix_QuietEdits")
m("CHK-2 a run of a Python file is no check", T,
  "return s.Launch || s.PyLaunch", "return s.Launch", "TestFailFix_TheLocalIncident")
m("CHK-2 a log read gives no lines", T,
  "if l.WhileRed {", "if false && l.WhileRed {", "TestFailFix_ALogReadBetween")
m("CHK-2 prose holds entries", T,
  "!codeFile(rel) && !inSet(", "!codeFile(rel) || !inSet(", "TestFailFix_QuietEdits")
m("CHK-2 a run read twice is told again", T,
  " || c.Rounds[n-1].First.ID != call", "", "TestFailFix_QuietCI")
m("CHK-2 every later CI round is told", T,
  "n > 2 && !repeated(n)", "false", "TestFailFix_LaterRounds")
m("CHK-2 a log left unread is not said", T,
  "if !c.Rounds[1].Logged {", "if false && !c.Rounds[1].Logged {", "TestFailFix_TheIncidentInCI")
m("CHK-2 a log that was read is said unread", T,
  "if !c.Rounds[1].Logged {", "if true || !c.Rounds[1].Logged {", "TestFailFix_ALogReadBetween")
m("CHK-2 a push with no edit is told", T,
  "c.LogSince || edits == 0", "c.LogSince || edits < 0", "TestFailFix_QuietCI")
m("CHK-2 a push after a log read is told", T,
  "c.LogSince || edits == 0", "edits == 0", "TestFailFix_QuietCI")
m("CHK-2 a push that reads the log is told", T,
  "if !b.PullRequest && logRead {", "if false && logRead {", "TestFailFix_QuietCI")
m("CHK-2 a pending newest read is red at a boundary", T,
  "if c.State != stateFailing || len(c.Rounds) == 0 {", "if len(c.Rounds) == 0 {", "TestFailFix_QuietCI")

m("CHK-2 the third failure is only the loop again", F,
  "if !repeated(len(chain)) {", "if true || !repeated(len(chain)) {", "TestFailFix_TheLocalIncident")
m("CHK-2 a re-run with no edit counts", F,
  "edits == 0 {\n\t\t\tbreak", "edits < 0 {\n\t\t\tbreak", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 a pass does not restart the count", F,
  "\t\tif !runs[i].failed() {\n\t\t\tbreak", "\t\tif !runs[i].failed() {\n\t\t\tcontinue", "TestFailFix_WhatRestartsTheCount")

m("CHK-2 a subagent's edit is told", TP,
  "if !ok || c.AgentID != \"\" || payload == nil {", "if !ok || payload == nil {", "TestFailFix_QuietEdits")
m("CHK-2 the file as it was is not read", TP,
  "\t\tw.Before = before\n", "\t\t_ = before\n", "TestFailFix_AWholeWrite")
m("CHK-2 a write over an unknown file is said added", TP,
  "w.Whole = kind != \"create\"", "w.Whole = kind == \"\"", "TestFailFix_AWholeWrite")
m("CHK-2 a shell write names no file", TP,
  "return paths\n", "return paths[:0]\n", "TestFailFix_TheLoopsPart")
m("CHK-2 a run inside is told as a beginning", TP,
  "found.Kept, found.Whole, false)", "found.Kept, found.Whole, true)", "TestFailFix_TheLoopsPart")

m("CHK-2 a commit reads CI", TB,
  " || b.Commit && !b.PullRequest", "", "TestFailFix_QuietCI")
m("CHK-2 a pending CI check is still failing at the end", TB,
  "if c.State == \"fail\" {", "if c.State != \"\" {", "TestFailFix_QuietCI")
m("CHK-2 no CI note before a push or a pull request", "cmd/rashomon/pretool_pr.go",
  "found = append(found, ciBoundary(st, p, run, b, pt)...)", "_ = ciBoundary", "TestFailFix_TheIncidentInCI")

m("CHK-2 a third failure is starved by the window", "internal/steer/decide.go",
  " || p == pattern.DeclaredFact && kind == KindFailedAgain", "", "TestFailFix_TheLocalIncident")
m("CHK-2 a near copy takes a failure's place", "internal/steer/budget.go",
  "\t\t\tif k.kind == string(KindNearCopy) {", "\t\t\tif false {", "TestFailFix_TheLocalIncident")
m("CHK-2 measure counts a near copy in the window", "internal/measure/record.go",
  "if l.Kind == string(steer.KindNearCopy) {", "if false {", "TestFailFix_MeasureReadsTheWindow")
m("CHK-2 measure takes any number of near copies", "internal/measure/record.go",
  "near[prompt] > steer.NearCopiesPerPrompt {", "false {", "TestFailFix_MeasureReadsTheWindow")
m("CHK-2 measure refuses a note the window never withholds", "internal/measure/record.go",
  "if steer.PassesWindow(pattern.ID(l.Pattern), steer.Kind(l.Kind)) {", "if false {", "TestFailFix_MeasureReadsTheWindow")

m("CHK-2 a red gate is named twice", SF,
  "if c.Gate == \"\" || verified {", "if true || verified {", "TestFailFix_OpenLines")
m("CHK-2 every open check is named", SF,
  "names[:min(len(names), openShown)]", "names[:len(names)]", "TestFailFix_OpenLines")
m("CHK-2 an open check does not open the line", "internal/recap/endline.go",
  "if open := openLines(p.Open, strings.HasPrefix(state, \"verified\")); open != \"\" {",
  "if open := openLines(p.Open, strings.HasPrefix(state, \"verified\")); false && open != \"\" {", "TestFailFix_EndLineNames")

m("CHK-2 a check's name holds a word no note says", SC,
  "[...][]string{checkNameBanned, approvedBanned}", "[...][]string{approvedBanned}", "TestFailFix_CheckName")
m("CHK-2 a check's name of any length", SC,
  "{1,80}$", "{1,200}$", "TestFailFix_CheckName")
