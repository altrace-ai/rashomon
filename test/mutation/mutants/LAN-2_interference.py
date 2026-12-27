# LAN-2: the note at an edit of a file another live session wrote
# (agent-interference: cmd/rashomon/lanes_post.go, internal/lanes/writers.go
# and internal/store/runtail.go). It is said of another session's write that
# landed within 30 minutes, at the main session's landed edit, once per write
# and twice per prompt at most; it looks at no more than 32 other runs by the
# last 4 KiB of their coverage, opens at most eight that have not ended, those
# working in this repository first, reads the last 256 KiB of their records and
# spill into one buffer, parses only what may name the file and looks up only
# the directories it must. Each break below is one of those undone.
P = "cmd/rashomon/lanes_post.go"
Q = "cmd/rashomon/post.go"
W = "internal/lanes/writers.go"
S = "internal/store/runtail.go"

TOLD = "TestLAN2a_"
m("LAN-2 the post asks for no note", Q,
  "interferenceJoin(st, p, env, payload)...)", "interferenceJoin(st, p, env, nil)...)", TOLD)
m("LAN-2 the two places swapped", P, "if w.SameCheckout {", "if !w.SameCheckout {", TOLD)
m("LAN-2 a later write elsewhere hides the shared checkout", W,
  "if same && !w.SameCheckout || same == w.SameCheckout && ms > w.LastMS {", "if ms > w.LastMS {", TOLD)
m("LAN-2 a relative path read from the root", P,
  "file = filepath.Join(c.Cwd, file)", "file = filepath.Join(\"/\", file)", TOLD)
m("LAN-2 a refused path drops the note", P,
  "\tif err != nil {\n\t\tm, err = render.New(", "\tif false {\n\t\tm, err = render.New(", TOLD)

m("LAN-2 the other session's id is kept raw", P, "intent.PathDigest(key, w.Session)", "w.Session", TOLD)

SILENT = "TestLAN2b_"
m("LAN-2 a failed edit is told", P,
  "!ok || c.Failed || c.AgentID", "!ok || c.AgentID", SILENT)
m("LAN-2 a subagent's edit is told", P,
  "c.Failed || c.AgentID != \"\" || payload", "c.Failed || payload", SILENT)
m("LAN-2 told where the record holds no path", P,
  "scope != store.RecordScopeV5 || p.Unheard(env)", "scope == \"\" || p.Unheard(env)", SILENT)
m("LAN-2 the session's own writes are another's", W,
  "if name == own || name ==", "if name == \"\" && own == \"\" || name ==", SILENT)
m("LAN-2 an ended session's write is told", W,
  "err == nil && !ended(run) {", "err == nil {", SILENT)
m("LAN-2 an old write is told", W,
  "!x.Backgrounded && x.RecordedAtMS >= since {", "!x.Backgrounded && x.RecordedAtMS >= since-since {", SILENT)
m("LAN-2 a failed write is told", W,
  "if x.Outcome == store.ExecOK && !x.Backgrounded", "if x.Outcome != \"\" && !x.Backgrounded", SILENT)
m("LAN-2 a launch in the background is a write", W,
  "&& !x.Backgrounded &&", "&&", SILENT)

ONCE = "TestLAN2c_"
m("LAN-2 a told write is told again", P,
  "slices.Contains(ever, rest)", "slices.Contains(ever[:0], rest)", ONCE)
m("LAN-2 a newer write is told twice in a prompt", P,
  " || slices.ContainsFunc(here, ofPair) {", " || len(here) < 0 && ofPair(rest) {", ONCE)
m("LAN-2 the prompt's limit counts this call alone", P,
  "if len(here)+len(out) >= interferencePerPrompt ||", "if len(out) >= interferencePerPrompt ||", ONCE)

BOUND = "TestLAN2d_"
m("LAN-2 an old run is opened", W,
  "err == nil && !info.ModTime().Before(since) {", "err == nil && (true || !info.ModTime().Before(since)) {", BOUND)
m("LAN-2 the runs written longest ago are opened", W,
  "b.at.Compare(a.at)", "a.at.Compare(b.at)", BOUND)

PLACES = "TestLAN2d_"
m("LAN-2 an ended run takes a place", W,
  "err == nil && !ended(run) {\n",
  "err == nil {\n\t\t\tif ended(run) {\n\t\t\t\trun = &store.Run{Dir: \"-\", Coverage: run.Coverage}\n\t\t\t}\n",
  PLACES)
m("LAN-2 a session is placed where all are opened", W,
  "if len(live) <= peerRuns {", "if len(live) == 0 {", "TestLAN2s_")
m("LAN-2 a run fewer is opened", W, "peerRuns   = 8", "peerRuns   = 7", PLACES)
m("LAN-2 a run more is opened", W, "peerRuns   = 8", "peerRuns   = 9", PLACES)

CHOSEN = "TestLAN2g_"
m("LAN-2 the opened runs are not capped", W,
  "return all[:min(len(all), peerRuns)]", "return all", CHOSEN)
m("LAN-2 a run of unknown repository is taken as elsewhere", W,
  "case at.elsewhere:", "case at.root == \"\":", CHOSEN)
m("LAN-2 the runs working elsewhere are opened first", W,
  "slices.Concat(ours, unknown, elsewhere)", "slices.Concat(elsewhere, ours, unknown)", CHOSEN)
m("LAN-2 a run of unknown repository takes a place first", W,
  "slices.Concat(ours, unknown, elsewhere)", "slices.Concat(unknown, ours, elsewhere)", CHOSEN)
m("LAN-2 a run of unknown repository is never opened", W,
  "slices.Concat(ours, unknown, elsewhere)", "slices.Concat(ours, unknown[:0], elsewhere)", CHOSEN)
m("LAN-2 a run works where its coverage tail begins", W,
  "if dir := lastDirectory(run); filepath.IsAbs(dir) {",
  "if dir := append(run.Coverage, store.Coverage{})[0].CWD; filepath.IsAbs(dir) {", CHOSEN)

m("LAN-2 a run working elsewhere is never opened", W,
  "slices.Concat(ours, unknown, elsewhere)", "slices.Concat(ours, unknown, elsewhere[:0])", CHOSEN)

LOOKED = "TestLAN2j_"
m("LAN-2 every recent run is looked at", W,
  "found[:min(len(found), peerLooked)]", "found[:max(min(len(found), peerLooked), len(found))]", LOOKED)
m("LAN-2 a run fewer is looked at", W, "peerLooked = 32", "peerLooked = 31", LOOKED)
m("LAN-2 a run more is looked at", W, "peerLooked = 32", "peerLooked = 33", LOOKED)

SPELLED = "TestLAN2p_"
m("LAN-2 a name JSON escapes is searched for as it is", W,
  "strings.ContainsRune(`\"\\<>&`, c)", "c == 0", "TestLAN2k_")
m("LAN-2 a name outside ASCII is searched for", W, "c > '~'", "c > 0x10ffff", SPELLED)
m("LAN-2 the record is not lowered", W, "low[i] = c + 'a' - 'A'", "low[i] = c", SPELLED)
m("LAN-2 the name is not lowered", W, "[]byte(strings.ToLower(base))", "[]byte(base)", SPELLED)
m("LAN-2 the long s is not looked for", W, "'s': \"\\u017f\"", "'q': \"\\u017f\"", SPELLED)
m("LAN-2 the Kelvin sign is not looked for", W, "'k': \"\\u212a\"", "'q': \"\\u212a\"", SPELLED)
m("LAN-2 the whole path is searched for", W,
  "named(filepath.Base(filepath.FromSlash(rel)))", "named(rel)", "TestLAN2r_")
m("LAN-2 a path is placed at every write", W,
  "if !found {\n\t\t\ta.root", "if !found || found {\n\t\t\ta.root", "TestLAN2q_")
m("LAN-2 every path of the name is placed", W,
  "if err != nil || statErr != nil || !os.SameFile(asked, info) {",
  "if len(p) == 0 && (err != nil || statErr != nil || !os.SameFile(asked, info)) {", "TestLAN2u_")
m("LAN-2 a file written through a link is passed over", W,
  "|| !os.SameFile(asked, info) {", "|| !os.SameFile(asked, info) || info != nil {", "TestLAN2u_")

BOUNDS = "TestLAN2n_"
m("LAN-2 less of the coverage is read", W, "peerEnd    = 4 << 10", "peerEnd    = 2 << 10", BOUNDS)
m("LAN-2 more of the coverage is read", W, "peerEnd    = 4 << 10", "peerEnd    = 8 << 10", BOUNDS)
m("LAN-2 less of the records is read", W, "peerTail   = 256 << 10", "peerTail   = 128 << 10", "TestLAN2o_")
m("LAN-2 more of the records is read", W, "peerTail   = 256 << 10", "peerTail   = 512 << 10", "TestLAN2o_")

TAIL = "TestLAN2e_"
m("LAN-2 the whole file is read", S,
  "max(0, info.Size()-tail)", "max(0, info.Size()-tail-info.Size())", TAIL)
m("LAN-2 the tail is the head", S, "f.ReadAt(data, from)", "f.ReadAt(data, 0)", TAIL)
m("LAN-2 the line the read cut is read", S, "if from > 0 {", "if from < 0 {", TAIL)

PARSED = "TestLAN2m_"
m("LAN-2 the spill file is not read", S, "}, FileRecords, FileSpill)", "}, FileRecords)", PARSED)
m("LAN-2 a last line with no newline runs into the next file", S,
  "append(append(t.buf, data...), '\\n')", "append(t.buf, data...)", PARSED)
m("LAN-2 every declaration is parsed", S,
  "case !ok || named(line):", "case !ok || named(line) || true:", PARSED)
m("LAN-2 a line in no writer's form is passed over", S,
  "case !ok || named(line):", "case named(line):", PARSED)
m("LAN-2 an execution is asked for the name", S,
  "case ok && kind == TypeExecution:", "case ok && kind == \"\":", PARSED)
m("LAN-2 executions are parsed with no declaration", S,
  "if err != nil || len(run.Declarations) == 0 {", "if err != nil {", PARSED)
m("LAN-2 each read takes a buffer of its own", S, "t.buf = t.buf[:0]", "t.buf = nil", "TestLAN2v_")

LONG = "TestLAN2t_"
m("LAN-2 an end longer than the read is not seen", S,
  "[...]int64{tail, longCoverage}", "[...]int64{tail, tail}", LONG)
m("LAN-2 a long end is sized before JSON escapes it", S,
  "jsonEscapeFactor*(MaxPathBytes+MaxIDBytes)", "(MaxPathBytes + MaxIDBytes)", LONG)
