package receipt

import "slices"

// TypeVerify is the type of a checkpoint, the one record a receipt names.
const TypeVerify = "verify"

// nonVerifyTypes is every other kind of record rashomon's store holds or has a
// name for, sorted (IsKnownNonVerifyType searches it). A kind the store gains
// is added here with it, or TestEveryStoreKindIsKnown fails: a reader built
// without it takes a genuine record for one of a later version.
var nonVerifyTypes = [...]string{
	"after_hit", "batch", "compact", "conflict_check", "coverage", "declaration", "directive", "execution",
	"forgotten_host", "gap", "human", "instructions", "model", "outcome_join", "plan_check", "pretool_denied",
	"prompt", "session", "spec_event", "subagent", "task", "terminal", "then_check", "turn_cost", "turn_end",
	"unitbrief_miss", "write_observed",
}

// NonVerifyTypes is the kinds of record that are no checkpoint, sorted. A
// fresh slice each call.
func NonVerifyTypes() []string { return slices.Clone(nonVerifyTypes[:]) }

// IsKnownNonVerifyType reports whether recordType is one of them, as written:
// a kind in capitals is no kind.
func IsKnownNonVerifyType(recordType string) bool {
	_, ok := slices.BinarySearch(nonVerifyTypes[:], recordType)
	return ok
}
