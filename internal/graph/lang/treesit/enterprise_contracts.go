package treesit

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const (
	kindFlag = "flag"
	kindJob  = "job"
	kindRPC  = "rpc"
)

// The kinds a file's contracts have until the files are read together, since
// one file does not say which table each is of (joinTables): a name of this
// file set to a table (Name the name, Base the table); a use of a table by a
// name the file takes from another, or by a member Base of one; a query of a
// table by the name its schema gives it; and a query of a model, Base set
// where its receiver says whose client it is. None is written to the graph.
const (
	kindTableBind  = "table-bind"
	kindTableRef   = "table-ref"
	kindTableQuery = "table-query"
	kindModel      = "model"
)

// tableNames is what a file says of the tables its calls name: the names it
// sets to tables, those it sets to schemas, and whose clients it mentions.
type tableNames struct {
	tables, schemas  map[string]string
	prisma, supabase bool
}

// enterpriseContracts extracts JAX-RS routes, Spring @Scheduled jobs,
// Prisma/Drizzle/JPA ORM table bindings, Supabase queries and remote
// procedures, Kafka/Queue/Cron contracts, feature-flag reads, and SQL DDL
// migrations.
func (r *reader) enterpriseContracts() {
	jaxrsPre := r.jaxrsPrefixes()
	drizzle := r.drizzleBindings()
	for i := range r.t {
		switch t := r.t[i]; {
		case t.text == "@" && r.isWord(i+1):
			r.enterpriseAnnotation(i, jaxrsPre)
		case t.kind == word:
			r.enterpriseCall(i, drizzle)
		case t.kind == str:
			r.ddlTables(i)
		}
	}
}

func (r *reader) jaxrsPrefixes() prefixes {
	var out prefixes
	var spans []span
	for i := range r.t {
		if !r.is(i, "@") || !r.is(i+1, "Path") {
			continue
		}
		if d := r.owner(i); d >= 0 && (r.f.Decls[d].Kind == "class" || r.f.Decls[d].Kind == "type") {
			if text := r.annotationText(i + 2); text != "" {
				spans = append(spans, span{r.f.Decls[d].From, r.f.Decls[d].To, -len(spans), len(spans)})
				out.paths = append(out.paths, text)
			}
		}
	}
	out.in = newSweep(spans)
	return out
}

func (r *reader) enterpriseAnnotation(i int, jaxrsPre prefixes) {
	name := r.text(i + 1)
	switch name {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		if r.sp.also != nil {
			return
		}
		d := r.owner(i)
		if d < 0 || r.f.Decls[d].Kind != "method" {
			return
		}
		base, hasBase := "", false
		if p := jaxrsPre.in.at(r.t[i].at); p >= 0 {
			base, hasBase = jaxrsPre.paths[p], true
		}
		if !hasBase && r.looksLikeRetrofitMethod(d) {
			return
		}
		sub := r.methodJAXRSPath(i)
		if !hasBase && sub == "" {
			return
		}
		r.expose(name, joined(base, sub), i)
	case "Table":
		if d := r.owner(i); d < 0 || r.f.Decls[d].Kind != "class" {
			return
		}
		if tbl := r.topLevelAnnotationAttr(i+2, "name"); isSimpleTable(tbl) {
			r.contract(Contract{Kind: kindTable, Name: tbl, Pred: graph.References}, i)
		}
	case "RabbitListener":
		if q := r.topLevelAnnotationAttr(i+2, "queues"); isTopic(q) {
			r.contract(Contract{Kind: kindEvent, Name: q, Pred: graph.Subscribes}, i)
		}
	case "SqsListener":
		if q := r.annotationText(i + 2); isTopic(q) {
			r.contract(Contract{Kind: kindEvent, Name: q, Pred: graph.Subscribes}, i)
		}
	case "Scheduled":
		if d := r.owner(i); d >= 0 && r.f.Decls[d].Kind == "method" {
			if job := r.f.Decls[d].Qual; job != "" {
				r.contract(Contract{Kind: kindJob, Name: job, Pred: graph.Schedules}, i)
			}
		}
	}
}

func (r *reader) looksLikeRetrofitMethod(d int) bool {
	lo, hi := r.f.Decls[d].From, r.f.Decls[d].To
	for k := range r.t {
		if r.t[k].at < lo || r.t[k].at > hi {
			continue
		}
		if r.is(k, "@") && r.in(k+1, "Body", "Query", "QueryMap", "Header", "Headers", "FormUrlEncoded", "Field", "Multipart") {
			return true
		}
		if r.is(k, "Call") && r.is(k+1, "<") {
			return true
		}
	}
	return false
}

func (r *reader) methodJAXRSPath(i int) string {
	d := r.owner(i)
	if d < 0 {
		return ""
	}
	lo, hi := r.f.Decls[d].From, r.f.Decls[d].To
	for k := i - 1; k >= 0 && r.t[k].at >= lo; k-- {
		if r.is(k, "@") && r.is(k+1, "Path") {
			return r.annotationText(k + 2)
		}
	}
	for k := i + 1; k < len(r.t) && r.t[k].at <= hi; k++ {
		if r.is(k, "@") && r.is(k+1, "Path") {
			return r.annotationText(k + 2)
		}
		if r.is(k, "(") {
			k = r.t[k].pair
			continue
		}
		if r.is(k, "{") {
			break
		}
	}
	return ""
}

func (r *reader) topLevelAnnotationAttr(open int, key string) string {
	if !r.is(open, "(") {
		return ""
	}
	end := r.t[open].pair
	for k := open + 1; k < end; k = r.past(k) {
		if r.is(k, key) && r.is(k+1, "=") {
			if r.isStr(k + 2) {
				return r.t[k+2].text
			}
			if r.is(k+2, "{") && r.isStr(k+3) {
				return r.t[k+3].text
			}
		}
	}
	return ""
}

func (r *reader) drizzleBindings() tableNames {
	out := tableNames{tables: map[string]string{}, schemas: map[string]string{}}
	if r.sp.lang == "ts" {
		out.prisma = strings.Contains(r.src, "prisma") || strings.Contains(r.src, "Prisma")
		out.supabase = strings.Contains(r.src, "supabase") || strings.Contains(r.src, "Supabase")
	}
	for i := range r.t {
		if r.in(i, "pgSchema", "mysqlSchema") && r.is(i+1, "(") && r.isStr(i+2) {
			if name := r.boundName(i - 1); name != "" {
				out.schemas[name] = r.t[i+2].text
			}
			continue
		}
		tbl, from := r.drizzleTable(i, out)
		if tbl == "" {
			continue
		}
		name := r.boundName(from - 1)
		if name == "" {
			continue
		}
		out.tables[name] = tbl
		if r.sp.lang == "ts" {
			r.contract(Contract{Kind: kindTableBind, Name: name, Base: tbl}, i)
		}
	}
	return out
}

// drizzleTable is the table the call at i declares, under its schema where it
// is one's, and the token its expression starts at; "" for any other call.
func (r *reader) drizzleTable(i int, names tableNames) (tbl string, from int) {
	if !r.is(i+1, "(") || !r.isStr(i+2) {
		return "", 0
	}
	tbl, from = r.t[i+2].text, i
	switch {
	case r.in(i, "pgTable", "mysqlTable", "sqliteTable"):
	case !r.is(i, "table") || !r.is(i-1, "."):
		return "", 0
	case r.is(i-2, ")"):
		open := r.t[i-2].pair
		if !r.in(open-1, "pgSchema", "mysqlSchema") || !r.isStr(open+1) {
			return "", 0
		}
		tbl, from = r.t[open+1].text+"."+tbl, open-1
	default:
		schema := names.schemas[r.text(i-2)]
		if schema == "" {
			return "", 0
		}
		tbl, from = schema+"."+tbl, i-2
	}
	if !isSimpleTable(tbl) {
		return "", 0
	}
	return tbl, from
}

// maxTypeTokens is how many tokens before an equals sign a declaration's name
// is looked for, past the type it states.
const maxTypeTokens = 64

// boundName is the name the equals sign at eq sets, past the type a
// declaration states of it, "" where eq is none or sets no name.
func (r *reader) boundName(eq int) string {
	if !r.is(eq, "=") {
		return ""
	}
	for k := eq - 1; k >= max(0, eq-maxTypeTokens) && !r.in(k, "=", ";"); k-- {
		if r.in(k, "const", "let", "var") {
			if r.isWord(k+1) && r.is(k+2, ":") {
				return r.text(k + 1)
			}
			break
		}
	}
	if r.isWord(eq - 1) {
		return r.text(eq - 1)
	}
	return ""
}

func (r *reader) enterpriseCall(i int, names tableNames) {
	name, open := r.text(i), i+1
	if r.sp.lang == "ts" && r.is(open, "<") && (name == "from" || name == "rpc" || prismaOpPred(name) != "") {
		open = r.angle(open)
	}
	if !r.is(open, "(") {
		return
	}
	args := r.parts(open, false)
	switch name {
	case "pgTable", "mysqlTable", "sqliteTable", "table":
		if tbl, _ := r.drizzleTable(i, names); tbl != "" {
			r.contract(Contract{Kind: kindTable, Name: tbl, Pred: graph.References}, i)
		}
		if name != "table" {
			return
		}
	case "Queue":
		if r.is(i-1, "new") && len(args) > 0 && r.isStr(args[0][0]) && isTopic(r.t[args[0][0]].text) {
			r.contract(Contract{Kind: kindEvent, Name: r.t[args[0][0]].text, Pred: graph.Publishes}, i)
		}
		return
	case "Worker":
		if r.is(i-1, "new") && len(args) > 0 && r.isStr(args[0][0]) {
			q := r.t[args[0][0]].text
			if isTopic(q) && !strings.Contains(q, "/") && !strings.HasSuffix(q, ".js") && !strings.HasSuffix(q, ".ts") {
				r.contract(Contract{Kind: kindEvent, Name: q, Pred: graph.Subscribes}, i)
			}
		}
		return
	}
	if len(args) > 0 && r.drizzleUse(i, name, args[0], names) {
		return
	}
	if r.sp.lang == "ts" && r.supabaseCall(i, open, name, args, names) {
		return
	}
	if r.prismaCall(i, name, names) {
		return
	}
	if isFlagMethod(name) && len(args) > 0 && r.isStr(args[0][0]) {
		if key := r.t[args[0][0]].text; isValidFlagKey(key) {
			r.contract(Contract{Kind: kindFlag, Name: key, Pred: graph.Reads}, i)
		}
		return
	}
	r.queueOrCronCall(i, name, args)
}

// drizzleUse reads a query builder's call at i whose first argument is a name
// set to a table, and reports whether it is one of this file's. A name of
// another file, or a member of one (schema.orders), is kept for joinTables,
// which finds the table or drops it: a map's delete takes a name too.
func (r *reader) drizzleUse(i int, name string, arg [2]int, names tableNames) bool {
	pred := graph.Reads
	switch name {
	case "from", "leftJoin", "rightJoin", "innerJoin", "fullJoin":
	case "insert", "update", "delete":
		pred = graph.Writes
	default:
		return false
	}
	local, member := r.text(arg[0]), ""
	switch {
	case !r.isWord(arg[0]):
		return false
	case arg[1] == arg[0]+3 && r.is(arg[0]+1, ".") && r.isWord(arg[0]+2):
		member = r.text(arg[0] + 2)
	case arg[1] != arg[0]+1:
		return false
	}
	if tbl := names.tables[local]; tbl != "" && member == "" {
		r.contract(Contract{Kind: kindTable, Name: tbl, Pred: pred}, i)
		return true
	}
	if r.sp.lang == "ts" && r.in(i-1, ".", "?.") {
		r.contract(Contract{Kind: kindTableRef, Name: local, Base: member, Pred: pred}, i)
	}
	return false
}

// maxChain is how many calls of a chain are read for what it does.
const maxChain = 64

// supabaseCall reads a call at i of a client of a database's own API, its
// arguments open at open: from('orders') and what is chained to it, and
// rpc('fn'). from is many another library's name too, so it is one here only
// where the chain selects or writes, and never a bucket's of the storage.
func (r *reader) supabaseCall(i, open int, name string, args [][2]int, names tableNames) bool {
	if name != "from" && name != "rpc" || !r.in(i-1, ".", "?.") || len(args) == 0 || !r.isStr(args[0][0]) || args[0][1] != args[0][0]+1 {
		return false
	}
	text := r.t[args[0][0]].text
	if !isSimpleTable(text) {
		return false
	}
	recv, schema := strings.ToLower(r.text(i-2)), ""
	if r.is(i-2, ")") {
		if at := r.t[i-2].pair; r.is(at-1, "schema") && r.isStr(at+1) && r.t[at].pair == at+2 {
			schema = r.t[at+1].text + "."
		}
	}
	if !isSimpleTable(schema + text) {
		return false
	}
	if name == "rpc" {
		if schema == "" && !names.supabase && !slices.Contains([]string{"db", "sb"}, recv) {
			return false
		}
		r.contract(Contract{Kind: kindRPC, Name: schema + text, Pred: graph.Consumes}, i)
		return true
	}
	if len(args) != 1 || strings.Contains(recv, "storage") || strings.HasSuffix(recv, "array") || slices.Contains([]string{"buffer", "object", "set", "map"}, recv) {
		return false
	}
	pred := graph.Pred("")
	for k, n := r.past(open), 0; n < maxChain && r.in(k, ".", "?.") && r.isWord(k+1); n++ {
		op := r.text(k + 1)
		k += 2
		if r.is(k, "<") {
			k = r.angle(k)
		}
		if !r.is(k, "(") {
			break
		}
		k = r.past(k)
		switch op {
		case "insert", "update", "upsert", "delete":
			pred = graph.Writes // and a select after it gives back what was written
		case "select":
			if pred == "" {
				pred = graph.Reads
			}
		}
	}
	if pred == "" {
		return false
	}
	r.contract(Contract{Kind: kindTable, Name: schema + text, Pred: pred}, i)
	return true
}

// prismaCall reads a call at i of a model's method, client.model.op(...). In
// TypeScript which table the model is of its schema says (joinTables).
func (r *reader) prismaCall(i int, op string, names tableNames) bool {
	pred := prismaOpPred(op)
	if pred == "" {
		return false
	}
	if !r.in(i-1, ".", "?.") || !r.isWord(i-2) || !r.in(i-3, ".", "?.") || !r.isWord(i-4) {
		return false
	}
	model, recv := r.text(i-2), strings.ToLower(r.text(i-4))
	if !isSimpleTable(model) {
		return false
	}
	named := strings.Contains(recv, "prisma")
	if r.sp.lang != "ts" {
		if named {
			r.contract(Contract{Kind: kindTable, Name: model, Pred: pred}, i)
		}
		return named
	}
	if recv == "query" && r.in(i-5, ".", "?.") { // Drizzle's db.query.orders.findMany()
		if tbl := names.tables[model]; tbl != "" {
			r.contract(Contract{Kind: kindTable, Name: tbl, Pred: graph.Reads}, i)
		} else {
			r.contract(Contract{Kind: kindTableQuery, Name: model, Pred: graph.Reads}, i)
		}
		return true
	}
	if !named && !prismaOnlyOp(op) && !slices.Contains([]string{"db", "tx", "trx"}, recv) && !(recv == "client" && names.prisma) {
		return false // create, update and the like are methods of many a client
	}
	c := Contract{Kind: kindModel, Name: model, Pred: pred}
	if named {
		c.Base = "prisma"
	}
	r.contract(c, i)
	return true
}

// prismaOnlyOp reports whether a method of that name is Prisma's whatever it is
// called on.
func prismaOnlyOp(op string) bool {
	switch op {
	case "findMany", "findFirst", "findUnique", "findFirstOrThrow", "findUniqueOrThrow", "createMany", "createManyAndReturn",
		"updateMany", "deleteMany", "upsert":
		return true
	}
	return false
}

func prismaOpPred(op string) graph.Pred {
	switch op {
	case "findMany", "findFirst", "findUnique", "findFirstOrThrow", "findUniqueOrThrow", "count", "aggregate", "groupBy":
		return graph.Reads
	case "create", "createMany", "createManyAndReturn", "update", "updateMany", "delete", "deleteMany", "upsert":
		return graph.Writes
	}
	return ""
}

func isFlagMethod(name string) bool {
	switch name {
	case "variation", "boolVariation", "stringVariation", "numberVariation", "jsonVariation",
		"isEnabled", "isFeatureEnabled", "useFlag", "useFeatureFlag", "featureFlag", "getFlag":
		return true
	}
	return false
}

func (r *reader) queueOrCronCall(i int, name string, args [][2]int) {
	if len(args) == 0 {
		return
	}
	recv, dotted := r.receiver(i)
	switch {
	case dotted && name == "send" && (strings.Contains(recv, "producer") || strings.Contains(recv, "kafka") || strings.Contains(recv, "template")):
		r.emitKafkaSendArg(args[0], i)
	case dotted && name == "subscribe" && strings.Contains(recv, "consumer"):
		r.emitKafkaSubscribeArg(args[0], i)
	case dotted && name == "schedule" && strings.Contains(recv, "cron"):
		if r.isStr(args[0][0]) && len(r.t[args[0][0]].text) <= maxContractBytes {
			jname := "cron:" + strings.ReplaceAll(r.t[args[0][0]].text, " ", "_")
			r.contract(Contract{Kind: kindJob, Name: jname, Pred: graph.Schedules}, i)
		}
	}
}

func (r *reader) emitKafkaSendArg(arg [2]int, i int) {
	if r.isStr(arg[0]) && isTopic(r.t[arg[0]].text) {
		r.contract(Contract{Kind: kindEvent, Name: r.t[arg[0]].text, Pred: graph.Publishes}, i)
		return
	}
	if r.is(arg[0], "{") {
		r.emitObjectTopicKey(arg[0], "topic", graph.Publishes)
	}
}

func (r *reader) emitKafkaSubscribeArg(arg [2]int, i int) {
	if r.is(arg[0], "{") {
		r.emitObjectTopicKey(arg[0], "topic", graph.Subscribes)
		r.emitObjectTopicKey(arg[0], "topics", graph.Subscribes)
		return
	}
	r.emitTopicArg(arg, graph.Subscribes, i)
}

func (r *reader) emitObjectTopicKey(open int, key string, pred graph.Pred) {
	end := r.t[open].pair
	for k := open + 1; k < end; k = r.past(k) {
		if r.is(k, key) && r.is(k+1, ":") {
			if r.isStr(k+2) && isTopic(r.t[k+2].text) {
				r.contract(Contract{Kind: kindEvent, Name: r.t[k+2].text, Pred: pred}, k+2)
			} else if r.is(k+2, "[") {
				r.emitTopicArg([2]int{k + 2, r.t[k+2].pair + 1}, pred, k+2)
			}
		}
	}
}

func (r *reader) emitTopicArg(arg [2]int, pred graph.Pred, i int) {
	if r.isStr(arg[0]) && isTopic(r.t[arg[0]].text) {
		r.contract(Contract{Kind: kindEvent, Name: r.t[arg[0]].text, Pred: pred}, i)
		return
	}
	if r.is(arg[0], "[") {
		end := r.t[arg[0]].pair
		for k := arg[0] + 1; k < end; k = r.past(k) {
			if r.isStr(k) && isTopic(r.t[k].text) {
				r.contract(Contract{Kind: kindEvent, Name: r.t[k].text, Pred: pred}, k)
			}
		}
	}
}

func (r *reader) ddlTables(i int) {
	text := r.t[i].text
	if !strings.Contains(text, "TABLE") {
		return
	}
	for _, stmt := range strings.FieldsFunc(text, func(ch rune) bool { return ch == ';' || ch == '\n' }) {
		fields := strings.FieldsFunc(stmt, func(ch rune) bool {
			return ch <= ' ' || ch == '(' || ch == ')' || ch == ','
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
			if clean := cleanEnterpriseDDLTable(fields[j]); clean != "" && !r.hasContractAt(r.t[i].at, kindTable, clean, graph.Migrates) {
				r.contract(Contract{Kind: kindTable, Name: clean, Pred: graph.Migrates}, i)
			}
		}
	}
}

func (r *reader) hasContractAt(at int, kind, name string, pred graph.Pred) bool {
	for _, c := range r.f.Contracts {
		if c.At == at && c.Kind == kind && c.Name == name && c.Pred == pred {
			return true
		}
	}
	return false
}

func cleanEnterpriseDDLTable(w string) string {
	w = strings.ReplaceAll(strings.ReplaceAll(w, `\"`, `"`), `\'`, `'`)
	if w == "" || strings.HasPrefix(w, "$") || strings.Contains(w, "{") {
		return ""
	}
	parts := strings.Split(w, ".")
	for idx, p := range parts {
		p = strings.Trim(p, "`\"'")
		if !isSimpleTable(p) || strings.Contains(p, ".") {
			return ""
		}
		switch strings.ToLower(p) {
		case "a", "an", "the", "for", "this", "that":
			return ""
		}
		parts[idx] = p
	}
	out := strings.Join(parts, ".")
	if len(out) > maxContractBytes {
		return ""
	}
	return out
}

func isSimpleTable(s string) bool {
	if s == "" || len(s) > maxContractBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(letter(c) && c < 0x80 || digit(c) || c == '_' || c == '.' || c == '$') {
			return false
		}
	}
	return true
}

func isValidFlagKey(s string) bool {
	if s == "" || len(s) > maxContractBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(letter(c) && c < 0x80 || digit(c) || c == '-' || c == '_' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}
