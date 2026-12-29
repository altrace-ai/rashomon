package verify

import (
	"path"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// acceptInert reports whether every write in (ref, at] that moved a key in
// the green run's tree is an inert edit (ClassInert with non-nil SHA) whose
// pre-image chain binds cleanly to runTree[k] -> first.BeforeSHA -> ... ->
// Point.Tree[k], with zero unnamed writes in between.
// Preserves an existing LastGreen across subsequent comment/format edits;
// never manufactures a LastGreen where none existed.
func acceptInert(writes []write, unnamed []int64, root string, ref, at int64, tree map[TreeKey]*string, picked ...map[string]*store.Execution) (ok bool, inertCount int) {
	if tree == nil {
		return false, 0
	}
	if slices.ContainsFunc(unnamed, func(s int64) bool { return s > ref && s <= at }) {
		return false, 0
	}
	var execs map[string]*store.Execution
	if len(picked) > 0 {
		execs = picked[0]
	}
	run := map[TreeKey]*string{}
	for _, w := range writes {
		if w.Seq >= ref {
			break
		}
		if w.SHA == &refusedSHA || w.SHA == &unrunSHA {
			continue
		}
		if w.Path != nil && Relevant(w.Class) && covers(root, &w) {
			run[w.key()] = w.SHA
		}
	}
	inertLast := map[TreeKey]*string{}
	for _, w := range writes {
		if w.Seq <= ref || w.Seq > at {
			continue
		}
		if w.Path == nil || !covers(root, &w) {
			continue
		}
		if w.Class == ClassDocs {
			continue
		}
		if w.Class != ClassInert || w.SHA == nil || w.SHA == &refusedSHA || w.SHA == &unrunSHA {
			return false, 0
		}
		k := w.key()
		if !inertChainValid(&w, k, execs, run, inertLast) {
			return false, 0
		}
		inertLast[k] = w.SHA
	}
	if len(inertLast) == 0 {
		return false, 0
	}
	for k, sha := range run {
		if _, wasInert := inertLast[k]; wasInert {
			continue
		}
		now, has := tree[k]
		if !has || sha == nil || now == nil || *now != *sha {
			return false, 0
		}
	}
	for k, inertSHA := range inertLast {
		now, has := tree[k]
		if !has || inertSHA == nil || now == nil || *now != *inertSHA {
			return false, 0
		}
	}
	return true, len(inertLast)
}

func acceptInertSet(writes []write, unnamed []int64, root string, ref, at int64, tree map[TreeKey]*string, picked ...map[string]*store.Execution) (rels map[string]bool, ok bool, inertCount int) {
	ok, inertCount = acceptInert(writes, unnamed, root, ref, at, tree, picked...)
	if !ok {
		return nil, false, 0
	}
	rels = map[string]bool{}
	for _, w := range writes {
		if w.Seq <= ref || w.Seq > at || w.Path == nil || w.Class == ClassDocs || !covers(root, &w) {
			continue
		}
		if rel, okRel := placed(root, &w); okRel {
			rels[path.Clean(rel)] = true
		} else {
			rels[path.Clean(*w.Path)] = true
		}
	}
	return rels, true, inertCount
}

func inertChainValid(w *write, k TreeKey, execs map[string]*store.Execution, run, inertLast map[TreeKey]*string) bool {
	if execs == nil {
		return w.decl == nil
	}
	if w.decl == nil {
		return false
	}
	ex := execs[w.decl.ToolUseID]
	if ex == nil || ex.BeforeSHA == nil || *ex.BeforeSHA == "" {
		return false
	}
	if prev, seen := inertLast[k]; seen {
		return prev != nil && *prev == *ex.BeforeSHA
	}
	runSHA, hasRun := run[k]
	return hasRun && runSHA != nil && *runSHA == *ex.BeforeSHA
}

// inertStateCleared reports whether a gate's treestate diff is fully
// explained by accepted ClassInert writes after the green run.
func (p *Point) pickedMap() map[string]*store.Execution {
	if p == nil {
		return nil
	}
	return p.picked
}

func inertStateCleared(f *fam, writes []write, unnamed []int64, root string, at int64, pt *Point) (int, bool) {
	if f.green == nil || f.green != f.last || f.state == nil || pt == nil {
		return 0, false
	}
	if f.state.Gone != 0 || f.state.Skipped > 0 || !f.state.CallSame || unnamedInCall(unnamed, f.green, at) {
		return 0, false
	}
	if len(f.state.IgnoredChanged) > 0 || f.state.IgnoredGone > 0 {
		return 0, false
	}
	rels, ok, n := acceptInertSet(writes, unnamed, root, f.green.Seq, at, pt.treeAt(), pt.picked)
	if !ok || n == 0 || len(f.state.Changed) > n {
		return 0, false
	}
	for _, ch := range f.state.Changed {
		if !rels[path.Clean(ch)] {
			return 0, false
		}
	}
	return n, true
}
