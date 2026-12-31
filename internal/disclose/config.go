package disclose

import "github.com/altrace-ai/rashomon/v2/internal/store"

// configFiles is the inventory's rows for the settings file `rashomon summary
// on|off`, `rashomon steer off|on`, its headless and continue-untested,
// `rashomon edit-marks on|off` and `rashomon shield on|off` write
// (cards REPORT1a, FUN-16 and STEER-CLI1; edit_marks, W-M3.7, #207), the lock
// its writers take, and the temporary file its write leaves. Like
// firedFiles, it sits apart from defaultFiles for Law 10.
func configFiles() []FileRule {
	return []FileRule{
		{
			Base:    "",
			Pattern: store.FileConfig,
			Mode:    "0600",
			Purpose: "the person's switches: whether the end-of-turn line prints its value line (`rashomon summary on|off`), whether the notes print (`rashomon steer off|on`) and whether lessons are learned and given (`rashomon learn off|on`), each for you or for one project; whether edit marks are kept (`rashomon edit-marks on|off`, the key edit_marks, for you in every project); and whether a call the shield names is refused (`rashomon shield on|off`, the key shield, for you in every project). " +
				"Three more keys, each set by its command or by hand in this file: continue_untested, on by default (`rashomon steer continue-untested on|off`), which set to off keeps the end of a turn from sending the agent back once; steer_headless, on by default (`rashomon steer headless on|off`), which gives the agent of claude -p, an Agent SDK program you record, or a run under CI the notes an attended session's agent gets; and continue_headless, off by default (`rashomon steer headless --continue on|off`), which set to on lets the end of a turn send the agent back once in claude -p and an Agent SDK program too. " +
				"An unquoted true or false is read as on or off for any switch, edit_marks and shield among them. " +
				"With edit_marks set to on, an Edit, MultiEdit or Write that ended ok, of a Go, Python, JavaScript or TypeScript, Rust, JVM (Java, Kotlin, Scala, Groovy), Ruby, PHP or .NET (C#, F#) source file, keeps in that call's record a mark holding table ids and line counts, and never a byte of the edit: " +
				"for each of 35 kinds of line whose count the call raises or lowers, the kind's id and the net number of lines of it, with a basis word and the table's version; a call that moves no count keeps none. " +
				"Twelve of the kinds are suppressions (a nolint, a type: ignore, an eslint-disable and the like), counted in source files and test files alike; the other 23 are a test's definition, a skip or an assertion, counted only where the path contains test, spec or e2e. " +
				"The basis is edit_delta for an Edit or MultiEdit. For a Write, the file it replaces is read before the call, up to 1 MiB, and only its counts per id are kept in the call's record: the basis is write_vs_before, or write_before_unread where that file could not be read or is larger, and the record says which. " +
				"After an Edit, MultiEdit or Write of any file, its first 1 KiB is read for a generator's header (Code generated, DO NOT EDIT and the like), and one more id, any.generated_header, is kept where there is one. " +
				"Set to any other quoted word, no mark is kept and no file is read for one, and the record of a call that would have kept one says only switched_off; set to an empty one, it reads as absent. " +
				"The shield names a command that empties a database over a connection that is not this machine's, deletes live infrastructure or approves or merges a pull request past its reviews, and an edit of a lockfile or one that switches a module boundary off. " +
				"To judge such a call before it runs, it reads in memory the .env files the command would load, for whether DATABASE_URL names another host or is SHADOW_DATABASE_URL's own value; a terraform.tfstate beside the command, for its serial, its lineage and the type of its backend; and the file a Write replaces. " +
				"Nothing those files hold is kept or told to the agent, only the rule, the command's fixed words, a file's name, and a state's serial and backend type. " +
				"With shield set to on the call is refused before it runs, in the main agent, in subagents and in claude -p alike; set to anything else, or absent, the agent is told and the call goes ahead, and it is told only in a session where a note can reach it. " +
				"Absent, every switch is at its default: the line, the notes, in a session nobody watches too, and the learner are on, and the edit marks are off, so no mark is kept, and the shield refuses nothing; where this file does not read, none is kept either, and nothing is refused, but where one key's value is the only fault, a shield set on still refuses",
			Holds:      "each switch's name and its on or off value; for a project's switch, the project's directory, as the person's working directory named it",
			NeverHolds: "a prompt, a session id, or anything about a call",
			RemovedBy:  "purge",
			Owner:      "store",
		},
		{
			// UpdateConfig locks this sidecar, never config.json, which is
			// replaced by rename under the lock.
			Base:       "",
			Pattern:    store.FileConfigLock,
			Mode:       "0600",
			Purpose:    "the lock config.json's writer takes; its content is never read",
			Holds:      "nothing",
			NeverHolds: "anything",
			RemovedBy:  "purge",
			Owner:      "store",
		},
		{
			Base:       "",
			Pattern:    "." + store.FileConfig + ".tmp-*",
			Mode:       "0600",
			Purpose:    "config.json's replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what config.json is about to hold",
			NeverHolds: "a prompt, a session id, a path, or anything about a call",
			RemovedBy:  "the write that made it (renamed over config.json); purge",
			Owner:      "store",
		},
	}
}
