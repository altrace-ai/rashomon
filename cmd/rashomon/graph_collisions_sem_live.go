package main

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const maxLiveSessionsBytes = 512 << 10

func semLiveTime(ms int64, now time.Time) bool {
	return ms >= now.Add(-store.LiveSessionTTL).UnixMilli() && ms <= now.Add(store.LiveSessionTTL).UnixMilli()
}

func semSameCommonDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

func parseLiveSessionsScan(b []byte, now time.Time) []store.LiveSessionEntry {
	var top [2]jsonscan.Span
	topKeys := jsonscan.NewKeySet("v", "sessions")
	if jsonscan.Top(b, topKeys, top[:]) != nil || semScanInt(b, top[0]) != 1 {
		return nil
	}
	var out []store.LiveSessionEntry
	entryKeys := jsonscan.NewKeySet("session", "common_dir", "worktree", "updated_unix_ms", "last_mut_unix_ms", "paths", "path_mut_ms")
	_ = jsonscan.Elements(b, top[1], func(el jsonscan.Span) bool {
		var sp [7]jsonscan.Span
		if jsonscan.Field(b, el, entryKeys, sp[:]) != nil {
			return true
		}
		e := store.LiveSessionEntry{
			Session:       semScanText(b, sp[0]),
			CommonDir:     semScanText(b, sp[1]),
			Worktree:      semScanText(b, sp[2]),
			UpdatedUnixMS: semScanInt(b, sp[3]),
			LastMutUnixMS: semScanInt(b, sp[4]),
		}
		if e.Session == "" || !semLiveTime(e.UpdatedUnixMS, now) {
			return true
		}
		var times []int64
		_ = jsonscan.Elements(b, sp[6], func(t jsonscan.Span) bool {
			times = append(times, semScanInt(b, t))
			return true
		})
		fallback := e.LastMutUnixMS
		if fallback <= 0 {
			fallback = e.UpdatedUnixMS
		}
		at := -1
		_ = jsonscan.Elements(b, sp[5], func(p jsonscan.Span) bool {
			at++
			s := semScanText(b, p)
			if s == "" {
				return true
			}
			mt := fallback
			if at < len(times) && times[at] > 0 {
				mt = times[at]
			}
			if semLiveTime(mt, now) {
				e.Paths = append(e.Paths, s)
			}
			return len(e.Paths) < store.MaxLiveSessionPaths
		})
		if len(e.Paths) > 0 {
			out = append(out, e)
		}
		return true
	})
	return out
}

func semScanText(b []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(b, sp)
	if err != nil {
		return ""
	}
	return s
}

func semScanInt(b []byte, sp jsonscan.Span) int64 {
	if sp.Kind != jsonscan.Number {
		return 0
	}
	n, err := strconv.ParseInt(string(sp.Raw(b)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func loadLiveSessionsForRepo(commonDir string, now time.Time) []store.LiveSessionEntry {
	storeRoot, err := store.DefaultRoot()
	if err != nil {
		return nil
	}
	if scope, _ := store.RecordScopeMarker(storeRoot); scope != store.RecordScopeV5 {
		return nil
	}
	b, err := regfile.ReadCapped(filepath.Join(storeRoot, store.FileLiveSessions), maxLiveSessionsBytes)
	if err != nil {
		return nil
	}
	var out []store.LiveSessionEntry
	for _, s := range parseLiveSessionsScan(b, now) {
		if s.CommonDir == "" || len(s.Paths) == 0 {
			continue
		}
		if semSameCommonDir(s.CommonDir, commonDir) {
			out = append(out, s)
		}
	}
	return out
}
