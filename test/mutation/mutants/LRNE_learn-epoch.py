# LRN-E: a lesson's compaction mark is read however far back the compaction
# lies, within maxEpochBack. The tail alone lost it as soon as more than
# TailBytes followed, and the lesson was not given again. The kill row is the
# named test's.
B = "internal/directive/boundary.go"
C = "cmd/rashomon/learn_deliver.go"

m("LRN-E the compaction looked for in the tail alone", C,
  "\tif err == nil && !ok {\n", "\tif false && err == nil && !ok {\n",
  "TestLRNT_ACompactionFarBehindTheTailGivesTheLessonAgainOnce")
m("LRN-E the look back cut short", C,
  "const maxEpochBack = continuityCap\n", "const maxEpochBack = 32 << 20\n",
  "TestLRNT_CompactionReadIsBounded")
m("LRN-E a step without the margin before it", B,
  "\t\tlo := max(start-maxBoundaryLine, 0)\n", "\t\tlo := start\n",
  "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps")
m("LRN-E a step without the margin after it", B,
  "\t\thi := min(end+maxBoundaryLine, size)\n", "\t\thi := end\n",
  "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps")
m("LRN-E the first record of a step taken", B,
  "\t\th := hits[k]\n", "\t\th := hits[len(hits)-1-k]\n",
  "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps")
m("LRN-E the look back past its cap", B,
  "\tfloor := max(size-capBytes, 0)\n", "\tfloor := int64(0)\n",
  "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps")
m("LRN-E a line too long read as a record", B,
  "\t\tif h+le-ls >= maxBoundaryLine {\n", "\t\tif false {\n",
  "TestLRNE_LastBoundaryWithinReadsBackOverItsSteps")
