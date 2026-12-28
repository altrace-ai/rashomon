# RES-36: the budgets file is the one source: the table compiled into the
# binary equals it, every benchmark has a row, and the bench gate fails
# closed on a budgeted benchmark that did not run or a row with no figures.
m("RES-36 the generated table drifts from budgets.json", "internal/budget/budgets_gen.go",
  '\\"bytes_per_call_max\\":6000}', '\\"bytes_per_call_max\\":6001}', "TestRES36_")
m("RES-36 the bench gate ignores a budgeted benchmark that did not run", "scripts/benchgate/main.go",
  '\t\t\tproblems = append(problems, fmt.Sprintf("%s: budgeted but did not run", b.Name))\n',
  '', "TestRES36c_")
m("RES-36 the bench gate parses a benchmark without allocation figures as gateable", "scripts/benchgate/main.go",
  '\t\tif m == nil {\n\t\t\treturn nil, fmt.Errorf("benchmark line without allocation figures: %q", ln)\n\t\t}\n',
  '\t\tif m == nil {\n\t\t\tcontinue\n\t\t}\n', "TestRES36b_")
m("RES-36 a zero-allocation benchmark is treated as an empty row", "scripts/benchgate/main.go",
  "if b.BytesPerOpMax < 0 || b.AllocsPerOpMax < 0 {",
  "if b.BytesPerOpMax <= 0 || b.AllocsPerOpMax < 0 {", "TestRES36r_")
m("RES-36 a benchmark loses its budget row", "test/perf/budgets.json",
  '    {"name": "BenchmarkDerive/edit_50k", "measured_bytes_per_op": 63464, "measured_allocs_per_op": 28, "bytes_per_op_max": 63464, "allocs_per_op_max": 28, "basis": "re-anchored 2026-12-28 from run 52318620394\'s bench-macos artifact (macos-latest image macos-26-arm64 20261215.0569.1, job 161807293706, go1.27.5): best of three, -benchtime 20x, the lowest-B/op run of the three, the same rule benchgate gates with; GOMAXPROCS 3 of 3 CPUs, measured children under []; replaces 63464 B/op and 28 allocs/op"},\n',
  '', "TestRES36_")
# The reference row, on its own indented line: linux/amd64's inline row for the
# same benchmark can carry the very same figures.
m("RES-36 a benchmark row hides a margin above its measurement", "test/perf/budgets.json",
  '    {"name": "BenchmarkDerive/bash_short", "measured_bytes_per_op": 3232, "measured_allocs_per_op": 44, "bytes_per_op_max": 3232, "allocs_per_op_max": 44,',
  '    {"name": "BenchmarkDerive/bash_short", "measured_bytes_per_op": 3232, "measured_allocs_per_op": 44, "bytes_per_op_max": 3555, "allocs_per_op_max": 48,', "TestRES36d_")
