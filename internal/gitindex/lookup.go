package gitindex

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// fewRels is the most paths a query compares with each entry one by one;
// over it the entries are looked up in a map of the paths.
const fewRels = 32

// HoldsPaths is HoldsPathsBy with no deadline.
func HoldsPaths(data []byte, rels []string) ([]bool, error) {
	return HoldsPathsBy(data, rels, nil)
}

// HoldsPathsBy answers Index.Holds of each of rels over the index ParseBy
// would read from data, one value per path, and refuses what ParseBy refuses
// with the same *Refusal. It keeps no name of the index: the whole file is
// checked as ParseBy checks it, and each entry's name is compared where it
// lies, so what it allocates grows with rels and never with the entries.
func HoldsPathsBy(data []byte, rels []string, stop func() bool) ([]bool, error) {
	h, err := readHeader(data, stop)
	if err != nil {
		return nil, err
	}
	q := newQuery(rels)
	off, err := scanEntries(data, h, q, stop)
	if err != nil {
		return nil, err
	}
	if err := checkExtensions(data, off, h.end); err != nil {
		return nil, err
	}
	return q.answer(), nil
}

// ContainsSortedPaths is the paths of sortedRels the index file at indexPath
// holds (Index.Holds), each mapped to true. The file is read whole up to
// MaxSize and through no link; a missing one is the read's own error.
func ContainsSortedPaths(indexPath string, sortedRels []string) (map[string]bool, error) {
	data, err := regfile.ReadNoLink(indexPath, MaxSize)
	if err != nil {
		return nil, err
	}
	held, err := HoldsPaths(data, sortedRels)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool)
	for i, rel := range sortedRels {
		if held[i] {
			out[rel] = true
		}
	}
	return out, nil
}

// header is what an index's first 12 bytes and its checksum say: end is where
// the checksum, of rawsz bytes, starts.
type header struct {
	version    int
	count      uint32
	rawsz, end int
}

// readHeader is ParseBy's checks before the first entry, in its order.
func readHeader(data []byte, stop func() bool) (header, error) {
	if len(data) > MaxSize {
		return header{}, &Refusal{Reason: fmt.Sprintf("file over %d bytes", MaxSize)}
	}
	if len(data) < 12+sha1.Size {
		return header{}, &Refusal{Reason: "shorter than a header and a checksum"}
	}
	if string(data[:4]) != "DIRC" {
		return header{}, &Refusal{Reason: "signature is not DIRC"}
	}
	version := binary.BigEndian.Uint32(data[4:8])
	if version < 2 || version > 4 {
		return header{}, &Refusal{Offset: 4, Reason: fmt.Sprintf("version %d", version)}
	}
	count := binary.BigEndian.Uint32(data[8:12])
	rawsz, _, stopped := checksum(data, stop)
	if stopped {
		return header{}, &Refusal{Offset: len(data), Reason: "stopped"}
	}
	if rawsz == 0 {
		return header{}, &Refusal{Offset: len(data), Reason: "checksum matches neither SHA-1 nor SHA-256"}
	}
	end := len(data) - rawsz
	if uint64(count)*uint64(40+rawsz+3) > uint64(end-12) {
		return header{}, &Refusal{Offset: 8, Reason: fmt.Sprintf("%d entries cannot fit", count)}
	}
	return header{version: int(version), count: count, rawsz: rawsz, end: end}, nil
}

// scanEntries shows q every entry and returns where the last one ends. A
// version 2 or 3 name is a slice of data (readEntry); a version 4 name is
// spelled into one of two buffers, the other holding the name before it.
func scanEntries(data []byte, h header, q *query, stop func() bool) (int, error) {
	var cur, prev []byte
	if h.version == 4 {
		cur, prev = make([]byte, maxPathV4), make([]byte, maxPathV4)
	}
	off, spelled, dir := 12, 0, 0
	var last entry
	for num := uint32(0); num < h.count; num++ {
		if stop != nil && num%stopEvery == 0 && stop() {
			return 0, &Refusal{Offset: off, Reason: "stopped"}
		}
		var ent entry
		var why string
		if h.version == 4 {
			ent, why = readEntryV4(data, off, h, last.name, cur)
			cur, prev = prev, cur
		} else if ent, dir = plainEntry(data, off, h, last.name, dir); ent.next == 0 {
			ent, why = readEntry(data, off, h.end, h.rawsz, h.version, nil)
			dir = 0
		}
		if spelled += len(ent.name); why == "" && h.version == 4 && spelled > maxPathsV4 {
			why = fmt.Sprintf("names over %d bytes together", maxPathsV4)
		}
		if why == "" && num > 0 {
			why = orderFault(last, ent)
		}
		if why != "" {
			return 0, &Refusal{Offset: off, Reason: why}
		}
		q.see(ent.name, ent.mode == modeGitlink)
		last, off = ent, ent.next
	}
	return off, nil
}

// plainEntry is readEntry of a version 2 or 3 entry with nothing unusual in
// it, for less: its name is taken by its length field, and of a name in the
// folder last is in, only the rest is checked. last[:dir] is a folder of last
// with its slash, already found clean; the new one is returned. Whatever it
// does not take gives an entry whose next is 0, for readEntry to read or
// refuse, so it says no reason of its own.
func plainEntry(data []byte, off int, h header, last []byte, dir int) (entry, int) {
	nameAt := off + 40 + h.rawsz + 2
	if nameAt > h.end {
		return entry{}, 0
	}
	mode := binary.BigEndian.Uint32(data[off+24:])
	flags := binary.BigEndian.Uint16(data[nameAt-2:])
	n := int(flags & 0x0FFF)
	next := off + (nameAt-off+n+8)&^7
	if mode != 0o100644 && mode != 0o100755 || flags&0x4000 != 0 || n == 0x0FFF || next > h.end {
		return entry{}, 0
	}
	// The padding is the last 1 to 8 bytes before next.
	name, pad := data[nameAt:nameAt+n], next-nameAt-n
	if binary.BigEndian.Uint64(data[next-8:])<<(64-8*pad) != 0 {
		return entry{}, 0
	}
	if n < dir || !bytes.Equal(name[:dir], last[:dir]) {
		dir = 0
	}
	if dir = plainRest(name, dir); dir < 0 {
		return entry{}, 0
	}
	return entry{name: name, stage: int(flags>>12) & 3, mode: mode, next: next}, dir
}

// plainRest is where name's last segment starts, given that a segment starts
// at from; -1 where one from there on is empty or opens with '.', or a byte
// is NUL. Every segment cleanName bars is empty or opens with '.'.
func plainRest(name []byte, from int) int {
	starts := true
	for i := from; i < len(name); i++ {
		ch := name[i]
		if ch == 0 || starts && (ch == '/' || ch == '.') {
			return -1
		}
		if starts = ch == '/'; starts {
			from = i + 1
		}
	}
	if starts {
		return -1
	}
	return from
}

// orderFault says why ent may not follow last, "" where it may: ParseBy's
// order of names, then stages, and its bar on a name both merged and not.
func orderFault(last, ent entry) string {
	order := bytes.Compare(ent.name, last.name)
	switch {
	case order < 0 || order == 0 && ent.stage <= last.stage:
		return "entries not in ascending order"
	case order == 0 && last.stage == 0:
		return "a merged name with stages"
	}
	return ""
}

// readEntryV4 is readEntry of a version 4 entry with its name spelled into
// buf, of maxPathV4 bytes, which must not hold prev. A change to one is a
// change to both (TestHoldsPathsRefusesAsParse).
func readEntryV4(data []byte, off int, h header, prev, buf []byte) (entry, string) {
	flagsAt := off + 40 + h.rawsz
	if flagsAt+2 > h.end {
		return entry{}, "entry cut short"
	}
	mode := binary.BigEndian.Uint32(data[off+24 : off+28])
	switch mode {
	case 0o100644, 0o100755, 0o120000, modeGitlink:
	default:
		return entry{}, fmt.Sprintf("mode %o", mode)
	}
	flags := binary.BigEndian.Uint16(data[flagsAt : flagsAt+2])
	nameAt := flagsAt + 2
	if flags&0x4000 != 0 {
		if nameAt+2 > h.end {
			return entry{}, "entry cut short"
		}
		ext := binary.BigEndian.Uint16(data[nameAt : nameAt+2])
		if ext&0x4000 != 0 {
			return entry{}, "skip-worktree entry (sparse checkout)"
		}
		if ext&^0x2000 != 0 {
			return entry{}, "unknown extended flag bits"
		}
		nameAt += 2
	}
	name, next, why := spellV4(data, nameAt, h.end, prev, buf)
	if why != "" {
		return entry{}, why
	}
	lenField := int(flags & 0x0FFF)
	if (lenField < 0xFFF && len(name) != lenField) || (lenField == 0xFFF && len(name) < 0xFFF) {
		return entry{}, "name length disagrees with the flags"
	}
	if !cleanName(name) {
		return entry{}, "name is not a clean relative path"
	}
	return entry{name: name, stage: int(flags>>12) & 3, mode: mode, next: next}, ""
}

// spellV4 is the name at nameAt, what it keeps of prev and its own suffix,
// written into buf, and where the next entry starts.
func spellV4(data []byte, nameAt, end int, prev, buf []byte) (name []byte, next int, why string) {
	strip, after, ok := varint(data, nameAt, end)
	if !ok {
		return nil, 0, "bad prefix length"
	}
	if strip > uint64(len(prev)) {
		return nil, 0, "prefix length longer than the previous name"
	}
	nul := bytes.IndexByte(data[after:end], 0)
	if nul < 0 {
		return nil, 0, "name not terminated"
	}
	keep := len(prev) - int(strip)
	if keep+nul > maxPathV4 {
		return nil, 0, fmt.Sprintf("name over %d bytes", maxPathV4)
	}
	copy(buf, prev[:keep])
	copy(buf[keep:], data[after:after+nul])
	return buf[:keep+nul], after + nul + 1, ""
}

// checkExtensions is ParseBy's reading of what follows the entries: optional
// extensions alone, each whole.
func checkExtensions(data []byte, off, end int) error {
	for off < end {
		if off+8 > end {
			return &Refusal{Offset: off, Reason: "bytes after the entries that are not an extension"}
		}
		sig := data[off : off+4]
		size := uint64(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if size > uint64(end-off-8) {
			return &Refusal{Offset: off, Reason: fmt.Sprintf("extension %q cut short", sig)}
		}
		if sig[0] < 'A' || sig[0] > 'Z' {
			return &Refusal{Offset: off, Reason: fmt.Sprintf("required extension %q", sig)}
		}
		off += 8 + int(size)
	}
	return nil
}

// query is the paths asked about and what the entries seen so far say of
// them. low is each path in ASCII lower case. A name equal to a path is equal
// to it folded too, so the folded comparison alone gives Index.Holds.
//
// filter has the bit of each path set (filterBit), so an entry whose bit is
// not set is no path's and is compared with none.
//
// Over fewRels paths, ids maps each folded path to the first path that folds
// to it (lead, by path), whose held value answers for them all; and once an
// entry is a gitlink, dirs numbers each folder above a path, folded, and
// linked says which of them a gitlink stands at.
type query struct {
	low     []string
	held    []bool
	filter  [1 << 10]uint64
	ids     map[string]int32
	lead    []int32
	dirs    map[string]int32
	linked  []bool
	scratch []byte
}

func newQuery(rels []string) *query {
	q := &query{low: make([]string, len(rels)), held: make([]bool, len(rels))}
	for i, rel := range rels {
		low := lowered(rel)
		q.low[i] = low
		bit := filterBit([]byte(low[max(0, len(low)-8):]), len(low))
		q.filter[bit>>6] |= 1 << (bit & 63)
	}
	if len(rels) <= fewRels {
		return q
	}
	q.ids = make(map[string]int32, len(rels))
	q.lead = make([]int32, len(rels))
	q.scratch = make([]byte, maxPathV4)
	for i, low := range q.low {
		first, ok := q.ids[low]
		if !ok {
			first = int32(i)
			q.ids[low] = first
		}
		q.lead[i] = first
	}
	return q
}

// filterBit is the filter's bit, of 1<<16, for a name of n bytes ending in
// tail, its last 8 bytes or all of a shorter one. Two names that fold alike
// have one bit: 0x20 is set in every byte of either.
func filterBit(tail []byte, n int) uint64 {
	var v uint64
	if len(tail) == 8 {
		v = binary.LittleEndian.Uint64(tail) | 0x2020202020202020
	} else {
		for _, ch := range tail {
			v = v<<8 | uint64(ch|0x20)
		}
	}
	const mix = 0x9E3779B97F4A7C15
	v = (v ^ uint64(n)) * mix
	return (v ^ v>>29) * mix >> 48
}

// see takes one entry's name, at most maxPathV4 bytes, and whether the entry
// is a gitlink. It allocates nothing but at the first gitlink (folders).
func (q *query) see(name []byte, link bool) {
	if !link {
		if bit := filterBit(name[max(0, len(name)-8):], len(name)); q.filter[bit>>6]>>(bit&63)&1 == 0 {
			return
		}
	}
	if q.ids == nil {
		q.seeFew(name, link)
		return
	}
	low := q.scratch[:len(name)]
	for i, ch := range name {
		low[i] = lowerByte(ch)
	}
	if i, ok := q.ids[string(low)]; ok {
		q.held[i] = true
	}
	if !link {
		return
	}
	if q.dirs == nil {
		q.folders()
	}
	if i, ok := q.dirs[string(low)]; ok {
		q.linked[i] = true
	}
}

// seeFew is see by comparison with each path.
func (q *query) seeFew(name []byte, link bool) {
	n := len(name)
	for i, low := range q.low {
		if q.held[i] || len(low) < n {
			continue
		}
		if len(low) == n || link && low[n] == '/' {
			q.held[i] = foldsTo(name, low[:n])
		}
	}
}

// folders numbers every folder above a path. A folder in already has the ones
// above it in too.
func (q *query) folders() {
	q.dirs = make(map[string]int32)
	for _, low := range q.low {
		for cut := strings.LastIndexByte(low, '/'); cut > 0; cut = strings.LastIndexByte(low[:cut], '/') {
			if _, ok := q.dirs[low[:cut]]; ok {
				break
			}
			q.dirs[low[:cut]] = int32(len(q.dirs))
		}
	}
	q.linked = make([]bool, len(q.dirs))
}

// answer is one value per path, once every entry was seen.
func (q *query) answer() []bool {
	for i := range q.lead {
		q.held[i] = q.held[q.lead[i]] || q.underLink(q.low[i])
	}
	return q.held
}

// underLink reports whether a gitlink stands at a folder above low.
func (q *query) underLink(low string) bool {
	if q.dirs == nil {
		return false
	}
	for cut := strings.LastIndexByte(low, '/'); cut > 0; cut = strings.LastIndexByte(low[:cut], '/') {
		if q.linked[q.dirs[low[:cut]]] {
			return true
		}
	}
	return false
}

// foldsTo reports whether name in ASCII lower case is low, of the same
// length. Neighbouring names share their folders, so the ends differ first.
func foldsTo(name []byte, low string) bool {
	for i := len(name) - 1; i >= 0; i-- {
		if lowerByte(name[i]) != low[i] {
			return false
		}
	}
	return true
}

func lowerByte(ch byte) byte {
	if 'A' <= ch && ch <= 'Z' {
		return ch + ('a' - 'A')
	}
	return ch
}

// lowered is lowerASCII, and text itself where it holds no upper case.
func lowered(text string) string {
	for i := 0; i < len(text); i++ {
		if lowerByte(text[i]) != text[i] {
			return lowerASCII(text)
		}
	}
	return text
}
