package gateout

// The rows of RulesVersion 40, beside the maps gateout_test.go and
// otherrun_test.go keep: its pin of the runner tables, and a failing line for
// each of sbt's fail patterns, in the row's order.
func init() {
	// RulesVersion 40 adds sbt's row (sbt), whose pass its build's own last
	// line closes.
	tablePins[40] = "0655b118527f427836810baa5e7a3606fc89fccb472df4d8d6f6bab589fa11fa"
	failingLines["sbt"] = []string{
		"[error] Failed: Total 5, Failed 1, Errors 0, Passed 4",
		"[error] Error: Total 5, Failed 0, Errors 1, Passed 4",
		"[error] (core / Test / testOnly) sbt.TestsFailedException: Tests unsuccessful",
	}
}
