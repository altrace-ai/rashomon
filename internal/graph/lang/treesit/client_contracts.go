package treesit

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// This file reads the calls of the two database clients whose own API names the
// table: Supabase's and Prisma's.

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
