package wiregraph

import (
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/domainpack"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The bounds on one walk. A file over maxFile is passed over: what is that
// long is written by a tool.
const (
	maxFiles   = 20_000
	maxEntries = 10_000 // the names read of one directory
	maxDepth   = 24
	maxFile    = 256 << 10
	// maxSeen is the names one walk looks at in all: past maxFiles it goes on
	// for the interface files still ahead of it, and this is where it ends.
	maxSeen = 250_000
	// maxSQLFile is maxFile for a file of SQL: a schema dumped whole, or years
	// of migrations squashed into one, is longer than source a person writes.
	maxSQLFile = 4 << 20
	// maxScan is the bytes one landed change may have read, over every tree:
	// the scan runs inside a hook, and only after the change dropped a key.
	maxScan = 32 << 20
)

// Tree is one checkout: Dir its directory, and Label what a path in it is
// shown under, "" for the repository the change landed in.
type Tree struct{ Label, Dir string }

// Site is one line of one file.
type Site struct {
	Repo string `json:"repo,omitempty"`
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
}

func (s Site) String() string {
	p := s.Path
	if s.Repo != "" {
		p = s.Repo + "/" + p
	}
	if s.Line > 0 {
		p += ":" + strconv.Itoa(s.Line)
	}
	return p
}

// skippedDir reports a directory that holds none of a project's own source:
// what a tool installs, builds or generates, and anything hidden.
func skippedDir(name string) bool {
	switch name {
	case "node_modules", "vendor", "dist", "build", "target", "out", "bin", "obj", "Pods", "coverage", "testdata",
		"__pycache__", "venv", "env", "site-packages", "third_party", "DerivedData":
		return true
	}
	return name == "" || name[0] == '.'
}

// InSource reports whether the file rel is under no directory a walk of this
// package passes over (skippedDir), for a caller that walks by another rule.
func InSource(rel string) bool {
	dir, _ := path.Split(rel)
	for _, name := range strings.Split(strings.TrimSuffix(dir, "/"), "/") {
		if dir != "" && skippedDir(name) {
			return false
		}
	}
	return true
}

// readable reports a file this package reads: source in a dialect it has, so
// never an environment file, which holds secrets.
func readable(rel string) bool { return dialectOf(rel) != noDialect }

// walk is the slash path of every file under dir this package reads, in the
// order of their names, and whether a bound cut it short. It follows no link
// and enters no other checkout inside dir.
func walk(dir string) (files []string, cut bool) { return walkKept(dir, readable) }

// IsWireFile reports whether rel declares what two languages meet at, a table,
// a remote method or a route, and is in none of them: SQL, an interface file or
// a schema (IsSchemaFile).
func IsWireFile(rel string) bool {
	switch dialectOf(rel) {
	case sql, proto, graphql:
		return true
	}
	return IsSchemaFile(rel)
}

// walkKept is walk for the files keep reports, whatever their dialect. The
// files that declare a wire (IsWireFile) are counted apart from the source:
// each kind is held to maxFiles, so a tree of more source than that still has
// its tables and its remote methods read, though cut says source was not.
func walkKept(dir string, keep func(rel string) bool) (files []string, cut bool) {
	return walkWithin(dir, maxFiles, keep)
}

// walkWithin is walkKept with each kind held to most files.
func walkWithin(dir string, most int, keep func(rel string) bool) (files []string, cut bool) {
	seen, wire, source := 0, 0, 0
	var into func(rel string, depth int)
	into = func(rel string, depth int) {
		es := entries(filepath.Join(dir, filepath.FromSlash(rel)))
		if rel != "" {
			for _, e := range es {
				if e.Name() == ".git" {
					return
				}
			}
		}
		cut = cut || len(es) == maxEntries
		for _, e := range es {
			if seen++; seen > maxSeen {
				cut = true
				return
			}
			at := path.Join(rel, e.Name())
			switch {
			case e.Type().IsRegular() && keep(at):
				n := &source
				if IsWireFile(at) {
					n = &wire
				}
				if *n >= most {
					cut = true
					continue
				}
				*n++
				files = append(files, at)
			case e.IsDir() && !skippedDir(e.Name()):
				if depth >= maxDepth {
					cut = true
					continue
				}
				into(at, depth+1)
			}
		}
	}
	into("", 0)
	return files, cut
}

// load is the file rel of dir, false for one that is missing, too long or no
// regular file.
func load(dir, rel string) ([]byte, bool) {
	most := int64(maxFile)
	if IsSQLFile(rel) {
		most = maxSQLFile
	}
	b, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), most)
	return b, err == nil
}

// client is the kind of client a path is under.
type client uint8

const (
	noClient client = iota
	web
	mobile
)

// clientOf reads a file's place: a phone app's language or folder, or a
// folder named for a front end. noClient says only that the path does not
// tell.
func clientOf(rel string) client {
	switch dialectOf(rel) {
	case swift, dart:
		return mobile
	}
	out := noClient
	segs := strings.Split(strings.ToLower(rel), "/")
	for _, s := range segs[:len(segs)-1] {
		switch s {
		case "mobile", "ios", "android", "react-native", "expo", "flutter":
			return mobile
		case "web", "webapp", "frontend", "front-end", "client", "clients", "ui", "dashboard", "www", "site", "sdk", "cli":
			out = web
		}
	}
	return out
}

// across reports whether a file at rel may be on the other end of the wire from
// one at from, in the same repository: a file of another language, or one in a
// client's folder that from is not in. Tests and what a tool wrote are neither.
func across(from, rel string) bool {
	if rel == from || domainpack.IsTestOrScript(rel) {
		return false
	}
	if dialectOf(rel) != dialectOf(from) {
		return true
	}
	return clientOf(rel) != noClient && clientOf(rel) != clientOf(from)
}
