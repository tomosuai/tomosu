package book_test

import (
	"context"
	"testing"

	. "github.com/tomosuai/tomosu/engine/book"
	"github.com/tomosuai/tomosu/engine/finding"
	"github.com/tomosuai/tomosu/engine/graph"
	"github.com/tomosuai/tomosu/engine/internal/booktest"
)

func Setup(t *testing.T, withSource bool) (*Book, *graph.Store) {
	b, st, _ := booktest.Setup(t, "../..", withSource)
	return b, st
}

func find(items []Item, check, symbol string) *Item {
	for i := range items {
		if items[i].CheckID == check && items[i].Location.Symbol == symbol {
			return &items[i]
		}
	}
	return nil
}

func TestCodeAndProductionAreJoined(t *testing.T) {
	b, _ := Setup(t, true)
	items, err := b.List(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"01.retry-backoff", "22.retry-repeats-one-time-action"} {
		it := find(items, id, "checkout")
		if it == nil || it.Origin != finding.OriginBoth || !it.Fix.DropIn() {
			t.Fatalf("%s in checkout should be Pre-merge + Runtime with a drop-in fix: %+v", id, it)
		}
	}
	if find(items, "R11.retry-amplification", "checkout") != nil {
		t.Fatal("the absorbed runtime finding must not be listed separately")
	}
	if it := find(items, "01.external-call-timeouts", "quote"); it == nil || it.Origin != finding.OriginPreMerge {
		t.Fatalf("an unpaired code finding stays Pre-merge review: %+v", it)
	}
	if items[0].Origin != finding.OriginBoth {
		t.Fatal("seen-in-production findings rank first")
	}
	c, _ := b.Count(context.Background())
	if c.Seen < 2 || c.Open != len(items) {
		t.Fatalf("counts %+v for %d items", c, len(items))
	}
}

func TestWithoutSourceFindingsKeepGuidance(t *testing.T) {
	b, _ := Setup(t, false)
	items, _ := b.List(context.Background(), Filter{})
	it := find(items, "01.retry-backoff", "checkout")
	if it == nil || it.Fix.DropIn() || it.Fix.NoDropIn == "" || it.Fix.Guidance == "" {
		t.Fatalf("no source: guidance and a reason, no patch: %+v", it.Fix)
	}
}

func TestRejectHidesAndAcceptMarks(t *testing.T) {
	b, _ := Setup(t, true)
	ctx := context.Background()
	items, _ := b.List(ctx, Filter{})
	rej, acc := find(items, "24.expiry-stampede", "top_products"), find(items, "01.retry-backoff", "checkout")
	if _, err := b.React(ctx, rej.ID, graph.ReactionRejected, "made-up", "", "test"); err == nil {
		t.Fatal("unknown reasons must be refused")
	}
	if _, err := b.React(ctx, rej.ID, graph.ReactionRejected, "handled-elsewhere", "we lock in the caller", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.React(ctx, acc.ID, graph.ReactionAccepted, "", "", "test"); err != nil {
		t.Fatal(err)
	}
	open, _ := b.List(ctx, Filter{})
	if find(open, "24.expiry-stampede", "top_products") != nil {
		t.Fatal("a rejected finding must leave the open list")
	}
	if it := find(open, "01.retry-backoff", "checkout"); it == nil || it.Reaction == nil || it.Reaction.Reaction != graph.ReactionAccepted {
		t.Fatalf("an accepted finding stays listed, marked accepted: %+v", it)
	}
	rejected, _ := b.List(ctx, Filter{View: "rejected"})
	if len(rejected) != 1 || rejected[0].Reaction.Reason != "handled-elsewhere" {
		t.Fatalf("rejected view: %+v", rejected)
	}
	if _, err := b.React(ctx, "f-nope", graph.ReactionAccepted, "", "", "test"); err == nil {
		t.Fatal("reacting to an unknown finding must fail")
	}
}
