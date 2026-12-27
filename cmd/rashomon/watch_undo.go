package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/fault"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The undo half of watch's step 6 (watch.go's applyWatch): each write that
// landed and how to take it back, moved here as it stood so that watch.go
// stays under its Law 10 length.

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// undoStep is one write of step 6 that has landed, and how to take it back.
type undoStep struct {
	name string
	undo func() error
}

// writes runs step 6's writes in order and, when one fails, undoes the ones
// before it in reverse and names the one that failed.
type writes struct{ done []undoStep }

func (w *writes) fail(step string, err error) error {
	var undone, stuck []string
	settingsLeft := false
	for i := len(w.done) - 1; i >= 0; i-- {
		if uerr := w.done[i].undo(); uerr != nil {
			stuck = append(stuck, fmt.Sprintf("%s (%v)", w.done[i].name, uerr))
			settingsLeft = settingsLeft || w.done[i].name == stepSettings
			continue
		}
		undone = append(undone, w.done[i].name)
	}
	msg := fmt.Sprintf("%s failed: %v", step, err)
	if len(undone) > 0 {
		msg += "; undid, in reverse: " + strings.Join(undone, ", ")
	}
	if settingsLeft {
		return fmt.Errorf("%s; COULD NOT UNDO: %s; %w", msg, strings.Join(stuck, ", "), errEntriesLeft)
	}
	if len(stuck) > 0 {
		return fmt.Errorf("%s; COULD NOT UNDO: %s", msg, strings.Join(stuck, ", "))
	}
	return errors.New(msg + "; nothing was left written")
}

// errEntriesLeft is a failed watch that could not put settings.json back:
// its entries are installed, and the undo line is printed for them.
var errEntriesLeft = errors.New("the entries are installed, and the line above removes them")

// openStoreUndoably opens the store, and returns how to remove what opening
// it created: install.json and install.key when they were not there, then
// the root and each parent directory it made, deepest first, while empty.
func openStoreUndoably(root string) (*store.Store, func() error, error) {
	if err := fault.Fail(fault.PointWatchStore); err != nil {
		return nil, nil, err
	}
	created, err := missingDirs(root)
	if err != nil {
		return nil, nil, err
	}
	var made []string
	for _, f := range []string{store.FileInstallKey, store.FileInstallMeta} {
		p := filepath.Join(root, f)
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			made = append(made, p)
		} else if err != nil {
			return nil, nil, err
		}
	}
	var mode fs.FileMode
	if info, err := os.Stat(root); err == nil {
		mode = info.Mode().Perm()
	}
	undo := func() error {
		var errs []error
		for i := len(made) - 1; i >= 0; i-- {
			if err := os.Remove(made[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		if len(created) == 0 && mode != 0 {
			if err := os.Chmod(root, mode); err != nil {
				errs = append(errs, err)
			}
		}
		errs = append(errs, removeDirs(created))
		return errors.Join(errs...)
	}
	st, err := store.Open(root)
	if err != nil {
		if uerr := undo(); uerr != nil {
			return nil, nil, errors.Join(err, uerr)
		}
		return nil, nil, err
	}
	return st, undo, nil
}

// restorable runs write, after the fault point, and returns how to put the
// file at path back as it was: its old bytes, or no file where there was
// none. A write that fails part way is put back before the error returns.
func restorable(path, point string, write func() error) (func() error, error) {
	old, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	undo := func() error {
		if !existed {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		return writeShareFile(path, old) // whole or not at all: a cut undo must not tear the old file
	}
	if err := fault.Fail(point); err != nil {
		return nil, err
	}
	if err := write(); err != nil {
		if uerr := undo(); uerr != nil {
			return nil, errors.Join(err, uerr)
		}
		return nil, err
	}
	return undo, nil
}

// editSettingsUndoably applies edit to settings.json, and returns what the
// edit found and left and how to put the file back: its old bytes, or no
// file and none of the directories the write created where there was none
// -- each only while the file still holds what this edit wrote, so a change
// made since is never overwritten.
func editSettingsUndoably(path string, edit func(*settings.Document) (bool, error)) (settingsEdit, func() error, error) {
	if err := fault.Fail(fault.PointWatchSettings); err != nil {
		return settingsEdit{}, nil, err
	}
	dirs, err := missingDirs(filepath.Dir(path))
	if err != nil {
		return settingsEdit{}, nil, err
	}
	res, err := editSettings(path, edit, nil)
	if err != nil {
		return settingsEdit{}, nil, errors.Join(err, removeDirs(dirs))
	}
	if !res.changed {
		return res, func() error { return nil }, nil
	}
	return res, func() error {
		if !res.existed {
			if err := settings.Remove(path, res.after); err != nil {
				return err
			}
			return removeDirs(dirs)
		}
		return settings.Write(path, res.after, res.before)
	}, nil
}

// removeDirs removes dirs, as missingDirs lists them (outermost first),
// deepest first, failing on one that is no longer empty rather than deleting
// what something else put there.
func removeDirs(dirs []string) error {
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
