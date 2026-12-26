package toolchain

// ruleFlag is what a rule asks beyond its patterns.
type ruleFlag uint16

const (
	// inText reads the view that keeps strings, for an import's path.
	inText ruleFlag = 1 << iota
	// annotation is a Python annotation, which a module may not evaluate.
	annotation
	// pep701 is an f-string the lexer marked.
	pep701
	// inTrait asks that the line stand in a Rust trait.
	inTrait
	// goBuiltin is a builtin the package may declare itself.
	goBuiltin
	// polyfilled is a PHP function a Composer polyfill supplies.
	polyfilled
	// edition2024 is Rust that only a crate of the 2024 edition reads,
	// whatever its compiler.
	edition2024
	// rubyCall asks for a call: a definition's `x:` is a required keyword.
	rubyCall
	// jsGlobal is a global a file may have imported a library for.
	jsGlobal
)

// rule is one construct and the version that brought it. hint is a word a
// line holds wherever pattern matches it, looked for first, so a pattern
// compiles only for a line that may match. construct and rewrite are what a
// note says, in the charset of its slot: no quote, backtick or angle bracket.
type rule struct {
	since         Version
	hint, pattern string
	// and is a second pattern of the same line, next one of the next line
	// that holds code.
	and, next          string
	construct, rewrite string
	flags              ruleFlag
}

// rulesOf is the constructs of an ecosystem.
func rulesOf(e Ecosystem) []rule {
	switch e {
	case Python:
		return pythonRules[:]
	case Go:
		return goRules[:]
	case Node:
		return nodeRules[:]
	case Java:
		return javaRules[:]
	case Kotlin:
		return javaRules[len(javaRules)-1:]
	case Rust:
		return rustRules[:]
	case Cpp:
		return cppRules[:]
	case Ruby:
		return rubyRules[:]
	case PHP:
		return phpRules[:]
	}
	return nil
}

// annotated is where Python reads an annotation: a function's line, a return
// type, or a line that is one name and its type.
const annotated = `\bdef\s|->|^\s*\*{0,2}\w+\s*:\s*\S`

const pyBuiltin = `(None|int|str|float|bool|bytes|complex|list|dict|tuple|set|object)`

var pythonRules = [...]rule{
	{since: Version{3, 0, 0, 2}, hint: "->", pattern: `^\s*def\s.*\)\s*->`, construct: "a function annotation", rewrite: "a type comment"},
	{since: Version{3, 0, 0, 2}, hint: "nonlocal", pattern: `^\s*nonlocal\s`, construct: "nonlocal", rewrite: "a one-element list the inner function changes"},
	{since: Version{3, 0, 0, 2}, hint: "super()", pattern: `\bsuper\(\)`, construct: "super() with no arguments", rewrite: "super(ClassName, self)"},
	{since: Version{3, 0, 0, 2}, hint: " from ", pattern: `^\s*raise\s.*\sfrom\s`, construct: "raise ... from", rewrite: "a plain raise"},
	{since: Version{3, 3, 0, 2}, hint: "yield from", pattern: `\byield from\b`, construct: "yield from", rewrite: "a for loop that yields each item"},
	{since: Version{3, 5, 0, 2}, hint: "async ", pattern: `^\s*async\s+(def|with|for)\b`, construct: "async def", rewrite: "a callback or a thread"},
	{since: Version{3, 6, 0, 2}, hint: "", pattern: `(^|\W)([fF][rR]?|[rR][fF])["']`, construct: "an f-string", rewrite: "str.format()"},
	{since: Version{3, 8, 0, 2}, hint: ":=", pattern: `[\w)]\s*:=`, construct: "an assignment expression (:=)", rewrite: "an assignment on its own line before the test"},
	{since: Version{3, 8, 0, 2}, hint: "/", pattern: `\bdef\s.*[(,]\s*/\s*[,)]`, construct: "positional-only parameters (/)", rewrite: "plain parameters"},
	{since: Version{3, 8, 0, 2}, hint: "typing", pattern: `from typing import\b.*\b(Literal|Final|Protocol|TypedDict|final|runtime_checkable)\b`,
		construct: "a name typing has from 3.8", rewrite: "the same name from typing_extensions"},
	{since: Version{3, 9, 0, 2}, hint: "[", pattern: annotated, and: `(:|->|[\[,(|])\s*(list|dict|tuple|set|frozenset|type)\[`, flags: annotation,
		construct: "a builtin generic in an annotation (list[int])", rewrite: "typing.List, typing.Dict and the like"},
	{since: Version{3, 9, 0, 2}, hint: ".remove", pattern: `\.remove(prefix|suffix)\(`, construct: "str.removeprefix()", rewrite: "a startswith() test and a slice"},
	{since: Version{3, 9, 0, 2}, hint: "zoneinfo", pattern: `^\s*(from|import)\s+zoneinfo\b`, construct: "the zoneinfo module", rewrite: "backports.zoneinfo in a try/except ImportError"},
	{since: Version{3, 9, 0, 2}, hint: "cache", pattern: `from functools import\b.*\bcache\b|\bfunctools\.cache\b`, construct: "functools.cache", rewrite: "functools.lru_cache(maxsize=None)"},
	{since: Version{3, 9, 0, 2}, hint: "typing", pattern: `from typing import\b.*\bAnnotated\b`, construct: "typing.Annotated", rewrite: "Annotated from typing_extensions"},
	{since: Version{3, 10, 0, 2}, hint: "match", pattern: `^\s*match\s+[^=]*:\s*$`, next: `^\s*case\s`, construct: "a match statement", rewrite: "an if/elif chain"},
	{since: Version{3, 10, 0, 2}, hint: "|", pattern: annotated, and: `\b` + pyBuiltin + `(\[[^=]*\])?\s*\|\s*[\w"']|[\w\])"']\s*\|\s*` + pyBuiltin + `\b`, flags: annotation,
		construct: "a union written X | Y", rewrite: "typing.Optional or typing.Union"},
	{since: Version{3, 10, 0, 2}, hint: "|", pattern: `\bis(instance|subclass)\([^()]*\|`, construct: "a union written X | Y in isinstance()", rewrite: "a tuple of types"},
	{since: Version{3, 10, 0, 2}, hint: "strict", pattern: `\bzip\(.*\bstrict\s*=`, construct: "zip(strict=...)", rewrite: "a length test before zip()"},
	{since: Version{3, 10, 0, 2}, hint: "slots", pattern: `\bdataclass\(.*\b(slots|kw_only)\s*=`, construct: "dataclass(slots=...)", rewrite: "a dataclass with its own __slots__"},
	{since: Version{3, 10, 0, 2}, hint: "typing", pattern: `from typing import\b.*\b(ParamSpec|TypeAlias|Concatenate|TypeGuard)\b`,
		construct: "a name typing has from 3.10", rewrite: "the same name from typing_extensions"},
	{since: Version{3, 11, 0, 2}, hint: "except", pattern: `^\s*except\s*\*`, construct: "except*", rewrite: "a plain except over the exceptions of the exceptiongroup package"},
	{since: Version{3, 11, 0, 2}, hint: "tomllib", pattern: `^\s*(from|import)\s+tomllib\b`, construct: "the tomllib module", rewrite: "tomli in a try/except ImportError"},
	{since: Version{3, 11, 0, 2}, hint: "StrEnum", pattern: `from enum import\b.*\bStrEnum\b|\benum\.StrEnum\b`, construct: "enum.StrEnum", rewrite: "class Name(str, Enum)"},
	{since: Version{3, 11, 0, 2}, hint: "asyncio.", pattern: `\basyncio\.(TaskGroup|timeout)\(`, construct: "asyncio.TaskGroup or asyncio.timeout", rewrite: "asyncio.gather or asyncio.wait_for"},
	{since: Version{3, 11, 0, 2}, hint: "UTC", pattern: `from datetime import\b.*\bUTC\b|\bdatetime\.UTC\b`, construct: "datetime.UTC", rewrite: "datetime.timezone.utc"},
	{since: Version{3, 11, 0, 2}, hint: "typing", pattern: `from typing import\b.*\b(Self|LiteralString|Never|assert_never|NotRequired|Required|Unpack|reveal_type)\b`,
		construct: "a name typing has from 3.11", rewrite: "the same name from typing_extensions"},
	{since: Version{3, 12, 0, 2}, hint: "type ", pattern: `^\s*type\s+\w+(\[.*\])?\s*=[^=]`, construct: "a type statement (type X = ...)", rewrite: "X: TypeAlias = ..."},
	{since: Version{3, 12, 0, 2}, hint: "[", pattern: `^\s*(async\s+)?(def|class)\s+\w+\[`, construct: "type parameters (def f[T])", rewrite: "a TypeVar"},
	{since: Version{3, 12, 0, 2}, hint: "", pattern: `["']`, flags: pep701, construct: "an f-string that reuses its own quote (PEP 701)", rewrite: "the other quote inside the braces"},
	{since: Version{3, 12, 0, 2}, hint: "batched", pattern: `from itertools import\b.*\bbatched\b|\bitertools\.batched\b`, construct: "itertools.batched", rewrite: "a loop over itertools.islice"},
	{since: Version{3, 12, 0, 2}, hint: "typing", pattern: `from typing import\b.*\b(override|TypeAliasType)\b`,
		construct: "a name typing has from 3.12", rewrite: "the same name from typing_extensions"},
}

var goRules = [...]rule{
	{since: Version{1, 18, 0, 2}, hint: "[", pattern: `^func\s+(\([^)]*\)\s*)?\w+\[\w+(,\s*\w+)*\s+[^\]]+\]\(|^type\s+\w+\[\w+(,\s*\w+)*\s+[\w~.|\s]+\]`,
		construct: "type parameters", rewrite: "an interface or one function for each type"},
	{since: Version{1, 19, 0, 2}, hint: "atomic.", pattern: `\batomic\.(Int32|Int64|Uint32|Uint64|Bool|Pointer)\b`, construct: "the atomic types (atomic.Int64)", rewrite: "atomic.AddInt64 and the like"},
	{since: Version{1, 20, 0, 2}, hint: "errors.Join", pattern: `\berrors\.Join\(`, construct: "errors.Join", rewrite: "fmt.Errorf over one error"},
	{since: Version{1, 20, 0, 2}, hint: ".Cut", pattern: `\b(strings|bytes)\.Cut(Prefix|Suffix)\(`, construct: "strings.CutPrefix", rewrite: "strings.HasPrefix and strings.TrimPrefix"},
	{since: Version{1, 21, 0, 2}, hint: "slices", pattern: `^\s*(import\s+)?(\w+\s+)?"slices"`, flags: inText, construct: "the slices package", rewrite: "the sort package or a loop"},
	{since: Version{1, 21, 0, 2}, hint: "maps", pattern: `^\s*(import\s+)?(\w+\s+)?"maps"`, flags: inText, construct: "the maps package", rewrite: "a loop over the map"},
	{since: Version{1, 21, 0, 2}, hint: "cmp", pattern: `^\s*(import\s+)?(\w+\s+)?"cmp"`, flags: inText, construct: "the cmp package", rewrite: "a comparison written out"},
	{since: Version{1, 21, 0, 2}, hint: "log/slog", pattern: `^\s*(import\s+)?(\w+\s+)?"log/slog"`, flags: inText, construct: "the log/slog package", rewrite: "the log package"},
	{since: Version{1, 21, 0, 2}, hint: "min(", pattern: `(^|[^\w.])min\(`, flags: goBuiltin, construct: "the min builtin", rewrite: "an if statement"},
	{since: Version{1, 21, 0, 2}, hint: "max(", pattern: `(^|[^\w.])max\(`, flags: goBuiltin, construct: "the max builtin", rewrite: "an if statement"},
	{since: Version{1, 21, 0, 2}, hint: "clear(", pattern: `(^|[^\w.])clear\(`, flags: goBuiltin, construct: "the clear builtin", rewrite: "a loop that deletes each key"},
	{since: Version{1, 21, 0, 2}, hint: "sync.Once", pattern: `\bsync\.Once(Func|Values?)\(`, construct: "sync.OnceFunc", rewrite: "a sync.Once and its Do method"},
	{since: Version{1, 21, 0, 2}, hint: "context.", pattern: `\bcontext\.(WithoutCancel|AfterFunc)\(`, construct: "context.WithoutCancel or context.AfterFunc", rewrite: "a goroutine that waits on Done"},
	{since: Version{1, 22, 0, 2}, hint: "range ", pattern: `\bfor\s+(\w+\s*:?=\s*)?range\s+(\d+|len\()`, construct: "a range over an integer", rewrite: "for i := 0; i less than n; i++"},
	{since: Version{1, 22, 0, 2}, hint: "Handle", pattern: `\.Handle(Func)?\("(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS) /`, flags: inText,
		construct: "a method in a ServeMux pattern", rewrite: "a pattern with no method and a test of r.Method"},
	{since: Version{1, 22, 0, 2}, hint: "math/rand/v2", pattern: `"math/rand/v2"`, flags: inText, construct: "the math/rand/v2 package", rewrite: "the math/rand package"},
	{since: Version{1, 23, 0, 2}, hint: "iter", pattern: `^\s*(import\s+)?(\w+\s+)?"iter"`, flags: inText, construct: "the iter package", rewrite: "a function that takes a callback"},
	{since: Version{1, 23, 0, 2}, hint: "unique", pattern: `^\s*(import\s+)?(\w+\s+)?"unique"`, flags: inText, construct: "the unique package", rewrite: "a map of canonical values"},
}

var nodeRules = [...]rule{
	{since: Version{17, 0, 0, 1}, hint: "structuredClone", pattern: `(^|[^\w.])structuredClone\(`, flags: jsGlobal, construct: "structuredClone", rewrite: "a copy made by hand or by a library"},
	{since: Version{18, 0, 0, 1}, hint: "fetch", pattern: `(^|[^\w.])await\s+fetch\(`, flags: jsGlobal, construct: "the global fetch", rewrite: "the http module or an HTTP library the project has"},
	{since: Version{18, 0, 0, 1}, hint: "node:test", pattern: `["']node:test["']`, flags: inText, construct: "the node:test module", rewrite: "the test runner the project has"},
	{since: Version{18, 0, 0, 1}, hint: ".findLast", pattern: `\.findLast(Index)?\(`, construct: "Array.prototype.findLast", rewrite: "a loop from the end"},
	{since: Version{20, 0, 0, 1}, hint: ".to", pattern: `\.to(Sorted|Reversed|Spliced)\(`, construct: "Array.prototype.toSorted and its kin", rewrite: "a copy by spread and then sort()"},
	{since: Version{20, 11, 0, 2}, hint: "import.meta.", pattern: `\bimport\.meta\.(dirname|filename)\b`, construct: "import.meta.dirname", rewrite: "fileURLToPath(import.meta.url)"},
	{since: Version{21, 0, 0, 1}, hint: "groupBy", pattern: `\b(Object|Map)\.groupBy\(`, construct: "Object.groupBy", rewrite: "a reduce into an object"},
	{since: Version{22, 0, 0, 1}, hint: "withResolvers", pattern: `\bPromise\.withResolvers\(`, construct: "Promise.withResolvers", rewrite: "new Promise with its two functions kept"},
	{since: Version{22, 0, 0, 1}, hint: "fromAsync", pattern: `\bArray\.fromAsync\(`, construct: "Array.fromAsync", rewrite: "a for await loop"},
	{since: Version{22, 5, 0, 2}, hint: "node:sqlite", pattern: `["']node:sqlite["']`, flags: inText, construct: "the node:sqlite module", rewrite: "a SQLite library the project has"},
}

// javaRules ends with the library call Kotlin shares (rulesOf): Kotlin's own
// syntax is its compiler's, not the JVM's.
var javaRules = [...]rule{
	{since: Version{9, 0, 0, 1}, hint: ".of(", pattern: `\b(List|Set|Map)\.of\(`, construct: "List.of, Set.of or Map.of", rewrite: "Collections.unmodifiableList over Arrays.asList"},
	{since: Version{10, 0, 0, 1}, hint: "var ", pattern: `(^|[({;])\s*(final\s+)?var\s+\w+\s*[=:]`, construct: "var for a local variable", rewrite: "the variable with its type written out"},
	{since: Version{11, 0, 0, 1}, hint: ".isBlank()", pattern: `\.isBlank\(\)`, construct: "String.isBlank()", rewrite: "trim().isEmpty()"},
	{since: Version{11, 0, 0, 1}, hint: ".repeat(", pattern: `"\s*\.repeat\(`, construct: "String.repeat()", rewrite: "a StringBuilder loop"},
	{since: Version{14, 0, 0, 1}, hint: "case ", pattern: `^\s*case\s[^:]*->`, construct: "a switch with arrow labels", rewrite: "a switch with colon labels and break"},
	{since: Version{15, 0, 0, 1}, hint: `"""`, pattern: `"""`, construct: "a text block", rewrite: "strings joined with +"},
	{since: Version{16, 0, 0, 1}, hint: "record ", pattern: `\brecord\s+[A-Z]\w*\s*(<[^(]*>)?\s*\(`, construct: "a record", rewrite: "a final class with a constructor and getters"},
	{since: Version{16, 0, 0, 1}, hint: "instanceof", pattern: `\binstanceof\s+(final\s+)?[A-Z][\w.]*(<[^>]*>)?\s+[a-z]\w*`, construct: "instanceof with a pattern variable", rewrite: "instanceof and a cast"},
	{since: Version{16, 0, 0, 1}, hint: ".toList()", pattern: `\.stream\(\).*\)\s*\.toList\(\)|^\s*\.toList\(\)`, construct: "Stream.toList()", rewrite: "collect(Collectors.toList())"},
	{since: Version{17, 0, 0, 1}, hint: "sealed ", pattern: `\b(non-)?sealed\s+(abstract\s+)?(class|interface)\b`, construct: "a sealed type", rewrite: "a plain class or interface"},
	{since: Version{21, 0, 0, 1}, hint: "case ", pattern: `^\s*case\s+[A-Z][\w.]*(<[^>]*>)?\s*(\s[a-z]\w*|\([^)]*\))\s*(->|when\b|&&)`, construct: "a pattern in a switch", rewrite: "an if/else chain of instanceof tests"},
	{since: Version{21, 0, 0, 1}, hint: "irtual", pattern: `\bThread\.(ofVirtual|startVirtualThread)\(|\bnewVirtualThreadPerTaskExecutor\(`, construct: "virtual threads", rewrite: "a thread pool"},
}

var rustRules = [...]rule{
	{since: Version{1, 65, 0, 2}, hint: "else {", pattern: `^\s*let\s+[^={}]+=[^={}][^{}]*\belse\s*\{`, construct: "let ... else", rewrite: "a match or an if let with a return"},
	{since: Version{1, 70, 0, 2}, hint: "Once", pattern: `\bstd::(sync|cell)::(\{[^}]*\b)?Once(Lock|Cell)\b`, construct: "std OnceLock or OnceCell", rewrite: "the once_cell crate"},
	{since: Version{1, 70, 0, 2}, hint: ".is_", pattern: `\.is_(some|ok)_and\(`, construct: "Option::is_some_and", rewrite: "map_or(false, ...)"},
	{since: Version{1, 73, 0, 2}, hint: ".div_ceil", pattern: `\.div_ceil\(`, construct: "div_ceil", rewrite: "(a + b - 1) / b"},
	{since: Version{1, 75, 0, 2}, hint: "async fn", pattern: `^\s*async\s+fn\s`, flags: inTrait, construct: "async fn in a trait", rewrite: "the async-trait crate"},
	{since: Version{1, 76, 0, 2}, hint: ".inspect_err", pattern: `\.inspect_err\(`, construct: "Result::inspect_err", rewrite: "map_err that returns its error"},
	{since: Version{1, 80, 0, 2}, hint: "Lazy", pattern: `\bstd::(sync|cell)::(\{[^}]*\b)?Lazy(Lock|Cell)\b`, construct: "std LazyLock or LazyCell", rewrite: "once_cell::sync::Lazy"},
	{since: Version{1, 81, 0, 2}, hint: "#[expect(", pattern: `#\[expect\(`, construct: "the expect attribute", rewrite: "the allow attribute"},
	{since: Version{1, 88, 0, 2}, hint: "let ", pattern: `&&\s*let\s|\b(if|while)\s+let\s[^=]*=\s*[\w.:?]+(\([^()]*\))?\s*&&\s`, flags: edition2024, construct: "a let chain", rewrite: "a nested if let"},
}

var cppRules = [...]rule{
	{since: Version{17, 0, 0, 1}, hint: "auto", pattern: `\bauto\s*&{0,2}\s*\[\s*\w+`, construct: "a structured binding", rewrite: "std::tie or the members by name"},
	{since: Version{17, 0, 0, 1}, hint: "constexpr", pattern: `\bif\s+constexpr\b`, construct: "if constexpr", rewrite: "tag dispatch or std::enable_if"},
	{since: Version{17, 0, 0, 1}, hint: "std::", pattern: `\bstd::(optional|variant|any|string_view|filesystem|clamp|scoped_lock)\b`, construct: "a C++17 library type", rewrite: "the Boost or Abseil type the project has"},
	{since: Version{20, 0, 0, 1}, hint: "concept", pattern: `^\s*concept\s+\w+\s*=`, construct: "a concept", rewrite: "std::enable_if"},
	{since: Version{20, 0, 0, 1}, hint: "requires", pattern: `\brequires\s*[({]|\brequires\s+std::`, construct: "a requires clause", rewrite: "std::enable_if"},
	{since: Version{20, 0, 0, 1}, hint: "co_", pattern: `\bco_(await|yield|return)\b`, construct: "a coroutine", rewrite: "a callback or std::future"},
	{since: Version{20, 0, 0, 1}, hint: "<=>", pattern: `<=>`, construct: "the three-way comparison operator", rewrite: "the comparison operators written out"},
	{since: Version{20, 0, 0, 1}, hint: "const", pattern: `\b(consteval|constinit)\b`, construct: "consteval or constinit", rewrite: "constexpr"},
	{since: Version{20, 0, 0, 1}, hint: "std::", pattern: `\bstd::(span|format|ranges|jthread|source_location|bit_cast|numbers)\b`, construct: "a C++20 library name", rewrite: "the library the project has for it"},
	{since: Version{23, 0, 0, 1}, hint: "std::", pattern: `\bstd::(expected|print|println|mdspan|generator|unreachable|to_underlying|flat_map)\b`, construct: "a C++23 library name", rewrite: "the library the project has for it"},
	{since: Version{23, 0, 0, 1}, hint: "consteval", pattern: `\bif\s+!?consteval\b`, construct: "if consteval", rewrite: "std::is_constant_evaluated()"},
}

var rubyRules = [...]rule{
	{since: Version{3, 0, 0, 2}, hint: "def ", pattern: `^\s*def\s+(self\.)?\w+[?!]?(\([^)]*\))?\s+=\s`, construct: "an endless method", rewrite: "a def with an end"},
	{since: Version{3, 1, 0, 2}, hint: ":", pattern: `[({,]\s*[a-z_]\w*:\s*[,})]`, and: `^[^|]*$`, flags: rubyCall, construct: "a hash with its values left out (x:)", rewrite: "x: x"},
	{since: Version{3, 1, 0, 2}, hint: "&)", pattern: `[(,]\s*&\)`, construct: "an anonymous block parameter", rewrite: "a named block parameter"},
	{since: Version{3, 2, 0, 2}, hint: "Data.define", pattern: `\bData\.define\b`, construct: "Data.define", rewrite: "Struct.new with keyword_init: true"},
	{since: Version{3, 4, 0, 2}, hint: "it", pattern: `\{\s*it(\.|\[|\s*\})`, construct: "it as a block parameter", rewrite: "a named block parameter"},
}

var phpRules = [...]rule{
	{since: Version{8, 0, 0, 2}, hint: "match", pattern: `(=|return|\(|=>)\s*match\s*\(`, construct: "a match expression", rewrite: "a switch statement"},
	{since: Version{8, 0, 0, 2}, hint: "?->", pattern: `\?->`, construct: "the nullsafe operator", rewrite: "a null test"},
	{since: Version{8, 0, 0, 2}, hint: "$", pattern: `^\s*(public|protected|private)\s+(\?|\w|\\|\|)+\s+\$\w+(\s*=[^;]*)?,\s*$|__construct\s*\([^)]*\b(public|protected|private)\s`,
		construct: "a promoted constructor property", rewrite: "a property and an assignment in the constructor"},
	{since: Version{8, 0, 0, 2}, hint: "str_", pattern: `(^|[^\w>:])str_(contains|starts_with|ends_with)\s*\(`, flags: polyfilled, construct: "str_contains and its kin", rewrite: "strpos()"},
	{since: Version{8, 1, 0, 2}, hint: "enum ", pattern: `^\s*enum\s+[A-Z]\w*`, construct: "an enum", rewrite: "a class with constants"},
	{since: Version{8, 1, 0, 2}, hint: "readonly", pattern: `\breadonly\s+(\?|\w|\\|\|)+\s+\$|\b(public|protected|private)\s+readonly\b`, construct: "a readonly property", rewrite: "a private property and a getter"},
	{since: Version{8, 1, 0, 2}, hint: "(...)", pattern: `\w\(\.\.\.\)`, construct: "a first-class callable", rewrite: "Closure::fromCallable()"},
	{since: Version{8, 2, 0, 2}, hint: "readonly", pattern: `^\s*((final|abstract)\s+)?readonly\s+((final|abstract)\s+)?class\b`, construct: "a readonly class", rewrite: "a class with readonly properties"},
	{since: Version{8, 3, 0, 2}, hint: "const ", pattern: `\bconst\s+(string|int|float|bool|array)\s+\w+\s*=`, construct: "a typed class constant", rewrite: "the constant with no type"},
	{since: Version{8, 3, 0, 2}, hint: "json_validate", pattern: `(^|[^\w>:])json_validate\s*\(`, flags: polyfilled, construct: "json_validate()", rewrite: "json_decode() and json_last_error()"},
	{since: Version{8, 4, 0, 2}, hint: "array_", pattern: `(^|[^\w>:])array_(find|find_key|any|all)\s*\(`, flags: polyfilled, construct: "array_find and its kin", rewrite: "a foreach loop"},
	{since: Version{8, 4, 0, 2}, hint: "(set)", pattern: `\b(private|protected)\(set\)`, construct: "asymmetric visibility", rewrite: "a private property and a getter"},
}

// moduleRule is a form one of Node's module systems does not have: esm is the
// system it fails in.
type moduleRule struct {
	esm                bool
	pattern            string
	construct, rewrite string
}

var moduleRules = [...]moduleRule{
	{esm: true, pattern: `(^|[^\w.])require\(`, construct: "require()", rewrite: "an import statement"},
	{esm: true, pattern: `\bmodule\.exports\b|^\s*exports\.\w+\s*=`, construct: "module.exports", rewrite: "an export statement"},
	{esm: true, pattern: `\b__(dirname|filename)\b`, construct: "__dirname", rewrite: "fileURLToPath(import.meta.url)"},
	{esm: false, pattern: `^\s*import\s+[\w*{"']`, construct: "an import statement", rewrite: "require() or a file with the .mjs suffix"},
	{esm: false, pattern: `^\s*export\s+(default|const|let|function|class|async|\{|\*)`, construct: "an export statement", rewrite: "module.exports or a file with the .mjs suffix"},
}
