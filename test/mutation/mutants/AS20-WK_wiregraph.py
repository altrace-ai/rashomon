# AS20-WK: Wire-key clause safety, zlib input cap, and partial-migration base-vs-head diff.

m("AS20-WK wireClause rewrites banned word into substitute",
  "cmd/rashomon/guardrails_wire.go",
  "\t\tif san, ok := render.SanitizeClause(text); ok && string(san) == text {",
  "\t\tif san, ok := render.SanitizeClause(text); ok && (string(san) == text || true) {",
  "TestWireClause_IsNeverRewritten")

m("AS20-WK inflater drops input byte limit",
  "internal/graph/lang/wiregraph/inflate.go",
  "\t\tif x.inLeft <= 0 {\n\t\t\tx.fail()\n\t\t\treturn 0\n\t\t}",
  "\t\tif false && x.inLeft <= 0 {\n\t\t\tx.fail()\n\t\t\treturn 0\n\t\t}",
  "TestInflate_ReadsWhatZlibWrites")

m("AS20-WK partialMigrationNote leaks identifier under v4",
  "cmd/rashomon/recap_migration.go",
  "\tif !scopeV5 {\n\t\treturn fmt.Sprintf(\"partial migration in progress: %d remaining\", headA), true\n\t}",
  "\tif false && !scopeV5 {\n\t\treturn fmt.Sprintf(\"partial migration in progress: %d remaining\", headA), true\n\t}",
  "TestPartialMigrationNoteBaseVsHead")
