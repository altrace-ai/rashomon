# CHK-2.3: CI checks. The command line, pushes, reads and log reads, the rows
# and their rounds, and the notes at a CI read, before a push and before a
# pull request. One break per judgment.
R = "internal/checktrail/read.go"
C = "internal/checktrail/command.go"
I = "internal/checktrail/ci.go"
L = "internal/checktrail/lines.go"
T = "internal/verify/trail.go"
TP = "cmd/rashomon/trail_post.go"
TB = "cmd/rashomon/trail_boundary.go"
SC = "internal/steer/render/slot/check.go"

# The tail.
m("CHK-2 a tail without the word is held all the same", R,
  "if word != nil && !holds(r, from, size, word) {", "if false {", "TestCheckTrail_TailHolds")
m("CHK-2 a word across two blocks is missed", R,
  "keep := min(kept+n, len(word)-1)", "keep := 0", "TestCheckTrail_TailHolds")

# The command line.
m("CHK-2 a line the splitter stops in runs nothing", C,
  "\tif !whole {\n\t\t// The splitter stops", "\tif false && !whole {\n\t\t// The splitter stops", "TestCheckTrail_Commands")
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
m("CHK-2 a long dry run is a push", C,
  "w == \"--dry-run\" || ", "", "TestCheckTrail_Commands")
m("CHK-2 a short dry run is a push", C,
  " || w == \"-n\"", "", "TestCheckTrail_Commands")
m("CHK-2 git push's help is a push", C,
  " || w == \"--help\" })", " })", "TestCheckTrail_Commands")
m("CHK-2 gh's help is a read", C,
  "case \"--help\", \"-h\":", "case \"-h\":", "TestCheckTrail_Commands")
m("CHK-2 gh's repository is its subcommand", C,
  "case \"-R\", \"--repo\", \"-i\",", "case \"--repo\", \"-i\",", "TestCheckTrail_Commands")
m("CHK-2 a flag's value is the pull request", C,
  "\"-i\", \"--interval\", ", "", "TestCheckTrail_PullRequest")
m("CHK-2 the pull request a read names is not kept", C,
  "pr: strings.Join(gh[2:min(len(gh), 3)], \"\")", "pr: \"\"", "TestCheckTrail_PullRequest")
m("CHK-2 git's fatal line lets a push count", C,
  " || strings.HasPrefix(line, \"fatal: \")", "", "TestCheckTrail_Rejected")

# Pushes, reads and log reads.
m("CHK-2 a failed push is a push", I,
  "(!c.Failed || len(table)", "(true || len(table)", "TestCheckTrail_State")
m("CHK-2 a red read's exit undoes the push before it", I,
  "len(table) > 0 && has(ran[i:], actChecks)", "false && has(ran[i:], actChecks)", "TestCheckTrail_State")
m("CHK-2 a read before a failed push vouches for it", I,
  "has(ran[i:], actChecks)", "has(ran[i*0:], actChecks)", "TestCheckTrail_State")
m("CHK-2 a rejected push is a push", I,
  "!rejected(c.Output) && ", "", "TestCheckTrail_State")
m("CHK-2 a log read that printed nothing gives its lines", I,
  "\t\t\tif hasPrinted(c.Output) {", "\t\t\tif true {", "TestCheckTrail_State")
m("CHK-2 another tool's call is a shell call", I,
  "calls[i].Tool == \"Bash\" && calls[i].Answered", "calls[i].Answered", "TestCheckTrail_State")
m("CHK-2 a call with no result counts", I,
  "calls[i].Tool == \"Bash\" && calls[i].Answered", "calls[i].Tool == \"Bash\"", "TestCheckTrail_State")
m("CHK-2 a log read in a form the commands do not show is not seen", I,
  "mayLog := has(ran, actLogs) || strings.Contains(c.Command, logWords)", "mayLog := has(ran, actLogs)", "TestCheckTrail_LogSince")
m("CHK-2 gh's flags between its words hide a log read", I,
  "mayLog := has(ran, actLogs) || strings.Contains(c.Command, logWords)", "mayLog := strings.Contains(c.Command, logWords)", "TestCheckTrail_LogSince")
m("CHK-2 a log read after the read in its line is before it", I,
  "\tif mayLog {\n\t\tt.logged()\n\t}\n}", "}", "TestCheckTrail_LogSince")
m("CHK-2 a log read before the read in its line is not between two runs", I,
  "\tif mayLog {\n\t\tt.logged()\n\t}\n\tread := false", "\tread := false", "TestCheckTrail_State")

# The rounds.
m("CHK-2 a push is not seen between reads", I,
  "\t\t\t\t\tt.ci.Checks[n].push = m\n", "\t\t\t\t\tt.ci.Checks[n].push = Mark{At: n + m.At*0}\n", "TestCheckTrail_State")
m("CHK-2 a log read is not seen between reads", I,
  ".logged, t.ci.Checks[i].LogSince = true, true", ".logged, t.ci.Checks[i].LogSince = false, true", "TestCheckTrail_State")
m("CHK-2 a log read is not seen since the newest read", I,
  ".logged, t.ci.Checks[i].LogSince = true, true", ".logged, t.ci.Checks[i].LogSince = true, false", "TestCheckTrail_LogSince")
m("CHK-2 a log read stands for every later read", I,
  "c.Last, c.State, c.Failing, c.LogSince = m, r.state, failing, false", "c.Last, c.State, c.Failing = m, r.state, failing", "TestCheckTrail_LogSince")
m("CHK-2 a log read while nothing was red counts", I,
  "\t\tif len(t.ci.Checks[i].Rounds) > 0 {", "\t\tif true {", "TestCheckTrail_State")
m("CHK-2 a pass clears nothing", I,
  "c.Rounds, c.urls, c.passed = nil, nil, m.At", "c.passed = m.At", "TestCheckTrail_State")
m("CHK-2 a log read before a pass is about a red check", I,
  "c.Rounds, c.urls, c.passed = nil, nil, m.At", "c.Rounds, c.urls = nil, nil", "TestCheckTrail_State")
m("CHK-2 a pass on another pull request clears this one", I,
  " || c.pr != read.pr && c.pr != \"\" && read.pr != \"\" {", " {", "TestCheckTrail_State")
m("CHK-2 a pass in another repository clears this one", I,
  " || c.repo != read.repo", "", "TestCheckTrail_State")
m("CHK-2 the branch's own pass clears no pull request named", I,
  " && c.pr != \"\" && read.pr != \"\" {", " {", "TestCheckTrail_State")
m("CHK-2 a pass on the branch's own leaves a named one failing in state", I,
  "\t\tif c.State == stateFail {\n\t\t\tc.State = statePass", "\t\tif false {\n\t\t\tc.State = statePass", "TestCheckTrail_State")
m("CHK-2 every pull request's rows are one check's", I,
  "key := repo + \"\\x00\" + pr + \"\\x00\" + r.name", "key := repo + \"\\x00\" + r.name", "TestCheckTrail_State")
m("CHK-2 every repository's rows are one check's", I,
  "key := repo + \"\\x00\" + pr + \"\\x00\" + r.name", "key := pr + \"\\x00\" + r.name", "TestCheckTrail_State")
m("CHK-2 a red needs no push to be a new run", I,
  "n == 0 || c.push.ID != \"\" && !c.urls[url]", "n == 0 || !c.urls[url]", "TestCheckTrail_State")
m("CHK-2 one run read twice is two", I,
  "n == 0 || c.push.ID != \"\" && !c.urls[url]", "n == 0 || c.push.ID != \"\"", "TestCheckTrail_State")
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
m("CHK-2 a row with no URL is one beside any program", I,
  "if bare || strings.HasPrefix(r.url, \"https://\")", "if true || strings.HasPrefix(r.url, \"https://\")", "TestCheckTrail_Rows")
m("CHK-2 a row with no URL is none beside gh alone", I,
  "if bare || strings.HasPrefix(r.url, \"https://\")", "if strings.HasPrefix(r.url, \"https://\")", "TestCheckTrail_Rows")
m("CHK-2 a program that prints beside gh is not seen", I,
  "return !whole || slices.ContainsFunc(cmds,", "return !whole && slices.ContainsFunc(cmds,", "TestCheckTrail_State")
m("CHK-2 a push beside gh prints rows", I,
  "return actOf(words).act != actPush", "return true", "TestCheckTrail_State")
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

# The wiring (cmd/rashomon/trail_*.go, internal/verify/trail.go): what is read
# for, what is said, and when a note passes the window.
m("CHK-2 a log read gives no lines", T,
  "if l.WhileRed {", "if false && l.WhileRed {", "TestFailFix_ALogReadBetween")
m("CHK-2 a run read twice is told again", T,
  " || c.Rounds[n-1].First.ID != call", "", "TestFailFix_QuietCI")
m("CHK-2 every later CI round is told", T,
  "n > 2 && !repeated(n)", "false", "TestFailFix_LaterRounds")
m("CHK-2 a log left unread is not said", T,
  "return render.CILoopUnreadBinding(b)", "return b", "TestFailFix_TheIncidentInCI")
m("CHK-2 a log that was read is said unread", T,
  "logged = logged || r.Logged", "logged = logged || false", "TestFailFix_ALogReadBetween")
m("CHK-2 a subagent's gh call between two runs is not seen", T,
  "logged := t.subagentRanGh(run, t.seq[rounds[0].First.ID])", "logged := false", "TestFailFix_ALogReadNoNoteSees")
m("CHK-2 a subagent's gh call before a push is not seen", T,
  " || t.subagentRanGh(run, at) {", " {", "TestFailFix_ALogReadNoNoteSees")
m("CHK-2 a subagent's gh call before the read counts", T,
  "return d.Seq > seq && d.AgentID != nil", "return d.AgentID != nil", "TestFailFix_ALogReadNoNoteSees")
m("CHK-2 the session's own gh call is a subagent's", T,
  "d.Seq > seq && d.AgentID != nil && ", "d.Seq > seq && ", "TestFailFix_ALogReadNoNoteSees")
m("CHK-2 a push with no edit is told", T,
  "c.LogSince || edits == 0", "c.LogSince || edits < 0", "TestFailFix_QuietCI")
m("CHK-2 a push after a log read is told", T,
  "logRead || c.LogSince || edits == 0", "logRead || edits == 0", "TestFailFix_QuietCI")
m("CHK-2 a push that reads the log is told", T,
  "logRead || c.LogSince || edits == 0", "c.LogSince || edits == 0", "TestFailFix_QuietCI")
m("CHK-2 a pending newest read is red at a boundary", T,
  "\t\tif !c.Red() {\n\t\t\tcontinue", "\t\tif len(c.Rounds) == 0 {\n\t\t\tcontinue", "TestFailFix_QuietCI")
m("CHK-2 a new pull request is told of another's check", T,
  "if b.Opens || !c.ReadFor(b.PR) {", "if !c.ReadFor(b.PR) {", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a pull request is told of a check read for another", T,
  "if b.Opens || !c.ReadFor(b.PR) {", "if b.Opens {", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a pull request named by its URL is another", I,
  "pullOf(c.pr) == pullOf(selector)", "c.pr == selector", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a CI read is looked for only where a command starts with it", TP,
  "const ciRead = \"gh pr checks\"", "const ciRead = \"\\\"gh pr checks\"", "TestFailFix_ARedReadBehindAPipe")
m("CHK-2 a failing check on record is looked for as a CI read", TP,
  "\tif need {\n", "\tif !need {\n", "TestFailFix_TheLocalIncident")
m("CHK-2 a failing check on record does not open the transcript", TP,
  "tailCalls(transcript, verify.HoldsFailingCheck(run))", "tailCalls(transcript, false)", "TestFailFix_TheLocalIncident")
m("CHK-2 a commit reads CI", TB,
  " || b.Commit && !b.PullRequest", "", "TestFailFix_QuietCI")
m("CHK-2 no CI note before a push or a pull request", "cmd/rashomon/pretool_pr.go",
  "found = append(found, ciBoundary(st, p, run, b, pt)...)", "_ = ciBoundary", "TestFailFix_TheIncidentInCI")
m("CHK-2 a check's name holds a word no note says", SC,
  "[...][]string{said, approvedBanned}", "[...][]string{said[:0], approvedBanned}", "TestFailFix_CheckName")
m("CHK-2 a check's name of any length", SC,
  "checkNameMax   = 80", "checkNameMax   = 200", "TestFailFix_CheckName")
m("CHK-2 a check's name holds any byte", SC,
  "ok = isAlnum(s[i]) || strings.IndexByte(checkNameParts+\"._-\", s[i]) >= 0", "ok = true", "TestFailFix_CheckName")
m("CHK-2 a name the slot refuses is shown", SC,
  "if c := CheckName(name); c.Validate() == nil {", "if c := CheckName(name); true {", "TestFailFix_CallsAndShortened")
m("CHK-2 a steer line holds a CI check's name", "internal/steer/slots.go",
  "\t\t\tif v.Shown() {", "\t\t\tif false {", "TestSlotsOf_EverySlotTypeHasARow")
