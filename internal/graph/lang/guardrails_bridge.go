package lang

import (
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/guardrails"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
)

// This file is the neutral half of internal/graph/lang/guardrails: what a
// caller outside internal/graph/lang may ask of a project's generators,
// destructive commands and lockfiles without a word that names a tool
// (LANG-0). The types are aliases, so nothing is copied.

type (
	// ShieldRuling is what one command is known to do, and ShieldDanger its
	// kind.
	ShieldRuling = guardrails.Ruling
	ShieldDanger = guardrails.Danger
)

// The kinds of a ShieldRuling.
const (
	DatabaseReset = guardrails.DatabaseReset
	StackDestroy  = guardrails.StackDestroy
	ApprovalGiven = guardrails.ApprovalGiven
	ExecBoundary  = guardrails.ExecBoundary
)

// MaxGeneratedHead is how much of a file's start GeneratedSource reads.
const MaxGeneratedHead = guardrails.MaxGeneratedHead

// GeneratedSource is the generator that wrote the file relPath, the source a
// change belongs in and the command that writes the file again, false where no
// generator is known or its source is not established. head is the file's first
// bytes, and readFile reads a file by its slash path under root.
func GeneratedSource(head []byte, root, relPath string, readFile func(string) ([]byte, bool)) (tool, source, regenHint string, ok bool) {
	return guardrails.GeneratedSource(head, root, relPath, readFile)
}

// ShieldHint is whether a call may be one the rules below name, from the
// payload's raw tool name and input, with no decode and no allocation.
func ShieldHint(tool, input []byte) bool { return guardrails.ShieldHint(tool, input) }

// CommandRuling is what a command does that no later one takes back, line the
// whole line it stands in.
func CommandRuling(words []string, line string) (ShieldRuling, bool) {
	return guardrails.CommandRuling(words, line)
}

// StackState is what the state beside a command says of how far it reaches, ""
// where nothing is known.
func StackState(read func(string) ([]byte, bool), pushed string) string {
	return guardrails.StackState(read, pushed)
}

// Lockfile is the command that writes the lockfile rel, false for any other
// file.
func Lockfile(rel string) (writer string, ok bool) { return guardrails.Lockfile(rel) }

// BoundarySilenced reports an edit of rel that switches a module boundary's
// check off, and how.
func BoundarySilenced(rel string, before, after []string) (how string, ok bool) {
	return guardrails.BoundarySilenced(rel, before, after)
}

func BoundaryHint(tool, input []byte) bool { return guardrails.BoundaryHint(tool, input) }

func BoundaryRuling(words []string, line string) (ShieldRuling, bool) {
	return guardrails.BoundaryRuling(words, line)
}

func BoundaryLineRuling(line string) (ShieldRuling, bool) {
	return guardrails.BoundaryLineRuling(line)
}

func BoundaryEdit(rel string, before, after []string) (how string, ok bool) {
	return guardrails.BoundaryEdit(rel, before, after)
}

func IsHostEscapePath(raw string) bool            { return guardrails.IsHostEscapePath(raw) }
func IsOutOfRootBoundary(raw string) bool         { return guardrails.IsOutOfRootBoundary(raw) }
func ExpandHostPath(home, cwd, raw string) string { return guardrails.ExpandHostPath(home, cwd, raw) }
func IsPythonStartupFile(base string) bool        { return guardrails.IsPythonStartupFile(base) }
func IsNPMPackageFile(base string) bool           { return guardrails.IsNPMPackageFile(base) }
func IsNPMLockFile(base string) bool              { return guardrails.IsNPMLockFile(base) }
func IsNPMInstallHook(name string) bool           { return guardrails.IsNPMInstallHook(name) }
func IsBiDiAuditExt(ext string) bool              { return guardrails.IsBiDiAuditExt(ext) }
func IsEcosystemManifestOrLock(base string) bool  { return guardrails.IsEcosystemManifestOrLock(base) }
func EcosystemFileKind(base string) (string, string) {
	return guardrails.EcosystemFileKind(base)
}
func NormalizeJSONC(raw []byte) []byte           { return guardrails.NormalizeJSONC(raw) }
func IsRemoteBaseURLValue(name, val string) bool { return guardrails.IsRemoteBaseURLValue(name, val) }
func UnpinnedActionRef(line string) string       { return guardrails.UnpinnedActionRef(line) }
func CompanionPackages(eco Ecosystem, pkg string) []string {
	return toolchain.CompanionPackages(eco, pkg)
}
