package main

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/gateinfer"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// inferredGate is the Stop's inferred test gate (card GATE-INFER1, W3'):
// the command gateinfer reads from the project at root while sp declares
// no test gate at any trust, as the brief's tests line reads it (a spec
// wins); Learned when idx holds a test family, which drops the line's label
// and never ends the gate, since a learned family that did not run is never
// a row (gates.go). A command read from the names of the project's files by
// a registered language's rule (card PYGATE1) is Pending, which the caller
// clears where the project's passed file names a pass (clearPassed). nil
// for none, or with no root.
func inferredGate(root string, sp *spec.Compiled, idx *verify.ProjectIndex) *verify.InferredGate {
	return inferredGateFrom(root, sp, idx, nil)
}

// manifestRead is one read of a project's test command from its own files
// (gateinfer.Infer) and the root it was made at. A prompt's note makes it
// (inferredName) and the Stop view of the same call is handed it (stopView),
// so a call that speaks both reads the manifests once. It is an argument, in
// memory for the one call: nothing keeps it and nothing writes it. The gates
// built from one read share its Argv, which nothing writes. The zero value
// is no read.
type manifestRead struct {
	root string
	in   gateinfer.Inferred
	ok   bool
}

// inferredGateFrom is inferredGate over read: where read was made at root the
// gate is built from it and no file is read; otherwise the files are read
// and, with a read to fill, the read is left there for the next caller. The
// spec's word and idx are this caller's own either way, so a spec's test gate
// still wins over a read handed in, and Learned is never taken from an
// earlier gate. A nil read is inferredGate.
func inferredGateFrom(root string, sp *spec.Compiled, idx *verify.ProjectIndex, read *manifestRead) *verify.InferredGate {
	if root == "" || sp != nil && slices.ContainsFunc(sp.Gates, func(d spec.Declared) bool { return d.Gate.Kind == "test" }) {
		return nil
	}
	var in gateinfer.Inferred
	var ok bool
	if read != nil && read.root == root {
		in, ok = read.in, read.ok
	} else {
		in, ok = gateinfer.Infer(root, index.Wire().TestNames()...)
		if read != nil {
			*read = manifestRead{root: root, in: in, ok: ok}
		}
	}
	if !ok {
		return nil
	}
	g := gateOf(in)
	if idx != nil {
		g.Learned = slices.ContainsFunc(idx.Entries, func(e verify.IndexEntry) bool { return e.Kind == "test" })
	}
	return g
}

// gateOf is the gate of the command in, Learned left to the caller.
func gateOf(in gateinfer.Inferred) *verify.InferredGate {
	return &verify.InferredGate{Argv: in.Argv, Dir: in.Dir, Pending: in.FromNames, From: in.From, Declared: in.Declared}
}

// init hands verify what names a repository's other test commands, as package
// recap's init hands it the scope tools: verify reads no project file.
func init() { verify.UseScopedGates(scopedBeside) }

// scopedCommands is the project's test commands for the touched files at rels
// (gateinfer.ScopedFrom), over g, the one already read.
func scopedCommands(g *verify.InferredGate, root string, rels []string) []gateinfer.Inferred {
	base := gateinfer.Inferred{Argv: g.Argv, Dir: g.Dir, From: g.From, Declared: g.Declared, FromNames: g.Pending}
	return gateinfer.ScopedFrom(root, base, rels, index.Wire().TestNames()...)
}

// inferredFor is g, the inferred gate of the project at root, or in its place
// the first command that tests a file at rels, the files the session wrote,
// where g's tests none of them: a root pom.xml names mvn test, and a session
// that edits python/ alone owes the Python tests. It keeps g's id, so what
// reads verify.InferredGateID reads it as before; the other touched
// ecosystems' commands join beside it (scopedBeside). It reads g.Pending as
// inferredGate set it, before the passed file or an index clears it.
func inferredFor(g *verify.InferredGate, root string, rels []string) *verify.InferredGate {
	if g == nil || len(rels) == 0 {
		return g
	}
	in := scopedCommands(g, root, rels)[0]
	if sameCommand(in, g) {
		return g
	}
	first := gateOf(in)
	first.Learned = g.Learned
	return first
}

// passedEco is the ecosystem whose passed file (verify.PassedPathFor) g's
// first pass is kept in, where g is inferredFor's over base: its own where it
// was put in base's place, by the test file it was read from, and "" where it
// is base, whose file is the project's, which the brief reads too.
func passedEco(base, g *verify.InferredGate) string {
	if base == nil || g == nil || base.Dir == g.Dir && slices.Equal(base.Argv, g.Argv) {
		return ""
	}
	return lang.EcosystemOfPath(g.From)
}

// scopedBeside is the commands of the ecosystems rels touch that inf, the
// gate the Stop judges, does not test (verify.UseScopedGates).
func scopedBeside(root string, rels []string, inf *verify.InferredGate) []verify.ScopedGate {
	var out []verify.ScopedGate
	for _, in := range scopedCommands(inf, root, rels) {
		if in.Ecosystem == "" || sameCommand(in, inf) {
			continue
		}
		g := verify.ScopedGate{Ecosystem: in.Ecosystem, InferredGate: *gateOf(in)}
		g.Learned = inf.Learned
		for _, rel := range rels {
			if lang.EcosystemOfPath(rel) == in.Ecosystem {
				g.Rels = append(g.Rels, rel)
			}
		}
		out = append(out, g)
	}
	return out
}

func sameCommand(in gateinfer.Inferred, g *verify.InferredGate) bool {
	return in.Dir == g.Dir && slices.Equal(in.Argv, g.Argv)
}

// nameScoped is the ScopedGates v judged beside inf, and names in v.Programs
// each whose row names no program, as the Stop names its own inferred gate
// that never ran: by its runner's row. None, and no file read, where v holds
// no such row.
func nameScoped(v *verify.StopView, root string, rels []string, inf *verify.InferredGate, key []byte) []verify.ScopedGate {
	if inf == nil || !slices.ContainsFunc(v.Snap.Gates, func(g verify.GateState) bool { return scopedID(g.Gate) }) {
		return nil
	}
	gates := scopedBeside(root, rels, inf)
	for i := range gates {
		g := &gates[i]
		if name := verify.InferredName(&g.InferredGate, key); name != "" && v.Programs != nil && v.Programs[g.ID()] == "" {
			v.Programs[g.ID()] = name
		}
	}
	return gates
}

// scopedID reports the id of a verify.ScopedGate's row.
func scopedID(id string) bool {
	return verify.IsInferredGateID(id) && id != verify.InferredGateID
}

// sameScoped reports whether snap, a replay's, holds the ScopedGate rows cp's
// Stop kept and no other; true where cp's cut left gates out, which it cannot
// tell.
func sameScoped(cp *verify.Checkpoint, snap *verify.Snapshot) bool {
	if cp.GatesOmitted > 0 {
		return true
	}
	var was, now []string
	for i := range cp.Gates {
		if id := cp.Gates[i].Gate; scopedID(id) {
			was = append(was, id)
		}
	}
	for i := range snap.Gates {
		if id := snap.Gates[i].Gate; scopedID(id) {
			now = append(now, id)
		}
	}
	slices.Sort(was)
	slices.Sort(now)
	return slices.Equal(was, now)
}

// replayInferred is inferredGate for a replayed Stop (laststop.go), from
// the project's files as they are now. With required, the replayed
// checkpoint's gates: where that Stop judged the inferred gate it is not
// pending, since that Stop judged it; where it judged none it is kept only
// while pending, and Replayed. A pending gate whose row did not join leaves
// no gate in the checkpoint, and its line (row 7, or the line marked
// required after a pass) is that Stop's, so the replay derives it again
// (card HANDOVER1); a Replayed row never joins. The limit: a checkpoint
// that judged none because none was read then replays a pending gate read
// now, which gives at most those lines. With none, there being no
// checkpoint, by the Stop's rule. named reports a gate read from the names
// of the project's files (Pending as inferredGate set it, before the
// checkpoint's word clears it), which the ledger's line reads (F-614-3 (b)).
// rels is the files the session wrote, which name the gate as the Stop's did
// (inferredFor, then refinePolyglotInferredGate over run).
func replayInferred(run *store.Run, root string, sp *spec.Compiled, idx *verify.ProjectIndex, required map[string]bool, rels ...string) (g *verify.InferredGate, named bool) {
	g = refinePolyglotInferredGate(root, run, inferredFor(inferredGate(root, sp, idx), root, rels))
	if g == nil || required == nil {
		return g, g != nil && g.Pending
	}
	named = g.Pending
	if _, ok := required[verify.InferredGateID]; ok {
		g.Pending = false
		return g, named
	}
	if !g.Pending {
		return nil, false
	}
	g.Replayed = true
	return g, named
}

// clearPassed makes g, a pending gate, required where the passed file of
// the project key under storeRoot, eco's own where eco names one, names a pass
// (card PYGATE1): from the Stop after the first pass on, the command is the
// inferred gate. A file that cannot be read, or no store root or key, leaves
// it pending.
func clearPassed(g *verify.InferredGate, storeRoot, key, eco string) {
	if g != nil && g.Pending && storeRoot != "" && key != "" && verify.HasPassed(verify.PassedPathFor(storeRoot, key, eco)) {
		g.Pending = false
	}
}

// passedBeside writes the passed file of each of gates, the ScopedGates judged
// at a Stop that snap holds, whose command is read from file names alone, has
// no pass recorded, and passed in its own words: a later session that writes
// that ecosystem's files alone is then judged by it (inferredFor). A write
// that fails records no pass.
func passedBeside(snap *verify.Snapshot, gates []verify.ScopedGate, storeRoot, key string, nowMS int64) {
	if key == "" {
		return
	}
	for i := range gates {
		g := &gates[i]
		clearPassed(&g.InferredGate, storeRoot, key, g.Ecosystem)
		if g.Pending && joinedPass(snap, g.ID()) {
			_ = verify.WritePassed(verify.PassedPathFor(storeRoot, key, g.Ecosystem), &verify.Passed{FirstMS: nowMS})
		}
	}
}

// clearBeside makes g, a pending gate, required where idx requires at nowMS
// a test family that is the command's own (verify.RequiredBeside, the read
// the brief's "required" comes from, card ROW7-A): the Stop then judges it
// as any required inferred gate, so row 7, the line marked required after a
// pass and the brief read one bit. Its first pass still writes the passed
// file (joinedPass). No gate, no argv or no key leaves it pending, and so
// does a nil idx, which requires nothing.
func clearBeside(g *verify.InferredGate, key []byte, root string, idx *verify.ProjectIndex, nowMS int64) {
	if g == nil || !g.Pending {
		return
	}
	if b, ok := verify.RequiredBeside(g, key, root, idx, nowMS); ok && b.Own {
		g.Pending = false
	}
}

// joinedPass reports whether snap's row id, an inferred gate's, holds a pass at
// or before the point in the gate's own words (GateState.OwnPass): for a gate
// clearBeside made required, and for a ScopedGate (passedBeside), the pass that
// writes the passed file, as StopView.FirstPass is for a pending one (card
// ROW7-A). A pass with other arguments writes none (F-614-3 (b)). The row is
// the one evaluate's pendingRow builds, since a declared gate's row is built
// from the gate, the candidates and the writes alone. False with no such row.
func joinedPass(snap *verify.Snapshot, id string) bool {
	for i := range snap.Gates {
		if snap.Gates[i].Gate == id {
			return snap.Gates[i].OwnPass()
		}
	}
	return false
}
