# AS20-GR: Guardrails per-turn cap, entropy-safe names, fence redirect, and domain pack.

m("AS20-GR guardrailGivenForTurn skips prompt_id check",
  "cmd/rashomon/guardrails_post.go",
  "\t\tif pid != promptID {\n\t\t\tcontinue\n\t\t}",
  "\t\tif false && pid != promptID {\n\t\t\tcontinue\n\t\t}",
  "TestAuditFixRegressions")

m("AS20-GR clauseSafeNames alters hex40 digest",
  "cmd/rashomon/guardrails_text.go",
  "\t\tif looksSecretLike(w) {\n\t\t\tcontinue\n\t\t}",
  "\t\tif false && looksSecretLike(w) {\n\t\t\tcontinue\n\t\t}",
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
