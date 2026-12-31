package gateout

// The rows of RulesVersion 40, beside the maps gateout_test.go and
// otherrun_test.go keep: its pin of the runner tables, and a failing line for
// each of sbt's fail patterns, in the row's order.
func init() {
	// RulesVersion 40 adds sbt's row (sbt).
	tablePins[40] = "cb862474b389c3e7ff73399ad1292ed828e6dec7e5bcd8463d4218fc98e8d29b"
	failingLines["sbt"] = []string{
		"[error] Failed: Total 5, Failed 1, Errors 0, Passed 4",
		"[error] Error: Total 5, Failed 0, Errors 1, Passed 4",
		"[error] (core / Test / testOnly) sbt.TestsFailedException: Tests unsuccessful",
	}
}
