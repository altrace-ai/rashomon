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

// readable reports a file this package reads: source in a dialect it has, so
// never an environment file, which holds secrets.
func readable(rel string) bool { return dialectOf(rel) != noDialect }

// walk is the slash path of every file under dir this package reads, in the
// order of their names, and whether a bound cut it short. It follows no link
// and enters no other checkout inside dir.
func walk(dir string) (files []string, cut bool) {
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
			at := path.Join(rel, e.Name())
			switch {
			case len(files) >= maxFiles:
				cut = true
				return
			case e.Type().IsRegular() && readable(at):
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
	b, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), maxFile)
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
