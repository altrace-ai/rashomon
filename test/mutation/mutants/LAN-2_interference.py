# LAN-2: the note at an edit of a file another live session wrote
# (agent-interference: cmd/rashomon/lanes_post.go, internal/lanes/writers.go
# and internal/store/runtail.go). It is said of another session's write that
# landed within 30 minutes, at the main session's landed edit, once per write
# and twice per prompt at most; it looks at no more than 32 other runs, opens
# at most four, those of this repository first, and reads the end of each of
# their files. Each break below is one of those undone.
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
  "if err != nil || ended(run) {", "if err != nil {", SILENT)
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

CHOSEN = "TestLAN2g_"
m("LAN-2 the cap comes before the repository", W,
  "for _, name := range recent {\n\t\tif len(ours)",
  "for _, name := range recent[:min(len(recent), peerRuns)] {\n\t\tif len(ours)", CHOSEN)
m("LAN-2 another repository's run is of unknown repository", W,
  "case !started.elsewhere:", "case true:", CHOSEN)
m("LAN-2 a run of unknown repository takes a place first", W,
  "all := append(ours, unknown...)", "all := append(unknown, ours...)", CHOSEN)
m("LAN-2 a run of unknown repository is never opened", W,
  "all := append(ours, unknown...)", "all := append(ours, unknown[:0]...)", CHOSEN)
m("LAN-2 the opened runs are not capped", W,
  "return all[:min(len(all), peerRuns)]", "return all", CHOSEN)
m("LAN-2 six runs of this repository are opened", W,
  "peerRuns   = 4", "peerRuns   = 6", CHOSEN)
m("LAN-2 every recent run is looked at", W,
  "found[:min(len(found), peerLooked)]", "found[:max(min(len(found), peerLooked), len(found))]", CHOSEN)
m("LAN-2 a run fewer is looked at", W,
  "peerLooked = 32", "peerLooked = 31", CHOSEN)

START = "TestLAN2h_"
m("LAN-2 the whole coverage file is read", S,
  "return forEachLine(io.LimitReader(f, head), fn)", "return forEachLine(f, fn)", START)

TAIL = "TestLAN2e_"
m("LAN-2 the tail is the head", S,
  "f.Seek(info.Size()-tail, io.SeekStart)", "f.Seek(0, io.SeekStart)", TAIL)
m("LAN-2 the line the seek cut is read", S,
  "readChunk)\n\tfor {\n", "readChunk)\n\tif tail > 0 {\n\t\treturn forEachLine(br, fn)\n\t}\n\tfor {\n", TAIL)
