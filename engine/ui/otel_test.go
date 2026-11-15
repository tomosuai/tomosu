package ui

import (
	"strings"
	"testing"

	"github.com/tomosuai/tomosu/engine/graph"
)

func TestIndexCommandsMatchTheRunningVersion(t *testing.T) {
	sha := "e17f0d7c18bf0c67335a0ae37565981520952801"
	// A commit: check it out, index it, and copy it into the container.
	got := indexCommands("shop", sha, "docker", "abc123", "/data/indexes")
	for _, want := range []string{"git checkout " + sha, " index . --service shop --out shop.json", "docker cp shop.json abc123:/data/indexes/"} {
		if !strings.Contains(got, want) {
			t.Errorf("docker commands lack %q:\n%s", want, got)
		}
	}
	// A label: index with --version, straight into the folder on this computer.
	got = indexCommands("shop", "demo-1", "", "", "/var/idx")
	if !strings.Contains(got, "--service shop --version demo-1 --out /var/idx/shop.json") || strings.Contains(got, "git checkout") || strings.Contains(got, "docker cp") {
		t.Errorf("label commands wrong:\n%s", got)
	}
	got = indexCommands("shop", sha, "kubernetes", "engine-0", "/data/indexes")
	if !strings.Contains(got, "kubectl cp shop.json engine-0:/data/indexes/") {
		t.Errorf("kubernetes commands lack kubectl cp:\n%s", got)
	}
}

func TestOtelServiceCommandOnlyWhenNotLinked(t *testing.T) {
	linked := newOtelService(graph.ServiceSummary{Name: "shop", Versions: []string{"demo-1"}, Code: graph.CodeStatus{Indexed: true, Match: "version"}}, "", "", "/i")
	if !linked.Linked || linked.Command != "" {
		t.Errorf("a matched service needs no command: %+v", linked)
	}
	stale := newOtelService(graph.ServiceSummary{Name: "shop", Versions: []string{"abcdef1"}, Code: graph.CodeStatus{Indexed: true, Match: "latest"}}, "", "", "/i")
	if stale.Linked || !strings.Contains(stale.Command, "git checkout abcdef1") {
		t.Errorf("a service on an older index needs its commit indexed: %+v", stale)
	}
	none := newOtelService(graph.ServiceSummary{Name: "shop"}, "", "", "/i")
	if none.Linked || none.Command != "" {
		t.Errorf("without service.version there is nothing to index yet: %+v", none)
	}
}
