package treestate

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// preStateMagic opens a before-call state (EncodePreState), the file of a
// call whose landed mutations its post compares (C1). It is preMagic's
// length and no other form's magic, as preRowsMagic is.
const preStateMagic = "rashomon tree-state pre 5\n"

// MaxPreState is the largest encoded before-call state, for a reader's
// limit: a whole walk's two sections as MaxEncoded bounds them, then the
// named rows and folders with a count each, and the flags byte.
const MaxPreState = MaxEncoded + maxStatTargets*(rowLen+keyLen) + 64

// PreState is what a call's PreToolUse kept of the project under Root
// (RootKey) before the call ran.
type PreState struct {
	Root Key
	// Walk is the walk of the listed files, where WalkOK says one ended in
	// time. AsideAsked is whether it asked which files git ignores
	// (Filter.Aside), so its deciding rows are the ones another such walk
	// decides by; a walk that did not ask holds the ignored files among them.
	Walk       Walked
	WalkOK     bool
	AsideAsked bool
	// Lexical is a call that names every file it may write, so its post
	// compares Named alone and needs no walk.
	Lexical bool
	// Named are the rows of the files the call names (StatTargets), listed by
	// the walk or not, and Dirs the keys of the folders it names (StatDirs).
	Named Table
	Dirs  []Key
}

// The bits of an encoded PreState's flags byte.
const (
	preWalkOK = 1 << iota
	preAsideAsked
	preLexical
	preFlags = preWalkOK | preAsideAsked | preLexical
)

// EncodePreState is s's file: preStateMagic, the root key and the flags,
// then five sections, each a count of 4 bytes and its entries: the walk's
// deciding rows, its skipped folders' keys, its aside rows, the named rows
// and the named folders' keys. No path is kept.
func EncodePreState(s PreState) []byte {
	rows := len(s.Walk.Table) + len(s.Walk.Aside) + len(s.Named)
	b := make([]byte, 0, len(preStateMagic)+keyLen+1+5*4+rows*rowLen+(len(s.Walk.Skipped)+len(s.Dirs))*keyLen)
	b = append(b, preStateMagic...)
	b = append(b, s.Root[:]...)
	var flags byte
	if s.WalkOK {
		flags |= preWalkOK
	}
	if s.AsideAsked {
		flags |= preAsideAsked
	}
	if s.Lexical {
		flags |= preLexical
	}
	b = append(b, flags)
	b = appendSection(b, s.Walk.Table)
	b = appendKeys(b, s.Walk.Skipped)
	b = appendSection(b, s.Walk.Aside)
	b = appendSection(b, s.Named)
	return appendKeys(b, s.Dirs)
}

func appendSection(b []byte, t Table) []byte {
	return appendRows(binary.BigEndian.AppendUint32(b, uint32(len(t))), t)
}

func appendKeys(b []byte, keys []Key) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(keys)))
	for _, k := range keys {
		b = append(b, k[:]...)
	}
	return b
}

// DecodePreState reads EncodePreState's form back, the walk with no Rels. A
// row table (EncodePreRows) reads as the state of its walk alone, which
// asked nothing of git. False for any other bytes, for a section over its
// bound or out of key order, a key in both of the walk's sections, a flag no
// writer sets, and a walk's rows where no walk ended.
func DecodePreState(b []byte) (s PreState, ok bool) {
	head := len(preStateMagic) + keyLen + 1
	if len(b) < head || string(b[:len(preStateMagic)]) != preStateMagic {
		root, w, ok := DecodePreRows(b)
		return PreState{Root: root, Walk: w, WalkOK: ok}, ok
	}
	copy(s.Root[:], b[len(preStateMagic):])
	flags := b[head-1]
	s.WalkOK, s.AsideAsked, s.Lexical = flags&preWalkOK != 0, flags&preAsideAsked != 0, flags&preLexical != 0
	c := sections{b: b[head:], ok: flags&^preFlags == 0}
	s.Walk.Table = c.rows(MaxFiles)
	s.Walk.Skipped = c.keys(MaxSkipped)
	s.Walk.Aside = c.rows(MaxFiles - len(s.Walk.Table))
	walked := len(s.Walk.Table) + len(s.Walk.Skipped) + len(s.Walk.Aside)
	s.Named = c.rows(maxStatTargets)
	s.Dirs = c.keys(maxStatTargets)
	if !c.ok || len(c.b) != 0 || !s.WalkOK && walked > 0 || !disjoint(s.Walk.Table, s.Walk.Aside) {
		return PreState{}, false
	}
	return s, true
}

// sections reads the counted sections of an encoded state from the head of
// b; once one does not read, ok is false and every later one is empty.
type sections struct {
	b  []byte
	ok bool
}

// take is the next section's body and its count, of entries size bytes each
// and at most limit of them.
func (c *sections) take(size, limit int) (body []byte, n int) {
	if !c.ok || len(c.b) < 4 {
		c.ok = false
		return nil, 0
	}
	count := binary.BigEndian.Uint32(c.b)
	if int64(count) > int64(limit) || len(c.b)-4 < int(count)*size {
		c.ok = false
		return nil, 0
	}
	n = int(count)
	body, c.b = c.b[4:4+n*size], c.b[4+n*size:]
	return body, n
}

func (c *sections) rows(limit int) Table {
	body, n := c.take(rowLen, limit)
	if n == 0 {
		return nil
	}
	t, ok := decodeRows(body, n)
	c.ok = c.ok && ok
	return t
}

func (c *sections) keys(limit int) []Key {
	body, n := c.take(keyLen, limit)
	if n == 0 {
		return nil
	}
	keys := make([]Key, n)
	for i := range keys {
		copy(keys[i][:], body[i*keyLen:])
		if i > 0 && bytes.Compare(keys[i-1][:], keys[i][:]) >= 0 {
			c.ok = false
		}
	}
	return keys
}

// StatDirs are the keys of the folders rels names under root, in key order,
// each once: StatTargets' bound and rules, for a folder and not a file.
func StatDirs(root string, key []byte, rels []string) []Key {
	var dirs []Key
	for _, rel := range rels[:min(len(rels), maxStatTargets)] {
		at := filepath.FromSlash(rel)
		if root == "" || !filepath.IsLocal(at) {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, at)); err == nil && fi.IsDir() {
			dirs = append(dirs, PathKey(key, filepath.ToSlash(filepath.Clean(at))))
		}
	}
	slices.SortFunc(dirs, func(a, b Key) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(dirs)
}

// Holds reports whether t, in key order, has a row of the key k.
func (t Table) Holds(k Key) bool { return holds(t, k) }

// Gone are the files of rels, under root, that t holds and that are not on
// disk now.
func (t Table) Gone(root string, key []byte, rels []string) []string {
	if len(t) == 0 {
		return nil
	}
	var gone []string
	for _, rel := range rels {
		if !t.Holds(PathKey(key, rel)) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, rel)
		}
	}
	return gone
}

// SameState reports whether after, a walk that asked what git ignores, has
// the deciding files s's walk had. Where s's walk asked too the two decide by
// the same rows, and they and the skipped folders are compared: StateDigest's
// answer, from the rows it digests, so an ignored file the call removed is no
// change. Where it did not, the rows after set aside are left out
// (DecidingRowsEqual).
func (s PreState) SameState(after Walked) bool {
	if s.AsideAsked {
		return Equal(s.Walk.Table, after.Table) && slices.Equal(s.Walk.Skipped, after.Skipped)
	}
	return DecidingRowsEqual(s.Walk.Table, after)
}

// Diff is DiffPreRows of s's walk and now, a walk that set nothing aside.
// The files s's walk set aside are left out of now, so none reads as created
// for being ignored; one that is gone was in no deciding row, so it is not
// counted. Where the walks skipped other folders only a file read at both is
// named.
func (s PreState) Diff(now Walked) (created, modified []string, gone int) {
	if len(s.Walk.Aside) > 0 {
		kept := Walked{Skipped: now.Skipped}
		for i, r := range now.Table {
			if !holds(s.Walk.Aside, r.Key) {
				kept.Table, kept.Rels = append(kept.Table, r), append(kept.Rels, now.Rels[i])
			}
		}
		now = kept
	}
	return DiffPreRows(s.Walk, now, !slices.Equal(s.Walk.Skipped, now.Skipped))
}
