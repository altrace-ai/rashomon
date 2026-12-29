package treesit

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const (
	kindFlag = "flag"
	kindJob  = "job"
)

// enterpriseContracts extracts JAX-RS routes, Spring @Scheduled jobs,
// Prisma/Drizzle/JPA ORM table bindings, Kafka/Queue/Cron contracts,
// feature-flag reads, and SQL DDL migrations.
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

func (r *reader) drizzleBindings() map[string]string {
	out := map[string]string{}
	for i := range r.t {
		if !r.in(i, "pgTable", "mysqlTable", "sqliteTable") || !r.is(i+1, "(") || !r.isStr(i+2) {
			continue
		}
		tbl := r.t[i+2].text
		if !isSimpleTable(tbl) {
			continue
		}
		if i >= 2 && r.is(i-1, "=") && r.isWord(i-2) {
			out[r.text(i-2)] = tbl
		}
	}
	return out
}

func (r *reader) enterpriseCall(i int, drizzle map[string]string) {
	if !r.is(i+1, "(") {
		return
	}
	name := r.text(i)
	args := r.parts(i+1, false)
	switch name {
	case "pgTable", "mysqlTable", "sqliteTable":
		if len(args) > 0 && r.isStr(args[0][0]) && isSimpleTable(r.t[args[0][0]].text) {
			r.contract(Contract{Kind: kindTable, Name: r.t[args[0][0]].text, Pred: graph.References}, i)
		}
		return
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
	if len(args) > 0 && len(drizzle) > 0 && r.isWord(args[0][0]) && args[0][1] == args[0][0]+1 {
		if tbl, ok := drizzle[r.text(args[0][0])]; ok {
			switch name {
			case "from":
				r.contract(Contract{Kind: kindTable, Name: tbl, Pred: graph.Reads}, i)
				return
			case "insert", "update", "delete":
				r.contract(Contract{Kind: kindTable, Name: tbl, Pred: graph.Writes}, i)
				return
			}
		}
	}
	if r.prismaCall(i, name) {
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

func (r *reader) prismaCall(i int, op string) bool {
	pred := prismaOpPred(op)
	if pred == "" {
		return false
	}
	if !r.in(i-1, ".", "?.") || !r.isWord(i-2) || !r.in(i-3, ".", "?.") || !r.isWord(i-4) {
		return false
	}
	if !strings.Contains(strings.ToLower(r.text(i-4)), "prisma") {
		return false
	}
	model := r.text(i - 2)
	if !isSimpleTable(model) {
		return false
	}
	r.contract(Contract{Kind: kindTable, Name: model, Pred: pred}, i)
	return true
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
