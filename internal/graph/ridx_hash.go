package graph

import (
	"encoding/binary"
	"math/bits"
)

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func hashStr64(s string, seed uint64) uint64 {
	h := uint64(14695981039346656037) ^ mix64(seed)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return mix64(h)
}

func xor8Pos(h uint64, blockLen uint32) (p0, p1, p2 uint32, fp uint8) {
	r0 := uint32(h)
	r1 := uint32(bits.RotateLeft64(h, 21))
	r2 := uint32(bits.RotateLeft64(h, 42))
	p0 = uint32((uint64(r0) * uint64(blockLen)) >> 32)
	p1 = blockLen + uint32((uint64(r1)*uint64(blockLen))>>32)
	p2 = 2*blockLen + uint32((uint64(r2)*uint64(blockLen))>>32)
	fp = uint8(h ^ (h >> 32))
	return
}

// buildXor8 constructs an 8-bit Xor filter over keys.
func buildXor8(keys []string) (seed uint64, blockLen uint32, fps []byte) {
	n := len(keys)
	if n == 0 {
		return 0, 0, nil
	}
	blockLen = uint32((n*123 + 299) / 300)
	if blockLen < 32 {
		blockLen = 32
	}
	for attempt := 0; attempt < 8; attempt++ {
		arrLen := int(blockLen) * 3
		for s := uint64(1); s <= 64; s++ {
			candSeed := uint64(attempt)*64 + s
			if b, ok := tryXor8(keys, candSeed, blockLen, arrLen); ok {
				return candSeed, blockLen, b
			}
		}
		blockLen = blockLen + blockLen/4 + 8
	}
	return 0, 0, nil
}

func tryXor8(keys []string, seed uint64, blockLen uint32, arrLen int) ([]byte, bool) {
	counts := make([]uint32, arrLen)
	masks := make([]uint32, arrLen)
	for i, k := range keys {
		h := hashStr64(k, seed)
		p0, p1, p2, _ := xor8Pos(h, blockLen)
		idx := uint32(i)
		counts[p0]++
		masks[p0] ^= idx
		counts[p1]++
		masks[p1] ^= idx
		counts[p2]++
		masks[p2] ^= idx
	}
	queue := make([]uint32, 0, len(keys))
	for slot := 0; slot < arrLen; slot++ {
		if counts[slot] == 1 {
			queue = append(queue, uint32(slot))
		}
	}
	type peel struct {
		keyIdx uint32
		slot   uint32
	}
	stack := make([]peel, 0, len(keys))
	for head := 0; head < len(queue); head++ {
		slot := queue[head]
		if counts[slot] != 1 {
			continue
		}
		keyIdx := masks[slot]
		stack = append(stack, peel{keyIdx: keyIdx, slot: slot})
		h := hashStr64(keys[keyIdx], seed)
		p0, p1, p2, _ := xor8Pos(h, blockLen)
		for _, p := range [3]uint32{p0, p1, p2} {
			counts[p]--
			masks[p] ^= keyIdx
			if counts[p] == 1 {
				queue = append(queue, p)
			}
		}
	}
	if len(stack) != len(keys) {
		return nil, false
	}
	fps := make([]byte, arrLen)
	for i := len(stack) - 1; i >= 0; i-- {
		it := stack[i]
		h := hashStr64(keys[it.keyIdx], seed)
		p0, p1, p2, fp := xor8Pos(h, blockLen)
		fps[it.slot] = fp ^ fps[p0] ^ fps[p1] ^ fps[p2]
	}
	return fps, true
}

func xor8Contains(seed uint64, blockLen uint32, fps []byte, key string) bool {
	if blockLen == 0 || uint64(len(fps)) != uint64(blockLen)*3 {
		return false
	}
	h := hashStr64(key, seed)
	p0, p1, p2, fp := xor8Pos(h, blockLen)
	return (fps[p0] ^ fps[p1] ^ fps[p2]) == fp
}

func chdHashes(key string, seed uint64) (h0, h1, h2 uint64) {
	h0 = hashStr64(key, seed)
	h1 = mix64(h0 ^ 0x9e3779b97f4a7c15)
	h2 = mix64(h1^0xbf58476d1ce4e5b9) | 1
	return
}

const chdMixFlag = uint32(1 << 31)

// buildCHD builds a Compress-Hash-Displace minimal perfect hash over keys
// (assumed distinct). slots[pos] holds the key's ordinal 0..len(keys)-1.
func buildCHD(keys []string) (seed uint64, numBuckets uint32, disp, slots []uint32) {
	n := uint32(len(keys))
	if n == 0 {
		return 0, 0, nil, nil
	}
	numBuckets = (n + 2) / 3
	if numBuckets == 0 {
		numBuckets = 1
	}
	maxDisp := max(n*4, 4096)
	for s := uint64(1); s <= 256; s++ {
		if d, sl, ok := tryCHD(keys, s, numBuckets, n, maxDisp); ok {
			return s, numBuckets, d, sl
		}
	}
	return 0, 0, nil, nil
}

func chdPos(h1 uint64, d, n uint32) uint32 {
	if d&chdMixFlag != 0 {
		return uint32(mix64(h1^uint64(d)) % uint64(n))
	}
	return uint32((h1%uint64(n) + uint64(d)) % uint64(n))
}

func tryCHD(keys []string, seed uint64, numBuckets, n, maxDisp uint32) ([]uint32, []uint32, bool) {
	buckets := make([][]uint32, numBuckets)
	h1s := make([]uint64, n)
	for i, k := range keys {
		h0, h1, _ := chdHashes(k, seed)
		b := uint32(h0 % uint64(numBuckets))
		buckets[b] = append(buckets[b], uint32(i))
		h1s[i] = h1
	}
	maxLen := 0
	for _, bk := range buckets {
		if len(bk) > maxLen {
			maxLen = len(bk)
		}
	}
	if maxLen > 64 {
		return nil, nil, false
	}
	byLen := make([][]uint32, maxLen+1)
	for b := uint32(0); b < numBuckets; b++ {
		byLen[len(buckets[b])] = append(byLen[len(buckets[b])], b)
	}
	disp := make([]uint32, numBuckets)
	slots := make([]uint32, n)
	occupied := make([]bool, n)
	cand := make([]uint32, maxLen)
	for sz := maxLen; sz > 1; sz-- {
		for _, b := range byLen[sz] {
			bk := buckets[b]
			placed := false
			for t := uint32(0); t <= maxDisp; t++ {
				d := chdMixFlag | t
				ok := true
				for i, keyIdx := range bk {
					pos := chdPos(h1s[keyIdx], d, n)
					if occupied[pos] {
						ok = false
						break
					}
					for j := 0; j < i; j++ {
						if cand[j] == pos {
							ok = false
							break
						}
					}
					if !ok {
						break
					}
					cand[i] = pos
				}
				if ok {
					disp[b] = d
					for i, keyIdx := range bk {
						pos := cand[i]
						occupied[pos] = true
						slots[pos] = keyIdx
					}
					placed = true
					break
				}
			}
			if !placed {
				return nil, nil, false
			}
		}
	}
	if len(byLen) > 1 && len(byLen[1]) > 0 {
		free := make([]uint32, 0, len(byLen[1]))
		for pos := uint32(0); pos < n; pos++ {
			if !occupied[pos] {
				free = append(free, pos)
			}
		}
		for i, b := range byLen[1] {
			keyIdx := buckets[b][0]
			f := free[i]
			disp[b] = uint32((uint64(f) + uint64(n) - (h1s[keyIdx] % uint64(n))) % uint64(n))
			slots[f] = keyIdx
		}
	}
	return disp, slots, true
}

func chdLookup(seed uint64, numBuckets, n uint32, dispBytes, slotsBytes []byte, key string) (uint32, bool) {
	if n == 0 || numBuckets == 0 {
		return 0, false
	}
	if uint64(len(dispBytes)) < uint64(numBuckets)*4 || uint64(len(slotsBytes)) < uint64(n)*4 {
		return 0, false
	}
	h0, h1, _ := chdHashes(key, seed)
	b := uint32(h0 % uint64(numBuckets))
	d := binary.LittleEndian.Uint32(dispBytes[uint64(b)*4 : uint64(b)*4+4])
	pos := chdPos(h1, d, n)
	ord := binary.LittleEndian.Uint32(slotsBytes[uint64(pos)*4 : uint64(pos)*4+4])
	if ord >= n {
		return 0, false
	}
	return ord, true
}
