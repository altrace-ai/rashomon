package pylite

import (
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// pyExtraContract holds one queue, cron, feature-flag, or DDL migration
// contract detected in Python source text.
type pyExtraContract struct {
	kind, name string
	pred       graph.Pred
	line       int
	decorates  bool
}

// scanPyQueuesFlags scans raw Python source for Celery/Kafka/Queue/Cron,
// feature-flag, Alembic migration, and SQL DDL migration contracts.
func scanPyQueuesFlags(src string) []pyExtraContract {
	code := blank(src)
	var out []pyExtraContract
	out = append(out, scanPyCallContracts(src, code)...)
	out = append(out, scanPyDecoratorContracts(src, code)...)
	out = append(out, scanPyDelayCalls(code)...)
	out = append(out, scanPyStringDDL(src)...)
	return out
}

func scanPyCallContracts(src, code string) []pyExtraContract {
	var out []pyExtraContract
	at, line := 0, 1
	for i := 0; i < len(src); {
		switch src[i] {
		case '#':
			i = lineEnd(src, i)
		case '\'', '"':
			from, to, next := quoted(src, i, 0)
			line += strings.Count(src[at:i], "\n")
			at = i
			if !fstring(src, i) {
				lit := strings.Clone(src[from:to])
				if c, ok := callContractAt(code, i, next, lit, line); ok {
					out = append(out, c)
				}
				for _, t := range listContractAt(code, i, lit, line) {
					out = append(out, t)
				}
			}
			i = next
		default:
			i++
		}
	}
	return out
}

func callContractAt(code string, i, next int, lit string, line int) (pyExtraContract, bool) {
	a, ok := argumentAt(code, i, next)
	if !ok || a.decorates {
		return pyExtraContract{}, false
	}
	return runtimeCallContract(a, lit, line)
}

func runtimeCallContract(a argument, lit string, line int) (pyExtraContract, bool) {
	switch a.method {
	case "send":
		if (strings.Contains(a.recv, "producer") || strings.Contains(a.recv, "kafka")) && topicName(lit) {
			return pyExtraContract{kind: contractEvent, name: lit, pred: graph.Publishes, line: line}, true
		}
	case "subscribe":
		if strings.Contains(a.recv, "consumer") && topicName(lit) {
			return pyExtraContract{kind: contractEvent, name: lit, pred: graph.Subscribes, line: line}, true
		}
	case "variation", "bool_variation", "string_variation", "json_variation",
		"is_enabled", "is_feature_enabled", "get_flag", "feature_flag":
		if validFlagKey(lit) {
			return pyExtraContract{kind: "flag", name: lit, pred: graph.Reads, line: line}, true
		}
	case "create_table", "drop_table", "add_column", "alter_column", "drop_column", "rename_table":
		if a.recv == "op" && isValidPyTable(lit) {
			return pyExtraContract{kind: "table", name: lit, pred: graph.Migrates, line: line}, true
		}
	case "add_job":
		if strings.Contains(a.recv, "sched") && topicName(lit) {
			return pyExtraContract{kind: "job", name: lit, pred: graph.Schedules, line: line}, true
		}
	}
	return pyExtraContract{}, false
}

// listContractAt handles consumer.subscribe(["topic_a", "topic_b"]). It walks
// backward with strict bracket checks so a closed list never leaks into later
// string literals in the same file.
func listContractAt(code string, i int, lit string, line int) []pyExtraContract {
	if !topicName(lit) {
		return nil
	}
	limit := max(0, i-4*maxContractName)
	k := i - prefixLen(code, i) - 1
	br := -1
	for k >= limit {
		switch code[k] {
		case ' ', '\t', '\r', '\n', ',':
			k--
		case '[':
			br = k
			k = -1
		case ']', '(', ')', '{', '}':
			return nil
		default:
			k--
		}
	}
	if br <= 0 {
		return nil
	}
	openParen := spaceless(code[:br])
	if !strings.HasSuffix(openParen, "(") {
		return nil
	}
	callee := dottedBefore(openParen[:len(openParen)-1])
	dot := strings.LastIndexByte(callee, '.')
	if dot <= 0 {
		return nil
	}
	recv := strings.ToLower(lastDotted(callee[:dot]))
	method := callee[dot+1:]
	if method == "subscribe" && strings.Contains(recv, "consumer") {
		return []pyExtraContract{{kind: contractEvent, name: lit, pred: graph.Subscribes, line: line}}
	}
	return nil
}

// scanPyDecoratorContracts handles @celery.task / @shared_task / @app.task
// (including multi-line name="..." kwargs) and @scheduler.scheduled_job /
// @crontab, using the decorated def name unless name=/id= overrides it.
func scanPyDecoratorContracts(src, code string) []pyExtraContract {
	var out []pyExtraContract
	lines := strings.Split(code, "\n")
	rawLines := strings.Split(src, "\n")
	for idx := 0; idx < len(lines); idx++ {
		trim := strings.TrimSpace(lines[idx])
		if !strings.HasPrefix(trim, "@") {
			continue
		}
		expr := strings.TrimPrefix(trim, "@")
		isTask := strings.HasPrefix(expr, "shared_task") ||
			strings.HasPrefix(expr, "celery.task") ||
			strings.HasPrefix(expr, "app.task")
		isCron := strings.HasPrefix(expr, "scheduler.scheduled_job") ||
			strings.HasPrefix(expr, "crontab")
		if !isTask && !isCron {
			continue
		}
		kwSpan, endIdx := decoratorHeaderSpan(lines, rawLines, idx)
		fnName := nextDefName(lines, endIdx+1)
		name := extractKwargString(kwSpan, "name=")
		if name == "" && isCron {
			name = extractKwargString(kwSpan, "id=")
		}
		if name == "" {
			name = fnName
		}
		if name == "" {
			continue
		}
		if isTask {
			out = append(out, pyExtraContract{kind: contractEvent, name: name, pred: graph.Subscribes, line: idx + 1, decorates: true})
		} else {
			out = append(out, pyExtraContract{kind: "job", name: name, pred: graph.Schedules, line: idx + 1, decorates: true})
		}
	}
	return out
}

func decoratorHeaderSpan(codeLines, rawLines []string, start int) (string, int) {
	depth := 0
	var b strings.Builder
	end := start
	for i := start; i < len(codeLines) && i < start+8; i++ {
		end = i
		b.WriteString(rawLines[i])
		b.WriteByte('\n')
		for j := 0; j < len(codeLines[i]); j++ {
			switch codeLines[i][j] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}
		if depth <= 0 {
			break
		}
	}
	return b.String(), end
}

func extractKwargString(raw, key string) string {
	idx := 0
	for {
		pos := strings.Index(raw[idx:], key)
		if pos < 0 {
			return ""
		}
		abs := idx + pos
		if abs > 0 && wordByte(raw[abs-1]) {
			idx = abs + len(key)
			continue
		}
		rest := strings.TrimSpace(raw[abs+len(key):])
		if len(rest) >= 2 && (rest[0] == '\'' || rest[0] == '"') {
			q := rest[0]
			if end := strings.IndexByte(rest[1:], q); end > 0 {
				if cand := rest[1 : 1+end]; topicName(cand) {
					return cand
				}
			}
		}
		idx = abs + len(key)
	}
}

func nextDefName(lines []string, from int) string {
	for i := from; i < len(lines) && i < from+8; i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimPrefix(t, "async ")
		rest, ok := strings.CutPrefix(t, "def ")
		if !ok {
			return ""
		}
		end := strings.IndexAny(rest, "( :")
		if end <= 0 {
			return ""
		}
		return rest[:end]
	}
	return ""
}

// scanPyDelayCalls detects Celery .delay(...) and .apply_async(...) dispatches,
// ignoring multiprocessing/thread pool.apply_async calls.
func scanPyDelayCalls(code string) []pyExtraContract {
	var out []pyExtraContract
	lines := strings.Split(code, "\n")
	for idx, l := range lines {
		for _, suffix := range [2]string{".delay(", ".apply_async("} {
			off := 0
			for {
				pos := strings.Index(l[off:], suffix)
				if pos < 0 {
					break
				}
				abs := off + pos
				recv := lastDotted(l[:abs])
				low := strings.ToLower(recv)
				if suffix == ".apply_async(" && (strings.Contains(low, "pool") || strings.Contains(low, "executor")) {
					off = abs + len(suffix)
					continue
				}
				if topicName(recv) && recv != "self" && recv != "cls" {
					out = append(out, pyExtraContract{kind: contractEvent, name: recv, pred: graph.Publishes, line: idx + 1})
				}
				off = abs + len(suffix)
			}
		}
	}
	return out
}

// scanPyStringDDL detects statement-leading uppercase CREATE/ALTER/DROP/TRUNCATE
// TABLE statements inside Python strings, ignoring prose, ONLY, and $variables.
func scanPyStringDDL(src string) []pyExtraContract {
	var out []pyExtraContract
	var notes [][2]int
	at, line := 0, 1
	for i := 0; i < len(src); {
		switch src[i] {
		case '#':
			notes = append(notes, [2]int{i, lineEnd(src, i)})
			i = lineEnd(src, i)
		case '\'', '"':
			from, to, next := quoted(src, i, 0)
			if sqlPlace(src, i, notes) && !fstring(src, i) {
				line += strings.Count(src[at:i], "\n")
				at = i
				for _, t := range pySQLDDLRefs(src[from:to]) {
					out = append(out, pyExtraContract{kind: "table", name: t, pred: graph.Migrates, line: line})
				}
			}
			i = next
		default:
			i++
		}
	}
	return out
}

func pySQLDDLRefs(text string) []string {
	var out []string
	for _, stmt := range strings.FieldsFunc(text, func(r rune) bool { return r == ';' || r == '\n' }) {
		fields := strings.FieldsFunc(stmt, func(r rune) bool {
			return r <= ' ' || r == '(' || r == ')' || r == ','
		})
		if len(fields) < 3 {
			continue
		}
		if fields[0] != "CREATE" && fields[0] != "ALTER" && fields[0] != "DROP" && fields[0] != "TRUNCATE" {
			continue
		}
		j := 1
		for j < len(fields) && (fields[j] == "UNIQUE" || fields[j] == "TEMP" || fields[j] == "TEMPORARY" || fields[j] == "OR" || fields[j] == "REPLACE") {
			j++
		}
		if j >= len(fields) || fields[j] != "TABLE" {
			continue
		}
		j++
		for j < len(fields) && (fields[j] == "IF" || fields[j] == "NOT" || fields[j] == "EXISTS" || fields[j] == "ONLY") {
			j++
		}
		if j < len(fields) {
			if clean := cleanPyDDLTable(fields[j]); clean != "" {
				out = append(out, clean)
			}
		}
	}
	return out
}

func cleanPyDDLTable(w string) string {
	w = strings.ReplaceAll(strings.ReplaceAll(w, `\"`, `"`), `\'`, `'`)
	if w == "" || strings.HasPrefix(w, "$") || strings.Contains(w, "{") {
		return ""
	}
	parts := strings.Split(w, ".")
	for idx, p := range parts {
		p = strings.Trim(p, "`\"'")
		if !isValidPyTable(p) || strings.Contains(p, ".") {
			return ""
		}
		switch strings.ToLower(p) {
		case "a", "an", "the", "for", "this", "that":
			return ""
		}
		parts[idx] = p
	}
	out := strings.Join(parts, ".")
	if len(out) > maxTableName {
		return ""
	}
	return out
}

func validFlagKey(s string) bool {
	if s == "" || len(s) > maxContractName {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}

func isValidPyTable(name string) bool {
	if name == "" || len(name) > maxTableName {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(wordByte(c) || c == '.') {
			return false
		}
	}
	return true
}

func pyExtraRecords(s scanned, rev graph.Rev, prov graph.Prov) []graph.Record {
	if len(s.extra) == 0 {
		return nil
	}
	_, byKey := symbols(s.f.defs, s.u.Path, s.mod)
	seen := map[string]bool{}
	var out []graph.Record
	for _, c := range s.extra {
		src := graph.FileID(s.rel)
		if k := (contractRef{line: c.line, decorates: c.decorates}).holder(s.f.defs); k != "" {
			src = byKey[k]
		}
		var dst graph.ID
		var node *graph.Node
		if c.kind == "table" {
			dst = graph.TableID(c.name)
			node = &graph.Node{ID: dst, Kind: "table", Tier: graph.Algorithmic, Conf: contractConf, Rev: rev, Prov: prov,
				Attrs: map[string]string{"name": c.name}}
		} else {
			dst = graph.ContractID(c.kind, graph.UnknownScope, c.name)
			node = &graph.Node{ID: dst, Kind: "contract", Tier: graph.Algorithmic, Conf: contractConf, Status: graph.Unresolved, Rev: rev, Prov: prov,
				Attrs: map[string]string{"ckind": c.kind, "name": c.name}}
		}
		e := graph.Edge{Src: src, Pred: c.pred, Dst: dst, Tier: graph.Algorithmic, Conf: contractConf, Rev: rev, Prov: prov,
			Attrs: map[string]string{"line": strconv.Itoa(c.line)}}
		if seen[e.Key()] {
			continue
		}
		seen[e.Key()] = true
		out = append(out, graph.Record{Node: node}, graph.Record{Edge: &e})
	}
	return out
}
