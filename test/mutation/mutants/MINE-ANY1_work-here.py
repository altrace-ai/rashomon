# MINE-ANY1: `rashomon learn mine` mines only what was recorded in this
# repository (#411 finding 1, the part that opens no other project's
# transcript), and `rashomon learn label` reads a session by the same rule.
# Linked worktrees are the repository, however a directory is spelled; a clone
# inside it and a sibling whose folder name shares the start are not. One break
# per rule.
M = "internal/learn/mine.go"
P = "internal/learn/pairs.go"
C = "cmd/rashomon/learn_mine.go"
B = "cmd/rashomon/learn_pairs.go"
S = "cmd/rashomon/learn_closed.go"
R = "internal/xray/repository.go"
HERE = "TestLearnMine_OnlyWorkRecordedHereIsMined"
TREE = "TestLearnMine_ALinkedWorktreeIsThisProject"
NEAR = "TestLearnMine_ANeighboursTranscriptIsNotOpened"
EVERY = "TestLearnMine_ForEveryAgentTheSameRecordsCount"
HOME = "TestLearnMine_ASessionBegunAtHomeIsNotOpened"
LABEL = "TestMineAny_LabellerFindsRecurrence"

# Which records.
m("MINE-ANY1 every record of a transcript is mined", M,
  "\tif src.Holds == nil {\n", "\tif true {\n", HERE)
m("MINE-ANY1 a failure is paired with a fix across a trip elsewhere", M,
  "\t\tif place == \"\" {\n\t\t\topen = -1\n", "\t\tif place == \"\" {\n\t\t\t_ = open\n", HERE)
m("MINE-ANY1 a result goes by its own directory", M,
  "\t\tif st.Kind == trace.Result && st.Result != nil {\n",
  "\t\tif false && st.Kind == trace.Result && st.Result != nil {\n", HERE)
m("MINE-ANY1 one run goes across two checkouts", M,
  "place != \"\" && sameDir(place, runs[open].Root)", "place != \"\" && (true || sameDir(place, runs[open].Root))", TREE)
m("MINE-ANY1 the look-back is counted over the transcript", M,
  "if e.To < run.Pre && e.Resolution == nil {", "if e.To < pre && e.Resolution == nil {",
  "TestLearnMine_AFailureAfterATripIsNotLookBack")
m("MINE-ANY1 a record's own steps end a run", M,
  "\t\t} else if open >= 0 || place == \"\" {\n", "\t\t} else if false && (open >= 0 || place == \"\") {\n", HERE)
m("MINE-ANY1 a checkout in another case ends a run", M,
  "\treturn err == nil && os.SameFile(x, y)\n", "\treturn false && err == nil && os.SameFile(x, y)\n",
  "TestLearnMine_ACheckoutSpelledInAnotherCaseIsThisOne")

# Which checkouts.
m("MINE-ANY1 the checkout asked about is the whole repository", R,
  "\tpr := scope{roots: checkouts(main)}\n", "\tpr := scope{roots: []string{root}}\n", "TestRepository_IsOneFromAnyCheckout")
m("MINE-ANY1 a linked worktree does not find its repository", R,
  "\t\t\tmain = m\n", "\t\t\t_ = m\n", "TestRepository_IsOneFromAnyCheckout")
m("MINE-ANY1 a worktree's word for its repository is enough", R,
  "if !wide && slices.ContainsFunc(checkouts(m), func(c string) bool { return SameDir(c, root) }) {", "if !wide {",
  "TestRepository_AWorktreeItsRepositoryDoesNotRecordStandsAlone")
m("MINE-ANY1 a home kept in git is a repository of every project", R,
  "\t\tif !wide && slices.", "\t\tif (true || !wide) && slices.", "TestRepository_AHomeKeptInGitIsNotTakenIn")
m("MINE-ANY1 home through a link is another folder", R,
  " || baseline.WideRoot(m, baseline.Resolve(home)) != \"\"\n", "\n", "TestRepository_AHomeKeptInGitIsNotTakenIn")
m("MINE-ANY1 a directory is in no checkout spelled otherwise", R,
  "\t\t\t\tat = pr.onDisk(dir)\n", "\t\t\t\t_ = pr.onDisk\n", "TestRepository_ADirectoryIsKnownHoweverItIsSpelled")
m("MINE-ANY1 a clone inside is the checkout's in another case", R,
  "\t\tif baseline.IsCheckout(dir) || dir == filepath.Dir(dir) {\n", "\t\tif dir == filepath.Dir(dir) {\n",
  "TestRepository_ACloneInsideIsAnother")

# Which transcripts are opened.
m("MINE-ANY1 every folder that goes on after the name is opened", C,
  "\treturn named && (below || !outside)\n", "\treturn named && (true || below || !outside)\n", NEAR)
m("MINE-ANY1 a clone inside the checkout names no other project", C,
  "\t\tcase baseline.IsCheckout(child) && !isOneOf(child, checkouts):\n",
  "\t\tcase false && baseline.IsCheckout(child) && !isOneOf(child, checkouts):\n", NEAR)
m("MINE-ANY1 a sibling's folder names no other project", C,
  "outside || out || namedBeside(c, folder, checkouts, name)", "outside || out || false && namedBeside(c, folder, checkouts, name)", NEAR)
m("MINE-ANY1 a folder named in another case is not this project's", C,
  "\t\tif other != c && xray.SameDir(c, other) {\n", "\t\tif false && other != c && xray.SameDir(c, other) {\n",
  "TestLearnMine_ACheckoutSpelledInAnotherCaseIsThisOne")

# The sessions found for --agent, and the closing line.
m("MINE-ANY1 the sessions --agent finds are mined whole", C,
  "\t\tsrc.Holds = repo.Holds\n", "\t\t_ = repo\n", EVERY)
m("MINE-ANY1 the closing line says other projects", C,
  "transcripts begun elsewhere were not mined: any work here in them is not counted",
  "transcripts of other projects were not read", HOME)

# The labeller.
m("MINE-ANY1 the labeller reads every step", B,
  "Root: root, Holds: holds,", "Root: func() string { _ = holds; return root }(), Holds: nil,", LABEL)
m("MINE-ANY1 the labeller anchors on where the session began", B,
  "\tfired := triggerDirs(l, shown, steps, seqs)\n",
  "\tfired := triggerDirs(l, shown, steps, seqs)\n\tfired = []string{steps[first].Cwd}\n\tl, storeRoot = &learn.Ledger{}, \"\"\n",
  "TestMineAny_LabellerFollowsSession")
m("MINE-ANY1 a removed worktree's paths are the main checkout's", R,
  "\t\t\tif wt := goneAround(gone, at, dir); wt != \"\" {\n", "\t\t\tif wt := goneAround(gone, at, dir); wt != \"\" && false {\n",
  "TestMineAny_LabellerPreservesScope")
m("MINE-ANY1 a worktree git no longer records was none", R,
  "\treturn removedWorktreeUnder(at, dir)\n", "\t_ = removedWorktreeUnder\n\treturn \"\"\n",
  "TestMineAny_LabellerPreservesScope")
m("MINE-ANY1 the sweep takes a worktree that keeps its own ledger", S,
  "\t\tif !shared {\n", "\t\tif false && !shared {\n", "TestMineAny_LabelClosedSweeps")
m("MINE-ANY1 the sweep takes a removed worktree's sessions with no origin", S,
  "\tbyOrigin := !ephemeral && rid", "\tbyOrigin := true || !ephemeral && rid", "TestMineAny_LabelClosedSweeps")
m("MINE-ANY1 the sweep passes over a removed worktree", S,
  "at, shared := holds(dir), byOrigin\n", "at, shared := holds(dir), byOrigin && false\n", "TestMineAny_LabelClosedSweeps")
m("MINE-ANY1 the labeller reads the first checkout's steps alone", P,
  "\t\tif before == len(run.Steps) {\n", "\t\tif before == 0 || before == len(run.Steps) {\n", LABEL)
m("MINE-ANY1 a repeat in one checkout loses to a pass in another", P,
  "if up := rank(r.Label) - rank(v.Label); up > 0 || up == 0 && at < v.EvidenceSeq {",
  "if up := rank(r.Label) - rank(v.Label); v.Label == steer.LabelUnresolved || up == 0 && at < v.EvidenceSeq {",
  "TestMineAny_APairIsReadInEveryCheckout")
m("MINE-ANY1 the evidence is a place in the checkout's run", P,
  "\t\tat := run.Indices[r.EvidenceSeq]\n", "\t\tat := r.EvidenceSeq\n",
  "TestMineAny_APairIsReadInEveryCheckout")
