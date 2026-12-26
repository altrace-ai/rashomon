package wiregraph

import (
	"bytes"
	"container/heap"
	"encoding/hex"
	"strconv"
	"strings"
)

// treeEntry is one name of a committed directory.
type treeEntry struct {
	name string
	id   objectID
	dir  bool
	file bool // a regular file: no link and no submodule
}

func (o *Objects) tree(id objectID) ([]treeEntry, error) {
	if es, ok := o.trees[id]; ok {
		return es, nil
	}
	typ, b, err := o.object(id, 0)
	if err != nil || typ != "tree" {
		return nil, ErrObjects
	}
	var es []treeEntry
	for len(b) > 0 {
		head, rest, ok := bytes.Cut(b, []byte{0})
		mode, name, ok2 := strings.Cut(string(head), " ")
		if !ok || !ok2 || len(rest) < idBytes || name == "" || name == ".." || strings.Contains(name, "/") {
			return nil, ErrObjects
		}
		es = append(es, treeEntry{name: name, id: objectID(rest[:idBytes]), dir: mode == "40000", file: strings.HasPrefix(mode, "100")})
		b = rest[idBytes:]
	}
	o.trees[id] = es
	return es, nil
}

// commit is what the walks read of one commit.
type commit struct {
	tree    objectID
	parents []objectID
	when    int64
}

func (o *Objects) commit(id objectID) (commit, error) {
	if c, ok := o.commits[id]; ok {
		return c, nil
	}
	typ, b, err := o.object(id, 0)
	if err != nil || typ != "commit" {
		return commit{}, ErrObjects
	}
	c := parseCommit(string(b))
	o.commits[id] = c
	return c, nil
}

func parseCommit(b string) commit {
	var c commit
	for line := range strings.Lines(b) {
		key, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		switch key {
		case "": // the message
			return c
		case "tree":
			c.tree, _ = parseID(rest)
		case "parent":
			if p, ok := parseID(rest); ok {
				c.parents = append(c.parents, p)
			}
		case "committer":
			if f := strings.Fields(rest); len(f) > 1 {
				c.when, _ = strconv.ParseInt(f[len(f)-2], 10, 64)
			}
		}
	}
	return c
}

// File is the regular file rel, a slash path, as commit has it: no bytes and
// no error where the commit has none there.
func (o *Objects) File(commit, rel string) ([]byte, bool, error) {
	id, ok := parseID(commit)
	if !ok {
		return nil, false, ErrObjects
	}
	c, err := o.commit(id)
	if err != nil {
		return nil, false, err
	}
	at, segs := c.tree, strings.Split(rel, "/")
	for i, seg := range segs {
		es, err := o.tree(at)
		if err != nil {
			return nil, false, err
		}
		found := false
		for _, e := range es {
			if last := i == len(segs)-1; e.name == seg && (last && e.file || !last && e.dir) {
				at, found = e.id, true
				break
			}
		}
		if !found {
			return nil, false, nil
		}
	}
	b, err := o.blob(at)
	return b, err == nil, err
}

func (o *Objects) blob(id objectID) ([]byte, error) {
	typ, b, err := o.object(id, 0)
	if err != nil || typ != "blob" {
		return nil, ErrObjects
	}
	return b, nil
}

// files is every regular file of commit this package reads, by its slash
// path, at most maxFiles of them.
func (o *Objects) files(commit string) (map[string]objectID, error) {
	id, ok := parseID(commit)
	if !ok {
		return nil, ErrObjects
	}
	c, err := o.commit(id)
	if err != nil {
		return nil, err
	}
	out := map[string]objectID{}
	return out, o.under(c.tree, "", 0, out)
}

func (o *Objects) under(id objectID, prefix string, depth int, out map[string]objectID) error {
	es, err := o.tree(id)
	if err != nil {
		return err
	}
	for _, e := range es {
		rel := prefix + e.name
		switch {
		case e.dir && depth < maxDepth && !skippedDir(e.name):
			if err := o.under(e.id, rel+"/", depth+1, out); err != nil {
				return err
			}
		case e.file && readable(rel):
			if len(out) >= maxFiles {
				return ErrObjects
			}
			out[rel] = e.id
		}
	}
	return nil
}

// queued is a commit still to be walked, the newest first.
type queued struct {
	id objectID
	commit
}

type byDate []queued

func (q byDate) Len() int { return len(q) }
func (q byDate) Less(i, j int) bool {
	if q[i].when != q[j].when {
		return q[i].when > q[j].when
	}
	return bytes.Compare(q[i].id[:], q[j].id[:]) < 0
}
func (q byDate) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *byDate) Push(v any)   { *q = append(*q, v.(queued)) }
func (q *byDate) Pop() any {
	last := len(*q) - 1
	v := (*q)[last]
	*q = (*q)[:last]
	return v
}

// MergeBase is the newest commit both a and b come from: git's own answer
// where there is one best base, and one of the best where a criss-cross merge
// left several. It is an error where the histories do not meet within
// maxCommits, as in a shallow clone.
func (o *Objects) MergeBase(a, b string) (string, error) {
	ids := [2]objectID{}
	for i, s := range [2]string{a, b} {
		id, ok := parseID(s)
		if !ok {
			return "", ErrObjects
		}
		ids[i] = id
	}
	from := map[objectID]uint8{}
	q := &byDate{}
	visit := func(id objectID, side uint8) error {
		if from[id]|side == from[id] {
			return nil
		}
		from[id] |= side
		c, err := o.commit(id)
		if err != nil {
			return err
		}
		heap.Push(q, queued{id, c})
		return nil
	}
	for i, id := range ids {
		if err := visit(id, 1<<i); err != nil {
			return "", err
		}
	}
	for n := 0; q.Len() > 0 && n < maxCommits; n++ {
		at := heap.Pop(q).(queued)
		side := from[at.id]
		if side == 3 {
			return hex.EncodeToString(at.id[:]), nil
		}
		for _, p := range at.parents {
			if err := visit(p, side); err != nil {
				return "", err
			}
		}
	}
	return "", ErrObjects
}
