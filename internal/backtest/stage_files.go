package backtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

const maxStageFileBytes = 256 << 10

type stageInput struct {
	FilePath   string      `json:"file_path"`
	Content    string      `json:"content"`
	OldString  string      `json:"old_string"`
	NewString  string      `json:"new_string"`
	ReplaceAll bool        `json:"replace_all"`
	Edits      []stageEdit `json:"edits"`
}

type stageEdit struct {
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

// reset clears staged files under g.root between the base and candidate passes,
// leaving .git and .claude intact.
func (g *stage) reset() error {
	entries, err := os.ReadDir(g.root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".git" || e.Name() == ".claude" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(g.root, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// stageRel resolves path inside g.root and refuses paths outside g.root or
// inside .git / .claude.
func (g *stage) stageRel(cwd, path string) (abs, rel string, ok bool) {
	if path == "" {
		return "", "", false
	}
	target := path
	if !filepath.IsAbs(target) {
		base := cwd
		if base == "" {
			base = g.root
		}
		target = filepath.Join(base, target)
	}
	r, err := filepath.Rel(g.root, target)
	if err != nil || !filepath.IsLocal(r) {
		return "", "", false
	}
	slash := filepath.ToSlash(r)
	if slash == ".git" || strings.HasPrefix(slash, ".git/") || slash == ".claude" || strings.HasPrefix(slash, ".claude/") {
		return "", "", false
	}
	return filepath.Join(g.root, r), slash, true
}

// stagedBytes computes the landed file bytes c would leave at abs inside g.root.
func (g *stage) stagedBytes(c Call) (abs, rel string, body []byte, ok bool) {
	switch c.Name {
	case "Write", "Edit", "MultiEdit":
	default:
		return "", "", nil, false
	}
	var in stageInput
	if json.Unmarshal(c.Input, &in) != nil {
		return "", "", nil, false
	}
	abs, rel, ok = g.stageRel(c.Cwd, in.FilePath)
	if !ok {
		return "", "", nil, false
	}
	if c.Name == "Write" {
		if len(in.Content) > maxStageFileBytes {
			return "", "", nil, false
		}
		return abs, rel, []byte(in.Content), true
	}
	edits := in.Edits
	if c.Name == "Edit" {
		edits = []stageEdit{{OldString: in.OldString, NewString: in.NewString, ReplaceAll: in.ReplaceAll}}
	}
	curBytes, err := os.ReadFile(abs)
	cur := string(curBytes)
	if err != nil {
		var seed strings.Builder
		for _, e := range edits {
			seed.WriteString(e.OldString)
			seed.WriteByte('\n')
		}
		cur = seed.String()
	}
	for _, e := range edits {
		if e.OldString == "" {
			cur += e.NewString
		} else if e.ReplaceAll {
			cur = strings.ReplaceAll(cur, e.OldString, e.NewString)
		} else {
			cur = strings.Replace(cur, e.OldString, e.NewString, 1)
		}
		if len(cur) > maxStageFileBytes {
			return "", "", nil, false
		}
	}
	return abs, rel, []byte(cur), true
}

// apply materializes a completed file-tool write inside g.root so whole-file
// forbid_code rules read the landed content at PostToolUse.
func (g *stage) apply(c Call) {
	abs, _, body, ok := g.stagedBytes(c)
	if !ok {
		return
	}
	if os.MkdirAll(filepath.Dir(abs), 0o700) != nil {
		return
	}
	_ = store.ReplaceFile(abs, body)
}

// refusedLanded returns the in-memory landed file a refused call would have
// written so forbid_code rules evaluate refused calls too.
func (g *stage) refusedLanded(c Call) []verify.LandedFile {
	abs, rel, body, ok := g.stagedBytes(c)
	if !ok {
		return nil
	}
	return []verify.LandedFile{{AbsPath: abs, Rel: rel, Content: body, ContentRead: true}}
}
