package lang

import "testing"

// Break: match a bare it/ or testing/ directory, and a shipped package is a test.
func TestClassifyPath(t *testing.T) {
	for want, paths := range map[PathRole][]string{
		RoleProd: {"", "src/app.py", "contest/a.go", "python/pyspark/testing/utils.py", "i18n/it/messages.py", "it/a.scala",
			"src/main/java/net/CipherSuite.java", "src/tests.py", "a/doc.go"},
		RoleDoc: {"docs/conf.py", "example/a.go", "examples/src/main/scala/Pi.scala", "api_docs/a.py", "site_doc/a.py"},
		RoleTest: {"core/src/test/scala/UtilsSuite.scala", "core/src/it/scala/Flow.scala", "a/b_test.go", "a/b.spec.ts", "a/b.bench.ts",
			"pkg/__tests__/a.js", "docs/tests/a.py", "examples/a_test.go", "a/test_b.py", "conftest.py", "Tests/A.cs", "e2e/a.ts"},
	} {
		for _, p := range paths {
			if got := ClassifyPath(p); got != want {
				t.Errorf("ClassifyPath(%q) = %d, want %d", p, got, want)
			}
		}
	}
}

func TestClassifySymbolRole(t *testing.T) {
	for _, tc := range []struct {
		file, unit, kind, qual, short string
		super                         bool
		want                          PathRole
	}{
		{"src/main/java/net/CipherSuite.java", "src/main/java/net", "class", "net.CipherSuite", "CipherSuite", false, RoleProd},
		{"src/main/scala/Helper.scala", "core", "class", "Helper", "Helper", true, RoleTest},
		{"src/test/scala/A.scala", "core", "method", "A.run", "run", false, RoleTest},
		{"", "app/tests", "func", "a.b", "b", false, RoleTest},
		{"", "docs", "func", "a.b", "b", false, RoleDoc},
		{"", "app", "func", "a.b", "b", false, RoleProd},
		{"app/x.py", "app/tests", "func", "x.b", "b", false, RoleTest},
		{"app/checks.py", "app", "method", "checks.TestLogin.test_ok", "test_ok", false, RoleTest},
		{"app/ab.py", "app", "func", "ab.test_variant", "test_variant", false, RoleProd},
		{"docs/a.py", "app", "func", "a.b", "b", false, RoleDoc},
	} {
		if got := ClassifySymbolRole(tc.file, tc.unit, tc.kind, tc.qual, tc.short, tc.super); got != tc.want {
			t.Errorf("ClassifySymbolRole(%q, %q, %q) = %d, want %d", tc.file, tc.unit, tc.qual, got, tc.want)
		}
	}
}

func TestIsTestFrameworkBase(t *testing.T) {
	for _, name := range []string{"TestCase", "SparkFunSuite", "FunSuite", "AnyFunSuite", "WordSpec", "FlatSpec", "SuiteBase",
		"ReusedConnectTestCase", "SQLTestUtils"} {
		if !IsTestFrameworkBase("a.b."+name, name) {
			t.Errorf("%s is no test base", name)
		}
	}
	if !IsTestFrameworkBase("org.scalatest.Suite", "Suite") {
		t.Error("org.scalatest.Suite is no test base")
	}
	for _, name := range []string{"CipherSuite", "Suite", "StructType", "JobSpec"} {
		if IsTestFrameworkBase("a.b."+name, name) {
			t.Errorf("%s is a test base", name)
		}
	}
}

// Break: drop the kind check, and a class named copy leaves the ranking.
func TestClassifyBoilerplate(t *testing.T) {
	for _, tc := range []struct {
		kind, name string
		want       BoilerplateTier
	}{
		{"method", "toString", BoilerplateExclude}, {"method", "__init__", BoilerplateExclude}, {"method", "component9", BoilerplateExclude},
		{"method", "<init>", BoilerplateExclude}, {"func", "unapply", BoilerplateExclude},
		{"method", "apply", BoilerplateDemote}, {"method", "String", BoilerplateDemote}, {"func", "from", BoilerplateDemote},
		{"method", "__call__", BoilerplateDemote},
		{"class", "apply", BoilerplateNone}, {"type", "Error", BoilerplateNone}, {"class", "constructor", BoilerplateNone},
		{"method", "createTempDir", BoilerplateNone}, {"method", "component10", BoilerplateNone},
	} {
		if got := ClassifyBoilerplate("", tc.kind, tc.name); got != tc.want {
			t.Errorf("ClassifyBoilerplate(%s %s) = %d, want %d", tc.kind, tc.name, got, tc.want)
		}
	}
}

func TestDisplaySymbolName(t *testing.T) {
	for _, tc := range []struct{ kind, qual, short, want string }{
		{"method", "org.apache.spark.SparkConf.get", "get", "SparkConf.get"},
		{"method", "StructType.apply", "apply", "StructType.apply"},
		{"method", "a.Row$.apply", "apply", "Row.apply"},
		{"method", "get", "get", "get"},
		{"method", "a.b.other", "get", "get"},
		{"func", "core.auth.verify_token", "verify_token", "verify_token"},
		{"class", "types.StructType", "StructType", "StructType"},
	} {
		if got := DisplaySymbolName(tc.kind, tc.qual, tc.short); got != tc.want {
			t.Errorf("DisplaySymbolName(%s %s) = %q, want %q", tc.kind, tc.qual, got, tc.want)
		}
	}
}
