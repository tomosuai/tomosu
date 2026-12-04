// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package graph

import (
	"testing"
	"time"

	"github.com/tomosuai/tomosu/engine/internal/otlptest"
	"github.com/tomosuai/tomosu/engine/telemetry"
)

func rowsIn(t *testing.T, st *Store, table string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func total(cs []PurgeCount) int64 {
	var n int64
	for _, c := range cs {
		n += c.Rows
	}
	return n
}

func TestPurgeCountsThenDeletesOneServiceTelemetry(t *testing.T) {
	st, w, _ := setup(t)
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "shop", Env: "prod"}, server("/checkout", time.Millisecond, 500, true)))
	add(t, w, telemetry.Traces, otlptest.Traces(otlptest.Res{Service: "pay", Env: "prod"}, server("/charge", time.Millisecond, 500, true)))
	w.Flush()
	spans, mins := rowsIn(t, st, "spans"), rowsIn(t, st, "op_minutes")
	if spans < 2 || mins < 2 {
		t.Fatalf("setup: %d spans, %d minutes", spans, mins)
	}
	later := time.Now().Add(time.Hour)
	dry, err := st.Purge("shop", later, false)
	if err != nil || total(dry) == 0 {
		t.Fatalf("a dry run counts shop's rows: %+v %v", dry, err)
	}
	if rowsIn(t, st, "spans") != spans || rowsIn(t, st, "op_minutes") != mins {
		t.Fatal("a dry run deletes nothing")
	}
	done, err := st.Purge("shop", later, true)
	if err != nil || total(done) != total(dry) {
		t.Fatalf("deletes what the dry run counted: dry %+v, done %+v, %v", dry, done, err)
	}
	if rowsIn(t, st, "spans") == 0 || rowsIn(t, st, "op_minutes") == 0 {
		t.Fatal("pay's telemetry is kept")
	}
	if rowsIn(t, st, "services") != 2 {
		t.Fatal("services and their links stay: only telemetry is purged")
	}
	if cs, _ := st.Purge("", time.Now().Add(-24*time.Hour), true); total(cs) != 0 {
		t.Fatalf("a cutoff before the data keeps it: %+v", cs)
	}
	if _, err := st.Purge("", time.Time{}, true); err != nil || rowsIn(t, st, "spans") != 0 || rowsIn(t, st, "op_minutes") != 0 {
		t.Fatalf("no service and no cutoff purges all telemetry: %v", err)
	}
}
