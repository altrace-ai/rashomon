package treesit

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestFileBasedRouters(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"web"}`,
		"src/app/(auth)/users/[id]/route.ts": `export async function GET(req: Request) { return new Response("ok"); }
export const DELETE = async (req: Request) => new Response("deleted");
function helper() {}
`,
		"src/app/dashboard/app/route.ts": `export function GET() { return new Response(); }
`,
		"app/@modal/docs/[[...slug]]/route.tsx": `export { GET, POST } from './impl';
`,
		"pages/api/health.ts": `export default function handler(req, res) {
  fetch("https://example.com/hook", { method: "POST" });
  res.end('ok');
}
`,
		"src/pages/api/orders/[orderId].ts": `export default function handler(req, res) {
  if (req.method === "POST") return res.end();
  if (req.method === 'DELETE') return res.end();
}
`,
		"src/routes/api/(v1)/[[lang]]/items/[id=integer]/+server.ts": `export function GET() { return new Response(); }
export async function PATCH() { return new Response(); }
`,
		"src/routes/api/report-[order-id]/+server.ts": `export function GET() { return new Response(); }
`,
		"pages/api/switch.ts": `export default function handler(req, res) {
  switch (req.method) {
    case 'GET': {
      res.end('get');
      break;
    }
    case 'POST': {
      if (true) {
        res.end('post');
      }
      break;
    }
  }
}
`,
	}
	recs := extract(t, "ts", []string{"."}, files)
	got := map[string]bool{}
	for _, rec := range recs {
		if rec.Edge != nil && rec.Edge.Pred == graph.Exposes {
			got[string(rec.Edge.Dst)] = true
		}
	}
	want := []string{
		"contract:http:comp:.:GET:/users/{}",
		"contract:http:comp:.:DELETE:/users/{}",
		"contract:http:comp:.:GET:/dashboard/app",
		"contract:http:comp:.:GET:/docs/{}",
		"contract:http:comp:.:POST:/docs/{}",
		"contract:http:comp:.:ALL:/api/health",
		"contract:http:comp:.:POST:/api/orders/{}",
		"contract:http:comp:.:DELETE:/api/orders/{}",
		"contract:http:comp:.:GET:/api/{}/items/{}",
		"contract:http:comp:.:PATCH:/api/{}/items/{}",
		"contract:http:comp:.:GET:/api/report-{}",
		"contract:http:comp:.:GET:/api/switch",
		"contract:http:comp:.:POST:/api/switch",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing exposed route %s (got %v)", w, got)
		}
	}
	if got["contract:http:comp:.:POST:/api/health"] {
		t.Error("outbound fetch({method:'POST'}) must not be read as a served Pages API verb")
	}
}
