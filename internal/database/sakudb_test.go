package database

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type mockCall struct {
	method      string
	path        string
	auth        string
	contentType string
	body        sakuQueryRequest
}

func newMockSakuDB(t *testing.T, respond func(call mockCall) (int, string)) (*httptest.Server, *[]mockCall) {
	t.Helper()
	calls := make([]mockCall, 0, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body sakuQueryRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		call := mockCall{
			method:      r.Method,
			path:        r.URL.Path,
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		}
		calls = append(calls, call)
		status, payload := respond(call)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func newTestSakuDB(t *testing.T, url string) *SakuDBStore {
	t.Helper()
	store, err := NewSakuDBStore(url+"/", "tanggalan", "", "secret-token")
	if err != nil {
		t.Fatalf("NewSakuDBStore: %v", err)
	}
	return store
}

func TestNewSakuDBStoreValidationAndPath(t *testing.T) {
	if _, err := NewSakuDBStore("", "db", "", "token"); err == nil {
		t.Fatal("expected error for empty base URL")
	}
	if _, err := NewSakuDBStore("http://example.com", "", "", "token"); err == nil {
		t.Fatal("expected error for empty database")
	}
	if _, err := NewSakuDBStore("http://example.com", "db", "", ""); err == nil {
		t.Fatal("expected error for empty token")
	}

	store, err := NewSakuDBStore("https://example.com///", "my db/x", "", "token")
	if err != nil {
		t.Fatalf("NewSakuDBStore: %v", err)
	}
	if store.branch != "main" {
		t.Fatalf("branch = %q, want main", store.branch)
	}
	if got, want := store.queryPath(), "https://example.com/v1/databases/my%20db%2Fx/branches/main/query"; got != want {
		t.Fatalf("queryPath = %q, want %q", got, want)
	}
}

func TestSakuDBInitSchema(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[]}`
	})
	store := newTestSakuDB(t, srv.URL)
	if err := store.InitSchema(context.Background()); err != nil {
		t.Fatalf("InitSchema: %v", err)
	}
	if len(*calls) != 3 {
		t.Fatalf("calls = %d, want 3 (create tracking, select applied, apply migration)", len(*calls))
	}
	call := (*calls)[0]
	if call.method != http.MethodPost {
		t.Fatalf("method = %q, want POST", call.method)
	}
	if call.path != "/v1/databases/tanggalan/branches/main/query" {
		t.Fatalf("path = %q", call.path)
	}
	if call.auth != "Bearer secret-token" {
		t.Fatalf("Authorization = %q", call.auth)
	}
	if call.contentType != "application/json" {
		t.Fatalf("Content-Type = %q", call.contentType)
	}
	if len(call.body.Statements) != 1 || !strings.Contains(call.body.Statements[0].SQL, "CREATE TABLE IF NOT EXISTS schema_migrations") {
		t.Fatalf("tracking table creation = %+v", call.body.Statements)
	}
	if len((*calls)[1].body.Statements) != 1 || (*calls)[1].body.Statements[0].SQL != selectAppliedMigrationsSQL {
		t.Fatalf("applied versions query = %+v", (*calls)[1].body.Statements)
	}
	apply := (*calls)[2].body.Statements
	if len(apply) != 2 {
		t.Fatalf("statements = %d, want 2", len(apply))
	}
	sql := apply[0].SQL
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS events", "id                  INTEGER PRIMARY KEY AUTOINCREMENT", "UNIQUE(title, date)"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("schema SQL missing %q: %s", want, sql)
		}
	}
	if apply[1].SQL != insertMigrationSQL {
		t.Fatalf("insert migration SQL = %q", apply[1].SQL)
	}
	if len(apply[1].Args) != 2 || apply[1].Args[0] != "20250513173625_init" {
		t.Fatalf("insert migration args = %#v", apply[1].Args)
	}
}

func TestSakuDBGetEventsByYear(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		if len(call.body.Statements) != 1 || len(call.body.Statements[0].Args) != 1 || call.body.Statements[0].Args[0] != "2025" {
			t.Errorf("unexpected query: %+v", call.body)
		}
		if !strings.Contains(call.body.Statements[0].SQL, "WHERE strftime('%Y', date) = ?") {
			t.Errorf("unexpected SQL: %s", call.body.Statements[0].SQL)
		}
		return http.StatusOK, `{"results":[{"columns":[{"name":"id","decltype":"INTEGER"},{"name":"title","decltype":"TEXT"},{"name":"date","decltype":"TEXT"},{"name":"is_national_holiday","decltype":"BOOLEAN"}],"rows":[[{"type":"integer","value":"1"},{"type":"text","value":"Tahun Baru 2025 Masehi"},{"type":"text","value":"2025-01-01"},{"type":"integer","value":"1"}],[{"type":"integer","value":"2"},{"type":"text","value":"Cuti Bersama"},{"type":"text","value":"2025-04-28"},{"type":"integer","value":"0"}]]}]}`
	})
	store := newTestSakuDB(t, srv.URL)
	events, err := store.GetEventsByYear(context.Background(), "2025")
	if err != nil {
		t.Fatalf("GetEventsByYear: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].ID != 1 || events[0].Title != "Tahun Baru 2025 Masehi" || events[0].Date != "2025-01-01" || !events[0].IsNationalHoliday {
		t.Fatalf("unexpected first event: %+v", events[0])
	}
	if events[1].ID != 2 || events[1].Title != "Cuti Bersama" || events[1].Date != "2025-04-28" || events[1].IsNationalHoliday {
		t.Fatalf("unexpected second event: %+v", events[1])
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
}

func TestSakuDBGetEventsEmptyResultIsNonNil(t *testing.T) {
	srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[{"columns":[{"name":"id"},{"name":"title"},{"name":"date"},{"name":"is_national_holiday"}],"rows":[]}]}`
	})
	store := newTestSakuDB(t, srv.URL)
	events, err := store.GetEventsByYear(context.Background(), "2030")
	if err != nil {
		t.Fatalf("GetEventsByYear: %v", err)
	}
	if events == nil || len(events) != 0 {
		t.Fatalf("events = %#v, want non-nil empty slice", events)
	}
}

func TestSakuDBGetEventsByMonthAndYear(t *testing.T) {
	srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		if len(call.body.Statements) != 1 {
			t.Errorf("statements = %d, want 1", len(call.body.Statements))
			return http.StatusBadRequest, `{"error":{"code":"bad_request","message":"bad"}}`
		}
		stmt := call.body.Statements[0]
		if len(stmt.Args) != 2 || stmt.Args[0] != "2025" || stmt.Args[1] != "04" {
			t.Errorf("args = %#v, want [2025 04]", stmt.Args)
		}
		if !strings.Contains(stmt.SQL, "strftime('%m', date) = ?") {
			t.Errorf("SQL missing month filter: %s", stmt.SQL)
		}
		return http.StatusOK, `{"results":[{"columns":[{"name":"id"},{"name":"title"},{"name":"date"},{"name":"is_national_holiday"}],"rows":[[{"type":"integer","value":"7"},{"type":"text","value":"Wafat Yesus Kristus"},{"type":"text","value":"2025-04-18"},{"type":"integer","value":"1"}]]}]}`
	})
	store := newTestSakuDB(t, srv.URL)
	events, err := store.GetEventsByMonthAndYear(context.Background(), "2025", "04")
	if err != nil {
		t.Fatalf("GetEventsByMonthAndYear: %v", err)
	}
	if len(events) != 1 || events[0].ID != 7 || events[0].Date != "2025-04-18" || !events[0].IsNationalHoliday {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestSakuDBGetAvailableYears(t *testing.T) {
	srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		if !strings.Contains(call.body.Statements[0].SQL, "strftime('%Y', date) AS year") {
			t.Errorf("unexpected SQL: %s", call.body.Statements[0].SQL)
		}
		return http.StatusOK, `{"results":[{"columns":[{"name":"year"}],"rows":[[{"type":"text","value":"2026"}],[{"type":"text","value":"2025"}]]}]}`
	})
	store := newTestSakuDB(t, srv.URL)
	years, err := store.GetAvailableYears(context.Background())
	if err != nil {
		t.Fatalf("GetAvailableYears: %v", err)
	}
	if len(years) != 2 || years[0] != "2026" || years[1] != "2025" {
		t.Fatalf("years = %#v, want [2026 2025]", years)
	}

	emptySrv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[{"columns":[{"name":"year"}],"rows":[]}]}`
	})
	emptyStore := newTestSakuDB(t, emptySrv.URL)
	emptyYears, err := emptyStore.GetAvailableYears(context.Background())
	if err != nil {
		t.Fatalf("GetAvailableYears empty: %v", err)
	}
	if emptyYears == nil || len(emptyYears) != 0 {
		t.Fatalf("emptyYears = %#v, want non-nil empty slice", emptyYears)
	}
}

func TestSakuDBInsertEvent(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[]}`
	})
	store := newTestSakuDB(t, srv.URL)
	err := store.InsertEvent(context.Background(), InsertEventParams{
		Title:             "Hari Natal",
		Date:              "2025-12-25",
		IsNationalHoliday: true,
	})
	if err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
	stmt := (*calls)[0].body.Statements[0]
	if !strings.Contains(stmt.SQL, "INSERT INTO events (title, date, is_national_holiday)") || !strings.Contains(stmt.SQL, "ON CONFLICT(title, date) DO NOTHING") {
		t.Fatalf("unexpected SQL: %s", stmt.SQL)
	}
	if len(stmt.Args) != 3 || stmt.Args[0] != "Hari Natal" || stmt.Args[1] != "2025-12-25" || stmt.Args[2] != true {
		t.Fatalf("args = %#v", stmt.Args)
	}
}

func TestSakuDBReplaceYearEventsAtomicBatch(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[]}`
	})
	store := newTestSakuDB(t, srv.URL)
	events := []InsertEventParams{
		{Title: "Tahun Baru", Date: "2025-01-01", IsNationalHoliday: true},
		{Title: "Cuti Bersama", Date: "2025-04-28", IsNationalHoliday: false},
	}
	if err := store.ReplaceYearEvents(context.Background(), "2025", events); err != nil {
		t.Fatalf("ReplaceYearEvents: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("requests = %d, want 1 atomic batch", len(*calls))
	}
	stmts := (*calls)[0].body.Statements
	if len(stmts) != 3 {
		t.Fatalf("statements = %d, want 3", len(stmts))
	}
	if stmts[0].SQL != "DELETE FROM events WHERE strftime('%Y', date) = ?" {
		t.Fatalf("delete SQL = %q", stmts[0].SQL)
	}
	if len(stmts[0].Args) != 1 || stmts[0].Args[0] != "2025" {
		t.Fatalf("delete args = %#v", stmts[0].Args)
	}
	for i, ev := range events {
		stmt := stmts[i+1]
		if !strings.Contains(stmt.SQL, "ON CONFLICT(title, date) DO NOTHING") {
			t.Fatalf("insert %d SQL = %q", i, stmt.SQL)
		}
		if len(stmt.Args) != 3 || stmt.Args[0] != ev.Title || stmt.Args[1] != ev.Date || stmt.Args[2] != ev.IsNationalHoliday {
			t.Fatalf("insert %d args = %#v", i, stmt.Args)
		}
	}
}

func TestSakuDBReplaceYearEventsBatchLimit(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[]}`
	})
	store := newTestSakuDB(t, srv.URL)

	tooMany := make([]InsertEventParams, 100)
	for i := range tooMany {
		tooMany[i] = InsertEventParams{Title: "Event", Date: "2025-01-01"}
	}
	if err := store.ReplaceYearEvents(context.Background(), "2025", tooMany); err == nil {
		t.Fatal("expected error for >99 events")
	}
	if len(*calls) != 0 {
		t.Fatalf("expected no HTTP request for oversized batch, got %d", len(*calls))
	}

	maxAllowed := tooMany[:99]
	if err := store.ReplaceYearEvents(context.Background(), "2025", maxAllowed); err != nil {
		t.Fatalf("ReplaceYearEvents with 99 events: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("requests = %d, want 1", len(*calls))
	}
	if got := len((*calls)[0].body.Statements); got != 100 {
		t.Fatalf("statements = %d, want 100", got)
	}
}

func TestSakuDBReplaceYearEventsPropagatesError(t *testing.T) {
	srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusInternalServerError, `{"error":{"code":"internal_error","message":"disk full","request_id":"req-500"}}`
	})
	store := newTestSakuDB(t, srv.URL)
	err := store.ReplaceYearEvents(context.Background(), "2025", []InsertEventParams{
		{Title: "Tahun Baru", Date: "2025-01-01"},
	})
	if err == nil {
		t.Fatal("expected error from failed batch")
	}
	var sakuErr *SakuDBError
	if !errors.As(err, &sakuErr) || sakuErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("error = %v, want SakuDBError with status 500", err)
	}
}

func TestSakuDBErrorDecoding(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantCode   string
		wantMsg    string
		wantReqID  string
		statusText string
	}{
		{
			name:       "401 unauthorized",
			status:     http.StatusUnauthorized,
			body:       `{"error":{"code":"unauthorized","message":"invalid token","request_id":"req-401"}}`,
			wantCode:   "unauthorized",
			wantMsg:    "invalid token",
			wantReqID:  "req-401",
			statusText: "HTTP 401",
		},
		{
			name:       "400 sql_error",
			status:     http.StatusBadRequest,
			body:       `{"error":{"code":"sql_error","message":"no such table: events","request_id":"req-400"}}`,
			wantCode:   "sql_error",
			wantMsg:    "no such table: events",
			wantReqID:  "req-400",
			statusText: "HTTP 400",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newMockSakuDB(t, func(call mockCall) (int, string) {
				return tc.status, tc.body
			})
			store := newTestSakuDB(t, srv.URL)
			_, err := store.GetEventsByYear(context.Background(), "2025")
			if err == nil {
				t.Fatal("expected error")
			}
			var sakuErr *SakuDBError
			if !errors.As(err, &sakuErr) {
				t.Fatalf("error = %T %v, want *SakuDBError", err, err)
			}
			if sakuErr.StatusCode != tc.status || sakuErr.Code != tc.wantCode || sakuErr.Message != tc.wantMsg || sakuErr.RequestID != tc.wantReqID {
				t.Fatalf("error = %+v", sakuErr)
			}
			msg := sakuErr.Error()
			for _, want := range []string{tc.statusText, tc.wantCode, tc.wantMsg, tc.wantReqID} {
				if !strings.Contains(msg, want) {
					t.Fatalf("error string %q missing %q", msg, want)
				}
			}
		})
	}
}

func TestOpenStoreFromEnvSelectsSakuDB(t *testing.T) {
	srv, calls := newMockSakuDB(t, func(call mockCall) (int, string) {
		return http.StatusOK, `{"results":[]}`
	})
	t.Setenv("SAKUDB_URL", srv.URL)
	t.Setenv("SAKUDB_DATABASE", "tanggalan")
	t.Setenv("SAKUDB_BRANCH", "preview")
	t.Setenv("SAKUDB_TOKEN", "secret-token")

	store, backend, err := OpenStoreFromEnv(context.Background())
	if err != nil {
		t.Fatalf("OpenStoreFromEnv: %v", err)
	}
	defer store.Close()
	if backend != "sakudb" {
		t.Fatalf("backend = %q, want sakudb", backend)
	}
	if len(*calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(*calls))
	}
	for _, call := range *calls {
		if call.path != "/v1/databases/tanggalan/branches/preview/query" {
			t.Fatalf("unexpected init call: %+v", call)
		}
	}
}

func TestOpenStoreFromEnvRequiresSakuDBToken(t *testing.T) {
	t.Setenv("SAKUDB_URL", "https://sakudb.example.com")
	t.Setenv("SAKUDB_DATABASE", "tanggalan")
	t.Setenv("SAKUDB_BRANCH", "main")
	t.Setenv("SAKUDB_TOKEN", "")
	if _, _, err := OpenStoreFromEnv(context.Background()); err == nil {
		t.Fatal("expected error for missing SAKUDB_TOKEN")
	}
}

func TestOpenStoreFromEnvFallsBackToSQLite(t *testing.T) {
	t.Setenv("SAKUDB_URL", "")
	dbPath := filepath.Join(t.TempDir(), "nested", "test.db")
	t.Setenv("DB_PATH", dbPath)

	store, backend, err := OpenStoreFromEnv(context.Background())
	if err != nil {
		t.Fatalf("OpenStoreFromEnv: %v", err)
	}
	defer store.Close()
	if backend != "sqlite" {
		t.Fatalf("backend = %q, want sqlite", backend)
	}
	if err := store.InsertEvent(context.Background(), InsertEventParams{
		Title:             "Tahun Baru 2025 Masehi",
		Date:              "2025-01-01",
		IsNationalHoliday: true,
	}); err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
	events, err := store.GetEventsByYear(context.Background(), "2025")
	if err != nil {
		t.Fatalf("GetEventsByYear: %v", err)
	}
	if len(events) != 1 || events[0].Title != "Tahun Baru 2025 Masehi" || !events[0].IsNationalHoliday {
		t.Fatalf("events = %+v", events)
	}
	years, err := store.GetAvailableYears(context.Background())
	if err != nil {
		t.Fatalf("GetAvailableYears: %v", err)
	}
	if len(years) != 1 || years[0] != "2025" {
		t.Fatalf("years = %#v", years)
	}
}
