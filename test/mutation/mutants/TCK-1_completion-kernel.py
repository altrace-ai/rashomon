# Completion Kernel v3 (A0-N3 / TCK-1..12): single-kernel scope, CSTH_L, acceptInert,
# 7-consumer VerifiedGreen unification, incomplete-graph T4 guard, and ScopeTicket.

TB = "internal/graph/lang/targets_bridge.go"
m("TCK-1 TargetsBridge drops !coneWhole guard allowing partial runs to claim full", TB,
  "\tcase !coneWhole || len(impactedUnits) == 0:\n",
  "",
  "TestFV21_PytestConfigAndBuildTagsAndPolyglot")

DC = "internal/verify/declared.go"
m("TCK-2 DeclaredGate drops Wrapped check in notOwnFull", DC,
  "func (g *declaredGate) notOwnFull(r *gateRun) bool {\n\treturn g.otherWords(r) || r.Wrapped\n}",
  "func (g *declaredGate) notOwnFull(r *gateRun) bool {\n\treturn g.otherWords(r)\n}",
  "TestP01_WrapperCannotMaskOwnRedOrPromoteFirstPass")

YD = "internal/verify/yield.go"
m("TCK-3 Yield nativeGreen allows PartialScope native pass to discharge delegate", YD,
  "\t\tif g.PartialScope() {\n\t\t\tcontinue\n\t\t}\n",
  "",
  "TestFV21AB_LearnedScopeAndYield")

SD = "internal/graph/lang/scope_dirty.go"
m("TCK-4 ScopeDirty skips dirty worktree Overlay merge", SD,
  "\treturn base, edges, mergeDirtyOverlays(s, h, base, root, dirtyRels, &edges, whole)\n",
  "\treturn base, edges, whole\n",
  "TestScope_DirtyWorktreeNewImportInvalidatesNarrowCone")

GC = "internal/graph/lang/gopg/csth.go"
m("TCK-5 GoCSTH drops ASI newline emission across multiline block comment", GC,
  "\t\t\tif hasNL {\n\t\t\t\ts.emitSemi()\n\t\t\t\tif !s.seenPkg {\n\t\t\t\t\ts.h.Put(lang.TokNewline, []byte{'\\n'})\n\t\t\t\t}\n\t\t\t}\n",
  "\t\t\t_ = hasNL\n",
  "TestCSTH_GoMultilineBlockCommentAfterReturnChangesTokens")

m("TCK-6 GoCSTH strips //go:embed directive as ordinary comment", GC,
  "\treturn bytes.HasPrefix(line, []byte(\"//go:\")) ||\n",
  "\treturn false ||\n",
  "TestCSTH_GoEmbedDirectiveIsSemantic")

PC = "internal/graph/lang/pylite/csth.go"
m("TCK-7 PythonCSTH drops TokIndent/TokDedent tracking", PC,
  "\t\tp.h.Put(lang.TokIndent, []byte{1})\n",
  "",
  "TestCSTH_PythonIndentShiftChangesTokens")

TI = "internal/verify/tree_inert.go"
m("TCK-8 AcceptInert skips out-of-band Point.Tree SHA equality check", TI,
  "\t\tif !has || inertSHA == nil || now == nil || *now != *inertSHA {\n\t\t\treturn false, 0\n\t\t}\n",
  "\t\t_, _, _ = has, inertSHA, now\n",
  "TestAcceptInert_OutOfBandEditAfterInertWriteStalesGate")

RL = "internal/verify/rules.go"
m("TCK-9 EvidenceTri maps PartialScope gate to triMaybe instead of triNo", RL,
  "\t\t\tif gates[i].State == Green && gates[i].PartialScope() {\n\t\t\t\treturn triNo\n\t\t\t}\n",
  "",
  "TestP12_SevenConsumersVerifiedGreen")

CP = "internal/verify/continue_policy.go"
m("TCK-10 PassedOnSource drops VerifiedGreen PartialScope guard", CP,
  "\t\tpassed := g.VerifiedGreen() && g.LastGreen != nil && g.LastGreen.Seq > wrote\n",
  "\t\tpassed := g.State == Green && g.LastGreen != nil && g.LastGreen.Seq > wrote\n",
  "TestP12_SevenConsumersVerifiedGreen")

CM = "internal/verify/completion.go"
m("TCK-11 Completion allows ClassUncoveredBuildVerifiedT4 when whole is false", CM,
  "\t\tif semCount > 0 && whole && len(cov) == 0 && len(uncov) > 0 {\n",
  "\t\t_ = whole\n\t\tif semCount > 0 && len(cov) == 0 && len(uncov) > 0 {\n",
  "TestCompletion_IncompleteGraphNeverClaimsUncoveredT4")

ST = "internal/verify/scope_ticket.go"
m("TCK-12 ScopeTicket lets Red failure hide behind DeferTests ticket", ST,
  "\tif hasRed && !(ticket.Mode == ticketExploratorySpike && scan.Disclosed) {\n\t\treturn DeonticBlockObligation, true\n\t}\n",
  "\t_ = hasRed\n",
  "TestScopeTicket_ObservedRedFailureCannotHideBehindDeferral")
