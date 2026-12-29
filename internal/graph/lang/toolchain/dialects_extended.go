package toolchain

import (
	"bytes"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// extendedDialects is the rows of dialects whose wrong form one line shows.
// The forms that need more of the file read are extended's.
func extendedDialects() []dialect {
	const from = `^\s*from\s+langchain\.`
	v0_2, v0_93 := Version{0, 2, 0, 2}, Version{0, 93, 0, 2}
	return []dialect{
		{eco: Python, label: "FastAPI", pkg: "fastapi", forms: []form{
			{lo: v0_93, hint: "on_event", pattern: `^\s*@.*\.on_event\(\s*["'](startup|shutdown)["']\s*\)`, flags: inText, theirs: "0.92", construct: "@app.on_event()", rewrite: "lifespan async context manager passed to FastAPI(lifespan=...)"},
		}},
		{eco: Python, label: "pandas", pkg: "pandas", forms: []form{
			{lo: v2, hint: ".iteritems(", pattern: `\.iteritems\(\s*\)`, theirs: "1", construct: "iteritems()", rewrite: "items()"},
			{lo: v2, hint: ".ix[", pattern: `\.ix\[`, theirs: "0", construct: ".ix[]", rewrite: ".loc[] or .iloc[]"},
		}},
		{eco: Python, label: "LangChain", pkg: "langchain", forms: []form{
			{lo: v0_2, hint: "langchain.chat_models", pattern: from + `chat_models(\.\w+)?\s+import\b.*\b(Azure)?Chat[A-Z]\w*`, theirs: "0.1", construct: "a chat model from langchain.chat_models", rewrite: "langchain_openai, langchain_anthropic, or langchain.chat_models.init_chat_model"},
			{lo: v0_2, hint: "langchain.llms", pattern: from + `llms(\.\w+)?\s+import\b.*\b(Azure)?(OpenAI|OpenAIChat|Anthropic|HuggingFace\w*|Ollama|Cohere|Bedrock|VertexAI|LlamaCpp|GPT4All|Replicate|CTransformers|GooglePalm|Together|VLLM)\b`, theirs: "0.1", construct: "a model from langchain.llms", rewrite: "langchain_openai or langchain_community.llms"},
			// CacheBackedEmbeddings is langchain's own still.
			{lo: v0_2, hint: "langchain.embeddings", pattern: from + `embeddings(\.\w+)?\s+import\b.*\b(AzureOpenAI|OpenAI|HuggingFace\w*|SentenceTransformer|Cohere|Bedrock|Ollama|VertexAI|GooglePalm|LlamaCpp|GPT4All|Fake)Embeddings\b`, theirs: "0.1", construct: "a provider from langchain.embeddings", rewrite: "langchain_openai or langchain_community.embeddings"},
			{lo: v0_2, hint: "langchain.vectorstores", pattern: from + `vectorstores(\.\w+)?\s+import\b.*\b(FAISS|Chroma|Pinecone|Qdrant|Weaviate|Milvus|Zilliz|PGVector|SupabaseVectorStore|Redis|Elastic\w+|OpenSearchVectorSearch|MongoDBAtlasVectorSearch|DocArray\w+|LanceDB|DeepLake|Annoy|Clickhouse|Cassandra|SKLearnVectorStore|Typesense|Vectara|Neo4jVector|AzureSearch)\b`, theirs: "0.1", construct: "a store from langchain.vectorstores", rewrite: "langchain_community.vectorstores"},
			// BaseLoader and BlobLoader are langchain_core's, and langchain
			// hands them on.
			{lo: v0_2, hint: "langchain.document_loaders", pattern: from + `document_loaders(\.\w+)?\s+import\b.*\b([AC-Z]\w*|B[^al\W]\w*|Ba[^s\W]\w*|Bl[^o\W]\w*|Blo[^b\W]\w*|Blob\w+)Loader\b`, theirs: "0.1", construct: "a loader from langchain.document_loaders", rewrite: "langchain_community.document_loaders"},
		}},
	}
}

// extendedOpenAIModels, extendedAnthropicModels and googleModels add to the
// offline sunset list, on the terms openAIModels states.
func extendedOpenAIModels() []string {
	return []string{"o1-preview", "o1-preview-2024-09-12", "o1-mini", "o1-mini-2024-09-12", "gpt-4o-2024-05-13",
		"gpt-4o-realtime-preview-2024-10-01"}
}

func extendedAnthropicModels() []string {
	return []string{"claude-3-haiku-20240307", "claude-3-5-haiku-20241022", "claude-3-5-haiku-latest",
		"claude-3-7-sonnet-20250219", "claude-3-7-sonnet-latest"}
}

func googleModels() []string {
	return []string{"gemini-pro", "gemini-pro-vision", "gemini-1.0-pro", "gemini-1.0-pro-001", "gemini-1.0-pro-latest",
		"gemini-1.5-pro-001", "gemini-1.5-flash-001"}
}

// extended is the first added line in a form no single line proves wrong: one
// whose receiver, import or binding elsewhere in the file decides.
func (s *scan) extended() (Note, bool) {
	var reads []func() (Note, bool)
	switch s.eco {
	case Node:
		reads = append(reads, s.awsSDK, s.nextHeaders)
	case Python:
		reads = append(reads, s.boto3, s.pandasAppend, s.googleGenAI)
	}
	for _, read := range reads {
		if n, ok := read(); ok {
			return n, true
		}
	}
	return Note{}, false
}

// matches reports an added line of code, not one that asks a version before,
// with a match of pattern that holds accepts.
func (s *scan) matches(pattern string, holds func(m [][]byte) bool) bool {
	re := regexp.MustCompile(pattern)
	for i, l := range s.code {
		if !s.added[i] {
			continue
		}
		for _, m := range re.FindAllSubmatch(l, -1) {
			if holds(m) && !s.guarded(i) && !s.versioned(i) {
				return true
			}
		}
	}
	return false
}

func always([][]byte) bool { return true }

// mismatch is the note of label's version theirs written where v resolved.
func mismatch(label, theirs string, v Version, source, construct, rewrite string) Note {
	return Note{Class: Dialect, Runtime: label, Construct: construct, Rewrite: rewrite,
		Since: label + " " + theirs, Floor: label + " " + v.String(), Source: source}
}

// namedImport is one name between the braces of an import statement.
type namedImport struct {
	// name is the module's name for it, local the file's, spec the module.
	name, local, spec string
	line              int
	// added says the call wrote the name's line, or the one that names the
	// module.
	added bool
}

// namedImports is every named import of a Node file. The statement is matched
// where strings and comments are blank, so one quoted in either is none.
func (s *scan) namedImports() []namedImport {
	code := s.v.code
	if !bytes.Contains(code, []byte("import")) {
		return nil
	}
	var out []namedImport
	re := regexp.MustCompile(`(?m)(?:^|;)[ \t]*import\b\s*(?:type\b\s*)?(?:[\w$]+\s*,\s*)?\{([^{}]*)\}\s*from\s*["']`)
	for _, m := range re.FindAllSubmatchIndex(code, -1) {
		q := m[1] - 1
		n := bytes.IndexByte(code[q+1:], code[q])
		if n < 0 {
			continue
		}
		spec, from := string(s.v.text[q+1:q+1+n]), bytes.Count(code[:q], []byte{'\n'})
		at := m[2]
		for _, item := range bytes.Split(code[m[2]:m[3]], []byte{','}) {
			line := bytes.Count(code[:at+len(item)-len(bytes.TrimLeft(item, " \t\r\n"))], []byte{'\n'})
			at += len(item) + 1
			f := strings.Fields(string(item))
			if len(f) > 1 && f[0] == "type" && f[1] != "as" {
				f = f[1:]
			}
			if len(f) == 0 || !isIdent(f[0]) {
				continue
			}
			out = append(out, namedImport{name: f[0], local: f[len(f)-1], spec: spec, line: line, added: s.added[line] || s.added[from]})
		}
	}
	return out
}

// isIdent reports an ASCII JavaScript name.
func isIdent(s string) bool {
	for i := range len(s) {
		if !isWord(s[i]) && s[i] != '$' || i == 0 && isDigit(s[i]) {
			return false
		}
	}
	return s != ""
}

// barePackage reports a specifier that is a package's own name, scoped or
// not: no path, no subpath, no alias and none of Node's own modules.
func barePackage(spec string) bool {
	scope, name, scoped := strings.Cut(spec, "/")
	if scoped {
		if len(scope) < 2 || scope[0] != '@' {
			return false
		}
		scope = scope[1:]
	} else {
		scope, name = "x", spec
	}
	for _, part := range [...]string{scope, name} {
		for i := range len(part) {
			if !isWord(part[i]) && (i == 0 || part[i] != '-' && part[i] != '.') {
				return false
			}
		}
	}
	return name != "" && len(spec) <= 96 && (scoped || !nodeBuiltin(spec))
}

// nodeBuiltin reports a module of Node's own, which a package of the same
// name in node_modules does not stand for.
func nodeBuiltin(name string) bool {
	switch name {
	case "assert", "async_hooks", "buffer", "child_process", "cluster", "console", "constants", "crypto", "dgram",
		"diagnostics_channel", "dns", "domain", "events", "fs", "http", "http2", "https", "inspector", "module", "net",
		"os", "path", "perf_hooks", "process", "punycode", "querystring", "readline", "repl", "stream",
		"string_decoder", "sys", "timers", "tls", "trace_events", "tty", "url", "util", "v8", "vm", "wasi",
		"worker_threads", "zlib":
		return true
	}
	return false
}

// tsSource reports a TypeScript file, the only kind tsc holds to a package's
// declarations unasked.
func tsSource(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".ts", ".tsx", ".mts", ".cts":
		return true
	}
	return false
}

// unchecked reports whether a comment right over line i, or one at the file's
// head, tells tsc to pass its errors over.
func (s *scan) unchecked(i int) bool {
	if !bytes.Contains(s.ch.Src, []byte("@ts-")) {
		return false
	}
	src := bytes.Split(s.ch.Src, []byte{'\n'})
	comment := func(j int) bool { return len(bytes.TrimSpace(s.code[j])) == 0 }
	for j := i - 1; j >= 0 && comment(j); j-- {
		if bytes.Contains(src[j], []byte("@ts-ignore")) || bytes.Contains(src[j], []byte("@ts-expect-error")) {
			return true
		}
	}
	for j := 0; j < len(src) && comment(j); j++ {
		if bytes.Contains(src[j], []byte("@ts-nocheck")) {
			return true
		}
	}
	return false
}

// closest is the export that differs from name in case alone, or else by at
// most two letters.
func (sf *surface) closest(name string) string {
	best, near := "", 3
	for _, n := range slices.Sorted(maps.Keys(sf.names)) {
		if len(n) > 50 || !isIdent(n) || strings.IndexByte(n, '$') >= 0 {
			continue
		}
		if strings.EqualFold(n, name) {
			return n
		}
		if d := len(n) - len(name); len(name) < 5 || d > 2 || d < -2 {
			continue
		}
		if d := editDistance(n, name); d < near {
			best, near = n, d
		}
	}
	return best
}

// editDistance is the letters to add, drop or change to make a of b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diag := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := diag
			if a[i] != b[j] {
				cost++
			}
			diag = row[j+1]
			row[j+1] = min(cost, diag+1, row[j]+1)
		}
	}
	return row[len(b)]
}

// awsSDK is a call of one major of the AWS SDK in a file that imports only the
// other. A file that imports both is moving between them, and is let be.
func (s *scan) awsSDK() (Note, bool) {
	const label = "AWS SDK for JavaScript"
	old, clients := s.imports("aws-sdk"), s.imports("@aws-sdk")
	switch {
	case old && !clients:
		v, source, ok := Resolved(s.t, Node, s.ch.Rel, "aws-sdk")
		if !ok || v.Compare(v3) >= 0 || !s.matches(`\bnew\s+(\w+Command)\(`, func(m [][]byte) bool { return !s.ownCommand(string(m[1])) }) {
			return Note{}, false
		}
		return mismatch(label, "3", v, source, "client.send(new ...Command())", "the client method and its .promise()"), true
	case clients && !old:
		v, source, ok := s.awsClient()
		// A project that has both is moving too: a client of version 2 may
		// come from another of its files.
		if _, _, hasV2 := Resolved(s.t, Node, s.ch.Rel, "aws-sdk"); !ok || hasV2 {
			return Note{}, false
		}
		// A promise() of a value not just called is some other library's, as
		// are those of mysql2 and jQuery.
		if !s.imports("mysql2", "jquery") && s.matches(`(\)\s*|^\s*)\.promise\(\)`, always) {
			return mismatch(label, "2", v, source, ".promise() on a request", "await client.send(new ...Command())"), true
		}
		// `import * as AWS from "@aws-sdk/client-s3"` is version 3 all the same,
		// and an AWS the file imports, declares or takes as a parameter is
		// whatever its giver made it.
		const bound = `\bimport\b[^;\n]*\bAWS\b|\b(?:as|const|let|var|class|function|namespace)\s+AWS\b|\bAWS\s*=|[({,:]\s*AWS\s*[)},:?]`
		if !regexp.MustCompile(bound).Match(s.v.code) && s.matches(`\bnew\s+AWS\.|\bAWS\.config\.update\(`, always) {
			return mismatch(label, "2", v, source, "the AWS namespace", "a client class such as new S3Client()"), true
		}
	}
	return Note{}, false
}

// awsClient is the version of the first @aws-sdk/client-* package the file
// imports that a lockfile resolves at 3 or over.
func (s *scan) awsClient() (Version, string, bool) {
	re := regexp.MustCompile(`["'](@aws-sdk/client-[a-z0-9-]+)["'/]`)
	for _, l := range s.text {
		m := re.FindSubmatch(l)
		if m == nil || !s.imports(string(m[1])) {
			continue
		}
		if v, source, ok := Resolved(s.t, Node, s.ch.Rel, string(m[1])); ok && v.Compare(v3) >= 0 {
			return v, source, true
		}
	}
	return Version{}, "", false
}

// ownCommand reports a command class the file declares, or takes from a
// module that is not the AWS SDK: a command bus has them too.
func (s *scan) ownCommand(name string) bool {
	for _, n := range s.namedImports() {
		if n.local == name {
			return n.spec != "aws-sdk"
		}
	}
	return regexp.MustCompile(`\b(?:class|function)\s+` + name + `\b|\bimport\s+` + name + `\b|\b` + name + `\s*=|\{[^{}]*\b` + name + `\b[^{}]*\}\s*=`).Match(s.v.code)
}

// nextHeaders is cookies() or headers() of next/headers read at once, where
// Next.js 15 made each a promise.
func (s *scan) nextHeaders() (Note, bool) {
	if !s.imports("next/headers") {
		return Note{}, false
	}
	v, source, ok := Resolved(s.t, Node, s.ch.Rel, "next")
	if !ok || v.Compare(Version{15, 0, 0, 1}) < 0 {
		return Note{}, false
	}
	for _, n := range s.namedImports() {
		if n.spec != "next/headers" || n.name != "cookies" && n.name != "headers" {
			continue
		}
		call := regexp.QuoteMeta(n.local) + `\(\)`
		if s.matches(`(?:^|[^\w.$])`+call+`\.(get|getAll|has|set|delete|entries|keys|values|forEach)\(`, always) ||
			s.matches(`\b(?:const|let|var)\s+(\w+)\s*(?::[^=]+)?=\s*`+call+`\s*;?\s*$`, func(m [][]byte) bool { return string(m[1]) != "_" && !s.promised(string(m[1])) }) {
			return mismatch("Next.js", "14", v, source, "cookies() or headers() read without await", "await cookies() or await headers() in Next.js 15"), true
		}
	}
	return Note{}, false
}

// promised reports whether the file ever uses name as the promise it is:
// awaited, passed on, or chained, and not read a property of.
func (s *scan) promised(name string) bool {
	word := regexp.MustCompile(`\b` + name + `\b`)
	declared := regexp.MustCompile(`\b(?:const|let|var)\s+$`)
	read := regexp.MustCompile(`^\??\.\w`)
	chained := regexp.MustCompile(`^\??\.(then|catch|finally)\b`)
	for _, l := range s.code {
		for _, m := range word.FindAllIndex(l, -1) {
			rest := l[m[1]:]
			if !declared.Match(l[:m[0]]) && (!read.Match(rest) || chained.Match(rest)) {
				return true
			}
		}
	}
	return false
}

// boto3 is wait() or paginate() called on a client, which has neither. A
// receiver counts where the file makes it a client and nothing else, or where
// its name says whose client it is.
func (s *scan) boto3() (Note, bool) {
	if !s.imports("boto3") {
		return Note{}, false
	}
	v, source, ok := Resolved(s.t, Python, s.ch.Rel, "boto3")
	if !ok || v.Compare(v1) < 0 {
		return Note{}, false
	}
	const client = `(?:boto3(?:\.(?:session\.)?Session\([^()]*\))?|(?:self\.)?\w*[sS]ession)\.client\(`
	clients := s.boundTo(client)
	named := regexp.MustCompile(`^(?:self\.)?_?(?:boto3|s3|ec2|sqs|sns|ddb|dynamodb|ecs|rds|cfn|cloudformation|iam|kms|ssm|sts|lambda)_client$`)
	onClient := func(m [][]byte) bool {
		is, bound := clients[string(m[1])]
		return is || !bound && named.Match(m[1])
	}
	if !s.matches(`(?:^|[^\w.])((?:self\.)?\w+)\.(?:wait|paginate)\(`, onClient) &&
		!s.matches(`\b`+client+`[^()]*\)\.(?:wait|paginate)\(`, always) {
		return Note{}, false
	}
	return mismatch("boto3", "resource", v, source, "wait() or paginate() on a client", "get_waiter() or get_paginator() on the client"), true
}

// boundTo is the names a Python file assigns: true for one that is only ever
// what a call of the pattern call returns, false for one that is anything else
// anywhere. None, and a name's own append(), leave it what it was.
func (s *scan) boundTo(call string) map[string]bool {
	code, out := s.v.code, map[string]bool{}
	assign := regexp.MustCompile(`(?m)(?:^|;)[ \t]*((?:\w+\.)*\w+)[ \t]*(?::[^=\n]+)?=[ \t]*([^=\s])`)
	made := regexp.MustCompile(`^(?:` + call + `)`)
	for _, m := range assign.FindAllSubmatchIndex(code, -1) {
		name, value := string(code[m[2]:m[3]]), code[m[4]:]
		if bytes.HasPrefix(value, []byte("None")) || bytes.HasPrefix(value, []byte(name+".append(")) {
			continue
		}
		is, bound := out[name]
		out[name] = (is || !bound) && wholeCall(value, made)
	}
	return out
}

// wholeCall reports whether the statement value starts is a call of made, whose
// pattern ends at the opening bracket, and nothing read or called of what it
// returns. A call too long to follow is none.
func wholeCall(value []byte, made *regexp.Regexp) bool {
	at := made.FindIndex(value)
	if at == nil {
		return false
	}
	depth := 1
	for i := at[1]; i < min(len(value), at[1]+4096); i++ {
		switch value[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth == 0 {
				rest, _, _ := bytes.Cut(value[i+1:], []byte{'\n'})
				rest = bytes.TrimSpace(rest)
				return len(rest) == 0 || rest[0] == ';'
			}
		}
	}
	return false
}

// pandasAppend is append() of a data frame, which pandas 2 dropped, told from
// a list's by what only a frame's is: assigned back, where a list's returns
// None, given ignore_index, or called on what pandas made.
func (s *scan) pandasAppend() (Note, bool) {
	if !s.imports("pandas") {
		return Note{}, false
	}
	v, source, ok := Resolved(s.t, Python, s.ch.Rel, "pandas")
	if !ok || v.Compare(v2) < 0 {
		return Note{}, false
	}
	const name = `(?:df|\w+_df|frame|series)`
	// read_html returns a list.
	frames := s.boundTo(`(?:pd|pandas)\.(?:DataFrame|Series|read_(?:[a-gi-z]\w*|hdf)|concat|merge)\(`)
	frame := func(m [][]byte) bool { return bytes.Equal(m[1], m[2]) || frames[string(m[2])] }
	if !s.matches(`(?:^|[^\w.])(?:((?:\w+\.)*\w+)\s*=\s*)?((?:\w+\.)*`+name+`)\.append\(`, frame) &&
		!s.matches(`\b`+name+`\.append\(.*\bignore_index\s*=`, always) &&
		!s.matches(`\b(?:pd|pandas)\.(?:DataFrame|Series)\([^()]*\)\.append\(`, always) {
		return Note{}, false
	}
	return mismatch("pandas", "1", v, source, "append() on a DataFrame or Series", "pd.concat([...])"), true
}

// googleGenAI is a call of one of Google's two SDKs, both imported as genai,
// in a file and a project that have only the other; or a retired model.
func (s *scan) googleGenAI() (Note, bool) {
	const fresh, legacy = "google-genai", "google-generativeai"
	if !bytes.Contains(s.v.text, []byte("google")) {
		return Note{}, false
	}
	hasNew := regexp.MustCompile(`(?m)^\s*(?:from\s+google\s+import\b.*\bgenai\b|(?:from|import)\s+google\.genai\b)`).Match(s.v.code)
	hasOld := regexp.MustCompile(`(?m)^\s*(?:from\s+google\s+import\b.*\bgenerativeai\b|(?:from|import)\s+google\.generativeai\b)`).Match(s.v.code)
	if !hasNew && !hasOld {
		return Note{}, false
	}
	newV, newSource, newOK := Resolved(s.t, Python, s.ch.Rel, fresh)
	oldV, oldSource, oldOK := Resolved(s.t, Python, s.ch.Rel, legacy)
	switch {
	case hasNew && !hasOld && newOK && !oldOK && s.matches(`\bgenai\.(?:configure|GenerativeModel)\(`, always):
		n := mismatch(fresh, "", newV, newSource, "genai.configure() or genai.GenerativeModel()", "genai.Client() and client.models.generate_content()")
		n.Since = legacy
		return n, true
	case hasOld && !hasNew && oldOK && !newOK && s.matches(`\bgenai\.Client\(|\bclient\.models\.generate_content\(`, always):
		n := mismatch(legacy, "", oldV, oldSource, "genai.Client() or client.models", "genai.configure() and genai.GenerativeModel()")
		n.Since = fresh
		return n, true
	case hasNew && newOK, hasOld && oldOK:
		return s.sunset(googleModels())
	}
	return Note{}, false
}
