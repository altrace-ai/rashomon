package digest

import "hash/maphash"

// idSet is a session's declared tool_use_ids, each with the number the fold
// gave it: a map[string]int32 in a third less memory, and exact. The id bytes
// sit end to end in fixed blocks rather than one allocation each, and the
// table holds a number per slot, the id behind it read back from the blocks
// to compare: no id is ever told apart from another by its hash alone.
//
// It is the one part of the fold that grows with the session rather than the
// turn (foldMaxIDs), which is why it is not a map: measured at 20,000 ids of
// 30 bytes, a map[string]int32 holds 1,444 KB live.
type idSet struct {
	seed   maphash.Seed
	blocks [][]byte // at most idBlock bytes each; an id never spans two
	pos    []uint32 // per number: block<<16 | offset of its id's bytes
	lens   []uint16 // per number: its id's length
	table  []int32  // open addressing, linear probing: number+1, 0 empty
}

// idBlock is the size of one block of id bytes, and one more than the longest
// id the set holds (maxIDLen).
const idBlock = 1 << 16

// maxIDLen is the longest tool_use_id the set holds. Claude Code's are 30
// bytes; one longer than this is no id a writer here made.
const maxIDLen = idBlock - 1

func newIDSet() *idSet {
	return &idSet{seed: maphash.MakeSeed(), table: make([]int32, 64)}
}

// bytes are the bytes of the id numbered n, the set's own: read, never kept
// or changed.
func (s *idSet) bytes(n int32) []byte {
	p := s.pos[n]
	off := p & (idBlock - 1)
	return s.blocks[p>>16][off : off+uint32(s.lens[n])]
}

// slot is the table slot id is in, or the empty one it would go in.
func (s *idSet) slot(id string) int {
	mask := len(s.table) - 1
	for i := int(maphash.String(s.seed, id)) & mask; ; i = (i + 1) & mask {
		if v := s.table[i]; v == 0 || string(s.bytes(v-1)) == id {
			return i
		}
	}
}

// len is how many ids the set holds, and the number put gives next.
func (s *idSet) len() int { return len(s.pos) }

// get is id's number.
func (s *idSet) get(id string) (int32, bool) {
	v := s.table[s.slot(id)]
	return v - 1, v != 0
}

// put numbers id, one the set does not hold, with the next number. ok is
// false for an id over maxIDLen.
func (s *idSet) put(id string) (ok bool) {
	if len(id) > maxIDLen {
		return false
	}
	i := s.slot(id)
	last := len(s.blocks) - 1
	if last < 0 || len(s.blocks[last])+len(id) > idBlock-1 {
		// Grown by append, so a session of a few calls holds a few hundred
		// bytes here, not a block.
		s.blocks = append(s.blocks, nil)
		last++
	}
	s.pos = append(s.pos, uint32(last)<<16|uint32(len(s.blocks[last])))
	s.lens = append(s.lens, uint16(len(id)))
	s.blocks[last] = append(s.blocks[last], id...)
	s.table[i] = int32(len(s.pos))
	if len(s.pos)*4 > len(s.table)*3 {
		s.grow()
	}
	return true
}

// grow doubles the table and places every number in it again.
func (s *idSet) grow() {
	old := s.table
	s.table = make([]int32, 2*len(old))
	mask := len(s.table) - 1
	for _, v := range old {
		if v == 0 {
			continue
		}
		i := int(maphash.Bytes(s.seed, s.bytes(v-1))) & mask
		for s.table[i] != 0 {
			i = (i + 1) & mask
		}
		s.table[i] = v
	}
}
