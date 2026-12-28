package disclose

import (
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// treeStateFiles is the check by file state's tables (item 10) under
// runSegment, kept at record scope v5 only (TREEGATE1): a run's table, then
// its write's temp name; and the per-session fold cursor, frontier and
// subagent markers (C5); apart from runSegmentFiles for Law 10 as noticeFiles
// is.
func treeStateFiles(runSegment string) []FileRule {
	return []FileRule{
		{
			Base:       runSegment,
			Pattern:    store.FileTreeStatePrefix + "*",
			Mode:       "0600",
			Purpose:    "the check by file state's table for one test or build run: the project's listed files as the run's call left them, which the end of the turn compares with the files as they are, so a file changed after a green run is read as changed; or, before such a call, the one digest its end is compared with",
			Holds:      "for a run's end, a keyed digest of the check and the folder it ran in, a keyed digest of the project root, and for each listed file a keyed digest of its path in the project with its size in bytes and its modification time, then a keyed digest of each folder the walk could not read; for a call's start, the root's keyed digest, the count of folders skipped and the SHA-256 of the walk; its name ends in a keyed digest of the call's tool use id",
			NeverHolds: "a path, a file's contents, the call's tool use id or a command's text",
			RemovedBy:  "the post of the same check's next run in the same folder, in the foreground with no error, unless that post fails to read the project's files or to write its own table; a call's start file at its post, or at the turn's end where no post came; forget --since, --before or --host, with the call's records; size-cap eviction, with its run; purge",
			Owner:      "store",
		},
		{
			Base:       runSegment,
			Pattern:    store.TreeStateTempPrefix + "*",
			Mode:       "0600",
			Purpose:    "a tree-state table's temp-then-rename write target; present only between the write and the rename, or after a crash in between",
			Holds:      "the same fields a tree-state table holds",
			NeverHolds: "a path, a file's contents, the call's tool use id or a command's text",
			RemovedBy:  "the write that made it (renamed over its table, or removed when the write fails); size-cap eviction, with its run; purge",
			Owner:      "store",
		},
		{
			Base:       runSegment,
			Pattern:    fold.FileName,
			Mode:       "0600",
			Purpose:    "the session's incremental fold cursor, pure-replay frontier cache and per-session recap turn state, so turn-end and continuity hooks read only new lines",
			Holds:      "record-file offsets and inodes, folded counts, standing directive digests, open obligation ids, compaction epoch and turn state",
			NeverHolds: "a prompt's words, a response's words or a file's contents",
			RemovedBy:  "forget --since, --before or --host, with the run's rewrite; size-cap eviction, with its run; purge",
			Owner:      "store",
		},
		{
			Base:       runSegment,
			Pattern:    fold.TempPrefix + "*",
			Mode:       "0600",
			Purpose:    "fold.json's temp-then-rename write target; present only between the write and the rename, or after a crash in between",
			Holds:      "what fold.json is about to hold",
			NeverHolds: "a prompt's words, a response's words or a file's contents",
			RemovedBy:  "the write that made it (renamed over fold.json, or swept when stale); size-cap eviction, with its run; purge",
			Owner:      "store",
		},
		{
			Base:       runSegment,
			Pattern:    store.FileSubagentPrefix + "*",
			Mode:       "0600",
			Purpose:    "an empty marker per subagent seen in the session, named by a 16-hex HMAC of the agent id",
			Holds:      "nothing (0 bytes)",
			NeverHolds: "an agent id in the clear, a prompt, a command or a path",
			RemovedBy:  "size-cap eviction, with its run; purge",
			Owner:      "store",
		},
	}
}
