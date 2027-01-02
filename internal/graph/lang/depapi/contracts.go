package depapi

import (
	"cmp"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Boundary obligations (PRD page 7, AC-05): what a change across a language
// or storage boundary should be tested for, read from the code alone. Each is
// a lexical reading of the files it cites, a check to run and no finding of a
// fault.

// The kinds of a boundary obligation.
const (
	KindSerializerCoincidence = "serializer_primitive_coincidence"
	KindSchemaRoundTrip       = "schema_explicit_vs_inferred"
	KindHTTPBoundary          = "http_json_boundary"
)

// MaxObligations is the most obligations DeriveBoundaryObligations returns.
const MaxObligations = 5

// Citation is one line of source an obligation rests on.
type Citation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// BoundaryObligation is one ranked check.
type BoundaryObligation struct {
	Kind      string     `json:"kind"`
	Title     string     `json:"title"`
	Check     string     `json:"check"`
	Rank      int        `json:"rank"`
	Score     int        `json:"score"`
	Citations []Citation `json:"citations"`
}

type httpRisk struct {
	what string
	re   *regexp.Regexp
}

type boundaryRegexes struct {
	serializerName *regexp.Regexp
	encodes        *regexp.Regexp
	decodes        *regexp.Regexp
	primitiveTest  *regexp.Regexp
	storagePrim    *regexp.Regexp
	semanticType   *regexp.Regexp
	explicitSchema *regexp.Regexp
	conversion     *regexp.Regexp
	typedCall      *regexp.Regexp
	httpContext    *regexp.Regexp
	httpRisks      []httpRisk
}

var getBoundaryRegexes = sync.OnceValue(func() boundaryRegexes {
	return boundaryRegexes{
		serializerName: regexp.MustCompile(`(?i)\b(?:class|object|interface)\s+\w*(?:serializer|deserializer|serde|codec|converter|mapper|encoder|decoder|adapter|typedecorator)\w*|\b(?:def|fun)\s+(?:serialize|deserialize|encode|decode|to_storage|from_storage|to_db|from_db|process_bind_param|process_result_value|convertToDatabaseColumn|convertToEntityAttribute)\w*|\b(?:convertToDatabaseColumn|convertToEntityAttribute)\s*\(|\b(?:TypeDecorator|ExtensionType|UserDefinedType|AttributeConverter)\b`),
		encodes:        regexp.MustCompile(`(?i)\b(?:serialize|encode|to_storage|to_db|process_bind_param|convertToDatabaseColumn|dumps)`),
		decodes:        regexp.MustCompile(`(?i)\b(?:deserialize|decode|from_storage|from_db|process_result_value|convertToEntityAttribute|loads)`),
		primitiveTest:  regexp.MustCompile(`isinstance\(\s*\w+\s*,\s*\(?\s*(?:str|int|bytes|float)\b|\binstanceof\s+(?:String|Integer|Long|Double|Float|byte\[\]|Timestamp)\b|\bis\s+(?:String|Int|Long|Double|Float|ByteArray)\b|case\s+\w+\s*:\s*(?:String|Int|Long|Double|Array\[Byte\])`),
		storagePrim:    regexp.MustCompile(`\b(?:str|int|bytes|float|String|Integer|Long|Double|Float|Timestamp|ByteArray)\b|byte\[\]|Array\[Byte\]|pa\.(?:string|int\d+|binary|float\d+|timestamp)\(|\b(?:StringType|IntegerType|LongType|BinaryType|DoubleType|TimestampType|VARCHAR|TEXT|BIGINT|INTEGER|BLOB|TIMESTAMP|LargeBinary)\b`),
		semanticType:   regexp.MustCompile(`\b(?:Decimal|BigDecimal|UUID|datetime|date|Instant|LocalDateTime|LocalDate|ZonedDateTime|OffsetDateTime|Duration|Enum|Money|Currency|Path|IPv[46]Address)\b|class\s+\w+\s*\(\s*(?:str|int|bytes|float)\b|\b(?:AttributeConverter|TypeDecorator)\b|->\s*["']?[A-Z]\w+`),
		explicitSchema: regexp.MustCompile(`\bpa\.schema\(|\bpa\.field\(|\bschema\s*=|\bStructType\s*\(|\bStructField\s*\(|(?i:\bCREATE\s+(?:OR\s+REPLACE\s+)?(?:TEMP\w*\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?[\w."]+\s*\()|\bSchemaBuilder\b|\bnew\s+Schema\(|\bdtype\s*=`),
		conversion:     regexp.MustCompile(`\.from_pandas\(|\bpa\.table\(|\bpd\.DataFrame\(|\bDataFrame\(|\.to_pandas\(|\.to_parquet\(|\bread_parquet\(|\bread_table\(|\bread_csv\(|\.toDF\(|\bcreateDataFrame\(|inferSchema|\.to_sql\(|\bread_sql\w*\(|(?i:\bCREATE\s+TABLE\s+[\w."]+\s+AS\s+SELECT\b|\bSELECT\s+\*\s+INTO\b)`),
		typedCall:      regexp.MustCompile(`\bschema\s*=|\bdtype\s*=|\bStructType\b`),
		httpContext:    regexp.MustCompile(`@(?:RestController|RequestMapping|GetMapping|PostMapping|JsonProperty|JsonInclude)\b|\b(?:FastAPI|APIRouter|BaseModel|JSONResponse|HttpStatus|HTTPStatus|HttpResponse)\b|@(?:app|router)\.(?:get|post|put|patch|delete|route)\b|json:"|http\.ResponseWriter|\bres\.status\(`),
		httpRisks: []httpRisk{
			{"status code", regexp.MustCompile(`status_code\s*=\s*\d|\bHTTPStatus\.\w+|\bHttpStatus\.\w+|\bres\.status\(\s*\d|\bWriteHeader\(|@ResponseStatus`)},
			{"timestamp", regexp.MustCompile(`:\s*(?:Optional\[)?datetime\b|\b(?:Instant|LocalDateTime|OffsetDateTime|ZonedDateTime)\s+\w+|\btime\.Time\s+` + "`json:")},
			{"nullable or omitted field", regexp.MustCompile(`:\s*Optional\[|\|\s*None\b|@Nullable|\bomitempty\b|@JsonInclude|\?\s*:\s*\w+`)},
		},
	}
})

// boundaryExts are the sources read.
var boundaryExts = []string{".py", ".java", ".scala", ".kt", ".sql", ".go", ".ts"}

// boundaryFile is one source: its root-relative name and its lines, comments
// kept so that a citation quotes the file.
type boundaryFile struct {
	name  string
	lines []string
}

// code is line with a whole-line comment left out.
func (f boundaryFile) code(i int) string {
	t := strings.TrimSpace(f.lines[i])
	if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "--") || strings.HasPrefix(t, "import ") || strings.HasPrefix(t, "from ") {
		return ""
	}
	return f.lines[i]
}

func (f boundaryFile) cite(i int) Citation {
	s := strings.TrimSpace(f.lines[i])
	if len(s) > 160 {
		s = strings.ToValidUTF8(s[:160], "")
	}
	return Citation{File: f.name, Line: i + 1, Snippet: s}
}

// first is the index of the first code line re matches in [from, to), -1 for
// none.
func (f boundaryFile) first(re *regexp.Regexp, from, to int) int {
	for i := from; i < to; i++ {
		if re.MatchString(f.code(i)) {
			return i
		}
	}
	return -1
}

// blockEnd is past the last line of the block that opens at start: the lines
// indented further, closing braces and blank lines included.
func (f boundaryFile) blockEnd(start int) int {
	indent := func(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }
	base := indent(f.lines[start])
	i := start + 1
	for ; i < len(f.lines) && i < start+200; i++ {
		t := strings.TrimSpace(f.lines[i])
		if t != "" && indent(f.lines[i]) <= base && !strings.HasPrefix(t, ")") && t != "{" {
			break
		}
	}
	return i
}

// DeriveBoundaryObligations reads files under root, every source under it
// where files is empty, and is their highest ranked obligations, at most
// MaxObligations. A file outside root, or one that does not read, is passed
// over.
func DeriveBoundaryObligations(root string, files []string) []BoundaryObligation {
	sources := boundarySources(NewCatalog(root), files)
	var out []BoundaryObligation
	for _, f := range sources {
		out = append(out, serializerObligations(f)...)
		if o, ok := httpObligation(f); ok {
			out = append(out, o)
		}
	}
	out = append(out, schemaObligations(sources)...)
	slices.SortFunc(out, func(a, b BoundaryObligation) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), strings.Compare(a.Kind, b.Kind),
			strings.Compare(a.Citations[0].File, b.Citations[0].File), cmp.Compare(a.Citations[0].Line, b.Citations[0].Line))
	})
	out = out[:min(len(out), MaxObligations)]
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

// boundarySources reads the sources, in name order.
func boundarySources(c *Catalog, files []string) []boundaryFile {
	var paths []string
	for _, f := range files {
		p := filepath.FromSlash(f)
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.root, p)
		}
		paths = append(paths, p)
	}
	if len(files) == 0 {
		_ = filepath.WalkDir(c.root, func(p string, e fs.DirEntry, err error) error {
			switch {
			case err != nil:
			case e.IsDir() && p != c.root && skipped(e.Name()):
				return fs.SkipDir
			case !e.IsDir() && len(paths) >= maxDirs:
				return fs.SkipAll
			case !e.IsDir():
				paths = append(paths, p)
			}
			return nil
		})
	}
	var out []boundaryFile
	for _, p := range paths {
		if !slices.Contains(boundaryExts, filepath.Ext(p)) {
			continue
		}
		b, err := c.read(p)
		if err != nil {
			continue
		}
		name := p
		if real, err := filepath.EvalSymlinks(p); err == nil {
			name = real
		}
		out = append(out, boundaryFile{name: c.rel(name), lines: strings.Split(string(b), "\n")})
	}
	slices.SortFunc(out, func(a, b boundaryFile) int { return strings.Compare(a.name, b.name) })
	return slices.CompactFunc(out, func(a, b boundaryFile) bool { return a.name == b.name })
}

// serializerObligations is one obligation for each serializer block that names
// a storage primitive and a user-facing type, or tests for the primitive.
func serializerObligations(f boundaryFile) []BoundaryObligation {
	var out []BoundaryObligation
	past := 0
	for i := range f.lines {
		if i < past || !getBoundaryRegexes().serializerName.MatchString(f.code(i)) {
			continue
		}
		past = f.blockEnd(i)
		test := f.first(getBoundaryRegexes().primitiveTest, i, past)
		prim := f.first(getBoundaryRegexes().storagePrim, i, past)
		sem := f.first(getBoundaryRegexes().semanticType, i, past)
		if test < 0 && (prim < 0 || sem < 0) {
			continue
		}
		var enc, dec bool
		for j := i; j < past; j++ {
			enc = enc || getBoundaryRegexes().encodes.MatchString(f.code(j))
			dec = dec || getBoundaryRegexes().decodes.MatchString(f.code(j))
		}
		score := 80
		if enc && dec {
			score = 90
		}
		cites := []Citation{f.cite(i)}
		if test >= 0 {
			score += 5
			prim = test
		}
		for _, at := range []int{sem, prim} {
			if at >= 0 && at != i && !slices.Contains(cites, f.cite(at)) {
				cites = append(cites, f.cite(at))
			}
		}
		out = append(out, BoundaryObligation{Kind: KindSerializerCoincidence, Score: score, Citations: cites,
			Title: "Serializer where a user-facing type shares its storage primitive in " + f.name,
			Check: "Round-trip a value of the user-facing type, and separately a native value of the storage primitive " +
				"that looks like an encoded one; assert each getBoundaryRegexes().decodes to its own type and value."})
	}
	return out
}

// schemaObligations pairs each file's untyped getBoundaryRegexes().conversion with an explicit
// schema, its own or else the first of the set's.
func schemaObligations(sources []boundaryFile) []BoundaryObligation {
	var shared *Citation
	for _, f := range sources {
		if i := f.first(getBoundaryRegexes().explicitSchema, 0, len(f.lines)); i >= 0 {
			c := f.cite(i)
			shared = &c
			break
		}
	}
	var out []BoundaryObligation
	for _, f := range sources {
		inferred, typed := -1, 0
		for i := range f.lines {
			if getBoundaryRegexes().conversion.MatchString(f.code(i)) {
				typed++
				if inferred < 0 && !getBoundaryRegexes().typedCall.MatchString(f.code(i)) {
					inferred = i
				}
			}
		}
		if inferred < 0 {
			continue
		}
		o := BoundaryObligation{Kind: KindSchemaRoundTrip,
			Title: "Conversion that infers its schema in " + f.name,
			Check: "Round-trip empty, all-null, large-integer, decimal, timezone-aware and categorical columns through " +
				"both the explicit-schema and the inferred path; assert the same column types, nullability and values."}
		switch own := f.first(getBoundaryRegexes().explicitSchema, 0, len(f.lines)); {
		case own >= 0:
			o.Score, o.Citations = 88, []Citation{f.cite(own), f.cite(inferred)}
		case shared != nil:
			o.Score, o.Citations = 75, []Citation{f.cite(inferred), *shared}
		case typed > 1:
			o.Score, o.Citations = 60, []Citation{f.cite(inferred)}
		default:
			continue
		}
		out = append(out, o)
	}
	return out
}

// httpObligation is one obligation for a file that serves or describes JSON
// over HTTP and states a status, a timestamp or an optional field.
func httpObligation(f boundaryFile) (BoundaryObligation, bool) {
	at := f.first(getBoundaryRegexes().httpContext, 0, len(f.lines))
	if at < 0 {
		return BoundaryObligation{}, false
	}
	var what []string
	var cites []Citation
	for _, r := range getBoundaryRegexes().httpRisks {
		if i := f.first(r.re, 0, len(f.lines)); i >= 0 {
			what = append(what, r.what)
			if c := f.cite(i); !slices.Contains(cites, c) {
				cites = append(cites, c)
			}
		}
	}
	if len(what) == 0 {
		return BoundaryObligation{}, false
	}
	return BoundaryObligation{Kind: KindHTTPBoundary, Score: 45 + 5*len(what), Citations: cites,
		Title: "HTTP/JSON contract (" + strings.Join(what, ", ") + ") in " + f.name,
		Check: "Assert on the wire form: the status of success and of each error, timestamps with their zone, " +
			"and an absent field against a null one, as the consumer reads them."}, true
}
