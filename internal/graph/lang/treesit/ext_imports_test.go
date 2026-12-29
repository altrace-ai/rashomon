package treesit

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestExtImports_AllLanguages(t *testing.T) {
	cases := []struct {
		name     string
		lang     string
		units    []string
		files    map[string]string
		wantPkgs map[string]bool // id -> stdlib
		skipPkgs []string
	}{
		{
			name:  "ts-npm-scoped-node",
			lang:  "ts",
			units: []string{"."},
			files: map[string]string{
				"src/a.ts":     "import { loadStripe } from '@stripe/stripe-js/pure';\nimport crypto from 'node:crypto';\nimport fs from 'fs';\nimport z from 'zod/v4';\nimport local from './local';\nimport u from '$lib/utils';\nimport f from '~/foo';\n",
				"src/local.ts": "export const local = 1;\n",
			},
			wantPkgs: map[string]bool{
				"pkg:ts:@stripe/stripe-js": false,
				"pkg:ts:crypto":            true,
				"pkg:ts:zod":               false,
			},
			skipPkgs: []string{"pkg:ts:fs", "pkg:ts:./local", "pkg:ts:$lib", "pkg:ts:~"},
		},
		{
			name:  "ts-tsconfig-unresolved-alias",
			lang:  "ts",
			units: []string{"."},
			files: map[string]string{
				"tsconfig.json": `{"compilerOptions":{"paths":{"@shared/*":["src/shared/*"],"@cfg":["src/cfg.ts"],"*":["types/*"]}}}`,
				"src/a.ts":      "import { x } from '@shared/not_created_yet';\nimport cfg from '@cfg';\nimport { S3Client } from '@aws-sdk/client-s3';\n",
			},
			wantPkgs: map[string]bool{
				"pkg:ts:@aws-sdk/client-s3": false,
			},
			skipPkgs: []string{"pkg:ts:@shared/not_created_yet", "pkg:ts:@shared", "pkg:ts:@cfg"},
		},
		{
			name:  "java-maven-and-jdk",
			lang:  "java",
			units: []string{"."},
			files: map[string]string{
				"src/main/java/com/acme/App.java": "package com.acme;\nimport com.stripe.model.Charge;\nimport java.util.List;\nimport java.sql.Connection;\nimport org.slf4j.Logger;\nclass App {}\n",
			},
			wantPkgs: map[string]bool{
				"pkg:java:com.stripe.model": false,
				"pkg:java:java.sql":         true,
				"pkg:java:org.slf4j":        false,
			},
			skipPkgs: []string{"pkg:java:java.util"},
		},
		{
			name:  "rust-cargo-and-std",
			lang:  "rust",
			units: []string{"."},
			files: map[string]string{
				"src/lib.rs":   "use serde::Serialize;\nuse std::collections::HashMap;\nuse crate::inner;\nmod inner;\n",
				"src/inner.rs": "pub fn f() {}\n",
			},
			wantPkgs: map[string]bool{
				"pkg:rust:serde": false,
			},
			skipPkgs: []string{"pkg:rust:std", "pkg:rust:crate", "pkg:rust:self", "pkg:rust:super"},
		},
		{
			name:  "ruby-gem-and-stdlib",
			lang:  "ruby",
			units: []string{"."},
			files: map[string]string{
				"lib/pay.rb":    "require 'stripe/api_client'\nrequire 'openssl'\nrequire 'json'\nrequire_relative 'helper'\n",
				"lib/helper.rb": "def h; end\n",
			},
			wantPkgs: map[string]bool{
				"pkg:ruby:stripe":  false,
				"pkg:ruby:openssl": true,
			},
			skipPkgs: []string{"pkg:ruby:json", "pkg:ruby:helper"},
		},
		{
			name:  "php-namespace-prefix",
			lang:  "php",
			units: []string{"."},
			files: map[string]string{
				"src/Pay.php": "<?php\nnamespace App;\nuse Stripe\\Checkout\\Session;\nuse Illuminate\\Http\\Request;\nrequire __DIR__ . '/missing.php';\n",
			},
			wantPkgs: map[string]bool{
				`pkg:php:Stripe\Checkout`: false,
				`pkg:php:Illuminate\Http`: false,
			},
		},
		{
			name:  "cpp-angle-headers",
			lang:  "cpp",
			units: []string{"."},
			files: map[string]string{
				"src/main.cpp": "#include <vector>\n#include <unistd.h>\n#include <openssl/ssl.h>\n#include \"missing_local.h\"\nint main() { return 0; }\n",
			},
			wantPkgs: map[string]bool{
				"pkg:cpp:unistd.h":      true,
				"pkg:cpp:openssl/ssl.h": false,
			},
			skipPkgs: []string{"pkg:cpp:vector", "pkg:cpp:missing_local.h"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recs := extract(t, tc.lang, tc.units, tc.files)
			nodes := map[graph.ID]graph.Node{}
			imps := map[graph.ID]bool{}
			for _, rec := range recs {
				if rec.Node != nil {
					nodes[rec.Node.ID] = *rec.Node
				}
				if rec.Edge != nil && rec.Edge.Pred == graph.Imports {
					imps[rec.Edge.Dst] = true
				}
			}
			for id, wantStd := range tc.wantPkgs {
				n, ok := nodes[graph.ID(id)]
				if !ok || n.Kind != "pkg" || n.Attrs["external"] != "true" {
					t.Errorf("missing or invalid pkg node %s: %+v", id, n)
				}
				if (n.Attrs["stdlib"] == "true") != wantStd {
					t.Errorf("pkg %s stdlib=%q; want %v", id, n.Attrs["stdlib"], wantStd)
				}
				if !imps[graph.ID(id)] {
					t.Errorf("missing Imports edge to %s", id)
				}
			}
			for _, id := range tc.skipPkgs {
				if _, bad := nodes[graph.ID(id)]; bad {
					t.Errorf("unexpected external pkg node %s", id)
				}
			}
		})
	}
}
