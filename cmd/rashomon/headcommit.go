package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// noCommit is the commit an index is keyed at where there is none to read.
const noCommit = "C1"

// headCommit is the repository's HEAD, short, read from .git without
// running git: HEAD from the git directory, a branch ref from the common
// directory's refs or packed-refs, so a worktree names its own branch's
// commit (W-M1.8). It is C1 where there is no commit to name: root is not a
// repository, its git directory holds no HEAD, or HEAD is on a branch with no
// commit yet. A refused read of the .git pointer or commondir
// (baseline.GitDirsErr: not a regular file, over baseline.MaxGitFileBytes) is
// the error, so graph index fails loud rather than index a repository at the
// commit of none, and so is a HEAD that is there and names no commit.
//
// What HEAD holds is the repository's word: a ref that is no path inside the
// git directory (one with a .., one from the root) is not followed, HEAD and
// the ref are read capped, and a text that is no commit's hash is never the
// answer. No error quotes that text, for an agent is told the error.
func headCommit(root string) (string, error) {
	gitDir, commonDir, err := baseline.GitDirsErr(root)
	switch {
	case errors.Is(err, baseline.ErrNotRepository):
		return noCommit, nil
	case err != nil:
		err = redactGitPathErr(err)
		return "", err
	}
	head, err := regfile.ReadCapped(filepath.Join(gitDir, "HEAD"), maxRefBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return noCommit, nil
	}
	if err != nil {
		return "", fmt.Errorf("corrupt .git/HEAD: %w", redactGitPathErr(err))
	}
	if cerr := confinedInDir(gitDir, "HEAD"); cerr != nil {
		return "", errors.New("corrupt .git/HEAD: it resolves outside the git directory")
	}
	h := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(h, "ref: "); ok {
		if !fs.ValidPath(ref) || !filepath.IsLocal(filepath.FromSlash(ref)) {
			return "", errors.New("corrupt .git/HEAD: its ref is no path inside the git directory")
		}
		if cerr := confinedInDir(commonDir, filepath.FromSlash(ref)); cerr != nil {
			return "", errors.New("corrupt .git/HEAD: its ref resolves outside the git directory")
		}
		if b, err := regfile.ReadCapped(filepath.Join(commonDir, filepath.FromSlash(ref)), maxRefBytes); err == nil {
			h = strings.TrimSpace(string(b))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("corrupt .git/HEAD: %w", redactGitPathErr(err))
		} else {
			h = packedRef(filepath.Join(commonDir, "packed-refs"), ref)
		}
		if h == "" {
			if _, rerr := os.Lstat(filepath.Join(commonDir, filepath.FromSlash(ref))); errors.Is(rerr, fs.ErrNotExist) && strings.HasPrefix(ref, "refs/heads/") {
				return noCommit, nil
			}
			return "", errors.New("corrupt .git/HEAD: its ref does not resolve to a commit")
		}
	}
	if len(h) < 12 || strings.Trim(h, "0123456789abcdef") != "" {
		return "", errors.New("corrupt .git/HEAD: it names no commit's hash")
	}
	if len(h) > 64 {
		return "", errors.New("corrupt .git/HEAD: its hash is longer than any commit's")
	}
	if len(h) != 40 && len(h) != 64 {
		return "", errors.New("corrupt .git/HEAD: it names no commit's hash")
	}
	return h[:12], nil
}

func confinedInDir(dir, rel string) error {
	target := filepath.Join(dir, rel)
	fi, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	r, err := filepath.Rel(realDir, realTarget)
	if err != nil || !filepath.IsLocal(r) {
		return errors.New("symlink resolves outside git directory")
	}
	return nil
}

// redactGitPathErr strips any *fs.PathError (and any path-prefixed message from
// baseline.GitDirsErr) so a .git gitdir: pointer target path never leaks into
// errors returned to MCP callers.
func redactGitPathErr(err error) error {
	if errors.Is(err, baseline.ErrGitPointer) {
		return fmt.Errorf("corrupt .git: %w", baseline.ErrGitPointer)
	}
	var oc *regfile.OverCapError
	if errors.As(err, &oc) {
		return fmt.Errorf("corrupt .git: %w", oc)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": over "); i >= 0 {
		return errors.New("corrupt .git: over " + msg[i+len(": over "):])
	}
	return errors.New("corrupt .git")
}

// The most read of HEAD or a loose ref, one line each, and of packed-refs, a
// line for every ref of the repository.
const (
	maxRefBytes    = 4 << 10
	maxPackedBytes = 64 << 20
)

// packedRef is ref's hash in packed-refs, or "".
func packedRef(path, ref string) string {
	if err := confinedInDir(filepath.Dir(path), filepath.Base(path)); err != nil {
		return ""
	}
	rc, err := regfile.OpenCapped(path, maxPackedBytes)
	if err != nil {
		return ""
	}
	defer rc.Close() //nolint:errcheck // read only
	br := bufio.NewReaderSize(rc, 64<<10)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			if err != nil {
				break
			}
			continue
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		if sp := bytes.IndexByte(trimmed, ' '); sp > 0 && string(trimmed[sp+1:]) == ref {
			return string(trimmed[:sp])
		}
		if err != nil {
			break
		}
	}
	return ""
}
