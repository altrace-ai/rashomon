# UK-1: spec.UnenforcedRuleKinds names exactly the kinds whose rule in a
# spec file changes no finding, and the readers behind the other kinds stay
# wired. Each break below lets a rule change no read through the real hook
# entries where a row says it does (TestRuleKinds_EnforcedChangeAFinding), or
# lets a rule change a read a limit row pins as unchanged
# (TestRuleKinds_LimitsChangeNothing), or breaks a reader of a decision rule.
# A decision comes from a spec file alone (C3), not from a knowledge row, so
# engine.SpecRulesFor, which gives the conflict and plan checks their rules,
# and what they do with a decision are judged by engine's own tests.
E = "internal/graph/engine/conflicts.go"
R = "internal/graph/engine/diff.go"
V = "internal/verify/rules.go"
ENF = "TestRuleKinds_EnforcedChangeAFinding"
DEC = "TestRules_SpecDecisionReachesConflicts"
LIM = "TestRuleKinds_LimitsChangeNothing"
m("UK-1 the conflict check drops the boundary case", E,
  "\t\tcase spec.Boundary:\n\t\t\tout = append(out, boundaryConflicts(g, d, r)...)\n",
  "\t\tcase spec.Boundary:\n",
  ENF)
m("UK-1 the conflict check drops the decision case", E,
  "\t\tcase spec.Decision:\n\t\t\tout = append(out, decisionConflicts(g, d, r)...)\n",
  "\t\tcase spec.Decision:\n",
  DEC)
m("UK-1 SpecRulesFor drops a spec file's decision rule", R,
  "\t\tif k != spec.Boundary && k != spec.ProtectPath && k != spec.Decision {\n",
  "\t\tif k != spec.Boundary && k != spec.ProtectPath {\n",
  DEC)
m("UK-1 SpecRulesFor drops a spec file's boundary rule", R,
  "\t\tif k != spec.Boundary && k != spec.ProtectPath && k != spec.Decision {\n",
  "\t\tif k != spec.ProtectPath && k != spec.Decision {\n",
  "TestRules_ManagedBoundaryRuleReachesCaution")
m("UK-1 SpecRulesFor keeps an untrusted source's rule", R,
  " && spec.RuleTrust(sp.TrustOf(d.Source)) {\n",
  " {\n",
  DEC)
m("UK-1 a rule's exclude_paths take no file out", R,
  " && !slices.ContainsFunc(r.ExcludePaths, func(p string) bool { return spec.MatchExclude(p, rel) })\n",
  "\n",
  "TestRules_ExcludePathsTakesAFileOut")
m("UK-1 the stored base drops a decision's predicate", "cmd/rashomon/conflictbase.go",
  "\t\tif spec.RuleKind(r.Kind) != spec.Decision || !slices.Contains(spec.RulePredicates, r.Predicate) {\n",
  "\t\tif spec.RuleKind(r.Kind) == spec.Decision || !slices.Contains(spec.RulePredicates, r.Predicate) {\n",
  "TestConflictBase_StoredRulesKeepADecisionsCheck")
m("UK-1 symbol_present fires at an overlay revision", "internal/graph/engine/decision.go",
  "\t\tif cur, ok := g.Node(n.ID, d.Rev); !ok || cur.Rev.Kind == graph.RevKindOverlay {\n",
  "\t\tif _, ok := g.Node(n.ID, d.Rev); !ok {\n",
  LIM)
m("UK-1 the Stop judges no forbid_code rule", V,
  "\t\t\tr = codeOver(&dr.Rule, c, rels, picked, at, codeSeenAt(run, &dr.Rule, c, rels, picked, dr.ID, sourceDigest(sp, dr.Source), at))\n",
  "\t\t\tcontinue\n",
  ENF)
m("UK-1 the Stop judges no require_evidence rule", V,
  "\t\t\tif r, ok = evidenceAt(&dr.Rule, snap, wrote); !ok {\n",
  "\t\t\tif r, ok = evidenceAt(&dr.Rule, snap, wrote); ok || !ok {\n",
  ENF)
m("UK-1 Reuse deleted from the list", "internal/spec/kinds.go",
  "var UnenforcedRuleKinds = []RuleKind{Reuse}\n",
  "var UnenforcedRuleKinds = []RuleKind{}\n",
  ENF)
m("UK-1 an enforced kind added to the list", "internal/spec/kinds.go",
  "var UnenforcedRuleKinds = []RuleKind{Reuse}\n",
  "var UnenforcedRuleKinds = []RuleKind{ForbidCode, Reuse}\n",
  ENF)
m("UK-1 Boundary put back on the list", "internal/spec/kinds.go",
  "var UnenforcedRuleKinds = []RuleKind{Reuse}\n",
  "var UnenforcedRuleKinds = []RuleKind{Boundary, Reuse}\n",
  ENF)
m("UK-1 Decision put back on the list", "internal/spec/kinds.go",
  "var UnenforcedRuleKinds = []RuleKind{Reuse}\n",
  "var UnenforcedRuleKinds = []RuleKind{Decision, Reuse}\n",
  ENF)
m("UK-1 the post checks an edit no boundary or path rule scopes", "internal/graph/engine/conflictbase.go",
  "\t\tcase pathRule(r):\n\t\t\tif slices.Contains(r.AppliesTo, string(unit)) || slices.Contains(r.AppliesTo, string(file)) ||\n",
  "\t\tcase pathRule(r) || spec.RuleKind(r.Kind) == spec.Decision:\n\t\t\tif slices.Contains(r.AppliesTo, string(unit)) || slices.Contains(r.AppliesTo, string(file)) ||\n",
  "TestConflictBase_InScope")
