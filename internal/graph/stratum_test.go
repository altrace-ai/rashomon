package graph

import "testing"

func TestClassifyPathStratum_AppDirsRemainProd(t *testing.T) {
	cases := []struct {
		path string
		want Stratum
	}{
		// Nested directories inside app code must remain StratumProd (P1-24).
		{"src/scripts/worker.py", StratumProd},
		{"app/gen/handler.go", StratumProd},
		{"pkg/build/runner.go", StratumProd},
		{"internal/dist/router.go", StratumProd},
		{"services/infra/aws.go", StratumProd},
		{"pkg/k8s/pod.go", StratumProd},
		{"app/deploy/rollout.go", StratumProd},
		{"./src/gen/client.go", StratumProd},

		// Top-level infra/gen remain classified.
		{"scripts/build.sh", StratumInfra},
		{".github/workflows/ci.yml", StratumInfra},
		{"infra/main.tf", StratumInfra},
		{"deploy/k8s/svc.yaml", StratumInfra},
		{"Dockerfile", StratumInfra},
		{"dist/bundle.js", StratumGen},
		{"build/out.js", StratumGen},
		{"gen/proto/v1.go", StratumGen},
		{"pkg/api/v1.pb.go", StratumGen},
		{"pkg/api/v1_pb2.py", StratumGen},

		// Test and vendor detection remain accurate at any depth.
		{"pkg/api/handler_test.go", StratumTest},
		{"tests/test_only.py", StratumTest},
		{"src/__tests__/app.test.ts", StratumTest},
		{"testdata/fix.json", StratumTest},
		{"vendor/x/x.go", StratumVendor},
		{"app/node_modules/pkg/index.js", StratumVendor},
	}
	for _, tc := range cases {
		if got := ClassifyPathStratum(tc.path); got != tc.want {
			t.Errorf("ClassifyPathStratum(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
