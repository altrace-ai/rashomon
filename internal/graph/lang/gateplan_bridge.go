package lang

import "github.com/altrace-ai/rashomon/v2/internal/graph/lang/gateplan"

// Gateplan bridge: keeps language-specific manifest, suffix, and toolchain
// rules for merge planning inside internal/graph/lang (LANG-0).
type (
	GatePlanStep      = gateplan.PlanStep
	GatePlanCallbacks = gateplan.Callbacks
)

func GatePlanIsDoc(f string) bool { return gateplan.IsDoc(f) }

func GatePlanPrepareSteps(cb GatePlanCallbacks, changed []string) []GatePlanStep {
	return gateplan.PrepareSteps(cb, changed)
}

func GatePlanBuildSteps(cb GatePlanCallbacks, code, prepareIDs []string) ([]GatePlanStep, string, string) {
	return gateplan.BuildSteps(cb, code, prepareIDs)
}

func GatePlanTestSteps(cb GatePlanCallbacks, code, beforeIDs []string) []GatePlanStep {
	return gateplan.TestSteps(cb, code, beforeIDs)
}

func GatePlanPackageManifestName() string { return gateplan.PackageManifestName() }
