package wiregraph

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The bounds on one Objects. What it reads came with a clone, so each size a
// file states is held to one of these before a byte is made room for.
const (
	maxObject  = 8 << 20   // one object, inflated
	maxRead    = 512 << 20 // every object one Objects reads, together
	maxChain   = 512       // the deltas under one object
	maxCommits = 20_000    // the commits one merge base is looked for among
	maxPacks   = 512
	maxRefFile = 64 << 20 // packed-refs
	maxHead    = 4 << 10
	idBytes    = 20
)

// ErrObjects is what every refusal of this file matches: an object, a pack or
// a ref that is not there, is over a bound, or is in a form git has and this
// reader does not (SHA-256 names, reftable).
var ErrObjects = errors.New("wiregraph: git object not read")

type objectID [idBytes]byte

// Objects reads what a repository has committed, with no git run (H-17):
// loose objects and packs, through regfile. It is not for concurrent use.
type Objects struct {
	dirs   []string
	packs  []*pack
	listed bool
	left   int
	// What was read of a commit and of a tree, which merge bases and listings
	// ask for again.
	commits map[objectID]commit
	trees   map[objectID][]treeEntry
}

// OpenObjects reads the repository whose common git directory is common. It
// opens nothing until it is asked for an object. Close it after.
func OpenObjects(common string) *Objects {
	dir := filepath.Join(common, "objects")
	o := &Objects{dirs: []string{dir}, left: maxRead,
		commits: map[objectID]commit{}, trees: map[objectID][]treeEntry{}}
	// The one file git names other object directories in. A relative one is
	// from the objects directory; a network path is never opened.
	b, _ := regfile.ReadCapped(filepath.Join(dir, "info", "alternates"), maxHead)
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || strings.HasPrefix(line, "//") || strings.HasPrefix(line, `\\`) {
			continue
		}
		if !filepath.IsAbs(line) {
			line = filepath.Join(dir, line)
		}
		o.dirs = append(o.dirs, line)
	}
	return o
}

// Close closes the packs that were opened.
func (o *Objects) Close() {
	for _, p := range o.packs {
		p.close()
	}
	o.packs = nil
}

// LastCommit reads files as the commit a work tree is on has them, reading at
// most maxScan bytes of history in all: it is asked inside a hook. It opens
// nothing before the first read; close closes what it opened.
func LastCommit(gitDir, common string) (read func(rel string) ([]byte, bool), close func()) {
	var o *Objects
	commit := ""
	read = func(rel string) ([]byte, bool) {
		if o == nil {
			o = OpenObjects(common)
			o.left = maxScan
			_, commit = Head(gitDir, common)
		}
		b, ok, err := o.File(commit, rel)
		return b, ok && err == nil
	}
	return read, func() {
		if o != nil {
			o.Close()
		}
	}
}

// Head is the branch a work tree is on, "" for a detached one, and its commit,
// "" for one with none: gitDir is its own git directory, common the one that
// holds the refs.
func Head(gitDir, common string) (branch, commit string) {
	b, err := regfile.ReadCapped(filepath.Join(gitDir, "HEAD"), maxHead)
	if err != nil {
		return "", ""
	}
	h := strings.TrimSpace(string(b))
	ref, ok := strings.CutPrefix(h, "ref: ")
	if !ok {
		return "", commitName(h)
	}
	if !fs.ValidPath(ref) || !filepath.IsLocal(filepath.FromSlash(ref)) {
		return "", ""
	}
	branch = strings.TrimPrefix(ref, "refs/heads/")
	if b, err := regfile.ReadCapped(filepath.Join(common, filepath.FromSlash(ref)), maxHead); err == nil {
		return branch, commitName(strings.TrimSpace(string(b)))
	}
	b, _ = regfile.ReadCapped(filepath.Join(common, "packed-refs"), maxRefFile)
	for line := range strings.Lines(string(b)) {
		if id, name, ok := strings.Cut(strings.TrimSpace(line), " "); ok && name == ref {
			return branch, commitName(id)
		}
	}
	return branch, ""
}

func commitName(s string) string {
	if _, ok := parseID(s); !ok {
		return ""
	}
	return s
}

func parseID(s string) (objectID, bool) {
	var id objectID
	if len(s) != 2*idBytes {
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(s))
	return id, err == nil
}

// object is the object id and its type.
func (o *Objects) object(id objectID, chain int) (string, []byte, error) {
	name := hex.EncodeToString(id[:])
	for _, dir := range o.dirs {
		f, err := regfile.Open(filepath.Join(dir, name[:2], name[2:]))
		if err != nil {
			continue
		}
		b, err := inflate(bufio.NewReader(f), maxObject+64)
		f.Close() //nolint:errcheck // read-only
		if err != nil {
			return "", nil, err
		}
		head, body, ok := bytes.Cut(b, []byte{0})
		typ, size, _ := strings.Cut(string(head), " ")
		if !ok || size != strconv.Itoa(len(body)) {
			return "", nil, ErrObjects
		}
		return typ, body, o.spend(len(body))
	}
	o.list()
	for _, p := range o.packs {
		if off, ok := p.find(id); ok {
			return o.packed(p, off, chain)
		}
	}
	return "", nil, ErrObjects
}

func (o *Objects) spend(n int) error {
	if o.left -= n; o.left < 0 {
		return ErrObjects
	}
	return nil
}

// list names the packs, once. None is opened here.
func (o *Objects) list() {
	if o.listed {
		return
	}
	o.listed = true
	for _, dir := range o.dirs {
		at := filepath.Join(dir, "pack")
		for _, e := range entries(at) {
			if base, ok := strings.CutSuffix(e.Name(), ".idx"); ok && len(o.packs) < maxPacks {
				o.packs = append(o.packs, &pack{path: filepath.Join(at, base)})
			}
		}
	}
}

// entries is what the directory at path holds, by name; nil where it cannot
// be read.
func entries(path string) []os.DirEntry {
	d, err := regfile.OpenDir(path)
	if err != nil {
		return nil
	}
	defer d.Close() //nolint:errcheck // a listing holds no write
	es, _ := d.ReadDir(maxEntries)
	slices.SortFunc(es, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return es
}

// pack is one pack and its index, each opened on the first look and read a
// few bytes at a time, so a pack of gigabytes costs what is asked of it.
type pack struct {
	path     string
	idx, dat *os.File
	fan      [256]uint32
	bad      bool
}

func (p *pack) close() {
	for _, f := range []*os.File{p.idx, p.dat} {
		if f != nil {
			f.Close() //nolint:errcheck // read-only
		}
	}
}

// opened reads the index's header: version 2, the only one git has written
// since 2008.
func (p *pack) opened() bool {
	if p.idx != nil || p.bad {
		return !p.bad
	}
	p.bad = true
	var err error
	if p.idx, err = regfile.Open(p.path + ".idx"); err != nil {
		p.idx = nil
		return false
	}
	if p.dat, err = regfile.Open(p.path + ".pack"); err != nil {
		p.dat = nil
		return false
	}
	var head [8 + 1024]byte
	if _, err := p.idx.ReadAt(head[:], 0); err != nil || string(head[:8]) != "\xfftOc\x00\x00\x00\x02" {
		return false
	}
	for i := range p.fan {
		p.fan[i] = binary.BigEndian.Uint32(head[8+4*i:])
		if i > 0 && p.fan[i] < p.fan[i-1] {
			return false
		}
	}
	p.bad = false
	return true
}

// find is where in the pack the object id starts.
func (p *pack) find(id objectID) (int64, bool) {
	if !p.opened() {
		return 0, false
	}
	const names = 8 + 1024
	total := int64(p.fan[255])
	lo, hi := int64(0), int64(p.fan[id[0]])
	if id[0] > 0 {
		lo = int64(p.fan[id[0]-1])
	}
	for lo < hi {
		mid := (lo + hi) / 2
		var at objectID
		if _, err := p.idx.ReadAt(at[:], names+mid*idBytes); err != nil {
			return 0, false
		}
		switch c := bytes.Compare(at[:], id[:]); {
		case c < 0:
			lo = mid + 1
		case c > 0:
			hi = mid
		default:
			return p.offset(names+total*(idBytes+4), total, mid)
		}
	}
	return 0, false
}

// offset reads the nth entry of the offset table at base, and of the table of
// long ones after it where the entry says so.
func (p *pack) offset(base, total, n int64) (int64, bool) {
	var b [8]byte
	if _, err := p.idx.ReadAt(b[:4], base+4*n); err != nil {
		return 0, false
	}
	v := binary.BigEndian.Uint32(b[:4])
	if v>>31 == 0 {
		return int64(v), true
	}
	if _, err := p.idx.ReadAt(b[:], base+4*total+8*int64(v&0x7fffffff)); err != nil {
		return 0, false
	}
	at := int64(binary.BigEndian.Uint64(b[:]))
	return at, at > 0
}

// packed reads the object at off, and what it is a delta of first.
func (o *Objects) packed(p *pack, off int64, chain int) (string, []byte, error) {
	if chain > maxChain || off <= 0 {
		return "", nil, ErrObjects
	}
	r := bufio.NewReader(io.NewSectionReader(p.dat, off, 1<<62))
	c, err := r.ReadByte()
	if err != nil {
		return "", nil, ErrObjects
	}
	kind := c >> 4 & 7
	for c&0x80 != 0 { // the size, which inflate finds for itself
		if c, err = r.ReadByte(); err != nil {
			return "", nil, ErrObjects
		}
	}
	var typ string
	var base []byte
	switch kind {
	case 1, 2, 3, 4:
		typ = [...]string{"commit", "tree", "blob", "tag"}[kind-1]
	case 6:
		back, ok := ofsDelta(r)
		if !ok || back <= 0 || back >= off {
			return "", nil, ErrObjects
		}
		typ, base, err = o.packed(p, off-back, chain+1)
	case 7:
		var id objectID
		if _, err := io.ReadFull(r, id[:]); err != nil {
			return "", nil, ErrObjects
		}
		typ, base, err = o.object(id, chain+1)
	default:
		return "", nil, ErrObjects
	}
	if err != nil {
		return "", nil, err
	}
	b, err := inflate(r, maxObject)
	if err == nil && kind > 4 {
		b, err = patched(base, b)
	}
	if err != nil {
		return "", nil, err
	}
	return typ, b, o.spend(len(b))
}

// ofsDelta reads how far back a delta's base starts.
func ofsDelta(r io.ByteReader) (int64, bool) {
	var v int64
	for i := range 9 {
		c, err := r.ReadByte()
		if err != nil {
			return 0, false
		}
		if i > 0 {
			v++
		}
		v = v<<7 | int64(c&0x7f)
		if c&0x80 == 0 {
			return v, true
		}
	}
	return 0, false
}

// patched is base with the delta d applied.
func patched(base, d []byte) ([]byte, error) {
	size := func() (int, bool) {
		v, n := binary.Uvarint(d)
		if n <= 0 || v > maxObject {
			return 0, false
		}
		d = d[n:]
		return int(v), true
	}
	from, ok1 := size()
	to, ok2 := size()
	if !ok1 || !ok2 || from != len(base) {
		return nil, ErrObjects
	}
	out := make([]byte, 0, min(to, 64<<10))
	for len(d) > 0 {
		op := d[0]
		d = d[1:]
		if op&0x80 == 0 {
			if n := int(op); n == 0 || n > len(d) || len(out)+n > to {
				return nil, ErrObjects
			}
			out, d = append(out, d[:op]...), d[op:]
			continue
		}
		var v [7]int
		for i := range v {
			if op>>i&1 == 0 {
				continue
			}
			if len(d) == 0 {
				return nil, ErrObjects
			}
			v[i], d = int(d[0]), d[1:]
		}
		at, n := v[0]|v[1]<<8|v[2]<<16|v[3]<<24, v[4]|v[5]<<8|v[6]<<16
		if n == 0 {
			n = 1 << 16
		}
		if at > len(base) || n > len(base)-at || len(out)+n > to {
			return nil, ErrObjects
		}
		out = append(out, base[at:at+n]...)
	}
	if len(out) != to {
		return nil, ErrObjects
	}
	return out, nil
}
