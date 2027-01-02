package depapi

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCatalog_PerImporterAcceptance is PRD page 10's fixture: one SDK at two
// versions and one that does not resolve, and a refresh of one importer that
// leaves the others as they were.
func TestCatalog_PerImporterAcceptance(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"pkg-a/package.json":                  `{"dependencies":{"sdk":"^3.2.0"}}`,
		"pkg-a/node_modules/sdk/package.json": `{"version":"3.2.0","types":"index.d.ts"}`,
		"pkg-a/node_modules/sdk/index.d.ts":   "// export function stream(): void\nexport declare function send(): void;\n",
		"pkg-b/package.json":                  `{"dependencies":{"sdk":"^4.1.0"}}`,
		"pkg-b/node_modules/sdk/package.json": `{"version":"4.1.0","types":"index.d.ts"}`,
		"pkg-b/node_modules/sdk/index.d.ts":   "export * from './client';\n",
		"pkg-b/node_modules/sdk/client.d.ts":  "\n/* docs */\nexport declare function stream(): void;\n",
		"pkg-c/package.json":                  `{"dependencies":{"sdk":"^5.0.0"}}`,
	})
	c := NewCatalog(root)
	if err := c.RefreshAll(); err != nil {
		t.Fatal(err)
	}

	a, b, x := c.Lookup("pkg-a", "sdk", "stream"), c.Lookup("pkg-b", "sdk", "stream"), c.Lookup("pkg-c", "sdk", "stream")
	if a.Status != ExportAbsent || a.DeclaredVersion != "^3.2.0" || a.InstalledVersion != "3.2.0" || a.Location != nil {
		t.Errorf("pkg-a: %+v", a)
	}
	want := DeclarationLocation{File: "pkg-b/node_modules/sdk/client.d.ts", Line: 3, Symbol: "stream"}
	if b.Status != ExportAvailable || b.InstalledVersion != "4.1.0" || b.Location == nil || *b.Location != want {
		t.Errorf("pkg-b: %+v", b)
	}
	if x.Status != ExportUnknown || x.Reason == "" {
		t.Errorf("pkg-c: %+v", x)
	}

	genA, genB, genC := c.Generation("pkg-a"), c.Generation("pkg-b"), c.Generation("pkg-c")
	snapB, snapC := c.snaps["pkg-b"], c.snaps["pkg-c"]
	write(t, root, map[string]string{
		"pkg-a/node_modules/sdk/index.d.ts": "export declare function send(): void;\nexport declare function stream(): void;\n",
		// B's files change too: its snapshot must not see it.
		"pkg-b/node_modules/sdk/client.d.ts": "export {};\n",
	})
	if got := c.Lookup("pkg-a", "sdk", "stream"); got.Status != ExportAbsent {
		t.Errorf("before the refresh: %+v", got)
	}
	if err := c.RefreshImporter("pkg-a"); err != nil {
		t.Fatal(err)
	}
	if got := c.Lookup("pkg-a", "sdk", "stream"); got.Status != ExportAvailable || got.Location.Line != 2 || got.Generation != genA+1 {
		t.Errorf("after the refresh: %+v, generation was %d", got, genA)
	}
	if c.Generation("pkg-b") != genB || c.Generation("pkg-c") != genC || c.snaps["pkg-b"] != snapB || c.snaps["pkg-c"] != snapC {
		t.Error("a refresh of pkg-a moved another importer")
	}
	if got := c.Lookup("pkg-b", "sdk", "stream"); !reflect.DeepEqual(got, b) {
		t.Errorf("pkg-b now %+v, was %+v", got, b)
	}
}

func TestCatalog_Python(t *testing.T) {
	root := t.TempDir()
	site := "svc/.venv/lib/python3.12/site-packages/"
	write(t, root, map[string]string{
		"svc/pyproject.toml":                       "[project]\nname = \"svc\"\ndependencies = [\n  \"acme-sdk[fast]>=2\",\n  \"lazy==1\",\n]\n",
		"svc/requirements.txt":                     "# pins\nopenish==1.0\n",
		site + "acme_sdk-2.3.1.dist-info/METADATA": "Name: acme-sdk\n",
		site + "acme_sdk/__init__.py":              "\"\"\"def ghost(): pass\"\"\"\nfrom .client import (\n    Client,\n    connect as dial,\n)\nfrom .extra import *\n__all__ = [\"Client\"]\nLIMIT: int = 3\n",
		site + "acme_sdk/client.py":                "class Client:\n    def hidden(self): pass\n",
		site + "acme_sdk/extra.py":                 "async def flush():\n    pass\n",
		site + "lazy/__init__.py":                  "def __getattr__(name):\n    return None\n",
		site + "openish.py":                        "from other import *\n",
	})
	c := NewCatalog(root)
	if err := c.RefreshAll(); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		dep, symbol string
		want        ExportStatus
	}{
		{"acme-sdk", "Client", ExportAvailable},
		{"acme_sdk", "dial", ExportAvailable},
		{"acme-sdk", "flush", ExportAvailable},
		{"acme-sdk", "LIMIT", ExportAvailable},
		{"acme-sdk", "ghost", ExportAbsent},
		{"acme-sdk", "hidden", ExportAbsent},
		{"lazy", "anything", ExportUnknown},
		{"openish", "anything", ExportUnknown},
		{"never-declared", "x", ExportUnknown},
	} {
		if got := c.Lookup("svc", x.dep, x.symbol); got.Status != x.want {
			t.Errorf("%s.%s: %+v, want %s", x.dep, x.symbol, got, x.want)
		}
	}
	if got := c.Lookup("svc", "acme-sdk", "Client"); got.InstalledVersion != "2.3.1" || got.DeclaredVersion != ">=2" {
		t.Errorf("versions %+v", got)
	}
}

func TestCatalog_Go(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"app/go.mod":                        "module app\n\nrequire (\n\texample.com/sdk v1.4.0\n\texample.com/local v0.0.0\n\texample.com/away v1.0.0 // indirect\n)\n\nreplace example.com/local => ../local\n",
		"app/vendor/modules.txt":            "# example.com/sdk v1.4.0\n",
		"app/vendor/example.com/sdk/a.go":   "package sdk\n\ntype T struct{}\n\nfunc (t *T) Do() {}\n\nfunc New() *T { return nil }\n\nfunc hidden() {}\n",
		"app/vendor/example.com/sdk/s/s.go": "package s\n\nconst Max = 1\n",
		"local/go.mod":                      "module example.com/local\n",
		"local/l.go":                        "package local\n\nvar V int\n",
	})
	c := NewCatalog(root)
	if err := c.RefreshAll(); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		dep, symbol string
		want        ExportStatus
	}{
		{"example.com/sdk", "New", ExportAvailable},
		{"example.com/sdk", "T.Do", ExportAvailable},
		{"example.com/sdk", "hidden", ExportAbsent},
		{"example.com/sdk/s", "Max", ExportAvailable},
		{"example.com/local", "V", ExportAvailable},
		{"example.com/away", "X", ExportUnknown},
	} {
		if got := c.Lookup("app", x.dep, x.symbol); got.Status != x.want {
			t.Errorf("%s.%s: %+v, want %s", x.dep, x.symbol, got, x.want)
		}
	}
}

func TestCatalog_StaysInTheWorkspace(t *testing.T) {
	outside, root := t.TempDir(), t.TempDir()
	write(t, outside, map[string]string{"package.json": `{"version":"1"}`, "index.d.ts": "export const x: number;\n"})
	write(t, root, map[string]string{"package.json": `{"dependencies":{"out":"1"}}`, "node_modules/.keep": ""})
	if err := os.Symlink(outside, filepath.Join(root, "node_modules", "out")); err != nil {
		t.Skip(err)
	}
	c := NewCatalog(root)
	if err := c.RefreshImporter("."); err != nil {
		t.Fatal(err)
	}
	if got := c.Lookup("", "out", "x"); got.Status != ExportUnknown {
		t.Errorf("%+v", got)
	}
	if c.RefreshImporter("../x") == nil || c.RefreshImporter("nowhere") == nil {
		t.Error("a directory that is no importer was refreshed")
	}
}
