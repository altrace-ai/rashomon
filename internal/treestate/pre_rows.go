package treestate

import (
	"bytes"
	"encoding/binary"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// preRowsMagic opens a before-call row table (EncodePreRows) of a walk that
// skipped no folder; preRowsMagic2 one of a walk that skipped one or more,
// whose rows are followed by the skipped count and keys. A row table is the
// before-call file of a call that may write files its line does not name
// (a script, a Python body, a launch): its post diffs the rows against its
// own walk to name the files the call landed (C1). The two are preMagic's
// length, and no magic of a run table (magic, magic2, magic3) nor of a
// before-call digest (preMagic, preMagic2) is either, so no reader takes
// one form for another.
const (
	preRowsMagic  = "rashomon tree-state pre 3\n"
	preRowsMagic2 = "rashomon tree-state pre 4\n"
)

// preRowsHeaderLen is preRowsMagic, the root key and the row count.
const preRowsHeaderLen = len(preRowsMagic) + keyLen + 4

// EncodePreRows is the before-call row table of a walk w of root (RootKey):
// w's deciding rows and, where it skipped a folder, the skipped keys. No
// path is kept, each row's key being a keyed digest of its path, and no
// aside row: the walk it encodes sets nothing aside (Filter.Aside nil).
func EncodePreRows(root Key, w Walked) []byte {
	n := preRowsHeaderLen + len(w.Table)*rowLen
	m := preRowsMagic
	if len(w.Skipped) > 0 {
		n += 4 + len(w.Skipped)*keyLen
		m = preRowsMagic2
	}
	b := make([]byte, 0, n)
	b = append(b, m...)
	b = append(b, root[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(w.Table)))
	b = appendRows(b, w.Table)
	if len(w.Skipped) > 0 {
		b = binary.BigEndian.AppendUint32(b, uint32(len(w.Skipped)))
		for _, k := range w.Skipped {
			b = append(b, k[:]...)
		}
	}
	return b
}

// DecodePreRows reads EncodePreRows' form back: the root key and the walk,
// with no Rels and no aside rows; false for any other bytes, for rows not
// in key order, over MaxFiles, and for a preRowsMagic2 table with no skipped
// folder or over MaxSkipped.
func DecodePreRows(b []byte) (root Key, w Walked, ok bool) {
	if len(b) < preRowsHeaderLen {
		return Key{}, Walked{}, false
	}
	form := 0
	switch string(b[:len(preRowsMagic)]) {
	case preRowsMagic:
		form = 1
	case preRowsMagic2:
		form = 2
	default:
		return Key{}, Walked{}, false
	}
	copy(root[:], b[len(preRowsMagic):])
	n := int(binary.BigEndian.Uint32(b[len(preRowsMagic)+keyLen:]))
	body := b[preRowsHeaderLen:]
	if n > MaxFiles || len(body) < n*rowLen {
		return Key{}, Walked{}, false
	}
	tail := body[n*rowLen:]
	if form == 1 && len(tail) != 0 {
		return Key{}, Walked{}, false
	}
	if w.Table, ok = decodeRows(body, n); !ok {
		return Key{}, Walked{}, false
	}
	if form == 1 {
		return root, w, true
	}
	if len(tail) < 4 {
		return Key{}, Walked{}, false
	}
	k := int(binary.BigEndian.Uint32(tail))
	tail = tail[4:]
	if k == 0 || k > MaxSkipped || len(tail) != k*keyLen {
		return Key{}, Walked{}, false
	}
	w.Skipped = make([]Key, k)
	for i := range w.Skipped {
		copy(w.Skipped[i][:], tail[i*keyLen:])
		if i > 0 && bytes.Compare(w.Skipped[i-1][:], w.Skipped[i][:]) >= 0 {
			return Key{}, Walked{}, false
		}
	}
	return root, w, true
}

// IsPreTable reports whether b is a before-call file of either form: a
// gate run's digest (DecodePre) or a row table (DecodePreRows). A run
// table (Decode) never is, so the Stop's sweep of orphaned before-call
// files (hook.RemovePreTables) keeps every gate run's snapshot.
func IsPreTable(b []byte) bool {
	if _, _, _, ok := DecodePre(b); ok {
		return true
	}
	_, _, ok := DecodePreRows(b)
	return ok
}

// PathKey is the key a walk gives the file at rel, a clean slashed path.
func PathKey(key []byte, rel string) Key { return keyed(domainMAC(key, pathDomain), rel) }

// maxStatTargets is the most files StatTargets reads.
const maxStatTargets = 64

// StatTargets is a walk of the files rels names under root and no other:
// a row for each that is a regular file, in key order, each once.
func StatTargets(root string, key []byte, rels []string) Walked {
	if root == "" || len(rels) == 0 {
		return Walked{}
	}
	type target struct {
		row Row
		rel string
	}
	mac := domainMAC(key, pathDomain)
	var ts []target
	for _, rel := range rels[:min(len(rels), maxStatTargets)] {
		rel = path.Clean(filepath.ToSlash(rel))
		at := filepath.FromSlash(rel)
		if rel == "." || !filepath.IsLocal(at) {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, at)); err == nil && fi.Mode().IsRegular() {
			ts = append(ts, target{Row{Key: keyed(mac, rel), Size: fi.Size(), Mod: fi.ModTime().UnixNano()}, rel})
		}
	}
	slices.SortFunc(ts, func(a, b target) int { return bytes.Compare(a.row.Key[:], b.row.Key[:]) })
	var w Walked
	for i, t := range ts {
		if i == 0 || t.row.Key != ts[i-1].row.Key {
			w.Table, w.Rels = append(w.Table, t.row), append(w.Rels, t.rel)
		}
	}
	return w
}

// DiffPreRows is Changed with the created files told from the modified:
// then read back (DecodePreRows), now a walk with its Rels. gone counts
// then's rows now does not hold. With bothOnly only modified is answered.
func DiffPreRows(then, now Walked, bothOnly bool) (created, modified []string, gone int) {
	i := 0
	for j, r := range now.Table {
		for i < len(then.Table) && bytes.Compare(then.Table[i].Key[:], r.Key[:]) < 0 {
			i, gone = i+1, gone+1
		}
		if i == len(then.Table) || then.Table[i].Key != r.Key {
			created = append(created, now.Rels[j])
			continue
		}
		if then.Table[i] != r {
			modified = append(modified, now.Rels[j])
		}
		i++
	}
	gone += len(then.Table) - i
	if bothOnly {
		created, gone = nil, 0
	}
	slices.Sort(created)
	slices.Sort(modified)
	return created, modified, gone
}

// DecidingRowsEqual reports whether pre, rows of a walk that set nothing
// aside, are after's deciding rows once those after set aside are left out.
func DecidingRowsEqual(pre Table, after Walked) bool {
	j := 0
	for _, r := range pre {
		if j < len(after.Table) && r == after.Table[j] {
			j++
		} else if !holds(after.Aside, r.Key) {
			return false
		}
	}
	return j == len(after.Table)
}
