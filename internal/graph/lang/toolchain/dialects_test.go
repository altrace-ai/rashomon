package toolchain

import (
	"maps"
	"regexp"
	"testing"
)

// uv is a uv.lock that resolves each name and version pair.
func uv(pairs ...string) memTree {
	s := "version = 1\n"
	for i := 0; i < len(pairs); i += 2 {
		s += "\n[[package]]\nname = \"" + pairs[i] + "\"\nversion = \"" + pairs[i+1] + "\"\n"
	}
	return memTree{"uv.lock": s}
}

// npm is a package-lock.json that resolves each name and version pair.
func npm(pairs ...string) memTree {
	s := `{"lockfileVersion":3,"packages":{"":{}`
	for i := 0; i < len(pairs); i += 2 {
		s += `,"node_modules/` + pairs[i] + `":{"version":"` + pairs[i+1] + `"}`
	}
	return memTree{"package-lock.json": s + "}}"}
}

func boot(v string) memTree {
	return memTree{"pom.xml": "<parent><artifactId>spring-boot-starter-parent</artifactId><version>" + v + "</version></parent>"}
}

// TestDialects holds each library's forms to the versions they are wrong on:
// said on the one, silent on the other.
func TestDialects(t *testing.T) {
	const anthropic, openai = "from anthropic import Anthropic\n", "import openai\n"
	for _, tc := range []struct {
		name, rel, src string
		wrong, right   memTree
	}{
		{"pydantic validator", "a.py", "from pydantic import BaseModel, validator\n\nclass A(BaseModel):\n    @validator('x')\n    def f(cls, v): ...\n", uv("pydantic", "2.5.3"), uv("pydantic", "1.10.13")},
		{"pydantic settings", "a.py", "from pydantic import BaseSettings\n", uv("pydantic", "2.0"), uv("pydantic", "1.10.13")},
		{"pydantic 2 on 1", "a.py", "from pydantic import BaseModel\n\nx = A.model_validate(d)\n", uv("pydantic", "1.10.13"), uv("pydantic", "2.5.3")},
		{"pydantic 2 names on 1", "a.py", "from pydantic import BaseModel, ConfigDict\n", uv("pydantic", "1.10.13"), uv("pydantic", "2.5.3")},
		{"sqlalchemy string", "a.py", "import sqlalchemy as sa\nconn.execute(\"SELECT 1\")\n", uv("sqlalchemy", "2.0.23"), uv("sqlalchemy", "1.4.50")},
		{"sqlalchemy mapped", "a.py", "from sqlalchemy.orm import Mapped, mapped_column\n", uv("sqlalchemy", "1.4.50"), uv("SQLAlchemy", "2.0.23")},
		{"zod 4 on 3", "a.ts", "import { z } from \"zod\";\nconst s = z.email();\n", npm("zod", "3.22.4"), npm("zod", "4.0.5")},
		{"zod 3 on 4", "a.ts", "import { z } from \"zod\";\nconst s = z.string({ required_error: \"x\" });\n", npm("zod", "4.0.5"), npm("zod", "3.22.4")},
		{"javax on 3", "A.java", "import javax.servlet.http.HttpServletRequest;\n", boot("3.2.0"), boot("2.7.18")},
		{"jakarta on 2", "A.kt", "import jakarta.persistence.Entity\n", boot("2.7.18"), boot("3.2.0")},
		{"react render", "a.tsx", "import ReactDOM from \"react-dom\";\nReactDOM.render(x, y);\n", npm("react", "19.0.0"), npm("react", "18.2.0")},
		{"react 19 hook", "a.tsx", "import { useActionState } from \"react\";\n", npm("react", "18.2.0"), npm("react", "19.0.0")},
		{"react 18 root", "a.tsx", "import { createRoot } from \"react-dom/client\";\n", npm("react", "17.0.2"), npm("react", "18.2.0")},
		{"express star", "a.js", "const express = require('express');\napp.get('*', h);\n", npm("express", "5.0.1"), npm("express", "4.18.2")},
		{"express optional", "a.js", "const express = require('express');\napp.get('/a/:id?', h);\n", npm("express", "5.0.1"), npm("express", "4.18.2")},
		{"express splat on 4", "a.js", "const express = require('express');\napp.get('/*splat', h);\n", npm("express", "4.18.2"), npm("express", "5.0.1")},
		{"openai 0 on 1", "a.py", openai + "r = openai.ChatCompletion.create(model=m)\n", uv("openai", "1.12.0"), uv("openai", "0.28.1")},
		{"openai 1 on 0", "a.py", "from openai import OpenAI\n", uv("openai", "0.28.1"), uv("openai", "1.12.0")},
		{"openai js 3 on 4", "a.js", "import { Configuration, OpenAIApi } from \"openai\";\n", npm("openai", "4.20.0"), npm("openai", "3.3.0")},
		{"openai js 4 on 3", "a.js", "import OpenAI from \"openai\";\nconst c = new OpenAI();\n", npm("openai", "3.3.0"), npm("openai", "4.20.0")},
		{"anthropic legacy", "a.py", "import anthropic\nc = anthropic.Client(k)\n", uv("anthropic", "0.18.1"), uv("anthropic", "0.2.10")},
		{"anthropic messages", "a.py", anthropic + "c = Anthropic()\n", uv("anthropic", "0.2.10"), uv("anthropic", "0.18.1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := ScanDialect(tc.wrong, whole(tc.rel, tc.src))
			if !ok || n.Class != Dialect || n.Source == "" || n.Since == "" || n.Floor == "" {
				t.Errorf("wrong version: %+v %v", n, ok)
			}
			if n, ok := ScanDialect(tc.right, whole(tc.rel, tc.src)); ok {
				t.Errorf("right version: %+v", n)
			}
			if n, ok := ScanDialect(memTree{}, whole(tc.rel, tc.src)); ok {
				t.Errorf("no lockfile: %+v", n)
			}
		})
	}
}

// TestDialectSilent: a file that does not import the library, or that asks
// for its other major by name, is no mismatch.
func TestDialectSilent(t *testing.T) {
	nextReact := npm("react", "18.2.0", "next", "14.1.0")
	for _, tc := range []struct {
		name, rel, src string
		tree           memTree
	}{
		{"no import", "a.py", "@validator('x')\ndef f(): ...\n", uv("pydantic", "2.5.3")},
		{"import in a docstring", "a.py", "\"\"\"no\"\"\"\n# from pydantic import validator\n@validator('x')\ndef f(): ...\n", uv("pydantic", "2.5.3")},
		{"pydantic.v1", "a.py", "from pydantic.v1 import BaseModel, validator\n\nclass A(BaseModel):\n    @validator('x')\n    def f(cls, v): ...\n", uv("pydantic", "2.5.3")},
		{"another package of the name", "a.py", "from pydantic_settings import BaseSettings\n", uv("pydantic", "2.5.3")},
		{"zod/v4 of a 3.25", "a.ts", "import { z } from \"zod/v4\";\nconst s = z.email();\n", npm("zod", "3.25.1")},
		{"zod/v3 of a 4", "a.ts", "import { z } from \"zod/v3\";\nconst s = z.string({ required_error: \"x\" });\n", npm("zod", "4.0.5")},
		{"javax.sql stays", "A.java", "import javax.sql.DataSource;\nimport javax.crypto.Cipher;\n", boot("3.2.0")},
		{"next serves its own react", "app/a.tsx", "import { useActionState } from \"react\";\n", nextReact},
		{"a guard", "a.py", "import pydantic\nif pydantic.VERSION.startswith('1'):\n    x = A.parse_obj(d)\n", uv("pydantic", "2.5.3")},
		{"an import guard", "a.py", "try:\n    from pydantic import ConfigDict\nexcept ImportError:\n    ConfigDict = dict\n", uv("pydantic", "1.10.13")},
		{"two majors", "a.ts", "import { z } from \"zod\";\nconst s = z.email();\n", memTree{"yarn.lock": "zod@^3:\n  version \"3.22.4\"\n\nzod@^4:\n  version \"4.0.0\"\n"}},
	} {
		if n, ok := ScanDialect(tc.tree, whole(tc.rel, tc.src)); ok {
			t.Errorf("%s: %+v", tc.name, n)
		}
	}
}

func TestSunsetModels(t *testing.T) {
	tree := uv("anthropic", "0.40.0", "openai", "1.50.0")
	maps.Copy(tree, npm("@anthropic-ai/sdk", "0.30.0"))
	for _, tc := range []struct{ name, rel, src, want string }{
		{"anthropic", "a.py", "import anthropic\nm = \"claude-3-5-sonnet-20241022\"\n", "claude-3-5-sonnet-20241022"},
		{"anthropic js", "a.ts", "import Anthropic from '@anthropic-ai/sdk';\nconst m = 'claude-3-opus-20240229';\n", "claude-3-opus-20240229"},
		{"openai", "a.py", "from openai import OpenAI\nm = 'gpt-4-0613'\n", "gpt-4-0613"},
		{"openai turbo", "a.py", "from openai import OpenAI\nm = 'gpt-4-turbo-2024-04-09'\n", "gpt-4-turbo-2024-04-09"},
		{"a longer id", "a.py", "from openai import OpenAI\nm = 'gpt-4-0613-mine'\n", ""},
		{"a comment", "a.py", "from openai import OpenAI\n# 'gpt-4-0613'\n", ""},
		{"no import", "a.py", "m = 'gpt-4-0613'\n", ""},
		{"a list of retired ones", "a.py", "from openai import OpenAI\nDEPRECATED = [\n    'gpt-4-0613',\n]\n", ""},
	} {
		n, ok := ScanDialect(tree, whole(tc.rel, tc.src))
		if ok != (tc.want != "") || n.Construct != tc.want || ok && n.Class != Sunset {
			t.Errorf("%s: %+v %v, want %q", tc.name, n, ok, tc.want)
		}
	}
}

func TestNextRouters(t *testing.T) {
	tree := npm("next", "14.1.0")
	for _, tc := range []struct{ name, rel, src, want string }{
		{"props in app", "src/app/x/page.tsx", "export async function getServerSideProps() {}\n", "the Pages Router"},
		{"router in app", "app/x.tsx", "import { useRouter } from \"next/router\";\n", "the Pages Router"},
		{"headers in pages", "pages/x.tsx", "import { cookies } from \"next/headers\";\n", "the App Router"},
		{"metadata in pages", "src/pages/x.tsx", "export const metadata = {};\n", "the App Router"},
		{"props in pages", "pages/x.tsx", "export async function getServerSideProps() {}\n", ""},
		{"metadata in app", "app/x.tsx", "export const metadata = {};\n", ""},
		{"neither", "lib/x.tsx", "export async function getServerSideProps() {}\n", ""},
	} {
		if n, ok := ScanDialect(tree, whole(tc.rel, tc.src)); ok != (tc.want != "") || n.Since != tc.want && ok {
			t.Errorf("%s: %+v %v, want %q", tc.name, n, ok, tc.want)
		}
	}
	if n, ok := ScanDialect(memTree{}, whole("app/x.tsx", "import { useRouter } from \"next/router\";\n")); ok {
		t.Errorf("no next in the lockfile: %+v", n)
	}
}

// TestResolved reads the version out of each lockfile's own format.
func TestResolved(t *testing.T) {
	for _, tc := range []struct {
		name string
		eco  Ecosystem
		pkg  string
		tree memTree
		want string
	}{
		{"poetry", Python, "pydantic", memTree{"poetry.lock": "[[package]]\nname = \"pydantic\"\nversion = \"1.10.2\"\n\n[package.dependencies]\nname = \"x\"\n"}, "1.10.2"},
		{"pipfile", Python, "pydantic", memTree{"Pipfile.lock": `{"default":{"pydantic":{"version":"==2.1.0"}}}`}, "2.1.0"},
		{"requirements", Python, "pydantic", memTree{"requirements-dev.txt": "a==1\npydantic[email]==2.4.2 ; python_version > '3'\n"}, "2.4.2"},
		{"a range resolves nothing", Python, "pydantic", memTree{"requirements.txt": "pydantic>=2\n"}, ""},
		{"npm 1", Node, "zod", memTree{"package-lock.json": `{"dependencies":{"zod":{"version":"3.1.0"}}}`}, "3.1.0"},
		{"npm nested copy", Node, "zod", memTree{"package-lock.json": `{"packages":{"node_modules/zod":{"version":"3.1.0"},"node_modules/a/node_modules/zod":{"version":"4.0.0"}}}`}, "3.1.0"},
		{"pnpm", Node, "zod", memTree{"pnpm-lock.yaml": "importers:\n\n  .:\n    dependencies:\n      zod:\n        specifier: ^3\n        version: 3.22.4\n      a:\n        version: 1.0.0\n\npackages:\n\n  zod@4.0.0:\n    x: y\n"}, "3.22.4"},
		{"pnpm 5", Node, "zod", memTree{"pnpm-lock.yaml": "dependencies:\n  zod: 3.20.0\n\npackages:\n"}, "3.20.0"},
		{"pnpm scoped", Node, "@a/b", memTree{"pnpm-lock.yaml": "    dependencies:\n      '@a/b':\n        specifier: ^3\n        version: 3.22.4(x@1)\n"}, "3.22.4"},
		{"yarn 1", Node, "zod", memTree{"yarn.lock": "# yarn\n\n\"zod@^3.0.0\", zod@^3.1.0:\n  version \"3.22.4\"\n"}, "3.22.4"},
		{"yarn berry", Node, "zod", memTree{"yarn.lock": "\"zod@npm:^3.0.0\":\n  version: 3.22.4\n"}, "3.22.4"},
		{"bun", Node, "zod", memTree{"bun.lock": "{\n  \"packages\": {\n    \"zod\": [\"zod@3.22.4\", \"\", {}],\n  }\n}"}, "3.22.4"},
		{"gradle", Java, springBoot, memTree{"build.gradle.kts": "plugins {\n  id(\"org.springframework.boot\") version \"3.1.2\"\n}\n"}, "3.1.2"},
		{"bom", Java, springBoot, memTree{"pom.xml": "<dependency><artifactId>spring-boot-dependencies</artifactId><version>2.7.1</version></dependency>"}, "2.7.1"},
	} {
		v, _, ok := Resolved(tc.tree, tc.eco, "src/x", tc.pkg)
		if v.String() != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q %v, want %q", tc.name, v, ok, tc.want)
		}
	}
}

// TestDialectsAreWellFormed: every form compiles, bounds a version and says
// its words in a note's charset.
func TestDialectsAreWellFormed(t *testing.T) {
	for _, d := range dialects() {
		for _, f := range d.forms {
			if _, err := regexp.Compile(f.pattern); err != nil {
				t.Errorf("%s: %v", f.construct, err)
			}
			if f.lo.Parts == 0 && f.hi.Parts == 0 || f.theirs == "" || !noted.MatchString(f.construct) || !noted.MatchString(f.rewrite) {
				t.Errorf("%s %q: rewrite %q", d.label, f.construct, f.rewrite)
			}
		}
		for _, id := range d.sunset {
			if !noted.MatchString(id) {
				t.Errorf("%q", id)
			}
		}
	}
}
