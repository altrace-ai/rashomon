# ONE-FP1 (#411 finding 2, #413 finding 1): one failure has one key for the
# miner, the hook and the labeller. The key reads the failed result alone,
# through one window both ends of which the hook holds; a line passing runs
# print keeps its key and makes no lesson; a key of the version 2 rule is told
# by its own digest, and one of a rule this build does not know is named.
W = "internal/failtext/failtext.go"
P = "internal/hook/post.go"
F = "internal/episode/fingerprint.go"
K = "internal/episode/kindrule.go"
D = "internal/episode/detect.go"
M = "internal/learn/mine.go"
R = "internal/learn/mine_rows.go"
C = "internal/learn/replay.go"
L = "internal/learn/pairs.go"
T = "internal/learn/trigger.go"
V = "cmd/rashomon/learn.go"
B = "cmd/rashomon/learn_pairs.go"
DUAL = "TestFingerprint_MaskInvarianceForDualSaltV2V3"

m("ONE-FP1 a long text keeps its start alone", W,
  "\treturn string(head) + \"\\n\" + string(tail)\n", "\treturn string(head) + \"\\n\" + string(tail[:0])\n",
  "TestOneFP_TheWindowIsBothEnds")
m("ONE-FP1 the hook holds the head alone", P,
  "\treturn failtext.Join(head, tail), nil\n", "\t_ = tail\n\treturn string(head), nil\n",
  "TestOneFP_TheHookHoldsTheWindow")
m("ONE-FP1 the miner reads the whole text", F,
  "lines(failtext.Window(stripToolUseError(out)))", "lines(stripToolUseError(out) + failtext.Window(\"\"))",
  "TestOneFP_MinerHookAndLabeller")
m("ONE-FP1 the transcript's tags are part of the text", F,
  "\tif !wrapped {\n", "\tif !wrapped || true {\n", DUAL)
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

# A key of the version 2 rule.
m("ONE-FP1 version 2 has this rule's salt", F,
  "\t\tsalt = \"episode-fp/2\\x00\"\n", "\t\tsalt = \"episode-fp/3\\x00\"\n", DUAL)
m("ONE-FP1 the salt moved", F,
  "\t\tsalt = \"episode-fp/3\\x00\"\n", "\t\tsalt = \"episode-fp/4\\x00\"\n", DUAL)
m("ONE-FP1 a rule nobody knows is known", F,
  "\t\treturn \"\", false\n", "\t\treturn \"\", true\n", DUAL)
m("ONE-FP1 the hook looks for this rule's fingerprint alone", K,
  "slices.Contains(DigestsFor(k.FPV, a.result), k.FP)", "slices.Contains(DigestsFor(FingerprintVersion, a.result), k.FP)",
  "TestOneFP_MinerHookAndLabeller")
m("ONE-FP1 the labeller looks for this rule's fingerprint alone", K,
  "\td, known := DigestFor(k.FPV, template)\n", "\td, known := DigestFor(FingerprintVersion, template)\n",
  "TestNames_AKeyOfAnotherRule")
m("ONE-FP1 the miner proposes a version 2 lesson's mistake again", R,
  "\t\tif *ls.Key == was {\n", "\t\tif false && *ls.Key == was {\n", "TestOneFP_AVersionTwoLessonIsNotProposedAgain")
m("ONE-FP1 any version 2 lesson of the act stands for the mistake", R,
  "|| !slices.Contains(oldFPs, ls.Key.FP) {\n", "|| false && !slices.Contains(oldFPs, ls.Key.FP) {\n", "TestOneFP_AVersionTwoLessonIsNotProposedAgain")
m("ONE-FP1 the row's version 2 digest is of the masked line", R,
  "episode.DigestFor(olderFPV, e.Template)", "episode.DigestFor(olderFPV, hideCommand(e.Template, e.Words))",
  "TestOneFP_ARowKeepsTheOlderRulesOneName")
m("ONE-FP1 the row drops the line version 2 chose", R,
  "\tif r.OldFP = e.OldFP; e.Key.FP != \"\" && r.OldFP == \"\" {\n", "\tif e.Key.FP != \"\" && r.OldFP == \"\" {\n",
  "TestOneFP_ARowKeepsTheOlderRulesOneName")
m("ONE-FP1 the miner's version 2 line is one passing runs print", F,
  "if _, seen := common[t]; !seen && rank >= most {", "if _, seen := common[t]; (true || !seen) && rank >= most {",
  "TestFingerprintV2_PicksOneLine")
m("ONE-FP1 a version 2 key of the exit status names every failure", F,
  "\t\tout = slices.DeleteFunc(out, isLowSignalV2)\n", "\t\tout = slices.DeleteFunc(out, func(string) bool { return false })\n",
  "TestOneFP_VersionTwoExitCodeDoesNotMatch")
m("ONE-FP1 a failure with no line but the exit status has none", F,
  "\tif slices.ContainsFunc(out, func(t string) bool { return !isLowSignalV2(t) }) {\n", "\tif len(out) > 0 {\n",
  "TestOneFP_VersionTwoExitCodeDoesNotMatch")
m("ONE-FP1 the labeller takes this rule's line for version 2's", K,
  "\tif k.FPV == historyVersion && k.FP != \"\" && len(e.OldFPs) > 0 {\n",
  "\tif k.FPV == historyVersion && k.FP != \"\" && len(e.OldFPs) > 0 && !k.Names(e.Key, e.Template) {\n",
  "TestOneFP_VersionTwoExitCodeDoesNotMatch")
m("ONE-FP1 a version 2 lesson holds a newer one's trial slot", T,
  "cmp.Or(older(x)-older(y), ", "cmp.Or(0*(older(x)-older(y)), ", "TestOneFP_AVersionTwoLessonGivesWay")
m("ONE-FP1 a version 2 lesson is silent", T,
  "ls.Key != nil && ls.Key.DeadRule() && (", "ls.Key != nil && ls.Key.OldRule() && (", "TestOneFP_AVersionTwoLessonGivesWay")

# A key of a rule this build does not know.
m("ONE-FP1 a pair of an older key is labelled", L,
  "\tif ls.Key != nil && ls.Key.DeadRule() {\n", "\tif ls.Key != nil && ls.Key.DeadRule() && false {\n",
  "TestOneFP_APairOfAnOlderKey")
m("ONE-FP1 a version 2 pair is not labelled", L,
  "\tif ls.Key != nil && ls.Key.DeadRule() {\n", "\tif ls.Key != nil && ls.Key.OldRule() {\n",
  "TestOneFP_AVersionTwoPairIsLabelled")
m("ONE-FP1 an older key's lesson says nothing", V,
  "\tif ls.Key == nil || !ls.Key.DeadRule() {\n", "\tif ls.Key == nil || ls.Key.DeadRule() || true {\n",
  "TestOneFP_ALessonKeyedByAnOlderRule")
m("ONE-FP1 a version 2 lesson reads as one no longer sent", V,
  "\tif ls.Key == nil || !ls.Key.DeadRule() {\n", "\tif ls.Key == nil || !ls.Key.OldRule() {\n",
  "TestOneFP_ALessonKeyedByAnOlderRule")
m("ONE-FP1 a lesson that is not sent reads as one that is", V,
  "\tif ls.Silent() {\n\t\teffect", "\tif ls.Silent() && false {\n\t\teffect", "TestOneFP_ALessonKeyedByAnOlderRule")
m("ONE-FP1 a lesson of an older key holds a trial slot", T,
  "|| ls.Key == nil || ls.Silent() {", "|| ls.Key == nil {", "TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot")
m("ONE-FP1 a proven preventive lesson of an older key is not given", T,
  "(ls.Mode == ModeCorrective || ls.Tier != TierProven)", "(ls.Mode == ModeCorrective || ls.Tier != \"\")",
  "TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot")
m("ONE-FP1 lessons drops an older key's line", "cmd/rashomon/verbs_lessons.go",
  "\t\t\t\trows.WriteString(ls.oldKey)\n", "", "TestOneFP_LessonsSaysItToo")

# A fix read by a later run, and where the labeller reads from.
m("ONE-FP1 a fix is dropped where the line is marked since", R,
  "r.Template == old.Template || r.Template == \"\" || old.Template == \"\"", "r.Template == old.Template || old.Template == \"\"",
  "TestOneFP_AFixReadLater")
m("ONE-FP1 a marked line's mark is lost with its fix", R,
  "\t\tif late && m.rows[at].Template == \"\" {\n", "\t\tif late && m.rows[at].ID == \"\" {\n", "TestOneFP_AFixReadLater")
m("ONE-FP1 the labeller reads paths from where the session began", B,
  "\t\t\tif at := of(dir); at != \"\" {\n\t\t\t\treturn at\n", "\t\t\tif at := of(dir); at != \"\" {\n\t\t\t\treturn dir\n",
  "TestOneFP_TheLabellerReadsASession")
