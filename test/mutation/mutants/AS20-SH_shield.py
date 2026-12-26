# AS20-SH: PreToolUse shield bypass defenses.

m("AS20-SH rawField ignores JSON depth",
  "internal/graph/lang/guardrails/shield_rules.go",
  "\t\t\tif depth == 1 && i+len(key) <= len(input) && string(input[i:i+len(key)]) == key {",
  "\t\t\tif i+len(key) <= len(input) && string(input[i:i+len(key)]) == key {",
  "TestShieldHint_NeverPassesOverARuling")

m("AS20-SH terraformRuling omits -chdir from operands",
  "internal/graph/lang/guardrails/shield_rules.go",
  "\tops := operands(args, \"-chdir\", \"--chdir\", \"-var\", \"-var-file\", \"-target\", \"-state\", \"-backup\", \"-lock-timeout\", \"-parallelism\")",
  "\tops := operands(args, \"-var\", \"-var-file\", \"-target\", \"-state\", \"-backup\", \"-lock-timeout\", \"-parallelism\")",
  "TestCommandRuling_NamesTheDestructiveFormAndNotItsNeighbour")

m("AS20-SH databaseReach stops at first localhost DATABASE_URL",
  "internal/shield/database.go",
  "\t\t\tif remote, stated := remoteURL(url); stated && remote {\n\t\t\t\treturn \"the command line names\" + elsewhere, true\n\t\t\t}",
  "\t\t\tif remote, stated := remoteURL(url); stated {\n\t\t\t\treturn \"the command line names\" + elsewhere, remote\n\t\t\t}",
  "TestCommand_ADatabaseResetIsJudgedByItsConnection")
