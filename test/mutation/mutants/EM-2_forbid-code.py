# EM-2 (EDITMARKS-WIRE1; C4 1.2): forbid_code read over whole landed files.
# PostToolUse reads each covered file the call left, up to maxCodeScanBytes,
# whatever tool wrote it: a match is a RuleHit, none in any file read is a
# SpecEventCodeChecked, and a file not read leaves neither (rules_code.go).
# The Stop reads the answers by path: a file's last clean write settles its
# earlier hits and unread writes (rules_landed.go).
C = "internal/verify/rules_code.go"
P = "internal/verify/rules_landed.go"
m("EM-2 a file over the cap is read", C,
  "regfile.ReadCapped(f.AbsPath, maxCodeScanBytes)", "regfile.ReadCapped(f.AbsPath, 4*maxCodeScanBytes)",
  "TestEM2_TheCallIsJudgedOnTheWholeFile")
IMPORTS["EM-2 a file over the cap is read"] = (C, "f.ContentRead && len(f.Content) <= maxCodeScanBytes", "f.ContentRead")
m("EM-2 forbid_code runs on failed calls", C,
  "\tif event != string(steer.EventPostToolUse) {\n\t\treturn view\n\t}\n\tfiles",
  "\tif event == \"\" {\n\t\treturn view\n\t}\n\tfiles",
  "TestEM2_OnlyACoveredLandedWriteIsRead")
m("EM-2 a call with no input reads its file", C,
  "rel == \"\" || len(call.Input) == 0 || call.Project", "rel == \"\" || call.Project",
  "TestEM2_OnlyACoveredLandedWriteIsRead")
m("EM-2 a file not read is a clean check", C,
  "\t\t\t\tunread = true\n", "\t\t\t\tunread = false\n",
  "TestEM2_TheCallIsJudgedOnTheWholeFile")
m("EM-2 a deleted file is not read", C,
  "\tif f.Deleted {\n\t\treturn nil, true\n", "\tif f.Deleted {\n\t\treturn nil, false\n",
  "TestEM2_TheCallIsJudgedOnTheWholeFile")
m("EM-2 clean check omitted so Stop stays undecided", C,
  "\t\t\tview.CodeChecks = append(view.CodeChecks, said)\n", "\t\t\t_ = said\n",
  "TestEM2_")
m("EM-2 rule hit omitted on a match", C,
  "\t\t\tview.Hits = append(view.Hits, said)\n", "\t\t\t_ = said\n",
  "TestEM2_")
m("EM-2 a code record ignores the source digest", P,
  "return sameRuleID(h.RuleID, id) && h.SourceDigest == digest }", "return sameRuleID(h.RuleID, id) }",
  "TestEM2_")
m("EM-2 a hit is never settled", P,
  "stands = stands || last[w.rel] <= hit || !clean[last[w.rel]]", "stands = true",
  "TestEM2_ALaterCleanWriteSettlesItsFile")
m("EM-2 any later write settles a hit", P,
  " || last[w.rel] <= hit || !clean[last[w.rel]]", " || last[w.rel] <= hit",
  "TestEM2_ALaterCleanWriteSettlesItsFile")
m("EM-2 a hit of a call that named no file is settled", P,
  "\t\tif stands || named == 0 {\n", "\t\tif stands {\n",
  "TestEM2_ALaterCleanWriteSettlesItsFile")
IMPORTS["EM-2 a hit of a call that named no file is settled"] = (P,
  "\t\tstands := slices.Contains(c.unnamed, call) || slices.Contains(c.unnamed, hit)\n", "\t\tstands := named < 0\n")
m("EM-2 an unread write is never superseded", P,
  "(clean[w.exec] || clean[last[w.rel]])", "clean[w.exec]",
  "TestEM2_ALaterCleanWriteSettlesItsFile")
