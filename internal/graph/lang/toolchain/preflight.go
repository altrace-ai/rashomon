package toolchain

import (
	"fmt"
	"strings"
)

// PreflightNote returns a compact factual constraint clause ONLY when the
// project has a Dockerfile/manifest floor disagreement, a legacy/strict floor
// (python < 3.10, go < 1.22, java < 17, node < 18, php < 8.1, ruby < 3.1,
// c++ < 20), or a curated v1/legacy lockfile dialect (pydantic 1.x, sqlalchemy
// 1.x, zod 3.x, javax.*, openai 0.x). Modern repos return "".
func PreflightNote(t Tree) string {
	var parts []string
	for _, eco := range Ecosystems() {
		pins := ReadPins(t, eco, ecoProbeFile(eco))
		if d := pins.Disagreements(); len(d) > 0 {
			floor, _ := pins.EffectiveFloor()
			parts = append(parts, fmt.Sprintf("%s pins disagree (%s %s vs %s %s)",
				eco.Name(), d[0].Source, d[0].Version, floor.Source, floor.Version))
			continue
		}
		if f, ok := pins.EffectiveFloor(); ok && isLegacyFloor(eco, f.Version) {
			parts = append(parts, fmt.Sprintf("%s floor %s (%s)", eco.Name(), f.Version, f.Source))
		}
	}
	for _, d := range legacyDialects() {
		if v, src, ok := Resolved(t, d.eco, ecoProbeFile(d.eco), d.pkg); ok && v.Major > 0 && v.Major < d.maxOld {
			parts = append(parts, fmt.Sprintf("%s %s (%s)", d.label, v, src))
		}
	}
	return strings.Join(parts, "; ")
}

type legacyDialect struct {
	eco    Ecosystem
	pkg    string
	label  string
	maxOld int
}

func legacyDialects() []legacyDialect {
	return []legacyDialect{
		{Python, "pydantic", "Pydantic", 2},
		{Python, "sqlalchemy", "SQLAlchemy", 2},
		{Node, "zod", "Zod", 4},
		{Python, "openai", "openai-sdk", 1},
	}
}

func ecoProbeFile(eco Ecosystem) string {
	switch eco {
	case Python:
		return "app.py"
	case Go:
		return "main.go"
	case Node:
		return "index.ts"
	case Java:
		return "App.java"
	case Kotlin:
		return "App.kt"
	case Rust:
		return "src/lib.rs"
	case Cpp:
		return "main.cpp"
	case Ruby:
		return "app.rb"
	case PHP:
		return "index.php"
	}
	return ""
}

func isLegacyFloor(eco Ecosystem, v Version) bool {
	if v.Parts == 0 {
		return false
	}
	switch eco {
	case Python:
		return v.Major < 3 || (v.Major == 3 && v.Minor < 10)
	case Go:
		return v.Major < 1 || (v.Major == 1 && v.Minor < 22)
	case Java, Kotlin:
		return v.Major < 17
	case Node:
		return v.Major < 18
	case PHP:
		return v.Major < 8 || (v.Major == 8 && v.Minor < 1)
	case Ruby:
		return v.Major < 3 || (v.Major == 3 && v.Minor < 1)
	case Cpp:
		return v.Major < 20
	}
	return false
}

// GoUnder122 reports whether the project declares a Go floor strictly below 1.22.
func GoUnder122(t Tree) bool {
	f, ok := ReadPins(t, Go, "main.go").EffectiveFloor()
	return ok && f.Version.Parts > 0 && (f.Version.Major < 1 || (f.Version.Major == 1 && f.Version.Minor < 22))
}
