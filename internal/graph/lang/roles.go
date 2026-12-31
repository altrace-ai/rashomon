package lang

import "strings"

// PathRole is what a path or a symbol is for. The order is the ranking's:
// production before documentation before tests.
type PathRole int

const (
	RoleProd PathRole = iota
	RoleDoc
	RoleTest
)

// ClassifyPath is the role of a slash-separated path by the common marks: a
// directory named for tests or for documentation, a test, spec or benchmark
// suffix before the file's extension, or a test file's prefix. Case is folded,
// a directory is matched whole, and a test under a documentation directory is
// a test. A directory it is a test's only right under src, where a JVM build
// keeps its integration tests: alone it is as often a package or a language
// code. A directory testing is production, the package a library ships for its
// users' tests.
func ClassifyPath(rel string) PathRole {
	rel = strings.ToLower(rel)
	for _, mark := range [...]string{"_test.", "_tests.", "-test.", "-tests.", ".test.", ".tests.", "_spec.", ".spec.", "_bench.", ".bench."} {
		if strings.Contains(rel, mark) {
			return RoleTest
		}
	}
	role, prev, rest := RoleProd, "", rel
	for {
		dir, after, ok := strings.Cut(rest, "/")
		if !ok {
			break
		}
		switch dirRole(prev, dir) {
		case RoleTest:
			return RoleTest
		case RoleDoc:
			role = RoleDoc
		}
		prev, rest = dir, after
	}
	if strings.HasPrefix(rest, "test_") || strings.HasPrefix(rest, "conftest.") {
		return RoleTest
	}
	return role
}

// dirRole is the role one lower-case directory name gives what lies under it,
// prev the directory that holds it.
func dirRole(prev, dir string) PathRole {
	switch dir {
	case "test", "tests", "__tests__", "testdata", "e2e", "bench", "benchmarks":
		return RoleTest
	case "it":
		if prev == "src" {
			return RoleTest
		}
	case "doc", "docs", "example", "examples":
		return RoleDoc
	}
	if strings.HasSuffix(dir, "_doc") || strings.HasSuffix(dir, "_docs") {
		return RoleDoc
	}
	return RoleProd
}

// ClassifySymbolRole is the role of a symbol: its file's, or its unit's where
// the file is unknown or the unit is a test directory. A type with a test
// framework's base above it (hasTestSuper) is a test wherever it lies, and so
// is a test_ function of a class named for tests. A type's own name decides
// nothing: CipherSuite is production.
func ClassifySymbolRole(fileRel, unit, kind, qual, shortName string, hasTestSuper bool) PathRole {
	if hasTestSuper {
		return RoleTest
	}
	role := ClassifyPath(fileRel)
	if role == RoleProd {
		if u := ClassifyPath(unit + "/"); fileRel == "" || u == RoleTest {
			role = u
		}
	}
	if callable(kind) && strings.HasPrefix(shortName, "test_") && testClassName(ownerName(qual, shortName)) {
		return RoleTest
	}
	return role
}

// testClassName reports whether a class is named as test runners collect one.
func testClassName(name string) bool {
	return strings.HasPrefix(name, "Test") || strings.HasSuffix(name, "Test") ||
		strings.HasSuffix(name, "Tests") || strings.HasSuffix(name, "TestCase")
}

// IsTestFrameworkBase reports whether a type is a base that only tests extend:
// one of a test framework's own packages, or one of the names below.
func IsTestFrameworkBase(qual, shortName string) bool {
	for _, pkg := range [...]string{"unittest.", "org.scalatest.", "org.junit.", "junit.framework."} {
		if strings.HasPrefix(qual, pkg) {
			return true
		}
	}
	switch shortName {
	case "TestCase", "AsyncTestCase", "IsolatedAsyncioTestCase", "SimpleTestCase", "TransactionTestCase",
		"LiveServerTestCase", "APITestCase",
		"FunSuite", "AnyFunSuite", "AsyncFunSuite", "FixtureAnyFunSuite",
		"FunSpec", "AnyFunSpec", "WordSpec", "AnyWordSpec", "FlatSpec", "AnyFlatSpec",
		"FreeSpec", "AnyFreeSpec", "PropSpec", "AnyPropSpec", "FeatureSpec", "AnyFeatureSpec",
		"SparkFunSuite", "SuiteBase", "QueryTest", "PlanTest", "SharedSparkSession", "SQLTestUtils", "SQLTestUtilsBase",
		"PySparkTestCase", "ReusedPySparkTestCase", "ReusedSQLTestCase", "ReusedConnectTestCase":
		return true
	}
	return false
}

// BoilerplateTier is how far a name every type repeats counts in a ranking.
type BoilerplateTier uint8

const (
	BoilerplateNone BoilerplateTier = iota
	// BoilerplateDemote is a real API as often as a convention: ranked lower.
	BoilerplateDemote
	// BoilerplateExclude is the compiler's or the runtime protocol's: not ranked.
	BoilerplateExclude
)

// callable reports whether a symbol kind is a function's or a method's.
func callable(kind string) bool { return kind == "method" || kind == "func" }

// ClassifyBoilerplate is the tier of a function or a method by its name. A
// class or a type is never boilerplate. The names are one table for every
// language, so the language key is not read; it is a parameter so that a name
// that is boilerplate in one language alone can be a row without touching a
// caller.
func ClassifyBoilerplate(_, kind, shortName string) BoilerplateTier {
	if !callable(kind) {
		return BoilerplateNone
	}
	switch shortName {
	case "<init>", "<clinit>", "$init$", "unapply", "unapplySeq", "canEqual",
		"productArity", "productElement", "productElementName", "productPrefix", "productIterator",
		"component1", "component2", "component3", "component4", "component5",
		"component6", "component7", "component8", "component9",
		"toString", "hashCode", "equals", "clone", "finalize",
		"__init__", "__new__", "__del__", "__repr__", "__str__", "__hash__",
		"__eq__", "__ne__", "__lt__", "__le__", "__gt__", "__ge__", "__bool__", "__dict__", "__weakref__",
		"constructor", "GoString":
		return BoilerplateExclude
	case "apply", "of", "from", "into", "copy", "valueOf", "values", "default",
		"Error", "String", "Unwrap",
		"__call__", "__enter__", "__exit__", "__iter__", "__getitem__", "__len__":
		return BoilerplateDemote
	}
	return BoilerplateNone
}

// DisplaySymbolName is the name a report prints: Owner.name for a method, so
// two types' apply are told apart, and the short name for anything else.
func DisplaySymbolName(kind, qual, shortName string) string {
	if kind != "method" {
		return shortName
	}
	if owner := ownerName(qual, shortName); owner != "" {
		return owner + "." + shortName
	}
	return shortName
}

// ownerName is the last name of qual before .shortName, or "" when qual holds
// none. A Scala object's trailing $ is the compiler's, and is left off.
func ownerName(qual, shortName string) string {
	owner, ok := strings.CutSuffix(qual, "."+shortName)
	if !ok {
		return ""
	}
	owner = strings.TrimSuffix(owner, "$")
	return owner[strings.LastIndexAny(owner, ".$")+1:]
}
