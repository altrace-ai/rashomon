package graphview

import (
	"slices"
	"sort"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"
)

// The most of each kind the summary of the code alone lists. What is over is
// counted, so a large repository adds a few KiB to a page and no more.
const (
	maxHubs          = 8
	maxLangs         = 16
	maxShared        = 12
	maxSharedIn      = 3
	maxUnclaimed     = 12
	maxRefusedSample = 10
	maxLeftOutSample = 10
	maxRuntimes      = 10
	maxDisagree      = 3
)

// LangCount is how much of the code is in one language, tests left out where
// they are held apart (Summary).
type LangCount struct {
	Lang  string `json:"lang"`
	Units int    `json:"units"`
	Files int    `json:"files,omitempty"`
}

// ExtCount is how many source files of one ending no reader covers.
type ExtCount struct {
	Ext   string `json:"ext"`
	Files int    `json:"files"`
}

// RefusalNote is one file a reader was handed and could not index.
type RefusalNote struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Reason string `json:"reason"`
}

// LeftDirNote is one directory the index was not made from.
type LeftDirNote struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// RuntimeInfo is the version of one runtime the project's files pin.
type RuntimeInfo struct {
	Name string `json:"name"`
	// Floor is the lowest version the code has to run on, and Source the
	// file that states it, both "" where only an edition is stated.
	Floor         string `json:"floor,omitempty"`
	Source        string `json:"source,omitempty"`
	Edition       int    `json:"edition,omitempty"`
	EditionSource string `json:"editionSource,omitempty"`
	// Disagree is the pins of another version, each "<file> <version>", and
	// MoreDisagree how many are over what it holds.
	Disagree     []string `json:"disagree,omitempty"`
	MoreDisagree int      `json:"moreDisagree,omitempty"`
}

// SharedContract is one route, table or topic and the units that hold it.
type SharedContract struct {
	Kind  string   `json:"kind"`
	Name  string   `json:"name"`
	Units int      `json:"units"`
	In    []string `json:"in"` // the first of them by name
}

// Completeness is what the index holds of the project, and what it does not.
// A caller hands Complete one that holds what a look at the disk found, which
// this package does not take: SourceFiles to Preflight, and LangName.
type Completeness struct {
	Langs     []LangCount `json:"langs,omitempty"`
	MoreLangs int         `json:"moreLangs,omitempty"`
	// Contracts names those most units share first. CrossUnit is how many
	// are held by two units or more.
	Contracts     []SharedContract `json:"contracts,omitempty"`
	MoreContracts int              `json:"moreContracts,omitempty"`
	CrossUnit     int              `json:"crossUnit,omitempty"`

	IndexedFiles  int           `json:"indexedFiles,omitempty"`
	Refused       int           `json:"refused,omitempty"`
	RefusedSample []RefusalNote `json:"refusedSample,omitempty"`
	LeftOut       int           `json:"leftOut,omitempty"`
	LeftOutSample []LeftDirNote `json:"leftOutSample,omitempty"`

	// SourceFiles is how many source files the look at the disk met,
	// UnclaimedFiles how many of them no reader covers, and ScanTruncated
	// says the look stopped at its bound, so both are at least that many.
	SourceFiles    int           `json:"sourceFiles,omitempty"`
	UnclaimedFiles int           `json:"unclaimedFiles,omitempty"`
	UnclaimedExts  []ExtCount    `json:"unclaimedExts,omitempty"`
	MoreExts       int           `json:"moreExts,omitempty"`
	ScanTruncated  bool          `json:"scanTruncated,omitempty"`
	Runtimes       []RuntimeInfo `json:"runtimes,omitempty"`
	Preflight      string        `json:"preflight,omitempty"`

	// LangName is the printed name of a language's key, nil to print the key.
	LangName func(string) string `json:"-"`
}

// Complete is what f's index and its header hold, with what seen, which may be
// nil, found on disk. Every list is cut to its bound and every word cleaned.
// seen is not changed.
func Complete(f Facts, hdr graph.Header, seen *Completeness) *Completeness {
	c := Completeness{}
	if seen != nil {
		c = *seen
	}
	name := c.LangName
	c.LangName = nil
	langs := f.unitsByLang(name)
	c.Langs, c.MoreLangs = first(langs, maxLangs), max(0, len(langs)-maxLangs)
	all := f.shared()
	c.Contracts, c.MoreContracts, c.CrossUnit = first(all, maxShared), max(0, len(all)-maxShared), 0
	for _, s := range all {
		if s.Units > 1 {
			c.CrossUnit++
		}
	}
	c.IndexedFiles = len(f.deps.Files)
	c.Refused, c.RefusedSample = max(hdr.Refused, len(hdr.RefusedFiles)), nil
	for _, r := range first(hdr.RefusedFiles, maxRefusedSample) {
		c.RefusedSample = append(c.RefusedSample, RefusalNote{Path: pagetext.Clean(r.Path, 120), Line: r.Line, Reason: pagetext.Clean(r.Reason, 160)})
	}
	c.LeftOut, c.LeftOutSample = max(hdr.LeftOut, len(hdr.LeftOutDirs)), nil
	for _, l := range first(hdr.LeftOutDirs, maxLeftOutSample) {
		c.LeftOutSample = append(c.LeftOutSample, LeftDirNote{Path: pagetext.Clean(l.Path, 120), Why: pagetext.Clean(l.Why, 160)})
	}
	c.MoreExts = max(0, len(c.UnclaimedExts)-maxUnclaimed)
	c.UnclaimedExts = slices.Clone(first(c.UnclaimedExts, maxUnclaimed))
	for i := range c.UnclaimedExts {
		c.UnclaimedExts[i].Ext = pagetext.Clean(c.UnclaimedExts[i].Ext, 20)
	}
	c.Runtimes = slices.Clone(first(c.Runtimes, maxRuntimes))
	for i := range c.Runtimes {
		c.Runtimes[i] = c.Runtimes[i].clean()
	}
	c.Preflight = pagetext.Clean(c.Preflight, 240)
	return &c
}

// clean is r fit for the page.
func (r RuntimeInfo) clean() RuntimeInfo {
	r.Name, r.Floor = pagetext.Clean(r.Name, 40), pagetext.Clean(r.Floor, 40)
	r.Source, r.EditionSource = pagetext.Clean(r.Source, 120), pagetext.Clean(r.EditionSource, 120)
	r.MoreDisagree = max(0, len(r.Disagree)-maxDisagree)
	r.Disagree = slices.Clone(first(r.Disagree, maxDisagree))
	for i := range r.Disagree {
		r.Disagree[i] = pagetext.Clean(r.Disagree[i], 140)
	}
	return r
}

// langSet is what the index holds in one language: its units, and its files
// by the unit each counts to.
type langSet struct {
	units map[string]bool
	files map[string]int
}

// langsOf is the units and the files of g by language. A file's own directory
// is a unit of its language, as DepsOf has it.
func langsOf(g *graph.Store, rev graph.Rev) map[string]langSet {
	out := map[string]langSet{}
	of := func(l string) langSet {
		if out[l].units == nil {
			out[l] = langSet{units: map[string]bool{}, files: map[string]int{}}
		}
		return out[l]
	}
	for _, n := range g.Nodes(rev) {
		if l := langOf(n.ID); l != "" {
			if u, ok := UnitOfID(n.ID); ok {
				of(l).units[u] = true
			}
		}
	}
	for _, e := range g.EdgesByPred(rev, graph.Contains) {
		l := langOf(e.Src)
		dir, ok := UnitOfID(e.Dst)
		if l == "" || !ok {
			continue
		}
		of(l).units[dir] = true
		of(l).files[dir]++
	}
	return out
}

// unitsByLang is the languages of the units Summary counts, the one of the
// most units first. A directory that holds two languages counts to both.
func (f Facts) unitsByLang(name func(string) string) []LangCount {
	apart := f.deps.production()
	var out []LangCount
	for l, set := range f.langs {
		c := LangCount{Lang: l}
		if name != nil {
			c.Lang = name(l)
		}
		c.Lang = pagetext.Clean(c.Lang, 40)
		for u := range set.units {
			if !apart || !IsTest(u) {
				c.Units++
				c.Files += set.files[u]
			}
		}
		if c.Units > 0 {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Units != out[j].Units {
			return out[i].Units > out[j].Units
		}
		return out[i].Lang < out[j].Lang
	})
	return out
}

// shared is every contract the units Summary counts hold, those of the most
// units first, and of as many units each kind in turn, so that a hundred
// routes do not leave out every table. A route is one unit's own: two services
// that each serve GET /health serve two.
func (f Facts) shared() []SharedContract {
	type key struct{ kind, name, server string }
	apart := f.deps.production()
	holders := map[key]map[string]bool{}
	for u, cs := range f.contracts {
		if apart && IsTest(u) {
			continue
		}
		for _, c := range cs {
			k := key{kind: c.Kind, name: c.Name}
			if c.Kind == "route" {
				k.server = u
			}
			if holders[k] == nil {
				holders[k] = map[string]bool{}
			}
			holders[k][u] = true
		}
	}
	out := make([]SharedContract, 0, len(holders))
	for k, us := range holders {
		s := SharedContract{Kind: k.kind, Name: k.name, Units: len(us)}
		for _, u := range first(sorted(us), maxSharedIn) {
			s.In = append(s.In, unitLabel(u))
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Units != b.Units {
			return a.Units > b.Units
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind+" "+a.In[0] < b.Kind+" "+b.In[0]
	})
	turn, at := map[string]int{}, make(map[int][]SharedContract, len(out))
	for _, s := range out {
		at[turn[s.Kind]] = append(at[turn[s.Kind]], s)
		turn[s.Kind]++
	}
	inTurn := make([]SharedContract, 0, len(out))
	for i := range len(at) {
		slices.SortStableFunc(at[i], func(a, b SharedContract) int { return kindOrder(a.Kind) - kindOrder(b.Kind) })
		inTurn = append(inTurn, at[i]...)
	}
	sort.SliceStable(inTurn, func(i, j int) bool { return inTurn[i].Units > inTurn[j].Units })
	return inTurn
}

// kindOrder is the place of a kind among those of one turn.
func kindOrder(kind string) int {
	switch kind {
	case "table":
		return 0
	case "topic":
		return 1
	case "route":
		return 2
	}
	return -1
}
