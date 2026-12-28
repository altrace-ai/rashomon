# LRNE (#475, #477): the epoch a lesson is re-armed by. The session's own count
# of compactions says it first; without one a Claude Code transcript is read
# back from its end, by steps with a margin either side, within a cap and a
# deadline, for the last boundary record. An external tool's error is given no
# Claude Code kind. Each rule is broken once.
B = "internal/directive/boundary.go"
D = "cmd/rashomon/learn_deliver.go"
BACK, LATE = "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps", "TestLRNE_LastBoundaryWithinStopsAtItsDeadline"
BOUND, FAR = "TestLRNT_CompactionReadIsBounded", "TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce"

# The read back.
m("LRNE a step has no margin before it", B, "lo := max(start-maxBoundaryLine, 0)", "lo := start", BACK)
m("LRNE a step has no margin after it", B, "hi := min(end+maxBoundaryLine, size)", "hi := end", BACK)
m("LRNE a word two steps cut is lost", B, "region := w[:min(to+len(word)-1, len(w))]", "region := w[:min(to, len(w))]", BACK)
m("LRNE a step's first boundary is the last", B,
  "for k := len(hits) - 1; k >= 0; k-- {", "for k := 0; k < len(hits); k++ {\n\t\tread = len(w)", BACK)
m("LRNE the read back has no cap", B, "floor := max(size-capBytes, 0)", "floor := min(size-capBytes, 0)", BACK)
m("LRNE a line of any length is a boundary", B, "if h+le-ls >= maxBoundaryLine {", "if false && h+le-ls >= maxBoundaryLine {", BACK)
m("LRNE the read back never asks the clock", B, "if now().After(deadline) {", "if false && now().After(deadline) {", LATE)
m("LRNE a budget of nothing reads a step", B, "if capBytes <= 0 || budget <= 0 {", "if capBytes <= 0 {", LATE)

# The epoch.
m("LRNE a compaction past the tail is not looked for", D, "\tif err == nil && !ok {\n", "\tif false && err == nil && !ok {\n", FAR)
m("LRNE the transcript alone tells of a compaction", D, "\tif st != nil && sessionID != \"\" {\n", "\tif false && st != nil && sessionID != \"\" {\n",
  "TestLRNT_SessionCompactionEpochSkipsTranscriptScan")
m("LRNE any harness's transcript is read", D, "if !claudeHarness(harnessID) || transcript == \"\" {", "if transcript == \"\" {", BOUND)
m("LRNE a presumed Claude Code is none", D, "harness.ID(id) == harness.ClaudeCode || harness.ID(id) == harness.ClaudeCodePresumed",
  "harness.ID(id) == harness.ClaudeCode", BOUND)
m("LRNE an external tool's error is Claude Code's", D, "if call.Class != trace.ActExternal {", "if true || call.Class != trace.ActExternal {",
  "TestLRNT_ExternalToolFailureSkipsClaudeToolError")
