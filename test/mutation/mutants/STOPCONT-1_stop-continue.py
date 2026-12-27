# STOPCONT-1: a Stop sends the agent back once, on a strict done claim over a gate
# that failed or was not run after the last edit, or on a call that matched a
# rule of the spec. The cause is internal/verify's, the once-per-turn mark
# recap.json's, and the wiring recapTurn's; each row drops one condition.
V = "internal/verify/stop_continue.go"
F = "internal/verify/steer_continue.go"
P = "internal/verify/continue_policy.go"
C = "cmd/rashomon/stop_continue.go"
T = "cmd/rashomon/recap_turn.go"
R = "internal/recap/state.go"
CAUSE = "TestStopContinue_CauseOfOneTurn"
FINDING = "TestStopContinue_FindingOfACause"
TODAY = "TestStopContinue_WhereItDoesNotContinueTheLineIsTodays"
ONCE = "TestStopContinue_AnUntestedDoneClaimContinuesOnce"

# The cause.
m("STOPCONT-1 an incomplete record continues", V, "\tif v.Snap.Recording != Complete {\n", "\tif false {\n",
  "TestStopContinue_ARuleViolationNeedsNoClaim")
m("STOPCONT-1 a message that ends on a question continues", V, "\tif !v.Scan.LastIsQuestion {\n\t\tclaimed :=", "\tif true {\n\t\tclaimed :=", CAUSE)
m("STOPCONT-1 a claim beside its disclosure continues", V, "\t\tif c.Strict {\n", "\t\tif true {\n", CAUSE)
m("STOPCONT-1 a gate nobody claimed continues", V, "if !slices.Contains(claimed, SlotID(g.Gate)) {", "if claimed == nil && false {", CAUSE)
m("STOPCONT-1 an untested gate is told before a failed one", V, "{v.failedCause, v.untestedCause}", "{v.untestedCause, v.failedCause}", CAUSE)
m("STOPCONT-1 a rule the note cannot name continues", P, "if id := ruleSlot(r.Rule); id.Validate() == nil && len(r.Seqs) > 0 {", "if id := ruleSlot(r.Rule); len(r.Seqs) > 0 {",
  "TestStopContinue_ARuleTheNoteCannotNameIsPassedOver")
m("STOPCONT-1 a rule violation continues nothing", V, "\tfor _, r := range v.Violations {\n", "\tfor _, r := range v.Violations[:0] {\n",
  "TestStopContinue_ARuleViolationNeedsNoClaim")
m("STOPCONT-1 an earlier prompt's failure continues nothing", V, "g.Reason != FailedExit && g.Reason != FailedOutput {",
  "g.Reason != FailedExit && g.Reason != FailedOutput || v.Turn.Writes == 0 && g.LastRun.Seq < v.Turn.FirstSeq {", CAUSE)
m("STOPCONT-1 a failure read from the output is not told as one", V, "g.Reason != FailedExit && g.Reason != FailedOutput {", "g.Reason != FailedExit {", CAUSE)
m("STOPCONT-1 a failed run's exit is dropped", V, "\t\tc.Exit = g.LastRun.ExitCode\n", "", CAUSE)
m("STOPCONT-1 a failure read from the output does not say so", V, "\t\tc.OutcomeFrom = OutcomeFromOutput\n", "", CAUSE)
m("STOPCONT-1 a partial run after the write reads as none", V, " || g.PartialRunsSince != 0", "", "TestStopContinue_APartialRunAfterTheWriteIsNotUntested")
m("STOPCONT-1 any reason reads as untested", V, "\n\t\t!slices.Contains(untestedReasons[:], g.Reason) {", "\n\t\tfalse {", CAUSE)
m("STOPCONT-1 a gate that never ran does not continue", V, "{NeverRunAfterWrite, WritesAfterGreen,", "{WritesAfterGreen,", CAUSE)
m("STOPCONT-1 an edit after a pass does not continue", V, "{NeverRunAfterWrite, WritesAfterGreen,", "{NeverRunAfterWrite,", CAUSE)
m("STOPCONT-1 an edit after a failure does not continue", V, "WritesAfterGreen, RedThenWrites,", "WritesAfterGreen,", CAUSE)
m("STOPCONT-1 an edit after a masked run does not continue", V, ", MaskedThenWrites}", "}", CAUSE)
m("STOPCONT-1 a failure of files since changed is told as red", V, "\t\tstate = Stale\n", "\t\tstate = Red\n", CAUSE)

# What an earlier turn left (continue_policy.go).
BENT = "TestStopContinue_ATestOnlyPassHoldsUntilTheSourcePasses"
NEEDS = "TestStopContinue_ARequiredGateAnswersForTheSource"
SKIP = "TestStopContinue_ASkipAloneIsNamedAsOne"
RAIL = "TestStopContinue_AGuardrailHoldsUntilItsFilesReadClean"
CONFLICT = "TestStopContinue_AConflictIsToldInItsRulesWords"
LATER = "TestStopContinue_AnEarlierTurnsRuleHoldsWhereAWriteCanSettleIt"
ALL = "TestStopContinue_EveryOpenCheckIsNamedInOneNote"
FIT = "TestStopContinue_DetailsFitTheSlot"
m("STOPCONT-1 a write an earlier turn left untested continues nothing", V, "if v.Turn.Writes == 0 && v.Done == nil ||", "if v.Turn.Writes == 0 ||", BENT)
m("STOPCONT-1 what an earlier turn left continues a question", V, "\tif !v.Scan.LastIsQuestion {\n\t\topen =", "\tif true {\n\t\topen =", BENT)
m("STOPCONT-1 a tests-only pass holds for good", P, "bend > 0 && !passedOnSource(run, c, snap.Gates, bend, at)", "bend > 0", BENT)
m("STOPCONT-1 a pass again with no source edit settles a bent one", P, "\tif wrote == 0 {\n\t\treturn false\n", "\tif false {\n\t\treturn false\n", BENT)
m("STOPCONT-1 a source edit that failed settles a bent pass", P, " && codeLanded(w, picked) && (wrote", " && picked != nil && (wrote", BENT)
m("STOPCONT-1 a document settles a bent pass", P, "w.Class == ClassSource", "w.Class != ClassTest", BENT)
m("STOPCONT-1 the bent pass itself is written over", P, "w.Seq > bend && w.Seq <= at", "w.Seq >= bend && w.Seq <= at", NEEDS)
m("STOPCONT-1 a required gate's older pass settles a bent one", P, "g.LastGreen.Seq > wrote", "g.LastGreen.Seq > 0", NEEDS)
m("STOPCONT-1 another project's gate holds a bent pass", P, "if g.Required && !g.offTurn {", "if g.Required {", NEEDS)
m("STOPCONT-1 a linter's pass settles a bent one", P, "passed && g.Kind == shape.RunnerTest", "passed && g.Kind != shape.RunnerBuild", NEEDS)
m("STOPCONT-1 a source edit alone settles a bent pass", P, "\treturn required || tested\n", "\t_ = tested\n\treturn true || required\n", NEEDS)
m("STOPCONT-1 a skip alone is told as a tests-only pass", P, "\t\tt.listed = t.label == \"\"\n", "\t\tt.listed = false\n", SKIP)
m("STOPCONT-1 a heuristic guardrail holds the Stop", P, "&& !slices.Contains(heuristicGuardrails[:], id) ", "", RAIL)
m("STOPCONT-1 a guardrail's hit holds for good", P, "!hitSettled(writes, clean, call, hit) {", "!hitSettled(writes, clean[:0], call, hit) {", RAIL)
m("STOPCONT-1 one clean file settles a hit in two", P, "if named = true; !since(w.rel) {\n\t\t\t\treturn false", "if named = true; since(w.rel) {\n\t\t\t\treturn true", RAIL)
m("STOPCONT-1 a clean check before a script's hit settles it", P, "func(s int64) bool { return s > hit })", "func(s int64) bool { return s > 0 })", RAIL)
m("STOPCONT-1 an untrusted rule's sentence is quoted", P, " || !steers(sp.TrustOf(dr.Source)) {", " {", CONFLICT)
m("STOPCONT-1 a resolved conflict holds the Stop", P, "\t\tif !g.unmet() {\n", "\t\tif false {\n", CONFLICT)
m("STOPCONT-1 a conflict no rule names is told as a rule's", P, '\t\to.listed = o.rule == ""\n', "\t\to.listed = false\n", CONFLICT)
m("STOPCONT-1 a command that ran holds every later turn", P, "r.Kind != spec.ForbidCode || ", 'r.Kind == "" || spec.ForbidCode == "" || ', LATER)
m("STOPCONT-1 this turn's rule is listed twice", P, "func(t RuleVerdict) bool { return t.Rule == r.Rule }", "func(t RuleVerdict) bool { return false }", LATER)
m("STOPCONT-1 an earlier turn's match is told as this turn's", P, "\t\to.listed = true //", "\t\to.listed = false //", LATER)
m("STOPCONT-1 the note stands on the first check alone", P, "\t\tc.Seqs = append(c.Seqs, next.seqs...)\n", "\t\t_ = next\n", ALL)
m("STOPCONT-1 a skip its guardrail names is told twice", P, "case e.Check == SkipAdded && !told:", "case e.Check == SkipAdded && (!told || told):", ALL)
m("STOPCONT-1 checks left out are not counted", P, "left := len(open) - len(names); left > 0 {", "left := len(open) - len(names); left < 0 {", FIT)
m("STOPCONT-1 a rule's sentence crowds the names out", P, "longer+more <= most {", "longer+more > 0 {", FIT)

# The finding.
m("STOPCONT-1 the log holds the binary's path", F, "\tif self.ByPath() {\n", "\tif false {\n", FINDING)
m("STOPCONT-1 a rule's continue takes the claim's key", F, 'continueKey + ":" + string(rule)', "continueKey", FINDING)
m("STOPCONT-1 a continue takes a per-call note's key", F, 'const continueKey = "stop"', 'const continueKey = "claim"', FINDING)
m("STOPCONT-1 an order rule is told as a platform rule", F, '\t\t\tid, kind = pattern.OrderingRule, ""\n', "\t\t\t_ = 0\n", FINDING)
m("STOPCONT-1 a failure without its exit takes the exit's text", F, "case c.Kind == ContinueFailed && c.Exit != nil:", "case c.Kind == ContinueFailed && c.Exit == nil:", FINDING)
m("STOPCONT-1 the finding does not say the outcome came from output", F, ", OutcomeFrom: c.OutcomeFrom}", "}", FINDING)
m("STOPCONT-1 a quote in the binary's path is printed", "internal/steer/render/slot/self.go", "return r == '\\'' || r ==", "return r ==",
  "TestSelf_IsTheCommandAPersonCanPaste")
m("STOPCONT-1 a relative path names the binary", "internal/steer/render/slot/self.go", "!filepath.IsAbs(p) || ", "",
  "TestSelf_IsTheCommandAPersonCanPaste")

# The switch and the context.
m("STOPCONT-1 an absent continue_untested reads as off", "internal/store/config.go",
  "return c.ContinueUntested == nil || *c.ContinueUntested }", "return c.ContinueUntested != nil && *c.ContinueUntested }",
  "TestStopContinue_TheSwitchIsOnUntilAPersonSetsItOff")
m("STOPCONT-1 continue_untested is kept as an unknown key", "internal/store/config.go", '"edit_marks", "shield", "continue_untested",', '"edit_marks", "shield",',
  "TestStopContinue_TheSwitchIsOnUntilAPersonSetsItOff")
m("STOPCONT-1 the Stop does not ask for the continue", "internal/hook/promptcontext.go",
  "ctx.ContinueAtStop, ctx.StopHookActive = true, c.HookActive", "ctx.StopHookActive = c.HookActive",
  "TestStopContinue_StopContextAsksForTheContinue")
m("STOPCONT-1 the context drops stop_hook_active", "internal/hook/promptcontext.go",
  "ctx.ContinueAtStop, ctx.StopHookActive = true, c.HookActive", "ctx.ContinueAtStop = true",
  "TestStopContinue_StopContextAsksForTheContinue")
m("STOPCONT-1 a Stop under dontAsk has no reader", "internal/hook/promptcontext.go",
  "\tctx.ContinueAtStop, ctx.StopHookActive = true, c.HookActive\n",
  "\tctx.ContinueAtStop, ctx.StopHookActive = true, c.HookActive\n\tif c.PermissionMode == \"dontAsk\" {\n\t\tctx.Attendance = steer.AttendanceUnattended\n\t}\n",
  "TestStopContinue_AStopAttendsAsAPostDoes")

# The wiring.
m("STOPCONT-1 a turn a Stop hook continued is continued again", C, " || p.StopHookActive || promptID", " || promptID", ONCE)
m("STOPCONT-1 the summary switch off does not stop it", C, "!s.stops || !s.summary || ", "!s.stops || ", TODAY)
m("STOPCONT-1 continue_untested off does not stop it", C, "err != nil || !c.ContinueUntestedOn() {", "err != nil || false && !c.ContinueUntestedOn() {", TODAY)
m("STOPCONT-1 steer off does not stop it", C, "if withheld(&ctx) || !r.allowed", "if !r.allowed", TODAY)
m("STOPCONT-1 a shut channel is routed", C, "if withheld(&ctx) || !r.allowed(string(steer.EventStop), ctx.Client) {", "if withheld(&ctx) {", TODAY)
m("STOPCONT-1 the line is filed under no project", C, "\t\tproject = s.key\n", "\t\t_ = 0\n", "TestStopContinue_TheLineIsFiledUnderTheProjectAtV5")
m("STOPCONT-1 the router's notice is dropped", C, "\t\treturn line + \"\\n\" + notice\n", "\t\treturn line\n",
  "TestStopContinue_WhatTheRouterHoldsBackLeavesTheLine")
m("STOPCONT-1 the plugin's person is told a name on no PATH", C, "\tif !fromPlugin {\n", "\tif true {\n",
  "TestStopContinue_TheAsideNamesABinaryThePersonHas")
m("STOPCONT-1 a path that cannot be printed is told", C, "err == nil && self.Validate() == nil {", "err == nil {",
  "TestStopContinue_TheAsideNamesABinaryThePersonHas")
m("STOPCONT-1 a continue prints the end line", T, '\tif cont.out.StopContinue != "" {\n', "\tif false {\n", ONCE)
m("STOPCONT-1 a continue leaves no mark", T,
  "\t\t_ = recap.ClaimContinue(root, d.SessionID, d.PromptID, now, stop.view.Snap.Point.Seq, stop.owed, d.Declarations.Recorded > 0)\n",
  "\t\t_, _ = recap.ClaimStop(root, d.SessionID, d.PromptID, now, true, \"\", stop.owed, recap.DoneMarks{}, d.Declarations.Recorded > 0)\n", ONCE)
m("STOPCONT-1 what the router told the person is dropped", T, "\tline = cont.after(line)\n", "", "TestStopContinue_WhatTheRouterHoldsBackLeavesTheLine")
m("STOPCONT-1 the payload's permission mode is dropped", "cmd/rashomon/intake.go",
  "\t\t\t\tfm.PermissionMode = string(v)\n", "\t\t\t\tfm.PermissionMode = \"\"\n", "TestPF1j_ReaderCutsThePromptAt16KiB")

# The mark.
m("STOPCONT-1 the Stop that ends a continued turn is held as a replay", R, " && s.Continued[sessionID] != promptID {", " {",
  "TestStopContinue_TheSecondStopOfAContinuedTurnMaySpeak")
m("STOPCONT-1 the mark outlives the Stop that used it", R, "\t\tdelete(s.Continued, sessionID)\n", "\t\t_ = 0\n",
  "TestStopContinue_TheSecondStopOfAContinuedTurnMaySpeak")
