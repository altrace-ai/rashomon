# CHK-2: what the transcript's tail says of a failing check. The bounded tail
# read, the push, CI read and log read a command line runs, the rows and their
# rounds, the lines the calls added to a file, and the shortened copy of a
# printed line. One break per judgment.
R = "internal/checktrail/read.go"
P = "internal/checktrail/parse.go"
C = "internal/checktrail/command.go"
I = "internal/checktrail/ci.go"
L = "internal/checktrail/lines.go"
Y = "internal/checktrail/copy.go"
A = "internal/checktrail/added.go"

# The tail.
m("CHK-2 the whole transcript is read", R,
  "from := max(size-tailBytes-1, 0)", "from := int64(0)", "TestCheckTrail_Bound")
m("CHK-2 a line beginning where the tail does is dropped", R,
  "from := max(size-tailBytes-1, 0)", "from := max(size-tailBytes, 0)", "TestCheckTrail_Cut")
m("CHK-2 the line the tail cuts is read", R,
  "\tif from > 0 {\n\t\t_, buf, _ =", "\tif false && from > 0 {\n\t\t_, buf, _ =", "TestCheckTrail_Cut")
m("CHK-2 a torn record is passed over", P,
  "return !whole || !errors.Is(err, jsonscan.ErrInvalid)", "return !whole || !errors.Is(err, nil)", "TestCheckTrail_Torn")
m("CHK-2 a line still being written is torn", P,
  "return !whole || !errors.Is(err, jsonscan.ErrInvalid)", "return !errors.Is(err, jsonscan.ErrInvalid)", "TestCheckTrail_Torn")
m("CHK-2 a short read is believed", R,
  "n != len(buf)", "n < 0", "TestCheckTrail_Torn")
m("CHK-2 a tail without the word is held all the same", R,
  "if word != nil && !holds(r, from, size, word) {", "if false {", "TestCheckTrail_TailHolds")
m("CHK-2 a word across two blocks is missed", R,
  "keep := min(kept+n, len(word)-1)", "keep := 0", "TestCheckTrail_TailHolds")
m("CHK-2 the current call is held twice", R,
  "\t\tif calls[i].ID == now.ID {", "\t\tif false && calls[i].ID == now.ID {", "TestCheckTrail_With")

# The records.
m("CHK-2 a subagent's call is the session's", P,
  "rec[recSidechain].Kind == jsonscan.True ||", "false && rec[recSidechain].Kind == jsonscan.True ||", "TestCheckTrail_Calls")
m("CHK-2 a call in the person's record counts", P,
  "case t == \"tool_use\" && kind == \"assistant\":", "case t == \"tool_use\":", "TestCheckTrail_Calls")
m("CHK-2 a result in the agent's record counts", P,
  "case t == \"tool_result\" && kind == \"user\":", "case t == \"tool_result\":", "TestCheckTrail_Calls")
m("CHK-2 a replayed call is held twice", P,
  "\t\t\tp.calls[i].ID = \"\"\n", "\t\t\tp.calls[i].ID = id\n", "TestCheckTrail_Calls")
m("CHK-2 a failed result reads as a success", P,
  "= true, b[blockError].Kind == jsonscan.True, resultText(", "= true, false, resultText(", "TestCheckTrail_Calls")
m("CHK-2 another tool's command is a shell line", P,
  "\tif tool == \"Bash\" {", "\tif true {", "TestCheckTrail_Calls")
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
m("CHK-2 an edit with no old text is one within the file", P,
  "Whole: old == \"\"}", "Whole: false}", "TestCheckTrail_Edits")
m("CHK-2 an edit that does not read is one of nothing", P,
  "Whole: old == \"\"}, ok && has", "Whole: old == \"\"}, ok || has", "TestCheckTrail_Edits")
m("CHK-2 an edit wherever its text stands is of the first", P,
  "All: in[inputAll].Kind == jsonscan.True", "All: false", "TestCheckTrail_Edits")
m("CHK-2 one unread edit of several is passed over", P,
  "\t\tif !ok {\n\t\t\tc.Edits = nil", "\t\tif false && !ok {\n\t\t\tc.Edits = nil", "TestCheckTrail_Edits")
m("CHK-2 an edit's text of any length is read", P,
  "int(sp.Len)-2 > maxText", "false", "TestCheckTrail_Edits")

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
m("CHK-2 git's own options hide its push", C,
  "case \"-C\", \"-c\", \"--git-dir\"", "case \"-c\", \"--git-dir\"", "TestCheckTrail_Commands")
m("CHK-2 a long dry run is a push", C,
  "w == \"--dry-run\" || ", "", "TestCheckTrail_Commands")
m("CHK-2 a short dry run is a push", C,
  " || w == \"-n\"", "", "TestCheckTrail_Commands")
m("CHK-2 git push's help is a push", C,
  " || w == \"--help\" })", " })", "TestCheckTrail_Commands")
m("CHK-2 a work tree checked out is left as it was", C,
  "case \"checkout\", \"switch\", \"restore\",", "case \"switch\", \"restore\",", "TestCheckTrail_Commands")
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
m("CHK-2 an interpreter's option is its script", C,
  " && !strings.HasPrefix(words[1], \"-\") {", " {", "TestCheckTrail_Script")
m("CHK-2 a script is the same in any directory", C,
  "\t\t\tout = append(out, strings.Join(words, \" \"))\n", "", "TestCheckTrail_Script")
m("CHK-2 an interpreter at a path is the script", C,
  "case interpreter(path.Base(words[0])):", "case interpreter(words[0]):", "TestCheckTrail_Script")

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
  "return was[e] || ", "return false && was[e] || ", "TestCheckTrail_AddedCopy")
m("CHK-2 a short line is a copy", Y,
  "len(a) < minKept || ", "", "TestCheckTrail_AddedCopy")
m("CHK-2 a line also printed whole is a copy", Y,
  " || p.lines[a]", "", "TestCheckTrail_AddedCopy")
m("CHK-2 a byte more is enough", Y,
  "solid(o)-solid(a) < minRest", "solid(o)-solid(a) < 1", "TestCheckTrail_AddedCopy")
m("CHK-2 spaces count as the rest", Y,
  "solid(o)-solid(a) < minRest", "len(o)-len(a) < minRest", "TestCheckTrail_AddedCopy")
m("CHK-2 a copy may end inside a word", Y,
  "\t\tcase !boundaryAfter(o[from+len(a):]):\n", "\t\tcase false:\n", "TestCheckTrail_AddedCopy")
m("CHK-2 a copy may end inside a number", Y,
  "unicode.IsLetter(r) || unicode.IsDigit(r)", "unicode.IsLetter(r)", "TestCheckTrail_PartOf")
m("CHK-2 an underscore ends a word", Y,
  "r == '_' || ", "", "TestCheckTrail_PartOf")
m("CHK-2 a copy may start inside a word", Y,
  "\t\tcase boundaryBefore(o[:from]):\n", "\t\tcase true:\n", "TestCheckTrail_PartOf")
m("CHK-2 a line the file holds whole is a copy", Y,
  " || whole[o] {", " {", "TestCheckTrail_AddedCopy")
m("CHK-2 the file's quoted whole line is not seen", Y,
  "\t\t\tout[e] = true\n", "\t\t\tout[e] = false\n", "TestCheckTrail_AddedCopy")
m("CHK-2 the edit's form tells a run inside a line", Y,
  "case inside && anywhere && !ran:", "case inside && !ran:", "TestCheckTrail_AddedCopy")
m("CHK-2 the second failure's form reads beginnings alone", Y,
  "return find(entries(lines), held(lines), calls, key, true)", "return find(entries(lines), held(lines), calls, key, false)", "TestCheckTrail_PartOf")
m("CHK-2 a beginning is told as a run inside", Y,
  "return p.copyOf(a, o, at, true, key), true", "return p.copyOf(a, o, at, false, key), true", "TestCheckTrail_PartOf")
m("CHK-2 the line cut short before the mark is a printed line", Y,
  "j+1 < len(lines) && strings.Contains(lines[j+1], cutMark)", "false", "TestCheckTrail_PartOf")
m("CHK-2 the line after the cut mark is a printed line", Y,
  "j > 0 && strings.Contains(lines[j-1], cutMark)", "false", "TestCheckTrail_PartOf")
m("CHK-2 the line the mark stands in is a printed line", Y,
  "cut := strings.Contains(l, cutMark) || ", "cut := ", "TestCheckTrail_PartOf")
m("CHK-2 the oldest call that printed it is named", Y,
  "for i := len(calls) - 1; i >= 0; i-- {", "for i := range calls {", "TestCheckTrail_NewestCall")
m("CHK-2 the digest has no key", Y,
  "hmac.New(sha256.New, key)", "hmac.New(sha256.New, nil)", "TestCheckTrail_NewestCall")
m("CHK-2 the output compared is unbounded", Y,
  " || text.Len()+len(l) >= maxPrinted", "", "TestCheckTrail_CopyBounds")
m("CHK-2 the file lines compared are unbounded", Y,
  "return out[max(len(out)-maxEntries, 0):]", "return out", "TestCheckTrail_CopyBounds")
m("CHK-2 lengths are in bytes", Y,
  "Kept: utf8.RuneCountInString(a)", "Kept: len(a)", "TestCheckTrail_PartOf")

# The lines the calls added to a file.
m("CHK-2 a work tree git rewrote is still followed", A,
  "\t\t\tif does(c.Command, actRewrite) {", "\t\t\tif false && does(c.Command, actRewrite) {", "TestCheckTrail_Added")
m("CHK-2 a failed shell line shows what it wrote", A,
  "; shown && !c.Failed {", "; shown {", "TestCheckTrail_Added")
m("CHK-2 a file written unseen is still followed", A,
  "\t\t\t\t\tf.dark = true\n", "\t\t\t\t\tf.dark = false\n", "TestCheckTrail_Added")
m("CHK-2 an edit whose input did not read is passed over", A,
  "f.dark = f.dark || c.Edits == nil", "f.dark = f.dark || false", "TestCheckTrail_Added")
m("CHK-2 a failed edit wrote its lines", A,
  "case c.Failed || c.File == \"\":", "case c.File == \"\":", "TestCheckTrail_Added")
m("CHK-2 a call with no result wrote its lines", A,
  "\t\tcase !c.Answered:\n", "\t\tcase false:\n", "TestCheckTrail_Added")
m("CHK-2 a notebook's edit is passed over", A,
  "at(c.File).dark = true", "at(c.File).dark = false", "TestCheckTrail_Added")
m("CHK-2 a file outside the project is followed", A,
  "\t\tif n == \"\" {\n\t\t\treturn &File{}", "\t\tif false {\n\t\t\treturn &File{}", "TestCheckTrail_Added")
m("CHK-2 the lines held of a file are unbounded", A,
  "f.Lines = f.Lines[max(len(f.Lines)-maxEntries, 0):]", "", "TestCheckTrail_AddedBound")
m("CHK-2 a whole write keeps what was followed", A,
  "f.Lines, f.Written = put, true", "f.Lines, f.Written = append(f.Lines, put...), true", "TestCheckTrail_Added")
m("CHK-2 a whole write is said to add", A,
  "f.Lines, f.Written = put, true", "f.Lines, f.Written = put, false", "TestCheckTrail_Added")
m("CHK-2 the first and last of an edit's text are whole lines", A,
  "return lines[min(1, len(lines)):max(len(lines)-1, 1)]", "return lines", "TestCheckTrail_Added")
m("CHK-2 an edit within a followed line leaves it", A,
  "if strings.Contains(line, e.Old) && (e.All || !hit) {", "if false {", "TestCheckTrail_Added")
m("CHK-2 a followed line's text is replaced once", A,
  "\tif e.All {\n\t\tn = -1", "\tif false {\n\t\tn = -1", "TestCheckTrail_Added")
m("CHK-2 a line of the old text stays followed", A,
  "touched := gone[line] || head", "touched := head", "TestCheckTrail_Added")
m("CHK-2 a line the edit begins in stays followed", A,
  "head && strings.HasSuffix(line, old[0])", "head && line == old[0]", "TestCheckTrail_Added")
m("CHK-2 a line the edit ends in stays followed", A,
  "tail && strings.HasPrefix(line, old[last])", "tail && line == old[last]", "TestCheckTrail_Added")
m("CHK-2 a first line the edit keeps lets its like go", A,
  "head := len(put) == 1 || put[0] != old[0]", "head := true", "TestCheckTrail_Added")
m("CHK-2 a last line the edit keeps lets its like go", A,
  "tail := len(put) == 1 || put[len(put)-1] != old[last]", "tail := true", "TestCheckTrail_Added")
m("CHK-2 a line the edit writes again is let go", A,
  "return touched && !stays[line]", "return touched", "TestCheckTrail_Added")
m("CHK-2 a line of the old text is added again", A,
  "\t\tif !was[line] {", "\t\tif true {", "TestCheckTrail_Added")
m("CHK-2 two redirections show the first's text", A,
  "if len(targets) != 1 || at < 0 {", "if len(targets) == 0 || at < 0 {", "TestCheckTrail_Added")
m("CHK-2 a second redirection on the line is not seen", A,
  " || strings.Contains(strings.TrimLeft(own, \">\"), \">\") {", " {", "TestCheckTrail_Added")
m("CHK-2 a redirection of another stream is the line's", A,
  "!slices.Equal(before[len(before)-1].Words, c.Words[:n]) || ", "", "TestCheckTrail_Added")
m("CHK-2 a word the shell expands is its text", A,
  " || slices.Contains(c.Expands, true) {", " {", "TestCheckTrail_Added")
m("CHK-2 a redirection on a later line is not seen", A,
  "case strings.Contains(rest, \">\") || ", "case ", "TestCheckTrail_Added")
m("CHK-2 echo's escape is its text", A,
  " || strings.Contains(strings.Join(args, \"\"), `\\`) && c.Words[0] != \"printf\":", ":", "TestCheckTrail_Added")
m("CHK-2 echo's flag is its text", A,
  " && !strings.HasPrefix(args[0], \"-\"):", ":", "TestCheckTrail_Added")
m("CHK-2 printf's text needs no line feed", A,
  "strings.HasSuffix(args[0], `\\n`) && ", "", "TestCheckTrail_Added")
m("CHK-2 printf's verb is its text", A,
  "!strings.ContainsAny(strings.ReplaceAll(args[0], `\\n`, \"\"), `%\\`):", "true:", "TestCheckTrail_Added")
m("CHK-2 a redirection over the file adds to it", A,
  "over = !strings.HasPrefix(own, \">>\")", "over = false", "TestCheckTrail_Added")
m("CHK-2 a here-document's expansions are its text", A,
  "closed && (quoted || !strings.ContainsAny(body, \"$`\\\\\"))", "closed", "TestCheckTrail_Added")
m("CHK-2 a here-document never closed is read", A,
  "end != \"\" && closed && (quoted", "end != \"\" && (closed || !quoted) && (quoted", "TestCheckTrail_Added")

# The wiring (cmd/rashomon/trail_*.go, internal/verify/trail.go): what is read
# for, what is said, and when a note passes the window.
T = "internal/verify/trail.go"
F = "internal/verify/failedloop.go"
TP = "cmd/rashomon/trail_post.go"
TB = "cmd/rashomon/trail_boundary.go"
SF = "internal/recap/stillfailing.go"
SC = "internal/steer/render/slot/check.go"
D = "internal/steer/decide.go"
M = "internal/measure/record.go"

m("CHK-2 a passed check still gives its lines", T,
  "c.failed() && !ranSince(runs[i+1:], c) && isCheck(", "c.failed() && len(runs[i+1:]) >= 0 && isCheck(", "TestFailFix_QuietEdits")
m("CHK-2 any failed line is a check", T,
  "if c.runner() != \"\" || c.d.Launch {", "if true {", "TestFailFix_QuietEdits")
m("CHK-2 a run of a Python file is no check", T,
  "return shape.Derive(\"Bash\", in, key).HookLaunch()", "return shape.Derive(\"Bash\", in, key).Launch", "TestFailFix_TheLocalIncident")
m("CHK-2 a log read gives no lines", T,
  "if l.WhileRed {", "if false && l.WhileRed {", "TestFailFix_ALogReadBetween")
m("CHK-2 a pass with another argument leaves the check failing", T,
  "return script != \"\" && slices.ContainsFunc(", "return false && slices.ContainsFunc(", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a later run that failed closes the failure", T,
  "return c.Answered && !c.Failed && checktrail.Script(c.Command) == script", "return c.Answered && checktrail.Script(c.Command) == script", "TestFailFix_APassWithOtherArguments")
m("CHK-2 another script's pass closes the failure", T,
  "checktrail.Script(c.Command) == script", "checktrail.Script(c.Command) != \"\"", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a pass with another argument is counted through", T,
  "\t\tif t.PassedSince(ids[i]) {", "\t\tif false {", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 prose holds entries", T,
  "!codeFile(rel) && !inSet(", "!codeFile(rel) || !inSet(", "TestFailFix_QuietEdits")
m("CHK-2 a payload that shows no file says a line was added", T,
  "\tif w.Added {\n", "\tif true {\n", "TestFailFix_NoProjectFileIsRead")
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
m("CHK-2 a pending CI check is still failing at the end", T,
  "if c.Red() && !named && madeUnder(run, c.Last.ID, prompt) {", "if !named && madeUnder(run, c.Last.ID, prompt) {", "TestFailFix_QuietCI")
m("CHK-2 a CI read of an earlier turn is named at every later end", T,
  "if c.Red() && !named && madeUnder(run, c.Last.ID, prompt) {", "if c.Red() && !named {", "TestFailFix_ACIReadOfAnEarlierTurn")
m("CHK-2 a read whose prompt the record holds is of every turn", T,
  "return prompt == \"\" || d.PromptID == nil || *d.PromptID == prompt", "return true", "TestFailFix_ACIReadOfAnEarlierTurn")
m("CHK-2 a new pull request is told of another's check", T,
  "if b.Opens || !c.ReadFor(b.PR) {", "if !c.ReadFor(b.PR) {", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a pull request is told of a check read for another", T,
  "if b.Opens || !c.ReadFor(b.PR) {", "if b.Opens {", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a pull request named by its URL is another", I,
  "pullOf(c.pr) == pullOf(selector)", "c.pr == selector", "TestFailFix_ThePullRequestTheReadWasOf")
m("CHK-2 a check edited since it failed is still failing", T,
  "\tf.Edited = edits > 0\n", "\tf.Edited = edits < 0\n", "TestFailFix_TheTurnsLine")
m("CHK-2 a run inside is told as a beginning", T,
  "found.Kept, found.Whole, found.Head, f.Written)", "found.Kept, found.Whole, true, f.Written)", "TestFailFix_TheLoopsPart")
m("CHK-2 a file written whole is said added to", T,
  "found.Kept, found.Whole, found.Head, f.Written)", "found.Kept, found.Whole, found.Head, false)", "TestFailFix_TheLoopsPart")
m("CHK-2 a code file's line is told beside the loop", T,
  "if !EntryFile(f.Name) || slot.Path(f.Name).Validate() != nil {", "if slot.Path(f.Name).Validate() != nil {", "TestFailFix_WhatTheLoopFollows")
m("CHK-2 a line added before the first failure is told", T,
  "failed, since = append(failed, c), min(since, i)", "failed, since = append(failed, c), min(0, i)", "TestFailFix_WhatTheLoopFollows")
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

m("CHK-2 a subagent's edit is told", TP,
  "if !ok || c.AgentID != \"\" || transcript == \"\" {", "if !ok || transcript == \"\" {", "TestFailFix_QuietEdits")
m("CHK-2 a CI read is looked for only where a command starts with it", TP,
  "const ciRead = \"gh pr checks\"", "const ciRead = \"\\\"gh pr checks\"", "TestFailFix_ARedReadBehindAPipe")
m("CHK-2 a failing check on record is looked for as a CI read", TP,
  "\tif need {\n", "\tif !need {\n", "TestFailFix_TheLocalIncident")
m("CHK-2 a failing check on record does not open the transcript", TP,
  "tailCalls(transcript, verify.HoldsFailingCheck(run))", "tailCalls(transcript, false)", "TestFailFix_TheLocalIncident")
m("CHK-2 the file as it was is not read from the payload", TP,
  "w := verify.NearWrite{Before: before, After: before, Added: known}", "w := verify.NearWrite{Before: before, After: before}", "TestFailFix_TheLocalIncident")
m("CHK-2 a write over an unknown file is said to add", TP,
  "kind == \"create\" {", "kind != \"\" {", "TestFailFix_AWholeWrite")
m("CHK-2 a new file's lines are said written", TP,
  "kind == \"create\" {", "kind == \"created\" {", "TestFailFix_AWholeWrite")
m("CHK-2 an edit the file as it was does not hold is followed into it", TP,
  "w.Added = w.Added && old != \"\" && strings.Contains(w.After, old)", "w.Added = w.Added && old != \"\"", "TestFailFix_NoProjectFileIsRead")
m("CHK-2 the first and last lines of an edit's text are whole", TP,
  "append(inner, lines[min(1, len(lines)):max(len(lines)-1, 1)]...)", "append(inner, lines...)", "TestFailFix_NoProjectFileIsRead")

m("CHK-2 a commit reads CI", TB,
  " || b.Commit && !b.PullRequest", "", "TestFailFix_QuietCI")
m("CHK-2 the turn's line names a script that passed since", TB,
  "if !trail.PassedSince(f.Call) {", "if true {", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a failed script on record does not open the transcript", TB,
  "tailCalls(transcript, len(failed) > 0)", "tailCalls(transcript, false)", "TestFailFix_APassWithOtherArguments")
m("CHK-2 no CI note before a push or a pull request", "cmd/rashomon/pretool_pr.go",
  "found = append(found, ciBoundary(st, p, run, b, pt)...)", "_ = ciBoundary", "TestFailFix_TheIncidentInCI")

m("CHK-2 a third failure is starved by the window", D,
  " || p == pattern.DeclaredFact && kind == KindFailedAgain", "", "TestFailFix_TheLocalIncident")
m("CHK-2 a prompt's near copies are unbounded", D,
  "case p.f.Kind == KindNearCopy && have.near >= maxNearCopies:", "case false:", "TestFailFix_TwoNearCopiesAPrompt")
m("CHK-2 a prompt gives three near copies", D,
  "const maxNearCopies = 2\n", "const maxNearCopies = 3\n", "TestFailFix_TwoNearCopiesAPrompt")
m("CHK-2 a near copy takes a failure's place", "internal/steer/budget.go",
  "\t\t\tif k.kind == string(KindNearCopy) {", "\t\t\tif false {", "TestFailFix_TheLocalIncident")
m("CHK-2 measure counts a near copy in the window", M,
  "if l.Kind == string(steer.KindNearCopy) {", "if false {", "TestFailFix_MeasureReadsTheWindow")
m("CHK-2 measure takes any number of near copies", M,
  "near[prompt] > steer.NearCopiesPerPrompt {", "false {", "TestFailFix_MeasureReadsTheWindow")
m("CHK-2 measure refuses a note the window never withholds", M,
  "if steer.PassesWindow(pattern.ID(l.Pattern), steer.Kind(l.Kind)) {", "if false {", "TestFailFix_MeasureReadsTheWindow")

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
m("CHK-2 a file removed is a file written before a re-run", F,
  "runs[at].d.Seq, removal); edits == 0 {", "runs[at].d.Seq, nil); edits == 0 {", "TestFailFix_WhatRestartsTheCount")
m("CHK-2 a line that removes and writes only removed", C,
  "return whole && n > 0 && len(targets) == n", "return whole && n > 0 && len(targets) >= n", "TestCheckTrail_Removed")
m("CHK-2 rm's option is a file it removes", C,
  "\t\t\t\tif !strings.HasPrefix(w, \"-\") {\n\t\t\t\t\tn++", "\t\t\t\tif !strings.HasPrefix(w, \"--\") {\n\t\t\t\t\tn++", "TestCheckTrail_Removed")
m("CHK-2 a line that removes nothing only removed", C,
  "return whole && n > 0 && len(targets) == n", "return whole && len(targets) == n", "TestCheckTrail_Removed")
m("CHK-2 a three-letter extension is passed over before verify's rule", TP,
  "dot < 1 || n < 1 || n > 2 || base[0] == '.'", "dot < 1 || n < 1 || n > 3 || base[0] == '.'", "TestFailFix_AShortExtensionIsNoEntryFile")
m("CHK-2 a dotfile with a short extension is passed over", TP,
  "n > 2 || base[0] == '.' || bytes.IndexByte", "n > 2 || bytes.IndexByte", "TestFailFix_AShortExtensionIsNoEntryFile")
m("CHK-2 a name with a backslash is passed over by its last bytes", TP,
  " || bytes.IndexByte(base, '\\\\') >= 0 {", " {", "TestFailFix_AShortExtensionIsNoEntryFile")
m("CHK-2 an extension of any two bytes is short", TP,
  "(c < '0' || c > '9') && (c|0x20 < 'a' || c|0x20 > 'z') {", "(c < '0' || c > '9') && false {", "TestFailFix_AShortExtensionIsNoEntryFile")
m("CHK-2 no name is passed over before verify's rule", TP,
  "dot < 1 || n < 1 || n > 2 || base[0] == '.'", "dot < 1 || n < 1 || n > 0 || base[0] == '.'", "TestFailFix_AShortExtensionIsNoEntryFile")
m("CHK-2 a push after the read is not passed to the line", TB,
  "recap.OpenCheck{CI: c.Name, Seq: c.Seq, Since: c.Pushed}", "recap.OpenCheck{CI: c.Name, Seq: c.Seq}", "TestFailFix_AShellEditAndTheName")
m("CHK-2 a push before the read is a push since it", I,
  "\t\tc.PushSince = false\n", "", "TestFailFix_TheIncidentInCI")
EL = "internal/recap/endline.go"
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

m("CHK-2 a check's name holds a word no note says", SC,
  "[...][]string{said, approvedBanned}", "[...][]string{said[:0], approvedBanned}", "TestFailFix_CheckName")
m("CHK-2 a check's name of any length", SC,
  "checkNameMax   = 80", "checkNameMax   = 200", "TestFailFix_CheckName")
m("CHK-2 a check's name holds any byte", SC,
  "ok = isAlnum(s[i]) || strings.IndexByte(checkNameParts+\"._-\", s[i]) >= 0", "ok = true", "TestFailFix_CheckName")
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
m("CHK-2 a name the slot refuses is shown", SC,
  "if c := CheckName(name); c.Validate() == nil {", "if c := CheckName(name); true {", "TestFailFix_CallsAndShortened")
m("CHK-2 an edit is said to repeat itself", SC,
  "if e.Of <= 0 || e.Of >= e.Call {", "if e.Of <= 0 {", "TestFailFix_CallsAndShortened")
m("CHK-2 a steer line holds a CI check's name", "internal/steer/slots.go",
  "\t\t\tif v.Shown() {", "\t\t\tif false {", "TestSlotsOf_EverySlotTypeHasARow")
