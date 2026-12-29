package treesit

import (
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
		"migrates tbl:public.orders",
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
