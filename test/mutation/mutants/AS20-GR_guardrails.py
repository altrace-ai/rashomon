# AS20-GR: Guardrail obligations, clauses said whole, and domain pack.

m("AS20-GR a likeness is held at the Stop as a fact is",
  "cmd/rashomon/guardrails_text.go",
  "\t\treturn true\n\t}\n\treturn false\n}\n\n// railRank",
  "\t\treturn true\n\t}\n\treturn true\n}\n\n// railRank",
  "TestAuditFixRegressions")

m("AS20-GR joinClauses says a clause it had to cut",
  "cmd/rashomon/guardrails_text.go",
  "\t\treturn whole, ok && string(got) == whole",
  "\t\treturn string(got), ok",
  "TestAuditFixRegressions")

m("AS20-GR mobile destructive migration rule silenced",
  "internal/graph/lang/domainpack/web_mobile.go",
  "\tif strings.Contains(added, \"fallbackToDestructiveMigration\") {",
  "\tif false && strings.Contains(added, \"fallbackToDestructiveMigration\") {",
  "TestAuditFixRegressions")

m("AS20-GR preflightToolchainKey collides with guardrail prefix",
  "cmd/rashomon/preflight_toolchain.go",
  "const preflightToolchainKey = \"preflight:toolchain\"",
  "const preflightToolchainKey = \"guardrail:toolchain-preflight\"",
  "TestAuditFixRegressions")
