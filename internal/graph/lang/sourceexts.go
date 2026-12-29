package lang

import (
	"path"
	"slices"
	"strings"
)

// sourceExts are the file extensions that Day-0 source scanning counts when
// a repository has no index yet. Kept here under internal/graph/lang so
// LANG-0 has a single place for language extension lists.
var sourceExts = [...]string{
	".c", ".cc", ".cpp", ".cs", ".ex", ".go", ".java", ".js", ".jsx", ".kt", ".kts",
	".php", ".py", ".rb", ".rs", ".scala", ".sh", ".sql", ".swift", ".ts", ".tsx",
}

// IsSourceExt reports whether ext (lowercase, with leading dot) names a
// source file counted by Day-0 repository scanning.
func IsSourceExt(ext string) bool {
	return slices.Contains(sourceExts[:], ext)
}

// unclaimedExts are the source extensions a repository may hold with no
// registered reader, in the form CanonicalSourceExt gives. An index counts the
// files of those that none claims (graph.Header.Unclaimed); one a reader is
// registered for later stops being counted with no edit here.
var unclaimedExts = [...]string{
	".scala", ".kt", ".kts", ".groovy", ".clj", ".swift", ".cs", ".dart", ".ex",
	".exs", ".erl", ".hs", ".lua", ".r", ".R", ".jl", ".zig",
}

// TrackableUnclaimedExts is every extension an index counts the files of
// where no reader claims them. The slice is the caller's own.
func TrackableUnclaimedExts() []string { return slices.Clone(unclaimedExts[:]) }

// IsTrackableUnclaimedExt reports whether ext, with its leading dot and in
// any case, is one of TrackableUnclaimedExts.
func IsTrackableUnclaimedExt(ext string) bool {
	return slices.Contains(unclaimedExts[:], CanonicalSourceExt(ext))
}

// IsTrackableUnclaimedPath reports whether the file at rel, a slash path, is
// counted where no reader claims it: one of a tracked extension that is not a
// Gradle or Zig build script, which configures a build and is no part of the
// program the build makes. One can still call the build's own code (buildSrc);
// such a call is not told of.
func IsTrackableUnclaimedPath(rel string) bool {
	if base := strings.ToLower(path.Base(rel)); base == "build.zig" || strings.HasSuffix(base, ".gradle.kts") {
		return false
	}
	return IsTrackableUnclaimedExt(path.Ext(rel))
}

// CanonicalSourceExt is the one spelling an extension is counted under: ".R"
// as it is, since R sources are written with both and each is counted apart,
// and every other in lower case.
func CanonicalSourceExt(ext string) string {
	if ext == ".R" {
		return ext
	}
	return strings.ToLower(ext)
}

// PeerUnclaimedExts is the extensions of the files that can call or refer to
// a symbol of the language lang though they are of another, because both
// build into one program or, for C and C++, because the other calls into it
// through its foreign function interface: with such files unread, no caller
// found is no proof of none. nil for a language with no such peer, so a stray
// file of an unrelated one makes no count unknown.
func PeerUnclaimedExts(lang string) []string {
	switch lang {
	case "java":
		return []string{".scala", ".kt", ".kts", ".groovy", ".clj"}
	case "scala":
		return []string{".java", ".kt", ".kts", ".groovy", ".clj"}
	case "kotlin":
		return []string{".java", ".scala", ".groovy", ".clj"}
	case "cpp":
		return []string{".zig", ".swift", ".cs", ".dart", ".kt", ".lua", ".hs", ".jl"}
	}
	return nil
}
