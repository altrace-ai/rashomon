package gopg

import (
	"go/parser"
	"go/token"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestClientSQLContracts(t *testing.T) {
	src := `package pay

import (
	"context"
	"database/sql"
	"net/http"
)

var apiBase = "https://billing.example.com"

func Charge(ctx context.Context, db *sql.DB, httpClient *http.Client, userID string, rows any) {
	http.Get("https://api.stripe.com/v1/charges?limit=10")
	http.Head("https://status.example.com/health")
	http.Post("https://hooks.example.com/events", "application/json", nil)
	httpClient.Get(apiBase + "/invoices/123")
	httpClient.Get(apiBase + "/users/" + userID + "/orders")
	httpClient.Post("/internal/refunds", "application/json", nil)
	http.NewRequest(http.MethodPut, "https://api.example.com/users/42", nil)
	http.NewRequestWithContext(ctx, "DELETE", "https://api.example.com/tokens/abc", nil)
	http.Get("https://user:p/w@host/secret")

	db.Query("SELECT id, total FROM invoices WHERE paid = false")
	db.Query(ctx, "SELECT id FROM pgx_events")
	db.Select(&rows, "SELECT id FROM sqlx_items")
	db.SelectContext(ctx, &rows, "SELECT id FROM sqlx_ctx_items")
	db.QueryRowContext(ctx, "SELECT email FROM customers WHERE id = $1", 1)
	db.Exec("INSERT INTO ledger (amount) VALUES (100)")
	db.ExecContext(ctx, "UPDATE accounts SET balance = balance - 100")
	db.Prepare("DELETE FROM temp_tokens WHERE expired = true")
	db.Exec("CREATE TABLE IF NOT EXISTS audit_log (id INT)")
	db.Exec("ALTER TABLE ONLY \"public\".\"invoices\" ADD COLUMN memo TEXT")
	db.Exec("DROP TABLE old_cache")
	db.Exec("SELECT something FROM the document")
	db.Exec("Failed to create table for tenant")
	db.Exec("CREATE TABLE $table (id INT)")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "pay/pay.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	recs := contractRecs(fset, f, "pay/pay.go", graph.RevCommit("c1"))
	nodes, edges := split(recs)
	sym := graph.SymID(Lang, "pay", "func", "Charge")

	wantEdges := []struct {
		pred graph.Pred
		dst  graph.ID
		base string
	}{
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "GET:/v1/charges"), "api.stripe.com"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "HEAD:/health"), "status.example.com"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "POST:/events"), "hooks.example.com"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "GET:/invoices/123"), "apiBase"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "GET:/users/{}/orders"), "apiBase"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "POST:/internal/refunds"), ""},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "PUT:/users/42"), "api.example.com"},
		{graph.Consumes, graph.ContractID("http", graph.UnknownScope, "DELETE:/tokens/abc"), "api.example.com"},
		{graph.Reads, graph.TableID("invoices"), ""},
		{graph.Reads, graph.TableID("pgx_events"), ""},
		{graph.Reads, graph.TableID("sqlx_items"), ""},
		{graph.Reads, graph.TableID("sqlx_ctx_items"), ""},
		{graph.Reads, graph.TableID("customers"), ""},
		{graph.Writes, graph.TableID("ledger"), ""},
		{graph.Writes, graph.TableID("accounts"), ""},
		{graph.Writes, graph.TableID("temp_tokens"), ""},
		{graph.Migrates, graph.TableID("audit_log"), ""},
		{graph.Migrates, graph.TableID("public.invoices"), ""},
		{graph.Migrates, graph.TableID("old_cache"), ""},
	}
	for _, w := range wantEdges {
		ek := key(sym, w.pred, w.dst)
		e, ok := edges[ek]
		if !ok {
			t.Errorf("missing edge %s %s %s", sym, w.pred, w.dst)
			continue
		}
		if w.base != "" && e.Attrs[graph.ConsumerBaseAttr] != w.base {
			t.Errorf("edge %s base=%q; want %q", ek, e.Attrs[graph.ConsumerBaseAttr], w.base)
		}
		if _, hasNode := nodes[w.dst]; !hasNode {
			t.Errorf("missing node %s", w.dst)
		}
	}
	for _, badTbl := range []string{"the", "for", "$table"} {
		if _, bad := nodes[graph.TableID(badTbl)]; bad {
			t.Errorf("unexpected bogus table node %q", badTbl)
		}
	}
	if _, bad := nodes[graph.ContractID("http", graph.UnknownScope, "GET:/w@host/secret")]; bad {
		t.Error("parted user:pass URL should be skipped")
	}
}

func TestReconcileConsumerBases_BlanksOnConflict(t *testing.T) {
	dst := graph.ContractID("http", graph.UnknownScope, "GET:/v1/orders")
	recPair := func(fn, base string) []graph.Record {
		return buildExtraContractRecords(graph.SymID(Lang, "pay", "func", fn),
			extraContract{kind: "http", name: "GET:/v1/orders", base: base, pred: graph.Consumes, line: 1},
			graph.RevCommit("c1"))
	}
	for _, order := range [][]string{{"baseA", "baseB"}, {"baseB", "baseA"}} {
		recs := append(recPair("A", order[0]), recPair("B", order[1])...)
		reconcileConsumerBases(recs)
		for _, rec := range recs {
			if rec.Node != nil && rec.Node.ID == dst && rec.Node.Attrs[graph.ConsumerBaseAttr] != "" {
				t.Errorf("order %v: conflicting base not blanked: %+v", order, rec.Node.Attrs)
			}
		}
	}
}
