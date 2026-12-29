package wiregraph

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSQLStatements_EndAtTheirSemicolon: a file is cut at each semicolon that
// ends a statement and at no other, each statement at its line, and what a
// dollar-quoted string holds is not in it. Break: cut in quotes, in a comment or
// in a function's body, or take $1 for a tag.
func TestSQLStatements_EndAtTheirSemicolon(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"", ""},
		{" \n", ""},
		{"a", `1:"a"`},
		{"a;b;", `1:"a;" 1:"b;"`},
		{"a;\n\nb", `1:"a;" 1:"\n\nb"`},
		{"a\nb;c", `1:"a\nb;" 2:"c"`},
		{"'x;''y;' \"p;\" `q;`;b", "1:\"'x;''y;' \\\"p;\\\" `q;`;\" 1:\"b\""},
		{"-- x;\na;/* y;\n; */b", `1:"-- x;\na;" 2:"/* y;\n; */b"`},
		// The closing tag is blank with the inside.
		{"f $$x;\ny$$;b", `1:"f $$  \n   ;" 2:"b"`},
		{"$t$x;$$;$t$;b", `1:"$t$        ;" 1:"b"`},
		{"$1;$2;a$b;c$b", `1:"$1;" 1:"$2;" 1:"a$b;" 1:"c$b"`},
		{"'x;", `1:"'x;"`},
		{"/*;", `1:"/*;"`},
		{"--;", `1:"--;"`},
		{"$", `1:"$"`},
	} {
		var got []string
		for _, s := range SQLStatements(c.src) {
			got = append(got, fmt.Sprintf("%d:%q", s.Line, s.Text))
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%q:\n got %s\nwant %s", c.src, g, c.want)
		}
	}
}

// TestSQLFiles_ATreeIsWalked: every .sql file of a tree is read but one a tool
// installed, one too long and one of another kind. Break: read them all.
func TestSQLFiles_ATreeIsWalked(t *testing.T) {
	root := t.TempDir()
	for rel, src := range map[string]string{
		"db/a.sql":           "a",
		"B.SQL":              "b",
		"node_modules/c.sql": "c",
		"d.py":               "d",
		"long.sql":           strings.Repeat("\n", maxFile+1),
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	if err := EachSQLFile(root, func(rel string, src []byte) { got = append(got, rel+" "+string(src)) }); err != nil {
		t.Fatal(err)
	}
	if g, want := strings.Join(got, "; "), "B.SQL b; db/a.sql a"; g != want {
		t.Errorf("got %q, want %q", g, want)
	}
	if err := EachSQLFile(filepath.Join(root, "none"), nil); err == nil {
		t.Error("a root that is not there is no error")
	}
}
