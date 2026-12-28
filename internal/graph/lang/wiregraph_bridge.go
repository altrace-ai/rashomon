package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"

// This file is the neutral half of internal/graph/lang/wiregraph: what a caller
// outside internal/graph/lang may ask of the names files put on the wire, and
// of a repository's other work trees, without a word that names a language
// (LANG-0). The types are aliases, so nothing is copied.

type (
	// WireRepo is what a landed change is held against, and WireTree one
	// checkout of it.
	WireRepo = wiregraph.Repo
	WireTree = wiregraph.Tree
	// WireNote is a name that no longer reads alike on both ends, and WireSite
	// a line of a file.
	WireNote = wiregraph.Note
	WireSite = wiregraph.Site
	// GitObjects reads what a repository has committed, with no git run.
	GitObjects = wiregraph.Objects
	// Worktree is one checkout of a repository, WorktreeCollision a place where
	// the changes of two meet, and WorktreeCollider what finds them for one.
	// WorktreeMeet is those places with the files each of the two changed.
	Worktree          = wiregraph.Worktree
	WorktreeCollision = wiregraph.Collision
	WorktreeCollider  = wiregraph.Collider
	WorktreeMeet      = wiregraph.Meet
)

// WireConcerns reports a file whose change WireDrift may have something to say
// of, by its name alone.
func WireConcerns(rel string) bool { return wiregraph.Concerns(rel) }

// WireDrift is the first name a landed change took off the wire, or changed
// there, while a file on the other end still has it as it was.
func WireDrift(r WireRepo, ch LandedChange) (WireNote, bool) { return wiregraph.Drift(r, ch) }

// LastCommit reads files as the commit the work tree is on has them, for a
// caller inside a hook: it opens nothing before the first read, and close
// closes what it opened. gitDir and common are the work tree's git directory
// and the one that holds the refs.
func LastCommit(gitDir, common string) (read func(rel string) ([]byte, bool), close func()) {
	return wiregraph.LastCommit(gitDir, common)
}

// FindIncidentFence is the commit that put in a guard the change to rel took
// out, for a caller inside a hook: the first twelve digits of its name and its
// subject, cut to what a clause carries. removed and added are the change's
// old and new texts; gitDir and common are the work tree's git directory and
// the one that holds the refs. It reads the last commits with no git run and
// within fixed bounds of bytes and of time, and false is nothing found.
func FindIncidentFence(gitDir, common, rel string, removed, added []string) (shortSHA, subject string, ok bool) {
	return wiregraph.FindIncidentFence(gitDir, common, rel, removed, added)
}

// OpenGitObjects reads the repository whose common git directory is common.
// Close it after.
func OpenGitObjects(common string) *GitObjects { return wiregraph.OpenObjects(common) }

// GitHead is the branch a work tree is on and its commit.
func GitHead(gitDir, common string) (branch, commit string) { return wiregraph.Head(gitDir, common) }

// Worktrees is every other checkout of a repository, and how many git lists
// whose folder is gone.
func Worktrees(gitDir, common string) (others []Worktree, gone int) {
	return wiregraph.Worktrees(gitDir, common)
}

// NewWorktreeCollider finds what the changes of mine collide with.
func NewWorktreeCollider(o *GitObjects, mine Worktree) *WorktreeCollider {
	return wiregraph.NewCollider(o, mine)
}
