package platform

import (
	"testing"
)

// linksText is a links file of rows, each two commits and two ids.
func linksText(rows ...string) string {
	text := LinksHeader + "\n"
	for _, row := range rows {
		text += row + "\n"
	}
	return text
}

// TestPL10_ReadLinksResolvesRenamedSymbol (PF-PL10): the links file reads as
// pgraph writes it, none is no error, and one pgraph's decoder would refuse is
// refused whole. A link is followed to the last name a symbol took, never
// round a cycle and never where a step has two answers. Break: read a torn or
// an unsorted file for what it holds, or follow the first of two answers.
func TestPL10_ReadLinksResolvesRenamedSymbol(t *testing.T) {
	root := t.TempDir()
	if links, err := ReadLinks(root); links != nil || err != nil {
		t.Errorf("no links file: %+v, %v; want none and no error", links, err)
	}
	for name, text := range map[string]string{
		"empty":              "",
		"another header":     "pgraph-links v1\nc1\tc2\tfunc:a.F\tfunc:a.G\n",
		"a torn last line":   LinksHeader + "\nc1\tc2\tfunc:a.F\tfunc:a.G",
		"three fields":       linksText("c1\tc2\tfunc:a.F"),
		"an empty field":     linksText("c1\t\tfunc:a.F\tfunc:a.G"),
		"out of order":       linksText("c2\tc3\tfunc:a.F\tfunc:a.G", "c1\tc2\tfunc:a.F\tfunc:a.G"),
		"a link named twice": linksText("c1\tc2\tfunc:a.F\tfunc:a.G", "c1\tc2\tfunc:a.F\tfunc:a.G"),
	} {
		put(t, LinksPath(root), []byte(text))
		if links, err := ReadLinks(root); links != nil || err == nil {
			t.Errorf("%s: %+v, %v; want refused whole", name, links, err)
		}
	}
	put(t, LinksPath(root), []byte(linksText()))
	if links, err := ReadLinks(root); links != nil || err != nil {
		t.Errorf("a header alone: %+v, %v; want none and no error", links, err)
	}

	link := func(from, to string) SymbolLink { return SymbolLink{"c1", "c2", from, to} }
	for _, tc := range []struct {
		name     string
		links    []SymbolLink
		id, want string
	}{
		{"none", nil, "a", "a"},
		{"one step", []SymbolLink{link("a", "b")}, "a", "b"},
		{"two steps", []SymbolLink{link("b", "c"), link("a", "b")}, "a", "c"},
		{"the last name", []SymbolLink{link("a", "b")}, "b", "b"},
		{"a cycle", []SymbolLink{link("a", "b"), link("b", "a")}, "a", "a"},
		{"a cycle past it", []SymbolLink{link("a", "b"), link("b", "c"), link("c", "b")}, "a", "a"},
		{"two answers", []SymbolLink{link("a", "b"), link("a", "c")}, "a", "a"},
		{"one answer twice", []SymbolLink{link("a", "b"), {"c2", "c3", "a", "b"}}, "a", "b"},
		{"itself", []SymbolLink{link("a", "a"), link("a", "b")}, "a", "b"},
	} {
		if got := ResolveLink(tc.links, tc.id); got != tc.want {
			t.Errorf("%s: ResolveLink(%s) = %s, want %s", tc.name, tc.id, got, tc.want)
		}
	}

	const app = "func:example.com/m/app."
	put(t, LinksPath(root), []byte(linksText(
		"c1\tc2\t"+app+"Gone\t"+app+"Missing",
		"c1\tc2\t"+app+"Sum\t"+app+"Tally",
		"c1\tc2\t"+app+"Total\t"+app+"RunAll",
		"c2\tc3\t"+app+"Tally\t"+app+"Total2")))
	links, err := ReadLinks(root)
	if want := (SymbolLink{"c1", "c2", app + "Sum", app + "Tally"}); err != nil || len(links) != 4 || links[1] != want {
		t.Fatalf("ReadLinks = %+v, %v; want four links, the second %+v", links, err, want)
	}
	if got := ResolveLink(links, app+"Sum"); got != app+"Total2" {
		t.Errorf("Sum, renamed twice: ResolveLink = %s, want %sTotal2", got, app)
	}
}
