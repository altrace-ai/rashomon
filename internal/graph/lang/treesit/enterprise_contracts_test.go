package treesit

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestEnterpriseContracts_JavaSpringJAXRSAndORM(t *testing.T) {
	files := map[string]string{
		"src/main/java/com/acme/OrderController.java": `package com.acme;
@RestController
@RequestMapping("/api/v1")
public class OrderController {
    @GetMapping("/orders/{id}")
    public String getOrder() { return ""; }

    @PostMapping("/orders")
    public void createOrder() {}

    @RabbitListener(queues = "orders.created")
    public void onOrder(String msg) {}

    @Scheduled(cron = "0 0 * * * *")
    public void sweep() {}
}
`,
		"src/main/java/com/acme/JaxResource.java": `package com.acme;
@Path("/jax")
public class JaxResource {
    @GET
    @Produces({"application/json"})
    @Path("/ping")
    public String ping() { return "pong"; }

    @DELETE
    @Path("/items/{id}")
    public void del() {}
}
`,
		"src/main/java/com/acme/RetrofitClient.java": `package com.acme;
public interface RetrofitClient {
    @GET
    Call<String> fetch(@Query("id") String id);
}
`,
		"src/main/java/com/acme/OrderEntity.java": `package com.acme;
@Entity(name = "OrderJPQL")
@Table(indexes = {@Index(name = "idx_orders")}, name = "orders")
public class OrderEntity {}
`,
	}
	recs := extract(t, "java", []string{"."}, files)
	got := map[string]bool{}
	for _, rec := range recs {
		if rec.Edge != nil {
			got[string(rec.Edge.Pred)+" "+string(rec.Edge.Dst)] = true
		}
	}
	want := []string{
		"exposes contract:http:comp:.:GET:/api/v1/orders/{}",
		"exposes contract:http:comp:.:POST:/api/v1/orders",
		"subscribes contract:event:?:orders.created",
		"schedules contract:job:?:OrderController.sweep",
		"exposes contract:http:comp:.:GET:/jax/ping",
		"exposes contract:http:comp:.:DELETE:/jax/items/{}",
		"references tbl:orders",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing contract edge %s", w)
		}
	}
	for _, bad := range []string{
		"reads tbl:orders",
		"writes tbl:orders",
		"references tbl:idx_orders",
		"declares tbl:OrderJPQL",
		"exposes contract:http:comp:.:GET:/",
	} {
		if got[bad] {
			t.Errorf("unexpected false-positive contract edge %s", bad)
		}
	}
}

func TestEnterpriseContracts_TSPrismaDrizzleQueuesFlags(t *testing.T) {
	src := `const usersTable = pgTable("users", {});
export async function run(prisma: any, db: any, ld: any, producer: any, consumer: any) {
  const rows = await prisma.order.findMany();
  await prisma.order.upsert({});
  db.select().from(usersTable);
  db.insert(usersTable);
  if (ld.boolVariation("checkout-v2", ctx, false)) {
    producer.send({ topic: "order.submitted", messages: [] });
  }
  const flagOn = useFlag("dark-mode");
  consumer.subscribe({ topics: ["order.paid", "order.failed"] });
  const q = new Queue("email-jobs");
  const w = new Worker("email-jobs", async () => {});
  const web = new Worker("./worker.js");
  cron.schedule("0 * * * *", () => {});
  db.exec("CREATE TABLE IF NOT EXISTS audit_logs (id INT)");
  db.exec("ALTER TABLE ONLY \"public\".\"orders\" ADD COLUMN x INT");
  const msg = "Failed to create table for tenant";
  return flagOn;
}
`
	files := map[string]string{"src/service.ts": src}
	recs := extract(t, "ts", []string{"."}, files)
	got := map[string]bool{}
	for _, rec := range recs {
		if rec.Edge != nil {
			got[string(rec.Edge.Pred)+" "+string(rec.Edge.Dst)] = true
		}
	}
	want := []string{
		"references tbl:users",
		"reads tbl:users",
		"writes tbl:users",
		"reads tbl:order",
		"writes tbl:order",
		"reads contract:flag:?:checkout-v2",
		"reads contract:flag:?:dark-mode",
		"publishes contract:event:?:order.submitted",
		"subscribes contract:event:?:order.paid",
		"subscribes contract:event:?:order.failed",
		"publishes contract:event:?:email-jobs",
		"subscribes contract:event:?:email-jobs",
		"schedules contract:job:?:cron:0_*_*_*_*",
		"migrates tbl:audit_logs",
		"migrates tbl:orders", // "public"."orders": the default schema is left out (graph.TableID)
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing contract edge %s", w)
		}
	}
	for _, bad := range []string{
		"declares tbl:users",
		"migrates tbl:for",
		"subscribes contract:event:?:./worker.js",
	} {
		if got[bad] {
			t.Errorf("unexpected false-positive contract edge %s", bad)
		}
	}
	s := graph.NewStore()
	for _, rec := range recs {
		if rec.Node != nil {
			s.AssertNode(*rec.Node)
		}
		if rec.Edge != nil {
			s.AssertEdge(*rec.Edge)
		}
	}
	r := Resolver{Of: "ts", Units: []string{"."}}
	ov, err := r.Overlay("src/service.ts", []byte(src+"\n"), graph.RevCommit("C1"), 1)
	if err != nil {
		t.Fatal(err)
	}
	s.ApplyOverlay(graph.FileID("src/service.ts"), []byte(src+"\n"), ov, graph.RevOverlay("C1", 1), r.OverlayCarried())
	if !s.HasNode(graph.TableID("users")) {
		t.Error("Overlay retracted shared table node tbl:users")
	}
}

// tableEnds is each table or remote procedure edge of recs, less the unit's
// part of its source.
func tableEnds(recs []graph.Record) []string {
	return edges(recs, graph.Reads, graph.Writes, graph.Migrates, graph.References, graph.Consumes)
}

// TestSupabase: a chain that writes is a write whatever it gives back, a schema
// is part of the name, and a remote procedure is consumed. from is no table's of
// an array, a buffer, a bucket or a chain that neither selects nor writes.
func TestSupabase(t *testing.T) {
	recs := extract(t, "ts", []string{"."}, map[string]string{"a.ts": `import { createClient } from '@supabase/supabase-js';
const a = await supabase.from('orders').select<Order>('*').eq('id', 1).maybeSingle();
const b = await supabase.from<Order>('logs').insert({ x: 1 }).select().single();
await supabase.schema('auth').from('users').delete().match({ id });
await createClient(u, k).from('public.carts').upsert(row);
await supabase.rpc('get_orders', { a: 1 });
await supabase.schema('api').rpc<Row>('f');
await supabase.storage.from('avatars').update('p', file);
Array.from('abc').select();
Buffer.from('hex').toString();
Observable.from('stream').pipe(x);
supabase.from(name).select();
`})
	eq(t, "supabase", tableEnds(recs), []string{
		"file:a.ts consumes contract:rpc:?:api.f", "file:a.ts consumes contract:rpc:?:get_orders",
		"file:a.ts reads tbl:orders", "file:a.ts writes tbl:auth.users", "file:a.ts writes tbl:carts", "file:a.ts writes tbl:logs",
	})
}

// TestPrisma: a client's model is the table its schema maps it to, by whatever
// name the client is held; a default with braces in it does not end the model,
// and a call no model answers to is a table's only of a client that says it is
// Prisma's. Raw queries are read as any SQL is.
func TestPrisma(t *testing.T) {
	recs := extract(t, "ts", []string{"."}, map[string]string{
		"prisma/schema.prisma": "model Order {\n  id Int @id\n  meta Json @default(\"{}\")\n  @@map(\"orders\")\n}\nmodel LineItem {\n  id Int @id\n}\n",
		"a.ts": "import { PrismaClient } from '@prisma/client';\n" +
			"prisma.order.findMany();\ndb.order.create({});\nctx.db.lineItem.findUnique({});\nclient.order.count();\nprisma.gone.findFirst();\n" +
			"await prisma.$queryRaw`SELECT * FROM \"raw_a\" WHERE id = ${id}`;\nawait prisma.$executeRaw`DELETE FROM raw_b`;\nconst q = sql`SELECT 1 FROM raw_c`;\n",
		"b.ts": "client.messages.create({});\ncache.users.update({});\ndb.widget.create({});\n",
	})
	eq(t, "prisma", tableEnds(recs), []string{
		"file:a.ts reads tbl:LineItem", "file:a.ts reads tbl:gone", "file:a.ts reads tbl:orders", "file:a.ts reads tbl:raw_a", "file:a.ts reads tbl:raw_c",
		"file:a.ts writes tbl:orders", "file:a.ts writes tbl:raw_b",
	})
}

// TestDrizzle_AcrossFiles: a table declared in one file is read and written in
// another by the name it imports, through a barrel, under another name, as a
// member of a whole module, and by the relational query's name; and a map's
// delete of a name the file imports is none.
func TestDrizzle_AcrossFiles(t *testing.T) {
	recs := extract(t, "ts", []string{"."}, map[string]string{
		"src/db/schema.ts": "export const orders: PgTable<A, B> = pgTable('orders', {});\nexport const auth = pgSchema('auth');\n" +
			"export const users = auth.table('users', {});\nexport const logs = pgSchema('s').table('logs', {});\nconst inner = pgTable('inner_t', {});\nexport { inner as outer };\nexport const key = 'k';\n",
		"src/db/index.ts": "export * from './schema';\nexport * as schema from './schema';\n",
		"src/a.ts": "import { orders } from '@/db/schema';\nimport { users as u, outer, key } from './db';\n" +
			"db.select().from(orders).leftJoin(u, x);\ndb.insert(orders).values({});\ndb.delete(outer);\ncache.delete(key);\ncache.delete(other);\n",
		"src/b.ts": "import * as all from './db/schema';\nimport { schema } from './db';\ndb.update(all.logs).set({});\ndb.select().from(schema.orders);\n",
		"src/c.ts": "db.query.orders.findMany({});\ndb.query.nothing.findFirst();\n",
	})
	got := slices.DeleteFunc(tableEnds(recs), func(e string) bool { return strings.HasPrefix(e, "file:src/db/schema.ts references ") })
	eq(t, "drizzle", got, []string{
		"file:src/a.ts reads tbl:auth.users", "file:src/a.ts reads tbl:orders", "file:src/a.ts writes tbl:inner_t", "file:src/a.ts writes tbl:orders",
		"file:src/b.ts reads tbl:orders", "file:src/b.ts writes tbl:s.logs", "file:src/c.ts reads tbl:orders",
	})
	for _, r := range recs {
		if r.Node != nil && (strings.HasPrefix(r.Node.Kind, "table-") || strings.Contains(string(r.Node.ID), "table-")) {
			t.Errorf("a use not yet joined was written: %+v", *r.Node)
		}
	}
}

// TestContractOverlay: the contracts of an edit are written at its revision, so
// that two of a file differ by the route and the table one of them drops; and
// Overlay, which the graph takes, still writes none.
func TestContractOverlay(t *testing.T) {
	r := Resolver{Of: "ts", Units: []string{"."}}
	ends := func(src string) []string {
		recs, err := r.ContractOverlay("a.ts", []byte(src), graph.RevCommit("C1"), 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range recs {
			if rec.Edge != nil && rec.Edge.Rev != graph.RevOverlay("C1", 1) {
				t.Errorf("an edge at %+v", rec.Edge.Rev)
			}
		}
		return edges(recs, graph.Exposes, graph.Writes)
	}
	const was = "app.get('/orders', h);\nsupabase.from('orders').insert({});\nprisma.cart.create({});\ndb.insert(imported);\n"
	eq(t, "before", ends(was), []string{"file:a.ts exposes contract:http:comp:.:GET:/orders", "file:a.ts writes tbl:cart", "file:a.ts writes tbl:orders"})
	eq(t, "after", ends("app.get('/carts', h);\n"), []string{"file:a.ts exposes contract:http:comp:.:GET:/carts"})
	recs, err := r.Overlay("a.ts", []byte(was), graph.RevCommit("C1"), 1)
	if err != nil || len(edges(recs, graph.Exposes, graph.Writes)) != 0 {
		t.Errorf("Overlay wrote contracts, or %v", err)
	}
}

func TestExtractSchemaContracts(t *testing.T) {
	rev := graph.RevCommit("c1")
	prisma := `model User {
  id Int @id
  @@map("app_users")
}
model Session {
  id String @id
}
`
	openapiJSON := `{"paths":{"/v1/users/{id}":{"get":{},"delete":{}}}}`
	openapiYAML := `openapi: 3.1.0
paths:
  /v1/orders:
    get:
      summary: list
    post:
      summary: create
  /v1/orders/{id}:
    patch:
      summary: update
`
	gql := `"""
Docs block
"""
type Query {
  users(
    limit: Int
  ): [User!]!
}
extend type Query { health: String }
type Mutation {
  createUser(name: String!): User!
}
type Subscription {
  userCreated: User!
}
type User {
  id: ID!
}
`
	got := map[string]bool{}
	for _, tc := range []struct {
		rel  string
		body string
	}{
		{"prisma/schema.prisma", prisma},
		{"api/openapi.json", openapiJSON},
		{"api/openapi.yaml", openapiYAML},
		{"api/schema.graphql", gql},
	} {
		for _, rec := range ExtractSchemaContracts(tc.rel, []byte(tc.body), rev) {
			if rec.Edge != nil {
				got[string(rec.Edge.Pred)+" "+string(rec.Edge.Dst)] = true
			}
		}
	}
	want := []string{
		"declares tbl:app_users",
		"declares tbl:Session",
		"exposes contract:http:spec:openapi:GET:/v1/users/{}",
		"exposes contract:http:spec:openapi:DELETE:/v1/users/{}",
		"exposes contract:http:spec:openapi:GET:/v1/orders",
		"exposes contract:http:spec:openapi:POST:/v1/orders",
		"exposes contract:http:spec:openapi:PATCH:/v1/orders/{}",
		"exposes contract:rpc:spec:graphql:Query.users",
		"exposes contract:rpc:spec:graphql:Query.health",
		"exposes contract:rpc:spec:graphql:Mutation.createUser",
		"publishes contract:rpc:spec:graphql:Subscription.userCreated",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing schema contract edge %s", w)
		}
	}
}
