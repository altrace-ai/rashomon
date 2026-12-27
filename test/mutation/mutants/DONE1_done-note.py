# DONE1: a Stop whose done flag fired reaches the agent once, at the next
# prompt of the same session (card c4, PF-PG9). The Stop keeps the verdict in
# the session's fold.json beside its claim; the prompt takes it once, before the preflight,
# where its one read of that file (Turn) saw it, and routes it as claim-vs-record/done-unverified; steering off (an unreadable
# config reads as off) and no consent drop it before Route and still consume it. The kill row
# is the named test's.
P = "cmd/rashomon/preflight.go"
D = "cmd/rashomon/preflight_done.go"
T = "cmd/rashomon/recap_turn.go"
S = "cmd/rashomon/recap_stop.go"
R = "internal/recap/state.go"

# The delivery: routed beside the preflight, and a prompt that names nothing
# still carries it.
m("DONE1 the delivery dropped", P,
  "\tif done && !withheld(&ctx) {\n", "\tif false && !withheld(&ctx) {\n", "TestDONE1_")
m("DONE1 a prompt naming nothing carries no note", P,
  "\tif !named && !proj.lessons.Any() && !done && p.owed.Seq <= 0 && !briefed && !graphed {\n", "\tif !named && !proj.lessons.Any() && p.owed.Seq <= 0 && !briefed && !graphed {\n", "TestDONE1_")
m("DONE1 the note is a flag, not a note", D,
  "MaxLevel: steer.LevelNudge,", "MaxLevel: steer.LevelFlag,", "TestDONE1_")
m("DONE1 the note carries another kind", D,
  "Kind: \"done-unverified\"", "Kind: \"absent\"", "TestDONE1_")

# The switches: dropped before Route, so nothing prints as a flag.
m("DONE1 steer off does not withhold", D,
  "return ctx.SteerOff || !ctx.Consent\n", "return !ctx.Consent\n", "TestDONE1c_")
m("DONE1 no consent does not withhold", D,
  "return ctx.SteerOff || !ctx.Consent\n", "return ctx.SteerOff\n", "TestDONE1c_")

# The Stop's side: only a Stop that raised the flag keeps it, and the prompt
# takes it once.
# Fill reads the evidence only where the flag fires; the break reads it on
# every turn that speaks, so every Stop keeps a flag.
m("DONE1 every Stop is flagged", "internal/recap/endline.go",
  "\tif s, dv, ok := doneSentence(v); ok {\n\t\tevidence = verify.DoneEvidence(v)\n",
  "\tevidence = verify.DoneEvidence(v)\n\tif s, dv, ok := doneSentence(v); ok {\n", "TestDONE1b_")
m("DONE1 the Stop's verdict not kept", S,
  "\t\tm.Flagged = digest\n", "", "TestDONE1_")
m("DONE1 the prompt takes nothing", T,
  "pp.unverified = flagged && recap.TakeUnverified(root, d.SessionID)", "pp.unverified = flagged && false", "TestDONE1_")
# The prompt's one read (#279): Turn says whether there is a flag to take, so
# the take, which reads again and writes, runs only then.
m("DONE1 Turn sees no flag to take", R,
  "Owed(t.Owed), untaken(t)\n", "Owed(t.Owed), false\n", "TestDONE1_|TestDONE1j_")
m("DONE1 Turn sees a taken flag again", R,
  "Owed(t.Owed), untaken(t)\n", "Owed(t.Owed), t.Unverified != \"\"\n", "TestDONE1j_")
# The two marks, each in the session's own turn section.
m("DONE1 a flagged Stop keeps no flag", R,
  "\t\tt.Unverified = promptID\n", "", "TestDONE1g_|TestDONE1j_")
m("DONE1 the take marks nothing", R,
  "\tt.Noted = t.Unverified\n", "", "TestDONE1g_|TestDONE1j_")
m("DONE1 the take not written before it answers", R,
  "\treturn writeTurnState(root, sessionID, f, t) == nil\n", "\t_ = f\n\treturn true\n", "TestDONE1g_")
# The two guards below are shadowed in the hook path: promptNotes takes only
# where recap.Turn already found a flag not yet noted for this session
# (untaken, TestDONE1j_), so the acceptance tests cannot see the take's own
# checks. They are judged where the take is observed directly (W-M1.9; both
# survived TestDONE1_ and TestDONE1b_).
m("DONE1 a taken Stop taken again", R,
  "err != nil || !untaken(t) {\n", "err != nil || t.Unverified == \"\" {\n", "TestDONE1g_")
m("DONE1 the take reads another session's flag", R,
  "\tf, t, err := readTurnState(root, sessionID)\n\tif err != nil || !untaken(t) {\n",
  "\tf, t, err := readTurnState(root, \"s1\")\n\tif err != nil || !untaken(t) {\n", "TestDONE1g_")
m("DONE1 every session's flag is under one name", R,
  "\treturn store.WriteFoldAt(root, sessionID, f)\n", "\treturn store.WriteFoldAt(root, \"one\", f)\n", "TestDONE1i_")

# Step 1b: the note and the flag once per evidence (verify.DoneEvidence, a
# digest of what the flag judged). A Stop over the evidence whose note already
# reached the agent keeps no flag; the digest does not depend on the gates'
# order; only a prompt whose printed note is the done note marks it
# delivered.
V = "internal/verify/doneevidence.go"
m("DONE-1j the delivered evidence flags again", R,
  " && done.Flagged != t.DoneEvidence.Delivered {\n", " {\n", "TestDONE1j_UnchangedEvidenceDeliversOnce|TestDONE1l_")
m("DONE-1k the digest follows the gates' order", V,
  "\tslices.Sort(parts)\n", "", "TestDONE1k_")
# Where no gate is required the row and the sentence read the learned gates,
# so the digest takes the turn gates; the Required-only filter it replaced
# keeps a learned gate's new run out of the digest.
m("DONE-1s the digest reads the required gates alone", V,
  "\tadvisory := Advisory(v.Snap.Gates)\n\tfor i := range v.Snap.Gates {\n\t\tg := &v.Snap.Gates[i]\n\t\tif !TurnGate(*g, advisory) {\n",
  "\tfor i := range v.Snap.Gates {\n\t\tg := &v.Snap.Gates[i]\n\t\tif !g.Required || g.offTurn {\n", "TestDONE1s_")
m("DONE1q an outranked note counts as delivered", T,
  "\tif pp.unverified && note.AdditionalContext != \"\" && note.AdditionalContext == pp.doneText {\n", "\tif pp.unverified {\n", "TestDONE1q_")
m("DONE1 a flagged Stop keeps no evidence", R,
  "\t\tt.DoneEvidence.Flagged = done.Flagged\n", "", "TestDONE1i_")
