package treestate

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The keyed digests a hook takes of one string each: the values FileName,
// RootKey and keyed give, without the two HMAC states domainMAC builds to
// digest many. A call takes a few of them on its hot path, and the states
// were most of what they cost (the hook's allocation budgets,
// test/perf/budgets.json).

// PreFileName is FileName of RolePre: the name a call's before-call file has.
func PreFileName(key []byte, toolUseID string) string {
	k := keyedOnce(key, nameDomain, RolePre+"\x00"+toolUseID)
	var b [len(store.FileTreeStatePrefix) + 16]byte
	return string(hex.AppendEncode(append(b[:0], store.FileTreeStatePrefix...), k[:8]))
}

// PreRootKey is RootKey, for the one root of a before-call file.
func PreRootKey(key []byte, root string) Key { return keyedOnce(key, rootDomain, root) }

// PathKey is the key a walk gives the file at rel, a clean slashed path.
func PathKey(key []byte, rel string) Key { return keyedOnce(key, pathDomain, rel) }

// keyedOnce is keyed of s under domainMAC(key, domain).
func keyedOnce(key []byte, domain, s string) Key {
	derived := hmacOnce(key, domain)
	sum := hmacOnce(derived[:], s)
	return Key(sum[:keyLen])
}

// hmacOnce is the HMAC-SHA256 of msg under key (RFC 2104), its two hashes
// each taken of one buffer: on the stack for a msg of up to 448 bytes.
// crypto/hmac gives the same bytes (TestOnce_IsTheKeyedDigest).
func hmacOnce(key []byte, msg string) [sha256.Size]byte {
	var pad [sha256.BlockSize]byte
	if len(key) > len(pad) {
		short := sha256.Sum256(key)
		copy(pad[:], short[:])
	} else {
		copy(pad[:], key)
	}
	const inner, outer = 0x36, 0x5c
	for i := range pad {
		pad[i] ^= inner
	}
	var buf [sha256.BlockSize + 448]byte
	sum := sha256.Sum256(append(append(buf[:0], pad[:]...), msg...))
	for i := range pad {
		pad[i] ^= inner ^ outer
	}
	return sha256.Sum256(append(append(buf[:0], pad[:]...), sum[:]...))
}
