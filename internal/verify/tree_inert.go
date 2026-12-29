package verify

import "slices"

// acceptInert reports whether every write in (ref, at] that moved a key in
// the green run's tree is an inert edit (ClassInert with non-nil SHA) whose
// final SHA equals Point.Tree[k], with zero unnamed writes in between.
// Preserves an existing LastGreen across subsequent comment/format edits;
// never manufactures a LastGreen where none existed.
func acceptInert(writes []write, unnamed []int64, root string, ref, at int64, tree map[TreeKey]*string) (ok bool, inertCount int) {
	if tree == nil {
		return false, 0
	}
	if slices.ContainsFunc(unnamed, func(s int64) bool { return s > ref && s <= at }) {
		return false, 0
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
		if w.Class == ClassDocs || w.Class == ClassGenerated {
			continue
		}
		if w.Class != ClassInert || w.SHA == nil || w.SHA == &refusedSHA || w.SHA == &unrunSHA {
			return false, 0
		}
		inertLast[w.key()] = w.SHA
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

// inertStateCleared reports whether a gate's treestate diff is fully
// explained by accepted ClassInert writes after the green run.
func inertStateCleared(f *fam, writes []write, unnamed []int64, root string, at int64, pt *Point) (int, bool) {
	if f.green == nil || f.green != f.last || f.state == nil {
		return 0, false
	}
	if f.state.Gone != 0 || f.state.Skipped > 0 || !f.state.CallSame || unnamedInCall(unnamed, f.green, at) {
		return 0, false
	}
	ok, n := acceptInert(writes, unnamed, root, f.green.Seq, at, pt.treeAt())
	if !ok || n == 0 || len(f.state.Changed) > n {
		return 0, false
	}
	return n, true
}
