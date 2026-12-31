package treesit

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// TestPeers_ScalaCallsJavaInPackageWithScalaPackageObject reproduces the multi-unit
// JVM layout where Scala declares `package object expressions` in `sql/catalyst`
// while Java declares `UnsafeRow.createFromByteArray` in the same package, and
// Scala in `sql/core` calls `UnsafeRow.createFromByteArray(0, 0)`.
func TestPeers_ScalaCallsJavaInPackageWithScalaPackageObject(t *testing.T) {
	files := map[string]string{
		"sql/catalyst/pom.xml": "",
		"sql/catalyst/src/main/java/org/acme/sql/catalyst/expressions/UnsafeRow.java": "package org.acme.sql.catalyst.expressions;\n" +
			"public final class UnsafeRow {\n  public static UnsafeRow createFromByteArray(int a, int b) { return null; }\n}\n",
		"sql/catalyst/src/main/scala/org/acme/sql/catalyst/expressions/package.scala": "package org.acme.sql.catalyst\n" +
			"package object expressions {\n  type ExprId = Long\n}\n",
		"sql/core/pom.xml": "",
		"sql/core/src/main/scala/org/acme/sql/execution/ObjectAgg.scala": "package org.acme.sql.execution\n" +
			"import org.acme.sql.catalyst.expressions._\n" +
			"class ObjectAgg {\n  def empty(): UnsafeRow = UnsafeRow.createFromByteArray(0, 0)\n}\n",
		"sql/core/src/main/scala/org/acme/sql/execution/ExplicitAgg.scala": "package org.acme.sql.execution\n" +
			"import org.acme.sql.catalyst.expressions.UnsafeRow\n" +
			"class ExplicitAgg extends UnsafeRow {\n  def empty(): UnsafeRow = UnsafeRow.createFromByteArray(0, 0)\n}\n",
	}
	recs := extractPeers(t, "scala", []string{"sql/catalyst", "sql/core"}, map[string]string{"java": "sql/catalyst sql/core"}, files)

	calls := edges(recs, graph.Calls)
	for _, want := range []string{
		"sym:scala:sql/core:method:src/main/scala/org/acme/sql/execution/ObjectAgg.ObjectAgg.empty calls sym:java:sql/catalyst:method:src/main/java/org/acme/sql/catalyst/expressions/UnsafeRow.UnsafeRow.createFromByteArray",
		"sym:scala:sql/core:method:src/main/scala/org/acme/sql/execution/ExplicitAgg.ExplicitAgg.empty calls sym:java:sql/catalyst:method:src/main/java/org/acme/sql/catalyst/expressions/UnsafeRow.UnsafeRow.createFromByteArray",
	} {
		if !slices.Contains(calls, want) {
			t.Errorf("missing cross-unit Scala->Java call %q in:\n%v", want, calls)
		}
	}

	imports := edges(recs, graph.Imports)
	wantImp := "file:sql/core/src/main/scala/org/acme/sql/execution/ExplicitAgg.scala imports sym:java:sql/catalyst:mod:src/main/java/org/acme/sql/catalyst/expressions/UnsafeRow"
	if !slices.Contains(imports, wantImp) {
		t.Errorf("missing cross-unit Scala->Java import %q in:\n%v", wantImp, imports)
	}

	refs := edges(recs, graph.References)
	wantRef := "sym:scala:sql/core:class:src/main/scala/org/acme/sql/execution/ExplicitAgg.ExplicitAgg references sym:java:sql/catalyst:class:src/main/java/org/acme/sql/catalyst/expressions/UnsafeRow.UnsafeRow"
	if !slices.Contains(refs, wantRef) {
		t.Errorf("missing cross-language Scala->Java inheritance %q in:\n%v", wantRef, refs)
	}
}

func TestInherit_CrossFileReferencesAcrossLanguages(t *testing.T) {
	ts := extract(t, "ts", []string{"."}, map[string]string{
		"base.ts": "export class Base {}\nexport interface IFace {}\n",
		"sub.ts":  "import { Base, IFace } from './base';\nexport interface SubFace extends IFace {}\nexport class Sub extends Base implements SubFace {}\n",
	})
	holds(t, "ts inheritance", edges(ts, graph.References),
		"sym:ts:.:type:sub.SubFace references sym:ts:.:type:base.IFace",
		"sym:ts:.:class:sub.Sub references sym:ts:.:class:base.Base",
		"sym:ts:.:class:sub.Sub references sym:ts:.:type:sub.SubFace",
	)

	javaRecs := extract(t, "java", []string{"."}, map[string]string{
		"a/Base.java":  "package a;\npublic class Base {}\n",
		"a/IFace.java": "package a;\npublic interface IFace {}\n",
		"b/Sub.java":   "package b;\nimport a.Base;\nimport a.IFace;\npublic class Sub extends Base implements IFace {}\n",
	})
	holds(t, "java cross-package inheritance", edges(javaRecs, graph.References),
		"sym:java:.:class:b/Sub.Sub references sym:java:.:class:a/Base.Base",
		"sym:java:.:class:b/Sub.Sub references sym:java:.:type:a/IFace.IFace",
	)

	scalaRecs := extract(t, "scala", []string{"."}, map[string]string{
		"p/Base.scala": "package p\nclass Base(n: Int)\ntrait Logging\n",
		"q/Sub.scala":  "package q\nimport p.{Base, Logging}\nclass Sub(n: Int) extends Base(n) with Logging\n",
	})
	holds(t, "scala inheritance", edges(scalaRecs, graph.References),
		"sym:scala:.:class:q/Sub.Sub references sym:scala:.:class:p/Base.Base",
		"sym:scala:.:class:q/Sub.Sub references sym:scala:.:type:p/Base.Logging",
	)

	ktRecs := extract(t, "kotlin", []string{"."}, map[string]string{
		"p/Base.kt": "package p\nopen class Base(val n: Int)\ninterface Closeable\n",
		"q/Sub.kt":  "package q\nimport p.Base\nimport p.Closeable\nclass Sub<T : Any>(n: Int) : Base(n), Closeable\n",
	})
	holds(t, "kotlin inheritance", edges(ktRecs, graph.References),
		"sym:kotlin:.:class:q/Sub.Sub references sym:kotlin:.:class:p/Base.Base",
		"sym:kotlin:.:class:q/Sub.Sub references sym:kotlin:.:type:p/Base.Closeable",
	)

	rustRecs := extract(t, "rust", []string{"."}, map[string]string{
		"src/lib.rs": "pub mod tr;\npub struct Worker;\nuse crate::tr::Runner;\nimpl Runner for Worker {}\n",
		"src/tr.rs":  "pub trait Base {}\npub trait Runner: Base {}\n",
	})
	holds(t, "rust trait inheritance", edges(rustRecs, graph.References),
		"sym:rust:.:type:src/tr.Runner references sym:rust:.:type:src/tr.Base",
		"sym:rust:.:type:src/lib.Worker references sym:rust:.:type:src/tr.Runner",
	)

	phpRecs := extract(t, "php", []string{"."}, map[string]string{
		"app/Base.php": "<?php\nnamespace App;\nclass Base {}\ninterface IFace {}\n",
		"app/Sub.php":  "<?php\nnamespace App;\nclass Sub extends Base implements IFace {}\n",
	})
	holds(t, "php inheritance", edges(phpRecs, graph.References),
		"sym:php:.:class:app/Sub.Sub references sym:php:.:class:app/Base.Base",
		"sym:php:.:class:app/Sub.Sub references sym:php:.:type:app/Base.IFace",
	)

	rbRecs := extract(t, "ruby", []string{"."}, map[string]string{
		"base.rb": "class Base\nend\n",
		"sub.rb":  "require_relative 'base'\nclass Sub < Base\nend\n",
	})
	holds(t, "ruby inheritance", edges(rbRecs, graph.References),
		"sym:ruby:.:class:sub.Sub references sym:ruby:.:class:base.Base",
	)
}
