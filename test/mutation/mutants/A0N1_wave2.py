# A0N1: Wave 2 false-Verified closure, 3-strike breaker & AtBoundary mutants.
m("A0N1 wrapper run allowed as ownGreen/ownRed", "internal/verify/declared.go",
  "\treturn g.otherWords(r) || r.Wrapped\n",
  "\treturn g.otherWords(r)\n",
  "TestP01_WrapperCannotMaskOwnRedOrPromoteFirstPass")

m("A0N1 nativeGreen accepts partial scope", "internal/verify/yield.go",
  "\t\tif g.PartialScope() {\n\t\t\tcontinue\n\t\t}\n",
  "",
  "TestFV21AB_LearnedScopeAndYield")

m("A0N1 pytest -c/-o leaves narrowed filter undetected", "internal/graph/lang/targets_bridge.go",
  "-c --config-file -o --override-ini --lf",
  "--lf",
  "TestFV21_PytestConfigAndBuildTagsAndPolyglot")

m("A0N1 contracts wire/v3 dropped from CurrentProducer", "internal/graph/lang/scope_fresh.go",
  "\tcase \"contracts\":\n\t\treturn prod == \"wire/v3\"\n",
  "",
  "TestScopeFresh_P14And40Hex")

m("A0N1 piped gateout failure dropped from FailedLoop", "internal/verify/failedloop.go",
  " ||\n\t\tc.pipedFailed()",
  "",
  "TestStrike_PipedFailureSubagentParityAndHeal")

m("A0N1 commit boundary dropped from PassesWindow", "internal/steer/decide.go",
  "(kind == \"pr\" || kind == \"push\" || kind == \"commit\")",
  "(kind == \"pr\" || kind == \"push\")",
  "TestPassesWindow_IsAClosedList")

m("A0N1 Unknown dropped from prgate claimsPassed", "internal/verify/prgate.go",
  "case Red, Stale, Absent, Unknown:",
  "case Red, Stale, Absent:",
  "TestP12_SevenConsumersVerifiedGreen")
