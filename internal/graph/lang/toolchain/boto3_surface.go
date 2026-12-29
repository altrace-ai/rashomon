package toolchain

import (
	"bytes"
	"encoding/json"
	"iter"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
)

// SurfaceKind is what a source file asks of an installed package that the
// package does not have.
type SurfaceKind uint8

const (
	SurfaceUnknownService SurfaceKind = iota + 1
	SurfaceUnknownOp
	SurfaceUnknownKwarg
	SurfaceMissingRequired
	SurfaceMissingSymbol
)

func (k SurfaceKind) String() string {
	// A kind past the last is the zero one.
	return [...]string{"unknown", "unknown-service", "unknown-operation", "unknown-kwarg", "missing-required", "missing-symbol"}[min(k, 6)%6]
}

// SurfaceFinding is one disagreement between a source file and an installed
// package. Version is "" where no METADATA states it, Line counts from 1, and
// Suggestions is the closest real names, at most three.
type SurfaceFinding struct {
	Kind        SurfaceKind
	Package     string
	Version     string
	Target      string
	Name        string
	Line        int
	Suggestions []string
	Message     string
}

// surfaceSites is the site-packages of the nearest environment at or above
// dir. A directory is one whose names can be listed: a Tree's Has answers for
// regular files alone.
func surfaceSites(t Tree, dir string) []string {
	dir = path.Clean(dir)
	for range maxClimb {
		var sites []string
		for _, env := range venvDirs {
			for _, name := range t.List(at(dir, env+"/lib")) {
				if strings.HasPrefix(name, "python") {
					sites = append(sites, at(dir, env+"/lib/"+name+"/site-packages"))
				}
			}
			sites = append(sites, at(dir, env+"/Lib/site-packages"))
		}
		sites = slices.DeleteFunc(sites, func(s string) bool { return len(t.List(s)) == 0 })
		if len(sites) > 0 || dir == "." || dir == "/" {
			return sites
		}
		dir = path.Dir(dir)
	}
	return nil
}

// surfaceVersion is the version the METADATA of dist states, "" for none and
// for a line that is no version (publicVersion).
func surfaceVersion(t Tree, site, dist string) string {
	norm := func(s string) string { return strings.ToLower(strings.NewReplacer("_", "-", ".", "-").Replace(s)) }
	for _, name := range t.List(site) {
		base, ok := strings.CutSuffix(name, ".dist-info")
		if i := strings.LastIndexByte(base, '-'); !ok || i < 0 || norm(base[:i]) != norm(dist) {
			continue
		}
		b, _ := surfaceRead(t, site+"/"+name+"/METADATA", maxPyStubBytes)
		head, _, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n\n")
		if _, v, ok := strings.Cut("\n"+head, "\nVersion:"); ok {
			v, _, _ = strings.Cut(v, "\n")
			return publicVersion(v)
		}
	}
	return ""
}

// surfVal is what a name is known to be: an import 'i' of name from mod, or
// what a verifier made of a value. The zero one is not known.
type surfVal struct {
	kind      byte
	mod, name string
}

// surfRules is a verifier as a walk asks it: what a target is bound to, and
// whether a statement's own imports and calls hold.
type surfRules interface {
	bind(e *surfEnv, t surfTarget) surfVal
	check(e *surfEnv, st surfStmt)
}

// surfEnv is one scope's names. shared is those some function rebinds in a
// scope not its own, which are never known.
type surfEnv struct {
	up     *surfEnv
	names  map[string]surfVal
	shared map[string]bool
}

func (e *surfEnv) get(name string) (surfVal, bool) {
	for ; e != nil; e = e.up {
		if v, ok := e.names[name]; ok {
			return v, true
		}
	}
	return surfVal{}, false
}

// path is toks as written, the first name by where it was imported from.
func (e *surfEnv) path(toks []surfTok) string {
	var s strings.Builder
	for i, t := range toks {
		if i == 0 {
			if v, ok := e.get(t.text); ok {
				t.text = strings.TrimSuffix(v.mod+"."+v.name, ".")
			}
		}
		s.WriteString(t.text)
	}
	return s.String()
}

// set binds name to v. In a block that may not run, a name bound to something
// else before may be either from there on.
func (e *surfEnv) set(name string, v surfVal, nested bool) {
	if old, ok := e.names[name]; e.shared[name] || nested && ok && old != v {
		v = surfVal{}
	}
	e.names[name] = v
}

// pyLast is the last name of a dotted one that toks starts with.
func pyLast(toks []surfTok) (name string) {
	for _, t := range toks {
		if t.in("([") {
			break
		}
		if t.kind == 'n' {
			name = t.text
		}
	}
	return name
}

// surfaceReceiver is x of a call x.name(...) whose name is toks[i].
func surfaceReceiver(toks []surfTok, i int) (string, bool) {
	if i < 2 || i+1 >= len(toks) || toks[i].kind != 'n' || !toks[i-1].is(".") || !toks[i+1].is("(") ||
		toks[i-2].kind != 'n' || i > 2 && toks[i-3].is(".") {
		return "", false
	}
	return toks[i-2].text, true
}

// botoServiceModel is what a service-2.json is read for.
type botoServiceModel struct {
	Operations map[string]struct {
		Input *struct {
			Shape string `json:"shape"`
		} `json:"input"`
	} `json:"operations"`
	Shapes map[string]botoShape `json:"shapes"`

	// byFold is each operation by its name folded.
	byFold map[string]string
}

// botoExtras is what a service-2.sdk-extras.json is read for: the parameters
// botocore takes past the service's own model.
type botoExtras struct {
	Merge struct {
		Shapes map[string]botoShape `json:"shapes"`
	} `json:"merge"`
}

type botoShape struct {
	Members  map[string]botoMember `json:"members"`
	Required []string              `json:"required"`
}

type botoMember struct {
	// IdempotencyToken marks a member botocore fills in itself.
	IdempotencyToken bool `json:"idempotencyToken"`
}

// Boto3Verifier checks a file's boto3 client calls against the service models
// of the botocore installed beside it. It opens no connection, reads a model
// on its first use and keeps it, and is not safe for concurrent use.
type Boto3Verifier struct {
	surfaceBase
	data     string
	services func() []string
	models   map[string]*botoServiceModel
}

// NewBoto3Verifier is the verifier for the environment at or above dir. It
// reads nothing.
func NewBoto3Verifier(t Tree, dir string) *Boto3Verifier {
	v := &Boto3Verifier{surfaceBase: newSurfaceBase(t, dir), models: map[string]*botoServiceModel{}}
	v.services = sync.OnceValue(v.locate)
	return v
}

// Verify is what src, the Python file rel, asks of boto3 that the installed
// botocore does not have, in line order and at most maxSurfaceFindings. It is
// nil where none is installed.
func (v *Boto3Verifier) Verify(rel string, src []byte) []SurfaceFinding {
	if !bytes.Contains(src, []byte("boto3")) || len(v.services()) == 0 {
		return nil
	}
	return v.verify(v, rel, src)
}

// locate finds the installed botocore's data and the services it has.
func (v *Boto3Verifier) locate() (services []string) {
	for _, site := range v.sites() {
		v.data = site + "/botocore/data"
		file := func(name string) bool { return slices.Contains([]string{".json", ".gz", ".py"}, path.Ext(name)) }
		if services = slices.DeleteFunc(slices.Clone(v.t.List(v.data)), file); len(services) > 0 {
			break
		}
	}
	return services
}

// has reports an installed service, or the one alias botocore still takes.
func (v *Boto3Verifier) has(svc string) bool {
	return svc == "runtime.sagemaker" || slices.Contains(v.services(), svc)
}

// botoDecode reads the JSON file base, plain or compressed. there is whether
// it exists, read or not.
func botoDecode[T any](t Tree, base string) (v *T, there bool) {
	for _, end := range [...]string{".json", ".json.gz"} {
		raw, ok := surfaceRead(t, base+end, maxServiceJSONBytes)
		if ok && end == ".json.gz" {
			raw, ok = surfaceGunzip(raw)
		}
		if v = new(T); ok && json.Unmarshal(raw, v) == nil {
			return v, true
		}
		there = there || t.Has(base+end)
	}
	return nil, there
}

// model is svc's newest model with what botocore adds to it, nil where either
// cannot be read.
func (v *Boto3Verifier) model(svc string) *botoServiceModel {
	if m, ok := v.models[svc]; ok {
		return m
	}
	v.models[svc] = nil
	latest := ""
	for _, name := range v.t.List(v.data + "/" + svc) {
		if name != "" && isDigit(name[0]) {
			latest = max(latest, name)
		}
	}
	base := v.data + "/" + svc + "/" + latest + "/service-2"
	m, _ := botoDecode[botoServiceModel](v.t, base)
	more, there := botoDecode[botoExtras](v.t, base+".sdk-extras")
	if m == nil || len(m.Operations) == 0 || there && more == nil {
		return nil
	}
	m.byFold = map[string]string{}
	for op := range m.Operations {
		m.byFold[botoFold(op)] = op
	}
	if more != nil {
		for name, extra := range more.Merge.Shapes {
			shape, ok := m.Shapes[name]
			if !ok {
				continue // no operation of the model takes it
			}
			if shape.Members == nil {
				shape.Members = map[string]botoMember{}
			}
			maps.Copy(shape.Members, extra.Members)
			m.Shapes[name] = shape
		}
	}
	v.models[svc] = m
	return m
}

// botoAlias is the member that name stands for in a call of op, by botocore's
// own _add_parameter_aliases, "" for a name that is no alias.
func botoAlias(svc, op, name string) string {
	switch {
	case svc == "ec2" && name == "Filters":
		return "Filter"
	case svc == "logs" && op == "CreateExportTask" && name == "fromTime":
		return "from"
	case svc == "cloudsearchdomain" && op == "Search" && name == "returnFields":
		return "return"
	}
	return ""
}

// pyKeyword reports a word no call can give as a keyword's name.
func pyKeyword(name string) bool {
	return slices.Contains(strings.Fields("False None True and as assert async await break class continue def del elif else except finally "+
		"for from global if import in is lambda nonlocal not or pass raise return try while with yield"), name)
}

// botoFold is an operation's name with its case and underscores dropped, the
// one form its model and its method share.
func botoFold(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }

// botoSnake is the method an operation is called by: GetDBInstance is
// get_db_instance, and DescribeVPCs describe_vpcs.
func botoSnake(op string) string {
	upper := func(i int) bool { return i < len(op) && op[i] >= 'A' && op[i] <= 'Z' }
	lower := func(i int) bool { return i < len(op) && op[i] >= 'a' && op[i] <= 'z' }
	var b strings.Builder
	for i := range len(op) {
		plural := i+1 < len(op) && op[i+1] == 's' && !lower(i+2)
		if i > 0 && upper(i) && (!upper(i-1) || lower(i+1) && !plural) {
			b.WriteByte('_')
		}
		b.WriteByte(op[i])
	}
	return strings.ToLower(b.String())
}

// botoBuiltin reports a method every client has, or one boto3 and botocore
// add to a service's client past its model.
func botoBuiltin(svc, name string) bool {
	in := func(names string) bool { return slices.Contains(strings.Fields(names), name) }
	return strings.HasPrefix(name, "_") ||
		in("can_paginate get_paginator get_waiter generate_presigned_url generate_presigned_post close exceptions meta waiter_names") ||
		svc == "s3" && in("upload_file download_file upload_fileobj download_fileobj copy") ||
		svc == "rds" && in("generate_db_auth_token") ||
		svc == "dsql" && in("generate_db_connect_auth_token generate_db_connect_admin_auth_token")
}

// created is the service of the client call whose method is named at toks[i],
// "" for any other call and for a service no literal names. end is the offset
// of the call's closing parenthesis, -1 where the call pins an API version of
// its own and so has another model.
func (v *Boto3Verifier) created(e *surfEnv, toks []surfTok, i int) (svc string, end int) {
	recv, ok := surfaceReceiver(toks, i)
	if !ok || !toks[i].word("client") {
		return "", -1
	}
	val, _ := e.get(recv)
	if val.kind != 's' && e.path(toks[i-2:i-1]) != "boto3" &&
		(val != surfVal{} || !strings.Contains(strings.ToLower(recv), "session")) {
		return "", -1
	}
	args, end := surfaceArgs(toks, i+1)
	var name []surfTok
	if len(args.pos) > 0 {
		name = args.pos[0]
	}
	if len(args.pos) > 2 {
		end = -1
	}
	for _, kw := range args.kw {
		switch kw[0].text {
		case "service_name":
			name = kw[2:]
		case "api_version":
			end = -1
		}
	}
	if len(name) != 1 || name[0].kind != 's' {
		return "", -1
	}
	return name[0].text, end
}

func (v *Boto3Verifier) check(e *surfEnv, st surfStmt) {
	for i, t := range st.toks {
		recv, ok := surfaceReceiver(st.toks, i)
		if !ok || st.guard&guardAll != 0 || v.full() {
			continue
		}
		svc, end := v.created(e, st.toks, i)
		if val, _ := e.get(recv); svc == "" && val.kind == 'c' {
			v.call(val.mod, st.toks, i)
		} else if svc != "" && !v.has(svc) {
			v.add(SurfaceFinding{Kind: SurfaceUnknownService, Package: "botocore", Target: svc, Name: svc, Line: t.line}, "botocore", slices.Values(v.services()))
		} else if j := end + 2; svc != "" && end > 0 && j+1 < len(st.toks) && st.toks[j-1].is(".") && st.toks[j+1].is("(") {
			v.call(svc, st.toks, j)
		}
	}
}

// call checks the operation named at toks[i], and its arguments, on svc.
func (v *Boto3Verifier) call(svc string, toks []surfTok, i int) {
	m := v.model(svc)
	if m == nil || botoBuiltin(svc, toks[i].text) {
		return
	}
	add := func(kind SurfaceKind, name string, line int, real iter.Seq[string]) {
		v.add(SurfaceFinding{Kind: kind, Package: "botocore", Target: svc + "." + toks[i].text, Name: name, Line: line}, "botocore", real)
	}
	op, ok := m.byFold[botoFold(toks[i].text)]
	if !ok {
		add(SurfaceUnknownOp, toks[i].text, toks[i].line, func(yield func(string) bool) {
			for op := range m.Operations {
				if !yield(botoSnake(op)) {
					return
				}
			}
		})
		return
	}
	var shape botoShape
	if in := m.Operations[op].Input; in != nil {
		shape, ok = m.Shapes[in.Shape]
	}
	args, end := surfaceArgs(toks, i+1)
	if !ok || end < 0 || args.splat {
		return
	}
	passed := map[string]bool{}
	for _, kw := range args.kw {
		name := kw[0].text
		_, known := shape.Members[name]
		if real := botoAlias(svc, op, name); !known && real != "" {
			_, known = shape.Members[real]
			passed[real] = known
		}
		if passed[name] = true; !known {
			add(SurfaceUnknownKwarg, name, kw[0].line, maps.Keys(shape.Members))
		}
	}
	for _, need := range shape.Required {
		// botocore fills in an idempotency token, and glacier's account. A
		// keyword of Python's is given by an alias, or not by name at all.
		// s3control's account is filled in from an Outposts ARN in Name or Bucket.
		if !passed[need] && !pyKeyword(need) && !shape.Members[need].IdempotencyToken && !(svc == "glacier" && need == "accountId") &&
			!(svc == "s3control" && need == "AccountId" && (passed["Name"] || passed["Bucket"])) {
			add(SurfaceMissingRequired, need, toks[i].line, nil)
		}
	}
}

// bind is the client ('c', of the service mod) or the session ('s') that a
// value makes or an annotation names. A session of another library is one no
// name gives away ('x').
func (v *Boto3Verifier) bind(e *surfEnv, t surfTarget) surfVal {
	k := slices.IndexFunc(t.val, func(t surfTok) bool { return t.is("(") }) - 1
	if k >= 0 && surfaceClose(t.val, k+1) == len(t.val)-1 {
		if svc, end := v.created(e, t.val, k); k == 2 && end > 0 && v.has(svc) {
			return surfVal{kind: 'c', mod: svc}
		}
		if slices.Contains([]string{"Session", "boto3.Session", "boto3.session.Session"}, e.path(t.val[:k+1])) {
			return surfVal{kind: 's'}
		} else if t.val[k].word("Session") {
			return surfVal{kind: 'x'}
		}
	}
	name := e.path(t.ann)
	svc, ok := strings.CutPrefix(name, "mypy_boto3_")
	if svc, _, _ = strings.Cut(svc, "."); !ok || !strings.HasSuffix(name, "Client") || strings.ContainsAny(name, "|[") {
		return surfVal{}
	}
	for _, s := range [...]string{svc, strings.ReplaceAll(svc, "_", "-")} {
		if v.has(s) {
			return surfVal{kind: 'c', mod: s}
		}
	}
	return surfVal{}
}
