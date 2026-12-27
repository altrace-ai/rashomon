# CHK-2.1: the transcript's tail and a line that is a shortened copy of a
# printed one. The bounded read, the calls it holds, the lines the calls added
# to a file, the copy test, and the notes at the edit and beside the second
# failure. One break per judgment.
R = "internal/checktrail/read.go"
P = "internal/checktrail/parse.go"
C = "internal/checktrail/command.go"
L = "internal/checktrail/lines.go"
Y = "internal/checktrail/copy.go"
A = "internal/checktrail/added.go"
T = "internal/verify/trail.go"
TP = "cmd/rashomon/trail_post.go"
D = "internal/steer/decide.go"
M = "internal/measure/record.go"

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
m("CHK-2 git's own options hide its push", C,
  "case \"-C\", \"-c\", \"--git-dir\"", "case \"-c\", \"--git-dir\"", "TestCheckTrail_Commands")
m("CHK-2 a work tree checked out is left as it was", C,
  "case \"checkout\", \"switch\", \"restore\",", "case \"switch\", \"restore\",", "TestCheckTrail_Commands")
m("CHK-2 an interpreter's option is its script", C,
  " && !strings.HasPrefix(words[1], \"-\") {", " {", "TestCheckTrail_Script")
m("CHK-2 a script is the same in any directory", C,
  "\t\t\tout = append(out, strings.Join(words, \" \"))\n", "", "TestCheckTrail_Script")
m("CHK-2 an interpreter at a path is the script", C,
  "case interpreter(path.Base(words[0])):", "case interpreter(words[0]):", "TestCheckTrail_Script")

# The printed line and the file's line.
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
m("CHK-2 a passed check still gives its lines", T,
  "c.failed() && !ranSince(runs[i+1:], c) && isCheck(", "c.failed() && len(runs[i+1:]) >= 0 && isCheck(", "TestFailFix_QuietEdits")
m("CHK-2 any failed line is a check", T,
  "if c.runner() != \"\" || c.d.Launch {", "if true {", "TestFailFix_QuietEdits")
m("CHK-2 a run of a Python file is no check", T,
  "return shape.Derive(\"Bash\", in, key).HookLaunch()", "return shape.Derive(\"Bash\", in, key).Launch", "TestFailFix_TheLocalIncident")
m("CHK-2 a pass with another argument leaves the check failing", T,
  "return script != \"\" && slices.ContainsFunc(", "return false && slices.ContainsFunc(", "TestFailFix_APassWithOtherArguments")
m("CHK-2 a later run that failed closes the failure", T,
  "return c.Answered && !c.Failed && checktrail.Script(c.Command) == script", "return c.Answered && checktrail.Script(c.Command) == script", "TestFailFix_APassWithOtherArguments")
m("CHK-2 another script's pass closes the failure", T,
  "checktrail.Script(c.Command) == script", "checktrail.Script(c.Command) != \"\"", "TestFailFix_APassWithOtherArguments")
m("CHK-2 prose holds entries", T,
  "!codeFile(rel) && !inSet(", "!codeFile(rel) || !inSet(", "TestFailFix_QuietEdits")
m("CHK-2 a payload that shows no file says a line was added", T,
  "\tif w.Added {\n", "\tif true {\n", "TestFailFix_NoProjectFileIsRead")
m("CHK-2 a run inside is told as a beginning", T,
  "found.Kept, found.Whole, found.Head, f.Written)", "found.Kept, found.Whole, true, f.Written)", "TestFailFix_TheLoopsPart")
m("CHK-2 a file written whole is said added to", T,
  "found.Kept, found.Whole, found.Head, f.Written)", "found.Kept, found.Whole, found.Head, false)", "TestFailFix_TheLoopsPart")
m("CHK-2 a code file's line is told beside the loop", T,
  "if !EntryFile(f.Name) || slot.Path(f.Name).Validate() != nil {", "if slot.Path(f.Name).Validate() != nil {", "TestFailFix_WhatTheLoopFollows")
m("CHK-2 a line added before the first failure is told", T,
  "failed, since = append(failed, c), min(since, i)", "failed, since = append(failed, c), min(0, i)", "TestFailFix_WhatTheLoopFollows")
m("CHK-2 a subagent's edit is told", TP,
  "if !ok || c.AgentID != \"\" || transcript == \"\" {", "if !ok || transcript == \"\" {", "TestFailFix_QuietEdits")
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
