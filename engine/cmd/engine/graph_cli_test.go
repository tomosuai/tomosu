package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGraphCLI(t *testing.T) {
	dir := t.TempDir()
	ix := filepath.Join(dir, "index.json")
	var out, errw bytes.Buffer
	if err := run([]string{"index", "--repo", "demo/shop", "--out", ix, "../../../demo/shop"}, &out, &errw); err != nil {
		t.Fatalf("index: %v %s", err, errw.String())
	}
	out.Reset()
	if err := run([]string{"graph", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), "function") || !strings.Contains(out.String(), "connections") {
		t.Fatalf("summary: %v %s", err, out.String())
	}
	cy := filepath.Join(dir, "g.cypher")
	out.Reset()
	if err := run([]string{"graph", "--format", "cypher", "--out", cy, ix}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cy); !strings.Contains(string(b), "MERGE (n:Repository {id: 'repo:demo/shop'})") {
		t.Fatalf("cypher: %.200s", b)
	}
	out.Reset()
	if err := run([]string{"graph", "--view", "system", "--format", "json", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), `"type": "area"`) || !strings.Contains(out.String(), "Checkout") {
		t.Fatalf("system view: %v %.300s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"graph", ix}, &out, &errw); err != nil || !strings.Contains(out.String(), "business areas: ") {
		t.Fatalf("summary lists the areas: %v %s", err, out.String())
	}
	if err := run([]string{"graph", "--view", "area", "--area", "nope", ix}, &out, &errw); err == nil {
		t.Fatal("unknown area")
	}
	if err := run([]string{"graph"}, &out, &errw); err == nil {
		t.Fatal("no source is a usage error")
	}
	if err := run([]string{"graph", "--focus", "nope", ix}, &out, &errw); err == nil {
		t.Fatal("unknown focus")
	}
}
