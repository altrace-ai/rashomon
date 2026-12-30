package vulnreach

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The bounds on what is read of one repository. Its files came with a clone,
// so every size one of them states is held to these before room is made.
const (
	maxGitObject  = 8 << 20 // one object, inflated
	maxGitRead    = 1 << 30 // every object one analysis reads, together
	maxGitChain   = 512     // the deltas under one object
	maxGitPacks   = 512
	maxGitListing = 1 << 16
	maxCommits    = 50000 // the commits an ancestor is looked for among
	gitIDBytes    = 20
	minGitPrefix  = 7
	packNamesAt   = 8 + 1024 // where a version 2 index's names start
)

type gitID [gitIDBytes]byte

// gitObjects reads loose objects and version 2 packs with no git run. An
// object that is absent, over a bound, or in a form this does not read is
// simply not read: a caller treats that as unknown, never as absent history.
type gitObjects struct {
	dirs   []string
	packs  []*gitPack
	listed bool
	left   int
	buf    *bufio.Reader
}

type gitPack struct {
	path     string
	idx, dat *os.File
	fan      [256]uint32
	bad      bool
}

// openGitObjects names the object directories of the repository whose common
// git directory is common: its own, and those its alternates file lists. A
// network path is never opened.
func openGitObjects(common string) *gitObjects {
	dir := filepath.Join(common, "objects")
	o := &gitObjects{dirs: []string{dir}, left: maxGitRead, buf: bufio.NewReader(nil)}
	b, _ := regfile.ReadCapped(filepath.Join(dir, "info", "alternates"), 64<<10)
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

func (o *gitObjects) close() {
	for _, p := range o.packs {
		for _, f := range [...]*os.File{p.idx, p.dat} {
			if f != nil {
				_ = f.Close()
			}
		}
	}
	o.packs = nil
}

func gitDirEntries(path string) []os.DirEntry {
	d, err := regfile.OpenDir(path)
	if err != nil {
		return nil
	}
	defer d.Close() //nolint:errcheck // a listing holds no write
	es, _ := d.ReadDir(maxGitListing)
	slices.SortFunc(es, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return es
}

func (o *gitObjects) list() {
	if o.listed {
		return
	}
	o.listed = true
	for _, dir := range o.dirs {
		at := filepath.Join(dir, "pack")
		for _, e := range gitDirEntries(at) {
			if base, ok := strings.CutSuffix(e.Name(), ".idx"); ok && len(o.packs) < maxGitPacks {
				o.packs = append(o.packs, &gitPack{path: filepath.Join(at, base)})
			}
		}
	}
}

// read is the object id and its type.
func (o *gitObjects) read(id gitID, chain int) (typ string, body []byte, ok bool) {
	name := hex.EncodeToString(id[:])
	for _, dir := range o.dirs {
		f, err := regfile.Open(filepath.Join(dir, name[:2], name[2:]))
		if err != nil {
			continue
		}
		o.buf.Reset(f)
		b, err := gitInflate(o.buf, maxGitObject+64)
		_ = f.Close()
		if err != nil {
			return "", nil, false
		}
		head, rest, cut := bytes.Cut(b, []byte{0})
		kind, size, _ := strings.Cut(string(head), " ")
		if !cut || size != strconv.Itoa(len(rest)) {
			return "", nil, false
		}
		return kind, rest, o.spend(len(rest))
	}
	o.list()
	for _, p := range o.packs {
		if off, found := p.find(id); found {
			return o.packed(p, off, chain)
		}
	}
	return "", nil, false
}

// has is whether the object is there, with nothing of it read.
func (o *gitObjects) has(id gitID) bool {
	name := hex.EncodeToString(id[:])
	for _, dir := range o.dirs {
		if f, err := regfile.Open(filepath.Join(dir, name[:2], name[2:])); err == nil {
			_ = f.Close()
			return true
		}
	}
	o.list()
	return slices.ContainsFunc(o.packs, func(p *gitPack) bool { _, ok := p.find(id); return ok })
}

func (o *gitObjects) spend(n int) bool {
	o.left -= n
	return o.left >= 0
}

func (p *gitPack) opened() bool {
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
	var head [packNamesAt]byte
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

// seek is the index of the first name in the pack not below id.
func (p *gitPack) seek(id gitID) (int64, bool) {
	if !p.opened() {
		return 0, false
	}
	lo, hi := int64(0), int64(p.fan[id[0]])
	if id[0] > 0 {
		lo = int64(p.fan[id[0]-1])
	}
	for lo < hi {
		mid := (lo + hi) / 2
		at, ok := p.name(mid)
		if !ok {
			return 0, false
		}
		if bytes.Compare(at[:], id[:]) < 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, true
}

func (p *gitPack) name(n int64) (id gitID, ok bool) {
	if n < 0 || n >= int64(p.fan[255]) {
		return id, false
	}
	_, err := p.idx.ReadAt(id[:], packNamesAt+n*gitIDBytes)
	return id, err == nil
}

// find is where in the pack the object id starts.
func (p *gitPack) find(id gitID) (int64, bool) {
	n, ok := p.seek(id)
	if !ok {
		return 0, false
	}
	if at, ok := p.name(n); !ok || at != id {
		return 0, false
	}
	total := int64(p.fan[255])
	base := packNamesAt + total*(gitIDBytes+4)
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

// packed reads the object at off, then what it is a delta of.
func (o *gitObjects) packed(p *gitPack, off int64, chain int) (typ string, body []byte, ok bool) {
	if chain > maxGitChain || off <= 0 {
		return "", nil, false
	}
	r := o.buf
	r.Reset(io.NewSectionReader(p.dat, off, 1<<62-off))
	c, err := r.ReadByte()
	kind := c >> 4 & 7
	for err == nil && c&0x80 != 0 { // the size, which the stream itself ends
		c, err = r.ReadByte()
	}
	if err != nil {
		return "", nil, false
	}
	var back int64
	var ref gitID
	switch kind {
	case 1, 2, 3, 4:
		typ = [...]string{"commit", "tree", "blob", "tag"}[kind-1]
	case 6:
		if back, ok = gitDeltaBack(r); !ok || back <= 0 || back >= off {
			return "", nil, false
		}
	case 7:
		if _, err := io.ReadFull(r, ref[:]); err != nil {
			return "", nil, false
		}
	default:
		return "", nil, false
	}
	b, err := gitInflate(r, maxGitObject)
	if err != nil || !o.spend(len(b)) {
		return "", nil, false
	}
	if typ != "" {
		return typ, b, true
	}
	var base []byte
	if kind == 6 {
		typ, base, ok = o.packed(p, off-back, chain+1)
	} else {
		typ, base, ok = o.read(ref, chain+1)
	}
	if !ok {
		return "", nil, false
	}
	b, ok = gitPatched(base, b)
	return typ, b, ok && o.spend(len(b))
}

func gitDeltaBack(r io.ByteReader) (int64, bool) {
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

// gitPatched is base with the delta d applied.
func gitPatched(base, d []byte) ([]byte, bool) {
	from, n := binary.Uvarint(d)
	if n <= 0 || from != uint64(len(base)) {
		return nil, false
	}
	d = d[n:]
	size, n := binary.Uvarint(d)
	if n <= 0 || size > maxGitObject {
		return nil, false
	}
	d = d[n:]
	to := int(size)
	out := make([]byte, 0, min(to, 64<<10))
	for len(d) > 0 {
		op := d[0]
		d = d[1:]
		if op&0x80 == 0 {
			if n := int(op); n == 0 || n > len(d) || len(out)+n > to {
				return nil, false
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
				return nil, false
			}
			v[i], d = int(d[0]), d[1:]
		}
		at, n := v[0]|v[1]<<8|v[2]<<16|v[3]<<24, v[4]|v[5]<<8|v[6]<<16
		if n == 0 {
			n = 1 << 16
		}
		if at > len(base) || n > len(base)-at || len(out)+n > to {
			return nil, false
		}
		out = append(out, base[at:at+n]...)
	}
	return out, len(out) == to
}

// gitHistory is what HEAD descends from, as far as the clone holds it.
type gitHistory struct {
	objs      *gitObjects
	headSHA   string
	ancestors map[gitID]struct{}
	sorted    []gitID // ancestors in order, for a shortened name
	complete  bool    // every commit back to each root was read
	diffs     map[string][]gitChange
}

// readGitHistory walks HEAD's parents breadth first. It is complete only
// where the clone is not shallow, no bound was hit and no parent was missing.
func readGitHistory(absRoot string) *gitHistory {
	h := &gitHistory{ancestors: map[gitID]struct{}{}, diffs: map[string][]gitChange{}}
	gitDir, common, ok := baseline.GitDirs(absRoot)
	if !ok {
		return h
	}
	h.objs = openGitObjects(common)
	_, commit := lang.GitHead(gitDir, common)
	head, ok := parseGitID(commit)
	if !ok {
		return h
	}
	h.headSHA = strings.ToLower(commit)
	h.complete = !gitFileThere(filepath.Join(common, "shallow")) && !gitFileThere(filepath.Join(gitDir, "shallow"))
	h.ancestors[head] = struct{}{}
	queue := []gitID{head}
	for at := 0; at < len(queue); at++ {
		c, ok := h.commit(queue[at])
		if !ok {
			// A commit that cannot be read is named by its child, so it is an
			// ancestor; what lies behind it is not known.
			h.complete = false
			continue
		}
		for _, p := range c.parents {
			if _, seen := h.ancestors[p]; seen {
				continue
			}
			if len(queue) >= maxCommits {
				h.complete = false
				break
			}
			h.ancestors[p] = struct{}{}
			queue = append(queue, p)
		}
	}
	slices.SortFunc(queue, func(a, b gitID) int { return bytes.Compare(a[:], b[:]) })
	h.sorted = queue
	return h
}

// gitFileThere is whether a file is at path. Anything but a plain absence
// counts as there: a shallow marker that cannot be read still marks.
func gitFileThere(path string) bool {
	f, err := regfile.Open(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	_ = f.Close()
	return true
}

func (h *gitHistory) close() {
	if h != nil && h.objs != nil {
		h.objs.close()
	}
}

type gitCommit struct {
	tree    gitID
	parents []gitID
}

func (h *gitHistory) commit(id gitID) (c gitCommit, ok bool) {
	typ, body, ok := h.objs.read(id, 0)
	if !ok || typ != "commit" {
		return c, false
	}
	named := false
	for line := range bytes.Lines(body) {
		key, val, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
		if key != "tree" && key != "parent" {
			break
		}
		at, ok := parseGitID(val)
		if !ok {
			return c, false
		}
		if key == "tree" {
			c.tree, named = at, true
		} else {
			c.parents = append(c.parents, at)
		}
	}
	return c, named
}

func parseGitID(s string) (id gitID, ok bool) {
	if len(s) != 2*gitIDBytes {
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(s))
	return id, err == nil
}

// normGitSHA is a commit name as it is looked for, "" for what is none.
func normGitSHA(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) < minGitPrefix || len(s) > 2*gitIDBytes {
		return ""
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return s
}

// isAncestor is whether HEAD descends from the commit shaHex names (or is
// it), and whether the clone holds enough to say.
func (h *gitHistory) isAncestor(shaHex string) (isAnc, known bool) {
	sha := normGitSHA(shaHex)
	if sha == "" || h.headSHA == "" {
		return false, false
	}
	if id, ok := parseGitID(sha); ok {
		if _, isAnc = h.ancestors[id]; isAnc {
			return true, true
		}
	} else if at := h.firstFrom(sha); at < len(h.sorted) && strings.HasPrefix(hex.EncodeToString(h.sorted[at][:]), sha) {
		return true, true
	}
	return false, h.complete
}

func (h *gitHistory) firstFrom(prefix string) int {
	low := gitPrefixFloor(prefix)
	at, _ := slices.BinarySearchFunc(h.sorted, low, func(a, b gitID) int { return bytes.Compare(a[:], b[:]) })
	return at
}

func gitPrefixFloor(prefix string) gitID {
	id, _ := parseGitID(prefix + strings.Repeat("0", 2*gitIDBytes-len(prefix)))
	return id
}
