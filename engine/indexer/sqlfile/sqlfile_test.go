// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package sqlfile

import (
	"testing"

	"github.com/tomosuai/tomosu/engine/indexer"
)

const migration = `-- add orders index and a required column
SET lock_timeout = '5s';
BEGIN;
CREATE INDEX idx_orders_user ON public.orders (user_id);
CREATE UNIQUE INDEX CONCURRENTLY idx_users_email ON users (email);
ALTER TABLE orders ADD COLUMN status text NOT NULL DEFAULT 'new';
ALTER TABLE orders ADD COLUMN id2 uuid DEFAULT gen_random_uuid();
ALTER TABLE orders ADD CONSTRAINT fk_user FOREIGN KEY (user_id) REFERENCES users (id) NOT VALID;
ALTER TABLE orders ADD PRIMARY KEY (id);
ALTER TABLE orders ALTER COLUMN total TYPE numeric(12,2);
UPDATE orders SET status = 'done';
COMMIT;
CREATE FUNCTION touch() RETURNS trigger AS $$
BEGIN
  NEW.updated_at = now(); -- semicolons inside a body are not statement ends
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
INSERT INTO audit (note) VALUES ('it''s; fine');
`

func site(t *testing.T, f indexer.File, kind string, n int) map[string]any {
	t.Helper()
	seen := 0
	for _, s := range f.Sites {
		if s.Facts["statement_kind"] == kind {
			if seen == n {
				return s.Facts
			}
			seen++
		}
	}
	t.Fatalf("no %s statement #%d", kind, n)
	return nil
}

func TestIndexMigration(t *testing.T) {
	f, err := (&Indexer{}).Index("db/migrations/V3__orders.sql", []byte(migration))
	if err != nil {
		t.Fatal(err)
	}
	if f.ParseErrors != 0 || len(f.Sites) != 13 {
		t.Fatalf("parse errors %d, %d statements:\n%+v", f.ParseErrors, len(f.Sites), f.Sites)
	}
	if f.Facts["is_migration"] != true || f.Facts["sets_lock_timeout"] != true || f.Facts["sets_statement_timeout"] != false {
		t.Errorf("file facts: %+v", f.Facts)
	}
	ci := site(t, f, "create_index", 0)
	if ci["concurrently"] != false || ci["table"] != "public.orders" || ci["in_transaction"] != true {
		t.Errorf("create index: %+v", ci)
	}
	if u := site(t, f, "create_index", 1); u["concurrently"] != true || u["unique"] != true {
		t.Errorf("unique concurrent index: %+v", u)
	}
	col := site(t, f, "alter_table", 0)
	if col["not_null"] != true || col["has_default"] != true || col["volatile_default"] != false {
		t.Errorf("add column: %+v", col)
	}
	if v := site(t, f, "alter_table", 1); v["volatile_default"] != true {
		t.Errorf("volatile default: %+v", v)
	}
	fk := site(t, f, "alter_table", 2)
	if fk["not_valid"] != true || fk["constraint_type"] != "foreign_key" {
		t.Errorf("foreign key: %+v", fk)
	}
	pk := site(t, f, "alter_table", 3)
	if acts, _ := pk["actions"].([]string); len(acts) != 1 || acts[0] != "add_constraint" {
		t.Errorf("primary key must not count as a new column: %+v", pk)
	}
	if ty := site(t, f, "alter_table", 4); ty["actions"].([]string)[0] != "change_type" {
		t.Errorf("type change: %+v", ty)
	}
	if up := site(t, f, "update", 0); up["has_where"] != false || up["in_transaction"] != true {
		t.Errorf("update: %+v", up)
	}
	ins := site(t, f, "insert", 0)
	if ins["in_transaction"] != false || ins["text"] != "INSERT INTO audit (note) VALUES ('it''s; fine')" {
		t.Errorf("insert after commit / quoted semicolon: %+v", ins)
	}
	// The function body stays one statement.
	for _, s := range f.Sites {
		if s.Facts["verb"] == "CREATE" && s.Facts["statement_kind"] == nil && s.Line != 13 {
			t.Errorf("function body split or misplaced: line %d %v", s.Line, s.Facts["text"])
		}
	}
}

func TestUnterminatedIsAParseError(t *testing.T) {
	f, _ := (&Indexer{}).Index("x.sql", []byte("SELECT 'oops;\n"))
	if f.ParseErrors == 0 {
		t.Error("an unterminated string must count as a parse error")
	}
}

func TestMigrationPaths(t *testing.T) {
	yes := []string{"db/migrations/0001_init.sql", "app/db/migrate/20240101_add.rb", "alembic/versions/abc_add.py", "sql/V2__orders.sql", "sql/0003_orders.up.sql", "orders/migrations/0004_auto.py"}
	no := []string{"queries/report.sql", "app/migrator.py", "seed.sql"}
	for _, p := range yes {
		if !indexer.IsMigrationPath(p) {
			t.Errorf("%s should be a migration", p)
		}
	}
	for _, p := range no {
		if indexer.IsMigrationPath(p) {
			t.Errorf("%s should not be a migration", p)
		}
	}
}

func TestTableCreatedInFile(t *testing.T) {
	src := `ALTER TABLE "Account" ADD COLUMN note text;
CREATE TABLE "public"."User" (id int);
CREATE UNIQUE INDEX "User_email_key" ON "User"("email");
ALTER TABLE "User" ADD CONSTRAINT "User_fk" FOREIGN KEY ("a") REFERENCES "Account"("id");
ALTER TABLE "Account" ADD CONSTRAINT "Account_fk" FOREIGN KEY ("u") REFERENCES "User"("id");
CREATE INDEX "Account_u_idx" ON public."Account"("u");
`
	f, err := (&Indexer{}).Index("migrations/1/migration.sql", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind    string
		n       int
		created bool
		ordinal int64
	}{
		{"alter_table", 0, false, 1}, // Account existed before the file
		{"create_table", 0, false, 1},
		{"create_index", 0, true, 0}, // User was created above, in any quoting
		{"alter_table", 1, true, 0},
		{"alter_table", 2, false, 2},
		{"create_index", 1, false, 1},
	} {
		s := site(t, f, c.kind, c.n)
		if s["table_created_in_file"] != c.created || s["kind_ordinal"] != c.ordinal {
			t.Errorf("%s #%d: table_created_in_file=%v kind_ordinal=%v, want %v %d",
				c.kind, c.n, s["table_created_in_file"], s["kind_ordinal"], c.created, c.ordinal)
		}
	}
}

func TestDialect(t *testing.T) {
	cases := []struct{ path, src, want string }{
		{"internal/database/migrations/mysql/0009_index.up.sql", "CREATE INDEX i ON b (c);", "mysql"},
		{"migrations/postgres/0002.up.sql", "CREATE INDEX i ON b (c);", "postgres"},
		{"db/sqlite/0001.sql", "CREATE TABLE t (id INTEGER);", "sqlite"},
		{"prisma/migrations/x/migration.sql", `CREATE TABLE "A" ("id" SERIAL NOT NULL);`, "postgres"},
		{"migrations/0003.sql", "CREATE TABLE t (id INT AUTO_INCREMENT) ENGINE=InnoDB;", "mysql"},
		{"migrations/0004.sql", "ALTER TABLE t ADD COLUMN c text;", ""},
		{"migrations/0005_pgbouncer.sql", "SELECT 1;", ""},
	}
	for _, c := range cases {
		if got := dialect(c.path, []byte(c.src)); got != c.want {
			t.Errorf("dialect(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}
