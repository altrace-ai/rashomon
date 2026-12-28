package disclose

import "github.com/altrace-ai/rashomon/v2/internal/store"

// liveSessionsNever is what neither the live-session index nor its
// replacement holds.
const liveSessionsNever = "file contents, prompts, command text, or any path below record scope v5"

// liveSessionsFiles is the inventory's rows for the bounded live-session
// index the hooks write under the store root and the peer-edit note reads
// (#469): the index, and its replacement. Like bodiesFiles, they sit apart
// from defaultFiles for Law 10.
func liveSessionsFiles() []FileRule {
	return []FileRule{
		{
			Base:       "",
			Pattern:    store.FileLiveSessions,
			Mode:       "0600",
			Purpose:    "at record scope v5, a bounded index of up to 32 live sessions active in the last 30 minutes, read within a 10 ms budget after a landed write to note when another live session of the same repository wrote the file",
			Holds:      "per active session (at most 32, pruned after 30 minutes): the session id, git common directory, worktree directory, last-updated and last-mutation Unix-millisecond timestamps, and up to 16 relative paths the session wrote with each path's write timestamp",
			NeverHolds: liveSessionsNever,
			RemovedBy:  "SessionEnd (its session's entry); 30-minute TTL pruning on the next write; purge",
			Owner:      "store",
		},
		{
			Base:       "",
			Pattern:    store.TempLiveSessionsPrefix + "*",
			Mode:       "0600",
			Purpose:    "live_sessions.json's replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what live_sessions.json is about to hold",
			NeverHolds: liveSessionsNever,
			RemovedBy:  "the write that made it (renamed over live_sessions.json); purge",
			Owner:      "store",
		},
	}
}
