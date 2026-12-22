package database

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMigrationGooseUpOnlyAndSplitStatements(t *testing.T) {
	content := `-- header comment
-- +goose Up
-- full-line comment
CREATE TABLE one (
  id INTEGER
);

INSERT INTO one (id) VALUES (1);

-- +goose Down
-- +goose StatementBegin
DROP TABLE one;
-- +goose StatementEnd
`
	migration := ParseMigration("20250513173625_init.sql", []byte(content))
	if migration.Version != "20250513173625_init" {
		t.Fatalf("version = %q, want 20250513173625_init", migration.Version)
	}
	if len(migration.Statements) != 2 {
		t.Fatalf("statements = %#v, want 2", migration.Statements)
	}
	if want := "CREATE TABLE one (\n  id INTEGER\n)"; migration.Statements[0] != want {
		t.Fatalf("statement[0] = %q, want %q", migration.Statements[0], want)
	}
	if want := "INSERT INTO one (id) VALUES (1)"; migration.Statements[1] != want {
		t.Fatalf("statement[1] = %q, want %q", migration.Statements[1], want)
	}
	for _, stmt := range migration.Statements {
		if strings.Contains(stmt, "+goose") || strings.Contains(stmt, "DROP TABLE") || strings.Contains(stmt, "--") {
			t.Fatalf("unexpected content in statement: %q", stmt)
		}
	}
}

func TestSQLiteStoreMigrationsIdempotent(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewSQLiteStore(conn)
	defer store.Close()

	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("first InitSchema: %v", err)
	}
	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("second InitSchema: %v", err)
	}

	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != 1 {
		t.Fatalf("schema_migrations rows = %d, want 1", count)
	}
	var version, appliedAt string
	if err := conn.QueryRowContext(ctx, "SELECT version, applied_at FROM schema_migrations").Scan(&version, &appliedAt); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != "20250513173625_init" {
		t.Fatalf("version = %q, want 20250513173625_init", version)
	}
	if _, err := time.Parse(time.RFC3339, appliedAt); err != nil {
		t.Fatalf("applied_at %q is not RFC3339: %v", appliedAt, err)
	}
	var tableName string
	if err := conn.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'events'").Scan(&tableName); err != nil {
		t.Fatalf("events table missing: %v", err)
	}
}

func TestSakuDBStoreMigrationsAtomicAndIdempotent(t *testing.T) {
	applied := []string{}
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		if len(call.body.Statements) == 0 {
			return http.StatusBadRequest, `{"error":{"code":"bad_request","message":"no statements"}}`
		}
		first := call.body.Statements[0].SQL
		switch {
		case strings.Contains(first, "CREATE TABLE IF NOT EXISTS schema_migrations"):
			return http.StatusOK, `{"results":[]}`
		case first == selectAppliedMigrationsSQL:
			if len(applied) == 0 {
				return http.StatusOK, `{"results":[{"columns":[{"name":"version"}],"rows":[]}]}`
			}
			return http.StatusOK, `{"results":[{"columns":[{"name":"version"}],"rows":[[{"type":"text","value":"` + applied[0] + `"}]]}]}`
		case len(call.body.Statements) > 1 && call.body.Statements[len(call.body.Statements)-1].SQL == insertMigrationSQL:
			args := call.body.Statements[len(call.body.Statements)-1].Args
			if len(args) != 2 {
				return http.StatusBadRequest, `{"error":{"code":"bad_request","message":"bad insert args"}}`
			}
			version, ok := args[0].(string)
			if !ok {
				return http.StatusBadRequest, `{"error":{"code":"bad_request","message":"bad version"}}`
			}
			applied = append(applied, version)
			return http.StatusOK, `{"results":[]}`
		default:
			return http.StatusBadRequest, `{"error":{"code":"bad_request","message":"unexpected statements"}}`
		}
	})
	store := newTestSakuDB(t, srv.URL)
	ctx := context.Background()

	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("first InitSchema: %v", err)
	}
	if err := store.InitSchema(ctx); err != nil {
		t.Fatalf("second InitSchema: %v", err)
	}

	if len(*calls) != 5 {
		t.Fatalf("calls = %d, want 5", len(*calls))
	}
	if len(applied) != 1 || applied[0] != "20250513173625_init" {
		t.Fatalf("applied = %#v, want [20250513173625_init]", applied)
	}

	// Each InitSchema starts by creating schema_migrations and querying applied versions.
	for _, idx := range []int{0, 3} {
		stmts := (*calls)[idx].body.Statements
		if len(stmts) != 1 || !strings.Contains(stmts[0].SQL, "CREATE TABLE IF NOT EXISTS schema_migrations") ||
			!strings.Contains(stmts[0].SQL, "version    TEXT PRIMARY KEY") ||
			!strings.Contains(stmts[0].SQL, "applied_at TEXT NOT NULL") {
			t.Fatalf("call %d tracking table statements = %+v", idx, stmts)
		}
	}

	migrationBatches := 0
	for _, call := range *calls {
		stmts := call.body.Statements
		if len(stmts) > 1 {
			migrationBatches++
			if len(stmts) != 2 {
				t.Fatalf("migration batch = %d statements, want 2", len(stmts))
			}
			if !strings.Contains(stmts[0].SQL, "CREATE TABLE IF NOT EXISTS events") {
				t.Fatalf("migration statement[0] = %q", stmts[0].SQL)
			}
			if stmts[1].SQL != insertMigrationSQL {
				t.Fatalf("migration statement[1] = %q", stmts[1].SQL)
			}
			if len(stmts[1].Args) != 2 || stmts[1].Args[0] != "20250513173625_init" {
				t.Fatalf("insert args = %#v", stmts[1].Args)
			}
			appliedAt, ok := stmts[1].Args[1].(string)
			if !ok {
				t.Fatalf("applied_at arg = %#v", stmts[1].Args[1])
			}
			ts, err := time.Parse(time.RFC3339, appliedAt)
			if err != nil || ts.Location() != time.UTC {
				t.Fatalf("applied_at = %q, want UTC RFC3339", appliedAt)
			}
			for _, stmt := range stmts {
				if strings.Contains(stmt.SQL, ";") {
					t.Fatalf("batch statement contains multiple statements or semicolon: %q", stmt.SQL)
				}
			}
		}
	}
	if migrationBatches != 1 {
		t.Fatalf("migration batches = %d, want 1 (second run must be a no-op)", migrationBatches)
	}
}

func TestSakuDBStoreMigrationsPropagatesBatchError(t *testing.T) {
	srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		if strings.Contains(call.body.Statements[0].SQL, "CREATE TABLE IF NOT EXISTS schema_migrations") {
			return http.StatusOK, `{"results":[]}`
		}
		if call.body.Statements[0].SQL == selectAppliedMigrationsSQL {
			return http.StatusOK, `{"results":[]}`
		}
		return http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"migration failed","request_id":"req-1"}}`
	})
	store := newTestSakuDB(t, srv.URL)
	err := store.InitSchema(context.Background())
	if err == nil {
		t.Fatal("expected migration error")
	}
	if !strings.Contains(err.Error(), "20250513173625_init") {
		t.Fatalf("error = %v, want migration version", err)
	}
}
