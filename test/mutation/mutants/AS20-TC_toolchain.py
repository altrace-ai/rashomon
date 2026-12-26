# AS20-TC: Runtime pins, legacy floor preflight, and Wrong-Interpreter Green Lie.

m("AS20-TC jsonText skips json.Valid guard",
  "internal/graph/lang/toolchain/pins_py_go_node.go",
  "\tif !json.Valid(body) {\n\t\treturn \"\", false\n\t}",
  "\tif false && !json.Valid(body) {\n\t\treturn \"\", false\n\t}",
  "TestEffectiveFloor")

m("AS20-TC PreflightNote ignores Go under 1.22",
  "internal/graph/lang/toolchain/preflight.go",
  "\tcase Go:\n\t\treturn v.Major < 1 || (v.Major == 1 && v.Minor < 22)",
  "\tcase Go:\n\t\treturn false",
  "TestPreflightToolchainLegacyVsModern")

m("AS20-TC formatToolchainBare leaks source path under v4",
  "cmd/rashomon/guardrails_text.go",
  "\tcase lang.NoteSyntax:\n\t\treturn n.Runtime + \" floor \" + n.Floor + \" lacks construct added in \" + n.Since",
  "\tcase lang.NoteSyntax:\n\t\treturn n.Runtime + \" floor \" + n.Floor + \" (\" + n.Source + \") lacks construct added in \" + n.Since",
  "TestAuditFixRegressions")
