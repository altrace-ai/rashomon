package pylite_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

func TestPyQueuesFlagsAndMigrations(t *testing.T) {
	root := t.TempDir()
	src := `from celery import shared_task

@shared_task(
    name="billing.charge",
)
def charge_task(order_id):
    if ld_client.bool_variation("new-billing-flow", {}, False):
        producer.send("billing.charged", order_id)
    consumer.subscribe(["billing.retry", "billing.refund"])
    pool.apply_async(worker_fn, (1,))

@celery.task
def send_receipt(order_id):
    pass

@scheduler.scheduled_job("cron", hour=3)
def nightly_reconcile():
    send_receipt.delay(1)
    charge_task.apply_async(args=[2])

def upgrade():
    op.create_table("invoices")
    op.add_column("accounts", "tier")
    sql = "ALTER TABLE ONLY \"public\".\"ledger\" ADD COLUMN currency TEXT"
    sql2 = "CREATE TABLE IF NOT EXISTS audit_events (id INT)"
    msg = "Failed to create table for tenant"
    dyn = "CREATE TABLE $table (id INT)"
    return sql, sql2, msg, dyn
`
	rel := "svc/tasks.py"
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	r := pylite.Resolver{
		Units:   []pylite.Unit{{Path: "svc", ModRoot: "."}},
		Modules: map[string]string{"svc": "svc"},
	}
	recs, err := r.Extract(root, []string{rel}, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	edges := map[string]bool{}
	for _, rec := range recs {
		if rec.Edge != nil {
			edges[string(rec.Edge.Src)+" "+string(rec.Edge.Pred)+" "+string(rec.Edge.Dst)] = true
		}
	}
	want := []string{
		"sym:py:svc:func:svc.tasks.charge_task subscribes contract:event:?:billing.charge",
		"sym:py:svc:func:svc.tasks.charge_task reads contract:flag:?:new-billing-flow",
		"sym:py:svc:func:svc.tasks.charge_task publishes contract:event:?:billing.charged",
		"sym:py:svc:func:svc.tasks.charge_task subscribes contract:event:?:billing.retry",
		"sym:py:svc:func:svc.tasks.charge_task subscribes contract:event:?:billing.refund",
		"sym:py:svc:func:svc.tasks.send_receipt subscribes contract:event:?:send_receipt",
		"sym:py:svc:func:svc.tasks.nightly_reconcile schedules contract:job:?:nightly_reconcile",
		"sym:py:svc:func:svc.tasks.nightly_reconcile publishes contract:event:?:send_receipt",
		"sym:py:svc:func:svc.tasks.nightly_reconcile publishes contract:event:?:charge_task",
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:invoices",
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:accounts",
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:ledger", // public.ledger: the default schema is left out (graph.TableID)
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:audit_events",
	}
	for _, w := range want {
		if !edges[w] {
			t.Errorf("missing edge: %s", w)
		}
	}
	for _, bad := range []string{
		"sym:py:svc:func:svc.tasks.nightly_reconcile subscribes contract:event:?:cron",
		"sym:py:svc:func:svc.tasks.nightly_reconcile schedules contract:job:?:cron",
		"sym:py:svc:func:svc.tasks.charge_task publishes contract:event:?:pool",
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:for",
		"sym:py:svc:func:svc.tasks.upgrade migrates tbl:$table",
	} {
		if edges[bad] {
			t.Errorf("unexpected false-positive edge: %s", bad)
		}
	}
}
