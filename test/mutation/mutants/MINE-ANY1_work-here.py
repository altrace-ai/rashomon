# MINE-ANY1: `rashomon learn mine` mines only what was recorded in this
# repository (#411 finding 1, the part that opens no other project's
# transcript). Linked worktrees are the repository; a clone inside it and a
# sibling whose folder name shares the start are not. One break per rule.
M = "internal/learn/mine.go"
C = "cmd/rashomon/learn_mine.go"
R = "internal/xray/repository.go"
HERE = "TestLearnMine_OnlyWorkRecordedHereIsMined"
TREE = "TestLearnMine_ALinkedWorktreeIsThisProject"
NEAR = "TestLearnMine_ANeighboursTranscriptIsNotOpened"
EVERY = "TestLearnMine_ForEveryAgentTheSameRecordsCount"
HOME = "TestLearnMine_ASessionBegunAtHomeIsNotOpened"

# Which records.
m("MINE-ANY1 every record of a transcript is mined", M,
  "\tif src.Holds == nil {\n", "\tif true {\n", HERE)
m("MINE-ANY1 a failure is paired with a fix across a trip elsewhere", M,
  "\t\tif place == \"\" {\n\t\t\topen = -1\n", "\t\tif place == \"\" {\n\t\t\t_ = open\n", HERE)
m("MINE-ANY1 a result goes by its own directory", M,
  "\t\tif st.Kind == trace.Result && st.Result != nil {\n",
  "\t\tif false && st.Kind == trace.Result && st.Result != nil {\n", HERE)
m("MINE-ANY1 one run goes across two checkouts", M,
  "if open < 0 || place != runs[open].root", "if open < 0 || false && place != runs[open].root", TREE)
m("MINE-ANY1 the look-back is counted over the transcript", M,
  "if e.To < run.pre && e.Resolution == nil {", "if e.To < pre && e.Resolution == nil {",
  "TestLearnMine_AFailureAfterATripIsNotLookBack")
m("MINE-ANY1 a record's own steps end a run", M,
  "\t\t} else if open >= 0 || place == \"\" {\n", "\t\t} else if false && (open >= 0 || place == \"\") {\n", HERE)

# Which checkouts.
m("MINE-ANY1 the checkout asked about is the whole repository", R,
  "\tpr := scope{roots: checkouts(main)}\n", "\tpr := scope{roots: []string{root}}\n", TREE)
m("MINE-ANY1 a linked worktree does not find its repository", R,
  "\t\t\tmain = m\n", "\t\t\t_ = m\n", TREE)

# Which transcripts are opened.
m("MINE-ANY1 every folder that goes on after the name is opened", C,
  "\treturn named && (below || !outside)\n", "\treturn named && (true || below || !outside)\n", NEAR)
m("MINE-ANY1 a clone inside the checkout names no other project", C,
  "\t\tcase baseline.IsCheckout(child) && !slices.Contains(checkouts, child):\n",
  "\t\tcase false && baseline.IsCheckout(child) && !slices.Contains(checkouts, child):\n", NEAR)
m("MINE-ANY1 a sibling's folder names no other project", C,
  "outside || out || namedBeside(c, folder, checkouts)", "outside || out || false && namedBeside(c, folder, checkouts)", NEAR)

# The sessions found for --agent, and the closing line.
m("MINE-ANY1 the sessions --agent finds are mined whole", C,
  "\t\tsrc.Holds = repo.Holds\n", "\t\t_ = repo\n", EVERY)
m("MINE-ANY1 the closing line says other projects", C,
  "transcripts begun elsewhere were not mined: their work here is not counted",
  "transcripts of other projects were not read", HOME)
