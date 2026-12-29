package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"

// This file is toolchain_bridge.go's half for what a project has installed: the
// version of a package a file imports, and what the file asks of it that it
// does not have. Every word that names a language or a library stays behind it.

// ResolvedDep is the version one file of a project gives a package.
type ResolvedDep = toolchain.ResolvedDep

// ManifestPinKind is the kind of the pin that is the floor a project declares
// it supports.
const ManifestPinKind = toolchain.Manifest

// ResolvePackage is the version of the package pkg, as an import of the source
// file rel names it, that rel gets: what is installed, else what a lockfile
// has, else what a manifest asks for. It reads what that one answer needs.
func ResolvePackage(t ProjectTree, eco Ecosystem, rel, pkg string) (ResolvedDep, bool) {
	return toolchain.ResolvePackage(t, eco, rel, pkg)
}

// ScanSurface is what a change asks of an installed package that the package
// does not have. It reads nothing for a file that imports none, and opens no
// connection.
func ScanSurface(t ProjectTree, ch LandedChange) []ToolchainNote { return toolchain.ScanSurface(t, ch) }

// ExtractImportNames is the packages the source file rel imports, by the names
// ResolvePackage takes, none for a language whose imports do not name one.
func ExtractImportNames(rel string, src []byte) []string { return toolchain.ImportNames(rel, src) }

// IsLegacyFloor reports whether v is an old floor of eco's runtime, one worth
// saying before an edit.
func IsLegacyFloor(eco Ecosystem, v RuntimeVersion) bool { return toolchain.IsLegacyFloor(eco, v) }
