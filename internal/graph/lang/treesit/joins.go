package treesit

import (
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// contractID is the id of the node a contract of a file at at is one end
// of. A route is under the component that serves it, which until a
// workspace names one is the unit by its path; a request names no service
// and an event no broker, so each is under graph.UnknownScope, and only a
// declared map joins it to another repository's.
func contractID(at place, c Contract) graph.ID {
	switch {
	case c.Kind == kindTable:
		return graph.TableID(c.Name)
	case c.Kind == kindEvent:
		return graph.ContractID(kindEvent, graph.UnknownScope, c.Name)
	case c.Kind == kindRPC:
		return graph.RPCID(c.Name)
	case c.Kind == kindFlag || c.Kind == kindJob:
		return graph.ContractID(c.Kind, graph.UnknownScope, c.Name)
	case c.Pred == graph.Exposes:
		return graph.ContractID(kindHTTP, string(graph.CompID(at.unit)), graph.HTTPCanonical(c.Method, c.Name))
	}
	return graph.ContractID(kindHTTP, graph.UnknownScope, graph.HTTPCanonical(c.Method, c.Name))
}

// consumerBases is what the requests of each route the files consume are
// built from (graph.ConsumerBaseAttr), "" where two are built from
// different ones: one node stands for them all, and a service map would
// bind them all by either.
func consumerBases(files []scanned) map[graph.ID]string {
	out := map[graph.ID]string{}
	for _, s := range files {
		for _, c := range s.f.Contracts {
			if c.Pred != graph.Consumes {
				continue
			}
			id := contractID(s.at, c)
			if was, ok := out[id]; ok && was != c.Base {
				c.Base = ""
			}
			out[id] = c.Base
		}
	}
	return out
}

// alone is the contracts of a file read with no other, as an edit is: a model
// is taken for the table of its name, and a use of a table that another file
// names is left out.
func alone(cs []Contract) []Contract {
	var out []Contract
	for _, c := range cs {
		switch c.Kind {
		case kindTableBind, kindTableRef, kindTableQuery:
			continue
		case kindModel:
			c.Kind, c.Base = kindTable, ""
		}
		out = append(out, c)
	}
	return out
}

// joinTables gives each use of a table the table, where another of files names
// it: by the import the name comes from, through the modules that give it on;
// by the one name a query builder's schemas give it; or by the model a Prisma
// schema under rt maps to it. A use that leads to no table is dropped, and a
// model no schema holds is the table of its name, but where a schema was read
// and its receiver does not say it is Prisma's.
func (r Resolver) joinTables(rt *os.Root, files []scanned, x *symIndex) {
	if r.Of != "ts" {
		return
	}
	tables := map[string]map[string]string{} // by the module's path, then the name
	queried := map[string]string{}           // by the name, alone and under its unit; "" for two tables
	var models *prismaModels
	for _, s := range files {
		for _, c := range s.f.Contracts {
			switch c.Kind {
			case kindModel:
				if models == nil {
					models = readPrismaModels(rt, r.Units)
				}
			case kindTableBind:
				if tables[s.at.stem] == nil {
					tables[s.at.stem] = map[string]string{}
				}
				tables[s.at.stem][c.Name] = c.Base
				for _, key := range [2]string{c.Name, s.at.unit + "\x00" + c.Name} {
					if was, ok := queried[key]; ok && was != c.Base {
						queried[key] = ""
					} else {
						queried[key] = c.Base
					}
				}
			}
		}
	}
	for i := range files {
		s := &files[i]
		if !slices.ContainsFunc(s.f.Contracts, func(c Contract) bool {
			return c.Kind == kindTableBind || c.Kind == kindTableRef || c.Kind == kindTableQuery || c.Kind == kindModel
		}) {
			continue
		}
		var out []Contract
		for _, c := range s.f.Contracts {
			name := c.Name
			switch c.Kind {
			case kindTableBind:
				continue
			case kindTableRef:
				name = x.tableTS(x.modules[s.at.stem], c.Name, c.Base, tables)
			case kindTableQuery:
				if name = queried[s.at.unit+"\x00"+c.Name]; name == "" {
					name = queried[c.Name]
				}
			case kindModel:
				if tbl, read := models.table(s.at.unit, c.Name); tbl != "" {
					name = tbl
				} else if read && c.Base == "" {
					continue
				}
			default:
				out = append(out, c)
				continue
			}
			if name != "" {
				c.Kind, c.Name, c.Base = kindTable, name, ""
				out = append(out, c)
			}
		}
		s.f.Contracts = out
	}
}

// tableTS is the table local, a name the module m imports, is set to where it
// is declared, or, where local is a whole module, the one its member is; ""
// for none. A name given on is followed as a function's is (exportTS), through
// at most maxHops modules.
func (x *symIndex) tableTS(m *module, local, member string, tables map[string]map[string]string) string {
	if m == nil {
		return ""
	}
	b, ok := m.binds[local]
	if !ok {
		return ""
	}
	type step struct {
		from   *module
		b      binding
		member string // what is asked of the module b.name is, "" for b.name itself
	}
	first := step{m, b, member}
	if member != "" && b.name == "" {
		first = step{m, binding{name: member, spec: b.spec}, ""}
	}
	todo := []step{first}
	for n := 0; n < len(todo) && n < maxHops; n++ {
		m, b, member := todo[n].from, todo[n].b, todo[n].member
		if b.name == "" {
			continue
		}
		if b.spec != "" {
			stem, ok := x.moduleTS(m.at, b.spec)
			if m = x.modules[stem]; !ok || m == nil {
				continue
			}
			if e, ok := m.exports[b.name]; ok {
				if e.name == "" && member != "" { // export * as schema from './schema'
					todo = append(todo, step{m, binding{name: member, spec: e.spec}, ""})
				} else {
					todo = append(todo, step{m, e, member})
				}
				continue
			}
		}
		if member == "" {
			if tbl := tables[m.at.stem][b.name]; tbl != "" {
				return tbl
			}
		}
		if b.spec == "" { // given under this name, and taken from another
			if from, ok := m.binds[b.name]; ok {
				if from.name == "" && member != "" {
					from, member = binding{name: member, spec: from.spec}, ""
				}
				todo = append(todo, step{m, from, member})
			}
			continue
		}
		if b.name == "default" {
			continue
		}
		for _, s := range m.stars[:min(len(m.stars), maxHops)] {
			if len(todo) < maxHops {
				todo = append(todo, step{m, binding{name: b.name, spec: s.spec}, member})
			}
		}
	}
	return ""
}

// confScoped is the confidence of a route served or requested by a test or a
// benchmark: it is written, and is no sign that the program itself does.
const confScoped = 0.3

// routeScope is what the file rel is run for, by the marks tools find such
// files by: "test", "benchmark", or "" for the program's own. The file's
// name says it before a directory does, and the nearest directory before
// one further out.
func routeScope(rel string) string {
	dir, name := path.Split(rel)
	for _, m := range [...]struct{ mark, scope string }{
		{"_test.", "test"}, {".test.", "test"}, {"_spec.", "test"}, {".spec.", "test"},
		{"_bench.", "benchmark"}, {".bench.", "benchmark"},
	} {
		if strings.Contains(name, m.mark) {
			return m.scope
		}
	}
	dirs := strings.Split(dir, "/")
	for k := len(dirs) - 1; k >= 0; k-- {
		switch dirs[k] {
		case "test", "tests", "__tests__":
			return "test"
		case "bench", "benchmarks":
			return "benchmark"
		}
	}
	return ""
}

// contracts writes the contracts and tables of a file, each from the
// function or the method around it, or from the file, at the line of the
// first. A request's edge holds what it is built from, which its node holds
// only where every request of that route is built from the same. A route's
// edge from a test or a benchmark says so, at confScoped.
func (w *writer) contracts(s scanned, bases map[graph.ID]string) {
	around := innermost(s.all, "func", "method")
	seen := map[string]bool{}
	scope := routeScope(s.rel)
	for _, c := range s.f.Contracts {
		id, src := contractID(s.at, c), graph.FileID(s.rel)
		if d := around.at(c.At); d >= 0 {
			src = w.r.symbol(w.sp, s.at, s.all[d])
		}
		if key := (graph.Edge{Src: src, Pred: c.Pred, Dst: id}).Key(); seen[key] {
			continue
		} else {
			seen[key] = true
		}
		line := map[string]string{"line": strconv.Itoa(c.Line)}
		if c.Kind == kindTable {
			w.node(id, "table", w.conf, "", map[string]string{"name": c.Name})
			w.edge(src, c.Pred, id, w.conf, line)
			continue
		}
		node, status := map[string]string{"ckind": c.Kind, "name": c.Name}, graph.Status("")
		if c.Pred != graph.Exposes {
			status = graph.Unresolved
		}
		if b := bases[id]; b != "" {
			node[graph.ConsumerBaseAttr] = b
		}
		if c.Pred == graph.Consumes && c.Base != "" {
			line[graph.ConsumerBaseAttr] = c.Base
		}
		conf := confContract
		if scope != "" && (c.Pred == graph.Exposes || c.Pred == graph.Consumes) {
			line["scope"], conf = scope, confScoped
		}
		w.node(id, "contract", confContract, status, node)
		w.edge(src, c.Pred, id, conf, line)
	}
}
