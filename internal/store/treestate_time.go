package store

import (
	"os"
	"path/filepath"
)

// TreeStateModUnixMS is when the session's table under name was written, in
// Unix milliseconds: 0 for a name IsTreeStateFile refuses, a missing file and
// one that is no regular file.
func (s *Store) TreeStateModUnixMS(sessionID, name string) int64 {
	if s.opened() != nil || !IsTreeStateFile(name) {
		return 0
	}
	info, err := os.Lstat(filepath.Join(s.RunDir(sessionID), name))
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.ModTime().UnixMilli()
}
