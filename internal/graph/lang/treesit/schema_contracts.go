package treesit

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// ExtractSchemaContracts is an exported helper for callers indexing standalone
// contract/schema files outside Resolver.Claims: schema.prisma,
// openapi.{yaml,yml,json}, and *.graphql/*.gql. Schema HTTP/RPC nodes are
// scoped under "spec:<format>" so they never collide with unresolved consumer
// "?" nodes.
func ExtractSchemaContracts(rel string, content []byte, rev graph.Rev) []graph.Record {
	base := strings.ToLower(path.Base(rel))
	switch {
	case base == "schema.prisma" || strings.HasSuffix(base, ".prisma"):
		return extractPrismaSchema(rel, content, rev)
	case base == "openapi.json" || base == "swagger.json":
		return extractOpenAPIJSON(rel, content, rev)
	case base == "openapi.yaml" || base == "openapi.yml" || base == "swagger.yaml" || base == "swagger.yml":
		return extractOpenAPIYAML(rel, content, rev)
	case strings.HasSuffix(base, ".graphql") || strings.HasSuffix(base, ".gql"):
		return extractGraphQLSchema(rel, content, rev)
	}
	return nil
}

// SchemaRecords implements lang.SchemaReader via ExtractSchemaContracts.
func (Resolver) SchemaRecords(rel string, content []byte, rev graph.Rev) []graph.Record {
	return ExtractSchemaContracts(rel, content, rev)
}

func schemaProv(fileID graph.ID) graph.Prov {
	return graph.Prov{Extractor: provExtractor, Version: provVersion, Evidence: []string{string(fileID)}}
}

func schemaTableRecords(fileID graph.ID, name string, line int, rev graph.Rev) []graph.Record {
	id := graph.TableID(name)
	p := schemaProv(fileID)
	return []graph.Record{
		{Node: &graph.Node{ID: id, Kind: "table", Tier: graph.Declared, Conf: 1.0, Rev: rev, Prov: p, Attrs: map[string]string{"name": name}}},
		{Edge: &graph.Edge{Src: fileID, Pred: graph.Declares, Dst: id, Tier: graph.Declared, Conf: 1.0, Rev: rev, Prov: p, Attrs: map[string]string{"line": strconv.Itoa(line)}}},
	}
}

func schemaContractRecords(fileID graph.ID, ckind, scope, name string, pred graph.Pred, line int, rev graph.Rev) []graph.Record {
	id := graph.ContractID(ckind, scope, name)
	p := schemaProv(fileID)
	return []graph.Record{
		{Node: &graph.Node{ID: id, Kind: "contract", Tier: graph.Declared, Conf: 1.0, Status: graph.Asserted, Rev: rev, Prov: p, Attrs: map[string]string{"ckind": ckind, "name": name}}},
		{Edge: &graph.Edge{Src: fileID, Pred: pred, Dst: id, Tier: graph.Declared, Conf: 1.0, Rev: rev, Prov: p, Attrs: map[string]string{"line": strconv.Itoa(line)}}},
	}
}

func extractPrismaSchema(rel string, content []byte, rev graph.Rev) []graph.Record {
	var out []graph.Record
	for _, m := range parsePrismaModels(content) {
		out = append(out, schemaTableRecords(graph.FileID(rel), m.table, m.line, rev)...)
	}
	return out
}

// prismaModel is one model of a Prisma schema, and the table it is of: the one
// @@map names, or the one of the model's own name.
type prismaModel struct {
	name, table string
	line        int
}

// prismaModels is the table of each model by the name a client gives it, the
// model's with its first letter in lower case, of each unit with a schema.
type prismaModels struct{ units map[string]map[string]string }

// readPrismaModels reads the schema of each of units, and the root's, where the
// tool looks for one.
func readPrismaModels(rt *os.Root, units []string) *prismaModels {
	out := &prismaModels{units: map[string]map[string]string{}}
	for _, u := range append([]string{"."}, units...) {
		if out.units[u] != nil {
			continue
		}
		for _, at := range [...]string{"prisma/schema.prisma", "schema.prisma", "src/prisma/schema.prisma", "db/schema.prisma"} {
			b, err := rootio.ReadRegular(rt, filepath.FromSlash(path.Join(u, at)), maxSourceBytes)
			if err != nil {
				continue
			}
			tables := map[string]string{}
			for _, m := range parsePrismaModels(b) {
				tables[strings.ToLower(m.name[:1])+m.name[1:]] = m.table
			}
			out.units[u] = tables
			break
		}
	}
	return out
}

// table is the table of the model a client in unit calls name: by the unit's
// own schema, or, where it has none, by the others', which must agree. read is
// whether any schema was read.
func (p *prismaModels) table(unit, name string) (tbl string, read bool) {
	if own := p.units[unit]; own != nil {
		return own[name], true
	}
	for _, tables := range p.units {
		t := tables[name]
		if t != "" && tbl != "" && t != tbl {
			return "", true
		}
		if t != "" {
			tbl = t
		}
	}
	return tbl, len(p.units) > 0
}

// parsePrismaModels is the models of a schema, in its order. A model ends at a
// line that opens with its brace: a default may hold one (@default("{}")).
func parsePrismaModels(content []byte) []prismaModel {
	var out []prismaModel
	modelName, modelLine, mapped := "", 0, ""
	flush := func() {
		if modelName == "" {
			return
		}
		tbl := modelName
		if mapped != "" {
			tbl = mapped
		}
		if isSimpleTable(tbl) {
			out = append(out, prismaModel{modelName, tbl, modelLine})
		}
		modelName, modelLine, mapped = "", 0, ""
	}
	for idx, raw := range strings.Split(string(content), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "//") {
			continue
		}
		if modelName == "" {
			if rest, ok := strings.CutPrefix(line, "model "); ok {
				fields := strings.Fields(rest)
				if len(fields) > 0 && isSimpleTable(fields[0]) {
					modelName, modelLine = fields[0], idx+1
				}
			}
			continue
		}
		if strings.HasPrefix(line, "@@map(") {
			if q := firstQuoted(line); q != "" {
				mapped = q
			}
		}
		if strings.HasPrefix(line, "}") {
			flush()
		}
	}
	flush()
	return out
}

func firstQuoted(s string) string {
	for _, q := range [2]byte{'"', '\''} {
		start := strings.IndexByte(s, q)
		if start < 0 {
			continue
		}
		end := strings.IndexByte(s[start+1:], q)
		if end > 0 {
			return s[start+1 : start+1+end]
		}
	}
	return ""
}

func extractOpenAPIJSON(rel string, content []byte, rev graph.Rev) []graph.Record {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil
	}
	fileID := graph.FileID(rel)
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		if strings.HasPrefix(p, "/") {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var out []graph.Record
	for _, routePath := range paths {
		methods := make([]string, 0, len(doc.Paths[routePath]))
		for m := range doc.Paths[routePath] {
			methods = append(methods, m)
		}
		sort.Strings(methods)
		for _, method := range methods {
			if verb := httpVerb(strings.ToLower(method)); verb != "" {
				out = append(out, schemaContractRecords(fileID, kindHTTP, "spec:openapi", graph.HTTPCanonical(verb, routePath), graph.Exposes, 1, rev)...)
			}
		}
	}
	return out
}

func extractOpenAPIYAML(rel string, content []byte, rev graph.Rev) []graph.Record {
	fileID := graph.FileID(rel)
	var out []graph.Record
	inPaths := false
	pathsIndent, pathIndent, methodIndent := -1, -1, -1
	curPath := ""
	for idx, raw := range strings.Split(string(content), "\n") {
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if !inPaths {
			if trim == "paths:" {
				inPaths, pathsIndent = true, indent
			}
			continue
		}
		if indent <= pathsIndent {
			break
		}
		key, _, hasColon := strings.Cut(trim, ":")
		if !hasColon {
			continue
		}
		key = strings.Trim(strings.TrimSpace(key), `"'`)
		if strings.HasPrefix(key, "/") && (pathIndent < 0 || indent == pathIndent) {
			curPath, pathIndent, methodIndent = key, indent, -1
			continue
		}
		if curPath == "" || indent <= pathIndent {
			continue
		}
		if methodIndent < 0 {
			methodIndent = indent
		}
		if indent == methodIndent {
			if verb := httpVerb(strings.ToLower(key)); verb != "" {
				out = append(out, schemaContractRecords(fileID, kindHTTP, "spec:openapi", graph.HTTPCanonical(verb, curPath), graph.Exposes, idx+1, rev)...)
			}
		}
	}
	return out
}

func extractGraphQLSchema(rel string, content []byte, rev graph.Rev) []graph.Record {
	fileID := graph.FileID(rel)
	var out []graph.Record
	curType, inBlockDoc, parenDepth := "", false, 0
	emitField := func(line string, lineNum int) {
		if end := strings.IndexAny(line, "(: "); end > 0 {
			if field := line[:end]; isSimpleTable(field) {
				pred := graph.Exposes
				if curType == "Subscription" {
					pred = graph.Publishes
				}
				out = append(out, schemaContractRecords(fileID, "rpc", "spec:graphql", curType+"."+field, pred, lineNum, rev)...)
			}
		}
	}
	for idx, raw := range strings.Split(string(content), "\n") {
		line := strings.TrimSpace(raw)
		if inBlockDoc {
			if strings.Contains(line, `"""`) {
				inBlockDoc = false
			}
			continue
		}
		if strings.HasPrefix(line, `"""`) {
			if strings.Count(line, `"""`) == 1 {
				inBlockDoc = true
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, `"`) {
			continue
		}
		if curType == "" {
			line = strings.TrimPrefix(line, "extend ")
			rest, ok := strings.CutPrefix(line, "type ")
			if !ok {
				continue
			}
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				continue
			}
			tname := strings.TrimSuffix(fields[0], "{")
			if tname != "Query" && tname != "Mutation" && tname != "Subscription" {
				continue
			}
			curType = tname
			if open := strings.IndexByte(rest, '{'); open >= 0 {
				if inner := strings.TrimSpace(rest[open+1:]); inner != "" {
					if closeIdx := strings.IndexByte(inner, '}'); closeIdx >= 0 {
						emitField(strings.TrimSpace(inner[:closeIdx]), idx+1)
						curType = ""
					} else {
						emitField(inner, idx+1)
					}
				}
			}
			continue
		}
		if parenDepth == 0 && strings.HasPrefix(line, "}") {
			curType = ""
			continue
		}
		if parenDepth == 0 {
			emitField(line, idx+1)
		}
		parenDepth += strings.Count(line, "(") - strings.Count(line, ")")
		if parenDepth < 0 {
			parenDepth = 0
		}
	}
	return out
}
