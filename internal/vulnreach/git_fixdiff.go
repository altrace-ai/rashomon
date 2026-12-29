package vulnreach

import (
	"bytes"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxDiffFiles = 64
	maxDiffBlob  = 2 << 20
	maxDiffDepth = 64
)

// gitChange is one file a commit changed, and the functions of it whose text
// differs before and after (none where the file is not C, or only what lies
// outside every function changed).
type gitChange struct {
	path  string
	funcs []string
}

type gitTreeChange struct {
	path     string
	old, new gitID // zero for a side that has no such file
}

// resolve is the object a full or shortened name stands for, false where the
// clone has none or more than one.
func (h *gitHistory) resolve(shaHex string) (gitID, bool) {
	sha := normGitSHA(shaHex)
	if sha == "" || h.objs == nil {
		return gitID{}, false
	}
	if id, ok := parseGitID(sha); ok {
		return id, h.objs.has(id)
	}
	found := map[gitID]bool{}
	add := func(id gitID) bool {
		if !strings.HasPrefix(hex.EncodeToString(id[:]), sha) {
			return false
		}
		found[id] = true
		return true
	}
	for _, dir := range h.objs.dirs {
		for _, e := range gitDirEntries(filepath.Join(dir, sha[:2])) {
			if id, ok := parseGitID(sha[:2] + e.Name()); ok {
				add(id)
			}
		}
	}
	h.objs.list()
	for _, p := range h.objs.packs {
		n, ok := p.seek(gitPrefixFloor(sha))
		for ok && len(found) < 2 {
			var id gitID
			if id, ok = p.name(n); ok {
				ok = add(id)
			}
			n++
		}
	}
	for id := range found {
		return id, len(found) == 1
	}
	return gitID{}, false
}

// changedInCommit is what the commit shaHex names changed against its first
// parent, nil where either is not in the clone. A commit over maxDiffFiles
// files is nil too: a part of what it changed would name the wrong code as
// the whole of a fix.
func (h *gitHistory) changedInCommit(shaHex string) []gitChange {
	id, ok := h.resolve(shaHex)
	if !ok {
		return nil
	}
	key := hex.EncodeToString(id[:])
	if got, seen := h.diffs[key]; seen {
		return got
	}
	h.diffs[key] = nil
	c, ok := h.commit(id)
	if !ok || len(c.parents) == 0 {
		return nil
	}
	parent, ok := h.commit(c.parents[0])
	if !ok {
		return nil
	}
	var changed []gitTreeChange
	if !h.diffTrees(parent.tree, c.tree, "", 0, &changed) {
		return nil
	}
	out := make([]gitChange, 0, len(changed))
	for _, t := range changed {
		out = append(out, gitChange{path: t.path, funcs: h.changedFuncs(t)})
	}
	h.diffs[key] = out
	return out
}

type gitTreeEntry struct {
	name string
	dir  bool
	id   gitID
}

// tree is the files and directories of the tree id; a zero id is an empty
// one. Links and submodules are left out.
func (h *gitHistory) tree(id gitID) (out []gitTreeEntry, ok bool) {
	if id == (gitID{}) {
		return nil, true
	}
	typ, b, ok := h.objs.read(id, 0)
	if !ok || typ != "tree" {
		return nil, false
	}
	for len(b) > 0 {
		head, rest, cut := bytes.Cut(b, []byte{0})
		mode, name, named := strings.Cut(string(head), " ")
		if !cut || !named || len(rest) < gitIDBytes {
			return nil, false
		}
		e := gitTreeEntry{name: name, dir: mode == "40000"}
		copy(e.id[:], rest)
		if e.dir || strings.HasPrefix(mode, "100") {
			out = append(out, e)
		}
		b = rest[gitIDBytes:]
	}
	return out, true
}

// diffTrees adds the files that differ under two trees, reading no subtree
// both sides hold alike. false is a tree not read, or too many files.
func (h *gitHistory) diffTrees(old, new gitID, prefix string, depth int, out *[]gitTreeChange) bool {
	if depth > maxDiffDepth {
		return false
	}
	before, ok1 := h.tree(old)
	after, ok2 := h.tree(new)
	if !ok1 || !ok2 {
		return false
	}
	type sides struct{ old, new gitID }
	files, dirs := map[string]sides{}, map[string]sides{}
	at := func(e gitTreeEntry) map[string]sides {
		if e.dir {
			return dirs
		}
		return files
	}
	for _, e := range before {
		at(e)[e.name] = sides{old: e.id}
	}
	for _, e := range after {
		s := at(e)[e.name]
		s.new = e.id
		at(e)[e.name] = s
	}
	for name, s := range files {
		if s.old != s.new {
			*out = append(*out, gitTreeChange{path: prefix + name, old: s.old, new: s.new})
		}
	}
	if len(*out) > maxDiffFiles {
		return false
	}
	for name, s := range dirs {
		if s.old != s.new && !h.diffTrees(s.old, s.new, prefix+name+"/", depth+1, out) {
			return false
		}
	}
	if depth == 0 {
		slices.SortFunc(*out, func(a, b gitTreeChange) int { return strings.Compare(a.path, b.path) })
	}
	return true
}

// changedFuncs is the C functions whose text the change touches, by name.
func (h *gitHistory) changedFuncs(t gitTreeChange) []string {
	if !isCSourcePath(t.path) {
		return nil
	}
	old, ok1 := h.blob(t.old)
	new, ok2 := h.blob(t.new)
	if !ok1 || !ok2 {
		return nil
	}
	before, after := cFuncBodies(old), cFuncBodies(new)
	var out []string
	for name, body := range before {
		if after[name] != body {
			out = append(out, name)
		}
	}
	for name := range after {
		if _, had := before[name]; !had {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// blob is a file's text, empty for a zero id. false is one not read, whose
// functions are not known to have changed or stayed.
func (h *gitHistory) blob(id gitID) (string, bool) {
	if id == (gitID{}) {
		return "", true
	}
	typ, b, ok := h.objs.read(id, 0)
	return string(b), ok && typ == "blob" && len(b) <= maxDiffBlob
}

// isCSourcePath is whether p ends as a C or C++ source or header does.
func isCSourcePath(p string) bool {
	dot := strings.LastIndexByte(p, '.')
	if dot <= 0 || p[dot-1] == '/' {
		return false
	}
	ext := p[dot+1:]
	if ext == "" || ext[0] != 'c' && ext[0] != 'h' {
		return false
	}
	switch len(ext) {
	case 1:
		return true
	case 2:
		return ext[1] == ext[0]
	case 3:
		return ext[1] == ext[2] && (ext[1] == 'p' || ext[1] == 'x')
	}
	return false
}

// cFuncBodies is the text of each function src defines, by name. Two
// definitions of one name (each branch of an #if) are one text. A closing
// brace in the first column ends whatever is open, so branches of an #if that
// each open a block cost at most the function they are in.
func cFuncBodies(src string) map[string]string {
	out := map[string]string{}
	depth, start, name := 0, 0, ""
	var head []byte
	for i := 0; i < len(src); {
		if n := skipCToken(src, i); n > i {
			i = n
			continue
		}
		c := src[i]
		switch {
		case c == '{':
			if depth == 0 {
				text := strings.TrimSpace(string(head))
				if strings.HasPrefix(text, "extern") && !strings.Contains(text, "(") || strings.HasPrefix(text, "namespace") {
					head = head[:0]
					break
				}
				start, name = i, cHeadName(text)
			}
			depth++
		case c == '}':
			if depth > 0 {
				depth--
			}
			if i == 0 || src[i-1] == '\n' {
				depth = 0
			}
			if depth == 0 {
				if name != "" {
					out[name] += string(head) + src[start:i+1]
				}
				name, head = "", head[:0]
			}
		case depth == 0 && c == ';':
			head = head[:0]
		case depth == 0:
			head = append(head, c)
		}
		i++
	}
	return out
}

// skipCToken is the end of the comment, string, character or directive that
// starts at i, or i where none does.
func skipCToken(src string, i int) int {
	switch src[i] {
	case '/':
		if strings.HasPrefix(src[i:], "//") {
			if n := strings.IndexByte(src[i:], '\n'); n >= 0 {
				return i + n
			}
			return len(src)
		}
		if strings.HasPrefix(src[i:], "/*") {
			if n := strings.Index(src[i+2:], "*/"); n >= 0 {
				return i + n + 4
			}
			return len(src)
		}
	case '"', '\'':
		for j := i + 1; j < len(src) && src[j] != '\n'; j++ {
			if src[j] == '\\' {
				j++
			} else if src[j] == src[i] {
				return j + 1
			}
		}
		return i + 1
	case '#':
		line := src[strings.LastIndexByte(src[:i], '\n')+1 : i]
		if strings.TrimSpace(line) != "" {
			return i
		}
		for j := i; j < len(src); j++ {
			if src[j] == '\n' && src[j-1] != '\\' {
				return j
			}
		}
		return len(src)
	}
	return i
}

// cHeadName is the name of the function a definition's head, up to its
// opening brace, declares: "" for a type, an initializer or anything else.
func cHeadName(head string) string {
	for i := 0; i < len(head); i++ {
		if head[i] == '=' {
			return ""
		}
		if head[i] != '(' {
			continue
		}
		end := len(strings.TrimRight(head[:i], " \t\n"))
		at := end
		for at > 0 && isIdentByte(head[at-1]) {
			at--
		}
		name := head[at:end]
		if name == "" {
			return ""
		}
		if strings.HasPrefix(name, "SYSCALL_DEFINE") || strings.HasPrefix(name, "COMPAT_SYSCALL_DEFINE") {
			arg, _, _ := strings.Cut(head[i+1:], ",")
			return "sys_" + strings.Trim(arg, " \t\n)")
		}
		if !strings.HasPrefix(name, "__attribute") && !strings.HasPrefix(name, "__aligned") && !strings.HasPrefix(name, "__section") && !strings.HasPrefix(name, "__printf") {
			return name
		}
		for depth := 0; i < len(head); i++ {
			if head[i] == '(' {
				depth++
			} else if head[i] == ')' {
				if depth--; depth == 0 {
					break
				}
			}
		}
	}
	return ""
}
