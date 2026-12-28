package learn

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// Delivery at a trigger (docs/autosteer/LEARNING.md, sections 6.1 and 7.1).
// Everything here is a pure function of its arguments and, for the arm alone
// (HeldBack), the holdout's opt-in: the clock, the files and the transcript
// are the caller's, which is the command, since the hook links no learner
// (TestP6_HookAndStoreImportNoLearner).

// Event is the call a hook has just seen, as the lesson rules read it: the
// call's step, and its result's when the call ended, in the agent-neutral
// form the detectors read (the command makes it from the payload, so this
// package names no agent). The views are made once for all the lessons a
// call is matched against.
type Event struct {
	views []episode.StepView
}

// NewEvent is the event of steps, the call and its result, with root the
// directory paths are made relative to (episode.Options.Root).
func NewEvent(steps []trace.Step, root string) Event {
	return Event{views: episode.Views(steps, root)}
}

// Trigger is whether ls fires at ev. A preventive lesson fires at an
// opportunity of its key's kind (section 4.4: the kind rule's predicate, in
// the key's own fields); a corrective one at a failure matching its key
// (episode.FailureMatch). It says nothing of whether the lesson was given
// before: a trigger fires the same way in both arms, because it reads only
// what happened before the lesson could act (section 7.1), and the first
// firing is the caller's to find (Armed). A lesson with no key, or a key of
// another version, or of a kind with no rule, never fires.
func Trigger(ls Lesson, ev Event) bool {
	k := ls.Key
	if k == nil || k.V != episode.KeyVersion {
		return false
	}
	if ls.Mode == ModeCorrective {
		return slices.ContainsFunc(ev.views, func(v episode.StepView) bool { return episode.FailureMatch(*k, v) })
	}
	r, ok := episode.RuleFor(k.Kind)
	if !ok {
		return false
	}
	return slices.ContainsFunc(ev.views, func(v episode.StepView) bool { return r.Opportunity(*k, v) })
}

// keyOf is the key an imported row may carry: its own when it is of the
// current version, of a kind with a rule and short enough to be a key, else
// none, so the row is a plain-text lesson and the prompt path's.
func keyOf(ls Lesson) *episode.Key {
	k := ls.Key
	if k == nil || k.V != episode.KeyVersion {
		return nil
	}
	if _, ok := episode.RuleFor(k.Kind); !ok {
		return nil
	}
	for _, s := range [...]string{string(k.Kind), k.Act.Program, k.Act.Verb, k.Scope.Dir, k.Scope.Ext, k.Detail, k.FP} {
		if len(s) > maxKeyField {
			return nil
		}
	}
	c := *k
	return &c
}

// maxKeyField is the longest string a lesson's key may hold.
const maxKeyField = 256

// modeOf is the mode an imported row keeps: corrective when it says so,
// otherwise preventive for a lesson with a key, and none for one without.
func modeOf(ls Lesson) string {
	switch {
	case keyOf(ls) == nil:
		return ""
	case ls.Mode == ModeCorrective:
		return ModeCorrective
	}
	return ModePreventive
}

// The holdout shares of section 8.1, in percent of the (lesson, session)
// pairs of a tier. By default no pair of a lesson that is given is held back
// (Ruling 1A), and all of one that is not are (parked and demoted, which
// active.json does not hold, are here for a caller that asks).
const (
	holdoutProbation = 0
	holdoutProven    = 0
)

// The shares of a lab that measures lessons against a held-out arm: equal
// arms on probation, one in ten of proven. Only envHoldout "on" asks for them.
const (
	optInHoldoutProbation = 50
	optInHoldoutProven    = 10
)

// envHoldout is the hook's own switch for the field holdout (hook.EnvHoldout),
// named again here since the hook and the learner do not import each other.
const envHoldout = "RASHOMON_HOLDOUT"

// HeldBack is the per-pair arm (section 8.1): whether the pair of ls and
// session is in the arm that is not given the note. With no opt-in it is
// false for every lesson that is given. With one it is a function of the
// lesson's id, the session and the lesson's tier alone, so it is fixed for
// the session (a lesson changes tier between sessions, when a person runs
// the learn verbs, not within one) and needs no source of randomness: the
// hash of the pair is the draw. A re-delivery after a compaction asks the
// same question and gets the same answer (section 6.1). The opt-in is the
// word "on" exactly: any other value is none.
func HeldBack(ls Lesson, session string) bool {
	probation, proven := holdoutProbation, holdoutProven
	if os.Getenv(envHoldout) == "on" {
		probation, proven = optInHoldoutProbation, optInHoldoutProven
	}
	share := 100
	switch ls.Tier {
	case TierProbation:
		share = probation
	case TierProven:
		share = proven
	}
	h := sha256.Sum256([]byte("learn-arm/1\x00" + ls.ID + "\x00" + session))
	return int(binary.BigEndian.Uint32(h[:4])%100) < share
}

// MaxProbation is the most lessons on probation a repository has in play at
// one time (section 6.1): what unproven lessons may spend of the note
// budget is bounded by it.
const MaxProbation = 5

// OnTrial is the lessons the trigger path may give from a: every proven
// row, then at most MaxProbation of the probation rows. The offline fit's
// expected effect would rank them (section 6.1) and is not in this build,
// so the order is a stable one: the first approved, ties by id, so the same
// lessons stay on probation until one moves tier. One whose key an earlier
// fingerprint rule made comes after every one of this rule's: it still fires,
// and takes a place only where one is left. A lesson whose key this build
// cannot tell is on no trial (Silent): no session could move its tier, so it
// would hold its place for good.
func OnTrial(a Active) []Lesson {
	var proven, probation []Lesson
	for _, ls := range a.Lessons {
		if ls.ApprovedUnixMS == 0 || ls.Key == nil || ls.Silent() {
			continue
		}
		switch ls.Tier {
		case TierProven:
			proven = append(proven, ls)
		case TierProbation:
			probation = append(probation, ls)
		}
	}
	older := func(ls Lesson) int {
		if ls.Key.OldRule() {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(probation, func(x, y Lesson) int {
		return cmp.Or(older(x)-older(y), cmp.Compare(x.ApprovedUnixMS, y.ApprovedUnixMS), strings.Compare(x.ID, y.ID))
	})
	return append(proven, probation[:min(len(probation), MaxProbation)]...)
}

// Silent is whether ls is never given because its key names a failure by a
// rule this build does not know (episode.Key.DeadRule): a corrective lesson,
// which waits for that failure, and a preventive one not yet proven, whose
// effect no session can show. A proven preventive one fires on its act, as
// before.
func (ls Lesson) Silent() bool {
	return ls.Key != nil && ls.Key.DeadRule() && (ls.Mode == ModeCorrective || ls.Tier != TierProven)
}

// epochMark separates a lesson's id from the compaction it was given after,
// in the key of its steer line. It is outside the id form (idForm), so no
// id holds it.
const epochMark = "#"

// DeliveryKey is the key a lesson's note is given under: its id before any
// compaction (epoch ""), and the id with the compaction's mark after one, so
// a lesson given again after a compaction is a line of its own, and the
// lines before it still say it was given (section 6.1, re-delivery).
func DeliveryKey(id, epoch string) string {
	if epoch == "" {
		return id
	}
	return id + epochMark + epoch
}

// BaseID is the lesson id a delivery key names: DeliveryKey's inverse, and
// the key itself when it holds no mark (and for UncheckedKey, whose mark
// leads).
func BaseID(key string) string {
	if i := strings.Index(key, epochMark); i > 0 {
		return key[:i]
	}
	return key
}

// Armed is whether the lesson named id may be given at its next trigger in
// the epoch it is read in: given is Delivered's set, and no line under the
// epoch's key says it was given (or withheld by its arm) since the last
// compaction. A compaction re-arms every lesson given before it, and
// nothing else does. With no epoch the caller read no compaction: there was
// none, or its mark was not read (a transcript that is gone, a boundary
// further back than the tail that is read). A lesson given after an earlier
// compaction then has its line under that epoch's key and none under its
// bare id, so with no epoch a line under any key of the id (BaseID) says it
// was given, and a mark that is not read re-arms nothing (HD6-1).
func Armed(given map[string]bool, id, epoch string) bool {
	if given[DeliveryKey(id, epoch)] {
		return false
	}
	if epoch != "" {
		return true
	}
	for key, was := range given {
		if was && BaseID(key) == id {
			return false
		}
	}
	return true
}

// Delivery is a lesson's finding at a trigger: the note, which renders as at
// the prompt (Message), under its delivery key, with the pair's arm drawn
// (HeldBack) and the router told, so a withheld note is decided and charged
// as a given one and written suppressed arm_off. afterSeq is the last record
// seq the decision saw. It is false when the lesson's text cannot arrive.
func Delivery(ls Lesson, epoch, session string, afterSeq int64) (steer.Finding, bool) {
	m, err := Message(ls)
	if err != nil {
		return steer.Finding{}, false
	}
	f := steer.Finding{Pattern: pattern.LearnedFact, Kind: steer.Kind(ls.DeliveryKind()), StopForm: steer.StopFormNone, AfterSeq: afterSeq,
		Key: DeliveryKey(ls.ID, epoch), MaxLevel: steer.LevelNudge, Message: m, ArmOff: HeldBack(ls, session)}
	if p, ok := pattern.Priority(pattern.LearnedFact); ok {
		f.Priority = p
	}
	return f, true
}
