package ui

import (
	"strings"
	"testing"
)

func TestIndexExampleFitsHowTheEngineRuns(t *testing.T) {
	// In Docker: index next to the code, then copy it into the container.
	got := indexExample("docker", "abc123", "/data/indexes")
	for _, want := range []string{"git checkout 3f9c2e1", " index . --service checkout --out checkout.json", "docker cp checkout.json abc123:/data/indexes/", "OTEL_SERVICE_NAME=checkout", "service.version=3f9c2e1"} {
		if !strings.Contains(got, want) {
			t.Errorf("docker example lacks %q:\n%s", want, got)
		}
	}
	// On this computer: write straight into the index folder, nothing to copy.
	got = indexExample("", "", "/var/idx")
	if !strings.Contains(got, "--out /var/idx/checkout.json") || strings.Contains(got, " cp ") {
		t.Errorf("local example wrong:\n%s", got)
	}
	if got := indexExample("kubernetes", "engine-0", "/data/indexes"); !strings.Contains(got, "kubectl cp checkout.json engine-0:/data/indexes/") {
		t.Errorf("kubernetes example lacks kubectl cp:\n%s", got)
	}
}
