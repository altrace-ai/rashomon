package main

import (
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/recap"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// platformRead is StopInput.Platform for the ledger verb's replay (card
// PL-WIRE1) and, through stopPlatformRead, for the Stop hook, whose line
// names the changed packages whose go test has not run (PW1b-ON-230 step
// 2); the session report and the catch-up pass none. It is
// internal/platform's Read of the pgraph log `pgraph sync <root>`, or the
// plugin's hook, wrote under the project root, taken only as the pair the
// walk file vouches for; a project nobody synced reads as no
// log, every family unknown, never as an unreadable one (platform.Read reads
// a log that is not there as none). What it reads, a person running the verb
// reads: the log, its digests, the go.mod files from each written file's
// directory up to the root, every file the digests list for a written
// package, the written Go files, and each written package's directory
// listing (for a test file) and the Go files in it (for an import of "C"). It writes nothing: pgraph is a command of its
// own that a person runs, and this binary starts no process (H-17).
func platformRead(root string, written []string) verify.PlatformRead {
	return platformReadWithin(root, written, 0)
}

// stopPlatformGuard is the Stop's guard on its read, well inside the Stop
// entry's 10 s timeout: a read that stalls reads LogTimedOut and the Stop
// still prints its own line. This repository's 3 MB log decodes in 11 to
// 17 ms (internal/platform's deadline note).
const stopPlatformGuard = 2 * time.Second

// stopPlatformRead is platformRead under the Stop's guard.
func stopPlatformRead(root string, written []string) verify.PlatformRead {
	return platformReadWithin(root, written, stopPlatformGuard)
}

// platformReadWithin is platform.Read under guard, as the repository's index
// reads it for the written packages (index.RepoIndex.PackageFacts, the one
// door every caller reads a repository's facts through), in the ledger's own
// types: internal/platform imports no internal/verify, so its states and
// families are spelled over here, word for word
// (TestPlatformRead_TheStatesAreTheLedgersWords). Families is never nil, as
// platform.Read's is not.
func platformReadWithin(root string, written []string, guard time.Duration) verify.PlatformRead {
	res := (&index.RepoIndex{Root: root}).PackageFacts(written, guard)
	out := verify.PlatformRead{Log: verify.LogState(res.Log), Families: []verify.PlatformFamily{}, More: res.More, TrackedConfigs: res.TrackedConfigs}
	for _, f := range res.Families {
		out.Families = append(out.Families, verify.PlatformFamily{Package: f.Package, Dir: f.Dir, ModuleDir: f.ModuleDir,
			Facts: verify.FactsState(f.Facts), Hash: f.Hash, Tests: f.Tests,
			UntrackedFiles: f.UntrackedFiles, Boundary: f.Boundary, BoundaryFiles: f.BoundaryFiles})
	}
	return out
}

// blastPort is the step's port for the deleted blast-radius read.
// SHIM-DELETE-AT-LANE6
func blastPort() hook.BlastPort { return hook.BlastPort{} }

// platformWarning is the ledger's warning under platformHeader for each
// package with a written file no tracked build configuration compiles
// (PF-PL12), and for each with a call the log cannot follow (PF-PL11), every
// one of them, in the Stop's own words; "" for none.
func platformWarning(read verify.PlatformRead) string {
	return recap.UntrackedLines(read, "", 0) + recap.BoundaryLines(read, "", 0)
}

// platformHeader is the ledger's line on the pgraph log, true to what the
// replay did: what it read where it read the log, why its rows read unknown
// where it could not, and nothing where there was no log to read (each row
// then names its package @unknown) or no Go file was written.
func platformHeader(log verify.LogState) string {
	switch log {
	case verify.LogRead:
		return "platform: read now, not at the Stop: pgraph log, digests, go.mod, Go files\n"
	case verify.LogUnreadable:
		return "platform: the pgraph log could not be read whole, so its row reads unknown\n"
	case verify.LogTimedOut:
		return "platform: the pgraph log was not read in time, so its row reads unknown\n"
	}
	return ""
}
