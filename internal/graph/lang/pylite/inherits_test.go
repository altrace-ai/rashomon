package pylite_test

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

// inheritsOf is "src > dst line ord" of each inherits edge of recs, in order.
func inheritsOf(recs []graph.Record) []string {
	var out []string
	for _, r := range recs {
		if r.Edge != nil && r.Edge.Pred == graph.Inherits {
			out = append(out, string(r.Edge.Src)+" > "+string(r.Edge.Dst)+" "+r.Edge.Attrs["line"]+" "+r.Edge.Attrs["ord"])
		}
	}
	slices.Sort(out)
	return out
}

// TestInherits_EachFormOfABase: a class has an edge to each base a file read
// declares, by the scope Python would look the name up in, with its line and
// the base's place. A keyword is no base, an unread base is no edge and moves
// no other's place, a class is no base of itself, and a base two branches name
// is one edge. Break: resolve a base by its last name alone.
func TestInherits_EachFormOfABase(t *testing.T) {
	r := func(name string) string { return string(pyrSym("class", name)) }
	s := func(name string) string { return string(graph.SymID(pylite.Lang, "s", "class", "base.core."+name)) }
	near := string(graph.SymID(pylite.Lang, "r", "class", "lib.near.Mixin"))
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"the same file", "class A:\n    pass\nclass B(A):\n    pass\n", []string{r("B") + " > " + r("A") + " 3 0"}},
		{"the class around it", "class Meta:\n    pass\nclass Out:\n    class Meta:\n        pass\n    class In(Meta):\n        pass\n",
			[]string{r("Out.In") + " > " + r("Out.Meta") + " 6 0"}},
		{"a relative import", "from .near import Mixin\nclass B(Mixin):\n    pass\n", []string{r("B") + " > " + near + " 2 0"}},
		{"an alias", "from base.core import Base as Alias\nclass B(Alias):\n    pass\n", []string{r("B") + " > " + s("Base") + " 2 0"}},
		{"a dotted, subscripted base and a metaclass", "import base.core\nclass B(base.core.Box[T], metaclass=M):\n    pass\n",
			[]string{r("B") + " > " + s("Box") + " 2 0"}},
		{"over lines, one unread", "from base.core import Base\nclass B(\n    Unread,\n    Base,  # why\n):\n    pass\n",
			[]string{r("B") + " > " + s("Base") + " 2 1"}},
		{"two branches", "class A:\n    pass\nif X:\n    class B(A):\n        pass\nelse:\n    class B(A):\n        pass\n",
			[]string{r("B") + " > " + r("A") + " 4 0"}},
		{"itself", "class A(A):\n    pass\n", nil},
		{"a call", "class B(make()):\n    pass\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			recs, _ := extractFiles(t, classUnits(), map[string]string{
				"s/base/core.py": coreSrc,
				"r/lib/near.py":  "class Mixin:\n    pass\n",
				"r/lib/m.py":     c.src,
			})
			// The one of coreSrc is there every time.
			want := append([]string{s("Child") + " > " + s("Base") + " 17 0"}, c.want...)
			slices.Sort(want)
			if got := inheritsOf(recs); !slices.Equal(got, want) {
				t.Errorf("inherits %q; want %q", got, want)
			}
		})
	}
}

// TestInherits_AnEditKeepsTheCommittedEdge: an edit of the class's file writes
// no inherits edge and takes none away, since its base is in a file the edit
// does not read. Break: carry the predicate in OverlayCarried.
func TestInherits_AnEditKeepsTheCommittedEdge(t *testing.T) {
	const src = "from base.core import Base\n\n\nclass Sub(Base):\n    pass\n"
	res := classUnits()
	_, st := extractFiles(t, res, map[string]string{"s/base/core.py": coreSrc, "r/lib/m.py": src})
	edited := []byte(src + "\n\ndef more():\n    pass\n")
	recs, err := res.Overlay("r/lib/m.py", edited, relRev, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := inheritsOf(recs); len(got) != 0 {
		t.Errorf("the edit writes %q; want none", got)
	}
	if res.OverlayCarried().Has(graph.Inherits) {
		t.Error("an overlay carries inherits, which it does not write")
	}
	u := res.Uses()[0]
	if !u.Carried.Has(graph.Inherits) || u.Edited.Has(graph.Inherits) {
		t.Errorf("Uses = %+v; want inherits carried and not read again in an edit", u)
	}
	at := graph.RevOverlay(relRev.Commit, 1)
	st.ApplyOverlay(graph.FileID("r/lib/m.py"), edited, recs, at, res.OverlayCarried())
	out := st.Out(pyrSym("class", "Sub"), at, graph.Inherits)
	if len(out) != 1 || out[0].Dst != graph.SymID(pylite.Lang, "s", "class", "base.core.Base") {
		t.Errorf("after the edit Sub inherits %v; want Base still", out)
	}
}
