package episode

import (
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// KindRule is what a kind needs beyond its detector (LEARNING.md, section
// 4.2). Recurrence has no function of its own: it is the kind's detector,
// run over the window, emitting an episode whose key is k (Recurred).
type KindRule interface {
	Kind() Kind
	// Opportunity is whether the step gives the session the chance to make
	// this mistake again: the preventive predicate of section 4.4, in the
	// key's own fields.
	Opportunity(k Key, s StepView) bool
}

// StepView is one step of a window and the window it is in. The window is
// carried, not the step alone, because a kind's predicate may read the
// calls and results around the step (a failure is a result joined to its
// call), and a detector's own comparison (a retry loop's raw input) is not
// in the key. Views makes them; the zero StepView is no step.
type StepView struct {
	w *window
	i int
}

// window is a session's steps joined into acts, shared by its views.
type window struct {
	s    *session
	call map[int]int // step index of a call to its act
	end  map[int]int // step index of a result to its act
}

// Views makes one StepView for each of steps; root is Options.Root.
func Views(steps []trace.Step, root string) []StepView {
	s := view(steps, root)
	w := &window{s: s, call: make(map[int]int, len(s.acts)), end: make(map[int]int, len(s.acts))}
	for i := range s.acts {
		w.call[s.acts[i].step] = i
		if s.acts[i].result != nil {
			w.end[s.acts[i].end] = i
		}
	}
	out := make([]StepView, len(steps))
	for i := range out {
		out[i] = StepView{w: w, i: i}
	}
	return out
}

// Index is the step's index in the steps the views were made of.
func (v StepView) Index() int { return v.i }

// Steps are all the steps of the window.
func (v StepView) Steps() []trace.Step {
	if v.w == nil {
		return nil
	}
	return v.w.s.steps
}

// Act is the signature of the main-session act whose call is this step, and
// whether there is one: a result, words, or a side session's call has none.
func (v StepView) Act() (ActSig, bool) {
	a := v.called()
	if a == nil {
		return ActSig{}, false
	}
	return a.sig, true
}

// called is the main-session act whose call is this step, nil when none.
func (v StepView) called() *act { return v.act(func(w *window) map[int]int { return w.call }) }

// resulted is the main-session act whose result is this step, nil when none.
func (v StepView) resulted() *act { return v.act(func(w *window) map[int]int { return w.end }) }

func (v StepView) act(by func(*window) map[int]int) *act {
	if v.w == nil {
		return nil
	}
	j, ok := by(v.w)[v.i]
	if !ok || v.w.s.acts[j].side {
		return nil
	}
	return &v.w.s.acts[j]
}

// inScope is whether one of paths is under sc.Dir with extension sc.Ext; the
// zero scope is the whole repository, so every act is in it.
func inScope(paths []string, sc Scope) bool {
	if sc == (Scope{}) {
		return true
	}
	return slices.ContainsFunc(paths, func(p string) bool {
		if sc.Dir != "" && p != sc.Dir && !strings.HasPrefix(p, sc.Dir+"/") {
			return false
		}
		return sc.Ext == "" || path.Ext(p) == sc.Ext
	})
}

// The five session kinds' rules (section 4.4). None holds state.
type (
	actFailureRule      struct{}
	checkRegressionRule struct{}
	correctionRule      struct{}
	selfRevertRule      struct{}
	retryLoopRule       struct{}
)

func (actFailureRule) Kind() Kind      { return ActFailure }
func (checkRegressionRule) Kind() Kind { return CheckRegression }
func (correctionRule) Kind() Kind      { return Correction }
func (selfRevertRule) Kind() Kind      { return SelfRevert }
func (retryLoopRule) Kind() Kind       { return RetryLoop }

// An act matching K.Act in K.Scope.
func (actFailureRule) Opportunity(k Key, s StepView) bool { return actInScope(k, s.called()) }

// An edit in K.Scope, run or not: the share of edits that a run of K.Act
// followed is the check rate, which section 8.2 reads.
func (checkRegressionRule) Opportunity(k Key, s StepView) bool { return editInScope(k, s.called()) }

// The full act, not its class: recurrence is key equality, and the key
// holds the whole act.
func (correctionRule) Opportunity(k Key, s StepView) bool { return actInScope(k, s.called()) }

// An edit in K.Scope.
func (selfRevertRule) Opportunity(k Key, s StepView) bool { return editInScope(k, s.called()) }

// A failure of an act matching K.Act in K.Scope: the result step of one.
func (retryLoopRule) Opportunity(k Key, s StepView) bool {
	a := s.resulted()
	return a != nil && a.failed() && actInScope(k, a)
}

func actInScope(k Key, a *act) bool { return a != nil && a.sig == k.Act && inScope(a.paths, k.Scope) }

func editInScope(k Key, a *act) bool { return a != nil && a.edits() && inScope(a.paths, k.Scope) }

// OldRule is whether k names a failure by the fingerprint of another rule than
// this build's. It still fires and recurs where this build knows that rule
// (NamesEpisode); DeadRule is the rest.
func (k Key) OldRule() bool { return k.FP != "" && k.FPV != FingerprintVersion }

// DeadRule is whether k names a failure by a rule this build does not know: no
// failure read now can be told to be it, so nothing fires on it and no
// recurrence of it can be seen.
func (k Key) DeadRule() bool {
	_, known := DigestFor(k.FPV, "")
	return k.FP != "" && !known
}

// Names is whether an episode of key e, whose masked line is template, is the
// mistake k names: the same key but for the fingerprint, and the same
// fingerprint, or, where the two are of different rules, k's own rule's digest
// of the line. Two keys with no fingerprint are of no rule.
func (k Key) Names(e Key, template string) bool {
	if k.unprinted() != e.unprinted() {
		return false
	}
	if k.FPV == e.FPV || k.FP == "" || e.FP == "" {
		return k.FP == e.FP
	}
	d, known := DigestFor(k.FPV, template)
	return known && template != "" && d == k.FP
}

// unprinted is k without its fingerprint.
func (k Key) unprinted() Key {
	k.FP, k.FPV = "", 0
	return k
}

// NamesEpisode is whether e is the mistake k names (Names), or, for a key of
// version 2, whether that rule could have named e so: it chose its line among
// those no passing run had printed, so its key may be of another line of the
// same failure than e's. Where e holds those lines they alone decide, as they
// do at the hook (FailureMatch): e's own line may be one that opens every
// failure (isLowSignalV2).
func (k Key) NamesEpisode(e Episode) bool {
	if k.FPV == historyVersion && k.FP != "" && len(e.OldFPs) > 0 {
		return k.unprinted() == e.Key.unprinted() && slices.Contains(e.OldFPs, k.FP)
	}
	return k.Names(e.Key, e.Template)
}

// FailureMatch is whether s is the answer to a failed act (not a refusal,
// which is a correction's) of the kind k names, in k's scope, and, when k
// carries a fingerprint of the failure, with that fingerprint under the rule
// k is of (DigestsFor; a key of a rule this build does not know never
// matches). It is the corrective mode's trigger (section 4.4): the first
// failure matching the key.
func FailureMatch(k Key, s StepView) bool {
	a := s.resulted()
	if a == nil || !a.failed() || !actInScope(k, a) {
		return false
	}
	return k.FP == "" || slices.Contains(DigestsFor(k.FPV, a.result), k.FP)
}

// Kinds registered by other packages (a kind that reads a richer source
// registers with the package that holds its detector's input). The table is
// built by the first Register, so a binary that registers none pays nothing
// at start-up.
var (
	regMu      sync.Mutex
	registered map[Kind]KindRule
)

// Register adds a kind's rule. It panics on a nil rule, an empty kind, a
// kind of this package or a kind already registered, as a second rule for one
// kind is a programming error.
func Register(r KindRule) {
	if r == nil || r.Kind() == "" {
		panic("episode: Register of a nil rule or an empty kind")
	}
	regMu.Lock()
	defer regMu.Unlock()
	if _, ok := builtin(r.Kind()); ok || registered[r.Kind()] != nil {
		panic("episode: a rule for " + string(r.Kind()) + " is already registered")
	}
	if registered == nil {
		registered = map[Kind]KindRule{}
	}
	registered[r.Kind()] = r
}

// builtin is the rule of one of the five session kinds. A switch over empty
// structs, so it allocates nothing, at start-up or when called.
func builtin(k Kind) (KindRule, bool) {
	switch k {
	case ActFailure:
		return actFailureRule{}, true
	case CheckRegression:
		return checkRegressionRule{}, true
	case Correction:
		return correctionRule{}, true
	case SelfRevert:
		return selfRevertRule{}, true
	case RetryLoop:
		return retryLoopRule{}, true
	}
	return nil, false
}

// RuleFor is the rule registered for kind k, and whether there is one.
func RuleFor(k Kind) (KindRule, bool) {
	if r, ok := builtin(k); ok {
		return r, true
	}
	regMu.Lock()
	defer regMu.Unlock()
	r, ok := registered[k]
	return r, ok
}

// Kinds are the kinds with a rule: the five session kinds, then the
// registered ones in name order.
func Kinds() []Kind {
	out := []Kind{ActFailure, CheckRegression, Correction, SelfRevert, RetryLoop}
	regMu.Lock()
	defer regMu.Unlock()
	rest := make([]Kind, 0, len(registered))
	for k := range registered {
		rest = append(rest, k)
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// Recurred is whether the kind's detector, run over steps, emits an episode
// that is the mistake k names (NamesEpisode) and which begins after the step trigger,
// and the step that shows it (its first evidence). It is the recurrence of
// every kind in section 4.4: a key of another V, or of a fingerprint rule this
// build does not know, never recurs.
func Recurred(k Key, steps []trace.Step, trigger int, o Options) (int, bool) {
	for _, e := range Detect(steps, o) {
		if e.From <= trigger || !k.NamesEpisode(e) {
			continue
		}
		if len(e.Evidence) > 0 {
			return e.Evidence[0], true
		}
		return e.From, true
	}
	return 0, false
}
