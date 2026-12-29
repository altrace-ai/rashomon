package pylite_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

func TestPyExtImports(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"app/__init__.py": "",
		"app/util.py":     "def helper():\n    return 1\n",
		"app/main.py": `from __future__ import annotations
import os
import json
import subprocess
import sqlite3
import stripe
import boto3
from urllib.parse import urlparse
from urllib.request import urlopen
from sqlalchemy.orm import Session
from . import util

def run():
    return util.helper()
`,
	}
	var list []string
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		list = append(list, rel)
	}
	r := pylite.Resolver{
		Units:   []pylite.Unit{{Path: "app", ModRoot: "."}},
		Modules: map[string]string{"app": "app"},
	}
	recs, err := r.Extract(root, list, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[graph.ID]graph.Node{}
	edges := map[string]graph.Edge{}
	for _, rec := range recs {
		if rec.Node != nil {
			nodes[rec.Node.ID] = *rec.Node
		}
		if rec.Edge != nil {
			edges[rec.Edge.Key()] = *rec.Edge
		}
	}
	want := map[string]bool{
		"pkg:py:subprocess": true,
		"pkg:py:sqlite3":    true,
		"pkg:py:urllib":     true,
		"pkg:py:stripe":     false,
		"pkg:py:boto3":      false,
		"pkg:py:sqlalchemy": false,
	}
	for id, wantStd := range want {
		n, ok := nodes[graph.ID(id)]
		if !ok || n.Kind != "pkg" || n.Attrs["external"] != "true" {
			t.Errorf("missing or bad node %s: %+v", id, n)
		}
		if (n.Attrs["stdlib"] == "true") != wantStd {
			t.Errorf("node %s stdlib=%q; want %v", id, n.Attrs["stdlib"], wantStd)
		}
		ek := (graph.Edge{Src: "file:app/main.py", Pred: graph.Imports, Dst: graph.ID(id)}).Key()
		if _, ok := edges[ek]; !ok {
			t.Errorf("missing Imports edge %s", ek)
		}
	}
	for _, skip := range []string{"pkg:py:__future__", "pkg:py:app", "pkg:py:os", "pkg:py:json"} {
		if _, bad := nodes[graph.ID(skip)]; bad {
			t.Errorf("unexpected external pkg node %s", skip)
		}
	}
}
