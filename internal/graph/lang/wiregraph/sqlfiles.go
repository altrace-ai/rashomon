package wiregraph

import (
	"fmt"
	"os"
	"strings"
)

// This file finds .sql files and their statements. What a statement does to a
// table is read by pylite (sqlfiles.go there), by the one rule every SQL string
// is read by: that package stands above this one, which can import neither it
// nor the graph.

// SQLStatement is one statement of a .sql file: its text, up to and with the
// semicolon that ends it, and the 1-based line the text starts on, which is
// the line the statement before it ended on.
type SQLStatement struct {
	Text string
	Line int
	// Bodies is what each dollar-quoted string of the statement holds, which
	// Text has blank, at the 1-based line of the file it starts on.
	Bodies []SQLBody
}

// SQLBody is the inside of one dollar-quoted string.
type SQLBody struct {
	Text string
	Line int
}

// SQLStatements is the statements of src, a .sql file. A semicolon in quotes,
// in a comment or in a dollar-quoted string ends none, and the inside of every
// dollar-quoted string, as the body of a function is, is blank but for its line
// ends, and is among the statement's Bodies. A quote or a comment that does not
// close runs to the end.
func SQLStatements(src string) []SQLStatement {
	src = strings.TrimPrefix(src, "\xef\xbb\xbf")
	b := []byte(src)
	var cuts []int
	var bodies [][2]int
	for j := 0; j < len(src); {
		switch c := src[j]; {
		case c == ';':
			j++
			cuts = append(cuts, j)
		case c == '\'' || c == '"' || c == '`':
			// A doubled quote closes one string and opens the next.
			j = after(src, j+1, src[j:j+1])
		case strings.HasPrefix(src[j:], "--"):
			j = after(src, j, "\n")
		case strings.HasPrefix(src[j:], "/*"):
			j = after(src, j+2, "*/")
		case c == '$' && (j == 0 || !nameByte(src[j-1])):
			tag := dollarTag(src[j:])
			if tag == "" {
				j++
				continue
			}
			from := j + len(tag)
			j = after(src, from, tag)
			to := j
			if j-len(tag) >= from && strings.HasSuffix(src[:j], tag) {
				to = j - len(tag)
			}
			bodies = append(bodies, [2]int{from, to})
			for k := from; k < j; k++ {
				if b[k] != '\n' {
					b[k] = ' '
				}
			}
		default:
			j++
		}
	}
	text, at, line := string(b), 0, 1
	out := make([]SQLStatement, 0, len(cuts)+1)
	for _, k := range append(cuts, len(src)) {
		var held []SQLBody
		from, on := at, line // the lines are counted on from the body before
		for len(bodies) > 0 && bodies[0][0] <= k {
			body := bodies[0]
			bodies = bodies[1:]
			on += strings.Count(text[from:body[0]], "\n")
			from = body[0]
			held = append(held, SQLBody{Text: src[body[0]:body[1]], Line: on})
		}
		if strings.TrimSpace(text[at:k]) != "" {
			out = append(out, SQLStatement{Text: text[at:k], Line: line, Bodies: held})
		}
		line += strings.Count(text[at:k], "\n")
		at = k
	}
	return out
}

// after is the index after the first end in s at or after j, len(s) where
// none is.
func after(s string, j int, end string) int {
	if k := strings.Index(s[j:], end); k >= 0 {
		return j + k + len(end)
	}
	return len(s)
}

// dollarTag is the tag that opens a dollar-quoted string at the start of s,
// $$ or $name$, and "" for any other dollar, as a parameter's $1.
func dollarTag(s string) string {
	k := 1
	for k < len(s) && nameByte(s[k]) && (k > 1 || s[k] < '0' || s[k] > '9') {
		k++
	}
	if k < len(s) && s[k] == '$' {
		return s[:k+1]
	}
	return ""
}

// nameByte reports whether c may be part of a SQL name, a byte beyond ASCII
// included.
func nameByte(c byte) bool {
	return c == '_' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'z'
}

// IsSQLFile reports whether rel is a file of SQL statements.
func IsSQLFile(rel string) bool { return dialectOf(rel) == sql }

// EachSQLFile calls read with the slash path and the bytes of every .sql file
// under root, in the order of the walk every reader of this package takes: it
// enters no directory a tool wrote, and passes over a file longer than
// maxSQLFile or that it cannot read. The walk's bound on files counts .sql
// files alone, so no number of others takes the place of one. Its error is that
// root is not there, or, after every file listed was read, that the walk's
// bounds cut the list short.
func EachSQLFile(root string, read func(rel string, src []byte)) error {
	if _, err := os.Stat(root); err != nil {
		return err
	}
	files, cut := walkKept(root, IsSQLFile)
	for _, rel := range files {
		if b, ok := load(root, rel); ok {
			read(rel, b)
		}
	}
	if cut {
		return fmt.Errorf("wiregraph: %s holds more files than one walk lists: some .sql files were not read", root)
	}
	return nil
}
