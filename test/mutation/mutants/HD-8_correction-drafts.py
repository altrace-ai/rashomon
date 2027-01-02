# HD-8 (PF-HD8; LRN-23..25): the acts a person corrects again and again draft
# a spec rule (internal/learn/corrections.go, internal/spec/compile,
# internal/diagnose). A draft needs three sessions on two days, holds no word
# that may not print, and is drafted of the act itself; what is built into a
# spec passes the promotion gate (C3).
C = "internal/learn/corrections.go"
K = "internal/spec/compile/compile.go"
LRN23 = "TestLRN23_CorrectionsStoreNoPromptText"
LRN25 = "TestLRN25_AnInterruptInThreeSessionsDraftsARule"

m("HD-8 draft: two sessions are enough", C,
  "p.Sessions >= CorrectionSessions && ", "(true || p.Sessions >= CorrectionSessions) && ", LRN23)
m("HD-8 draft: one day is enough", C,
  "p.Days >= CorrectionDays {", "(true || p.Days >= CorrectionDays) {", LRN23)
m("HD-8 draft: a rule's own refusal is a correction", C,
  " || r.Key.Detail == \"block\" {", " || false && r.Key.Detail == \"block\" {", LRN23)
m("HD-8 draft: a masked word is drafted", K,
  "\tcase shownKey != rawKey:\n", "\tcase false && shownKey != rawKey:\n", LRN23)
m("HD-8 draft: a folder that reads as a pattern is drafted", K,
  "!strings.ContainsAny(dir, ", "!strings.ContainsAny(dir[:0], ", LRN23)
m("C3 compile: a rule that stops a clean session is promoted", K,
  "\tif score.FalseBlocks != 0 {\n", "\tif false && score.FalseBlocks != 0 {\n", "TestC3_PassesGate")
m("C3 compile: a mined rule that hit nothing is promoted", K,
  "\tif origin.Mined() {\n\t\treturn score.TrueHits >= 1 && score.CleanSessions > 0\n\t}",
  "\tif origin.Mined() {\n\t\treturn score.CleanSessions > 0\n\t}", "TestC3_PassesGate")
m("C3 compile: a spec is built past the gate", K,
  "\t\tif !PassesGate(&c.Origin, score) {\n", "\t\tif false && !PassesGate(&c.Origin, score) {\n", "TestC3_BuildSpec")
m("C3 compile: a secret-shaped word is promoted", K,
  " || secretshape.Secretish(w) ||", " || false && secretshape.Secretish(w) ||", "TestC3_BuildSpec")
m("C3 compile: a promoted rule names no origin", K,
  "\treturn &o\n", "\treturn was\n", "TestC3_BuildSpec")
m("HD-8 draft: a command's folder splits its count", C,
  "\t\tk.Scope = episode.Scope{}\n", "", LRN23)
m("HD-8 draft: an interrupt drafts from two sessions", "internal/diagnose/triage.go",
  "c.Sessions >= draftSessions && ", "(true || c.Sessions >= draftSessions) && ", LRN25)
m("HD-8 draft: the stopped act is not read", "internal/diagnose/cluster.go",
  "\t\t\t\tin.turned = []int{j}\n", "\t\t\t\tin.turned = nil\n", LRN25)
m("HD-8 draft: the drafts are not counted", "internal/diagnose/diagnose.go",
  "\t\t\trep.CorrectionDrafts++\n", "\t\t\trep.CorrectionDrafts += 0\n", LRN25)
