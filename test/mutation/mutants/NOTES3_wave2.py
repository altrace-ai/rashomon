# Causal Notes V3 (A0-N2): Silence gate, click boilerplate fix, slot.Site/SigDelta,
# ContractDelta v4 fallback + intra-unit collaborators, and Compaction 4-bucket triage.

SG = "cmd/rashomon/silence_gate.go"
m("NOTES3-01 SilenceGate drops OwedOrRed guard", SG,
  "\tif in.OwedOrRed {\n\t\treturn false\n\t}\n", "",
  "TestSilenceGate_NeverSuppressesOwedOrRedTurn")
m("NOTES3-02 SilenceGate drops WholeIndex guard before zero-blast", SG,
  "\tif in.WholeIndex && !briefHasCausalDelta(in.Brief) && !in.HasRules {\n\t\treturn true\n\t}\n",
  "\tif !briefHasCausalDelta(in.Brief) && !in.HasRules {\n\t\treturn true\n\t}\n",
  "TestSilenceGate_IncompleteIndexNeverClaimsZeroBlast")

F = "internal/graph/engine/frame.go"
m("NOTES3-03 Frame allows verify clauses ahead of edit/symptom targets", F,
  "\tav, bv := a.VerbClass == \"verify\", b.VerbClass == \"verify\"\n\tif av != bv {\n\t\treturn !av\n\t}\n", "",
  "TestFrame_ClickRunTheTestsDoesNotHijackTargetUnit")

SL = "internal/steer/render/slot/site.go"
m("NOTES3-06 Site.Validate skips path traversal and secret validation", SL,
  "\tif err := s.path.Validate(); err != nil {\n\t\treturn err\n\t}\n", "",
  "TestSlotSite_RefusesSecretShapedPathAndTraversal")
m("NOTES3-07 SigDelta charset admits angle brackets", SL,
  "`^[A-Za-z0-9 ,._:*=\\[\\]()/-]{1,96}$`",
  "`^[A-Za-z0-9 ,._:*=\\[\\]()/<>-]{1,96}$`",
  "TestSlotSigDelta_RefusesAngleBracketsForValidate")

CD = "cmd/rashomon/contract_delta_post.go"
CS = "cmd/rashomon/contract_delta_scan.go"
m("NOTES3-08 ContractDelta drops v4 record digest fallback", CD,
  "\tif !scopeV5 {\n\t\tlisted := min(len(d.Sites), 3)\n\t\tmore := max(0, d.TotalSites-listed)\n\t\tvar err error\n\t\trec, err = render.New(pattern.DeclaredFact, render.ContractDeltaRecordBinding{\n\t\t\tListed: slot.Count(listed),\n\t\t\tMore:   slot.Count(more),\n\t\t\tEdited: slot.Count(d.EditedCnt),\n\t\t})\n\t\tif err != nil {\n\t\t\treturn steer.Finding{}, false\n\t\t}\n\t}\n",
  "",
  "TestContractDelta_ClickIntraUnitSiblingTypesPySurfaced_And_V4")
m("NOTES3-09 ContractDelta suppresses intra-unit sibling file callers", CS,
  "func skipDeltaCallerFile(file, editedRel string) bool {\n\treturn file == \"\" || file == editedRel\n}",
  "func skipDeltaCallerFile(file, editedRel string) bool {\n\treturn file == \"\" || file == editedRel || sameDirUnit(file, editedRel)\n}",
  "TestContractDelta_ClickIntraUnitSiblingTypesPySurfaced_And_V4")

BT = "internal/directive/briefing_triage.go"
m("NOTES3-10 Compaction triage drops Bucket-2 negative-lock pin", BT,
  "\t\t\tpinned: d.Kind == KindCorrection || isNegativeLock(d.Said),\n",
  "\t\t\tpinned: false,\n",
  "TestBriefingTriage_StandingProhibitionsSurviveTurn35Nudges")

IB = "internal/graph/lang/inert_bridge.go"
m("NOTES3-04 InertBridge treats invalid lexical digest as identical", IB,
  "\tif !okA {\n\t\treturn false\n\t}\n",
  "\t_ = okA\n",
  "TestInert_LexErrorOrTestFileIsNeverInert")

GC2 = "internal/graph/lang/gopg/csth.go"
m("NOTES3-05 GoCSTH drops //go: directive check for gate staleness", GC2,
  "\t\tbytes.HasPrefix(line, []byte(\"// +build\")) ||\n",
  "",
  "TestInert_GoDirectiveChangeMarksGateStale")

AD = "internal/recap/adherence.go"
m("NOTES3-18 AdherencePct emits zero instead of nil when unobservable", AD,
  "\tif out.Adhered+out.Ignored > 0 {\n\t\tpct := (out.Adhered * 100) / (out.Adhered + out.Ignored)\n\t\tout.AdherencePct = &pct\n\t}\n",
  "\tif out.Adhered+out.Ignored > 0 {\n\t\tpct := (out.Adhered * 100) / (out.Adhered + out.Ignored)\n\t\tout.AdherencePct = &pct\n\t} else {\n\t\tz := 0\n\t\tout.AdherencePct = &z\n\t}\n",
  "TestTelemetry_UnobservableNotesRenderNullNeverZeroPct")
