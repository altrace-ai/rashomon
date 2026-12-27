# ONE-FP1 (#411 finding 2, #413 finding 1): one failure has one key for the
# miner, the hook and the labeller. The key reads the failed result alone,
# through one window both ends of which the hook holds; a line passing runs
# print keeps its key and makes no lesson; keys of the earlier rule are named.
W = "internal/failtext/failtext.go"
P = "internal/hook/post.go"
F = "internal/episode/fingerprint.go"
D = "internal/episode/detect.go"
M = "internal/learn/mine.go"
R = "internal/learn/mine_rows.go"
C = "internal/learn/replay.go"
L = "internal/learn/pairs.go"
T = "internal/learn/trigger.go"
V = "cmd/rashomon/learn.go"
B = "cmd/rashomon/learn_pairs.go"

m("ONE-FP1 a long text keeps its start alone", W,
  "\treturn string(head) + \"\\n\" + string(tail)\n", "\treturn string(head) + \"\\n\" + string(tail[:0])\n",
  "TestOneFP_TheWindowIsBothEnds")
m("ONE-FP1 the hook holds the head alone", P,
  "\treturn failtext.Join(head, tail), nil\n", "\t_ = tail\n\treturn string(head), nil\n",
  "TestOneFP_TheHookHoldsTheWindow")
m("ONE-FP1 the miner reads the whole text", F,
  "lines(failtext.Window(out))", "lines(out + failtext.Window(\"\"))", "TestOneFP_MinerHookAndLabeller")
m("ONE-FP1 a passing run's line marks nothing", D,
  "\t_, common := b[a.sig][tmpl]\n", "\t_, common := b[a.sig][\"\\x00\"]\n",
  "TestDetect_ALinePassingRunsPrint")
m("ONE-FP1 a marked line's row keeps the line", R,
  "\tif !e.Common {\n", "\tif !e.Common || true {\n", "TestOneFP_ALinePassingRunsPrintMakesNoLesson")
m("ONE-FP1 a marked key is a candidate", C,
  "\t\tif g.common || !Candidate(ev) {\n", "\t\tif !Candidate(ev) {\n", "TestOneFP_ALinePassingRunsPrintMakesNoLesson")
m("ONE-FP1 a row of an earlier rule is a candidate's", R,
  "\t\tif r.Key.FPV != 0 && r.Key.FPV != episode.FingerprintVersion {\n", "\t\tif r.Key.FPV < 0 {\n",
  "TestOneFP_ARowOfAnEarlierRule")
m("ONE-FP1 marks of an earlier rule are read", "internal/learn/mine_marks.go",
  " || f.Schema == marksSchemaByRule {", " {", "TestOneFP_ATranscriptReadAgain")
m("ONE-FP1 a new rule is not said", M,
  "\tif r.Rekeyed {\n", "\tif r.Rekeyed && false {\n", "TestOneFP_ATranscriptReadAgain")
m("ONE-FP1 a pair of an older key is labelled", L,
  "\tif ls.Key.OldRule() {\n", "\tif ls.Key.OldRule() && false {\n", "TestOneFP_APairOfAnOlderKey")
m("ONE-FP1 an older key's lesson says nothing", V,
  "\tif ls.Key == nil || !ls.Key.OldRule() {\n", "\tif ls.Key == nil || ls.Key.OldRule() || true {\n",
  "TestOneFP_ALessonKeyedByAnOlderRule")
m("ONE-FP1 a lesson that is not sent reads as one that is", V,
  "\tif ls.Silent() {\n\t\teffect", "\tif ls.Silent() && false {\n\t\teffect", "TestOneFP_ALessonKeyedByAnOlderRule")
m("ONE-FP1 a lesson of an older key holds a trial slot", T,
  "|| ls.Key == nil || ls.Silent() {", "|| ls.Key == nil {", "TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot")
m("ONE-FP1 a proven preventive lesson of an older key is not given", T,
  "(ls.Mode == ModeCorrective || ls.Tier != TierProven)", "(ls.Mode == ModeCorrective || ls.Tier != \"\")",
  "TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot")
m("ONE-FP1 a fix is dropped where the line is marked since", R,
  "r.Template == old.Template || r.Template == \"\" || old.Template == \"\"", "r.Template == old.Template || old.Template == \"\"",
  "TestOneFP_AFixReadLater")
m("ONE-FP1 a marked line's mark is lost with its fix", R,
  "\t\tif late && m.rows[at].Template == \"\" {\n", "\t\tif late && m.rows[at].ID == \"\" {\n", "TestOneFP_AFixReadLater")
m("ONE-FP1 the labeller reads paths from where the session began", B,
  "learn.DetectOptions(sessionRoot(steps), nil)", "learn.DetectOptions(\"\", nil)", "TestOneFP_TheLabellerReadsASession")
m("ONE-FP1 lessons drops an older key's line", "cmd/rashomon/verbs_lessons.go",
  "\t\t\t\trows.WriteString(ls.oldKey)\n", "", "TestOneFP_LessonsSaysItToo")
