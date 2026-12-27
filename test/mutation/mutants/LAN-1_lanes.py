# LAN-1: the live sessions of one repository (internal/lanes,
# internal/verify/lanefacts.go, cmd/rashomon/verbs_lanes.go and
# lanes_text.go). A lane is a live session of this repository and no other;
# an overlap says where; a list the record cannot show whole is "not known"
# and never "none"; a name stays on its line. Each break below is one of those
# undone.
L = "internal/lanes/lanes.go"
R = "internal/lanes/repo.go"
O = "internal/lanes/overlap.go"
F = "internal/verify/lanefacts.go"
V = "cmd/rashomon/verbs_lanes.go"
T = "cmd/rashomon/lanes_text.go"

LIVE = "TestLAN1a_"
m("LAN-1 an old session is a lane", L, "if last < since || ended(run) {", "if ended(run) {", LIVE)
m("LAN-1 an ended session is a lane", L, "if last < since || ended(run) {", "if last < since {", LIVE)
m("LAN-1 a resumed session stays ended", L, "return end > 0 && end >= start", "return end > 0 && start >= 0", LIVE)
m("LAN-1 another repository's session is a lane", R,
  "if common, ok := commonDir(root); ok && common == r.common {", "if _, ok := commonDir(root); ok {", LIVE)
m("LAN-1 a run untouched for an hour is opened", L,
  "err == nil && !info.ModTime().Before(since) {", "err == nil && (true || !info.ModTime().Before(since)) {", LIVE)
m("LAN-1 a mistyped directory is its parent", V, "if _, ok := briefRoot(dir); !ok {", "if _, ok := briefRoot(dir); !ok && dir == \"\" {", LIVE)

OVER = "TestLAN1j_"
m("LAN-1 two checkouts read as one", O, "if f.Worktree == g.Worktree {", "if f.Path == g.Path {", OVER)
m("LAN-1 the shared checkout is not preferred", O,
  "case out[n].Where != SameCheckout && o.Where == SameCheckout:", "case false:", OVER)
HOLE = "TestLAN1k_"
m("LAN-1 one lane's own gaps are said", O, "if len(v.Lanes) < 2 {", "if len(v.Lanes) < 1 {", HOLE)

SCOPE = "TestLAN1c_"
m("LAN-1 a hidden path is no gap", O, "if l.ScopeHidden > 0 {", "if l.ScopeHidden < 0 {", SCOPE)
m("LAN-1 none is said over a gap", T, "case n == 0 && !doc.OverlapsComplete:", "case n == 0 && !doc.OverlapsComplete && false:", SCOPE)
GAP = "TestLAN1d_"
m("LAN-1 an unnamed write is no gap", O, "if l.Unnamed > 0 {", "if l.Unnamed < 0 {", GAP)
m("LAN-1 a forgotten window is no gap", L,
  "return g.Reason != store.GapSizeCap && g.ToUnixMS >= since", "return false && g.ToUnixMS >= since", GAP)
m("LAN-1 a pause is no gap", O, "if v.Paused {", "if v.Paused && false {", GAP)

WRITES = "TestLAN1n_"
m("LAN-1 an mcp call writes nothing", F, "case d.Shape.VerbClass == shape.VerbMCP:\n\t\tw.Unnamed = true",
  "case d.Shape.VerbClass == shape.VerbMCP:\n\t\tw.Unnamed = false", WRITES)
m("LAN-1 a half-named line is whole", F,
  "w.Unnamed = d.WrittenPathsComplete == nil || !*d.WrittenPathsComplete", "w.Unnamed = false", WRITES)
FAILING = "TestLAN1o_"
m("LAN-1 a hidden status clears a failure", F,
  "return c.x.Outcome == store.ExecOK && (hidden || c.x.Backgrounded)",
  "return c.x.Outcome == store.ExecOK && hidden && c.x.Backgrounded", FAILING)
m("LAN-1 a pass clears nothing", F, "&& !ranSince(runs[i+1:], c) {", "&& (true || !ranSince(runs[i+1:], c)) {", FAILING)

m("LAN-1 a failed shell line's paths are written", R,
  "if x.Outcome != store.ExecOK && len(w.Paths) > 0 {", "if x.Outcome == \"\" && len(w.Paths) > 0 {", "TestLAN1q_")

NAMES = "TestLAN1g_"
m("LAN-1 a session id is cut in a rune", T, "r := []rune(shown(id))\n\treturn string(r[:min(len(r), 8)])",
  "r := []byte(shown(id))\n\treturn string(r[:min(len(r), 8)])", NAMES)
m("LAN-1 a name is printed raw", T, "\ts = shown(s)\n\tif columns(s) <= width {", "\tif columns(s) <= width {", NAMES)
m("LAN-1 a long name is not clipped", T, "if columns(s) <= width {", "if true || columns(s) <= width {", NAMES)
m("LAN-1 json carries terminal controls", T, "case r < 0x7f || unicode.IsPrint(r):", "case true || unicode.IsPrint(r):", NAMES)
