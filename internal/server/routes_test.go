package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

const testAdminPassword = "test-secret"

func setupTestServer(t *testing.T, password string) (*Server, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	_, err = conn.Exec(`
CREATE TABLE events (
  id                  INTEGER PRIMARY KEY AUTOINCREMENT,
  title               TEXT    NOT NULL,
  date                TEXT    NOT NULL,
  is_national_holiday BOOLEAN NOT NULL DEFAULT FALSE,
  UNIQUE(title, date)
);`)
	if err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return NewServerWithDB(conn, password), conn
}

func seedEvents(t *testing.T, conn *sql.DB) {
	t.Helper()
	_, err := conn.Exec(`
INSERT INTO events (title, date, is_national_holiday) VALUES
  ('Tahun Baru 2025 Masehi', '2025-01-01', 1),
  ('Wafat Yesus Kristus', '2025-04-18', 1),
  ('Cuti Bersama', '2025-04-28', 0),
  ('Hari Natal', '2025-12-25', 1),
  ('Tahun Baru 2026 Masehi', '2026-01-01', 1);`)
	if err != nil {
		t.Fatalf("seed events: %v", err)
	}
}

func doRequest(t *testing.T, h http.Handler, method, target string, body io.Reader, setup func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	if setup != nil {
		setup(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeEvents(t *testing.T, body []byte) []map[string]interface{} {
	t.Helper()
	var events []map[string]interface{}
	if err := json.Unmarshal(body, &events); err != nil {
		t.Fatalf("decode events %q: %v", body, err)
	}
	return events
}

func TestPublicGetEventsFullYearAndMonth(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	seedEvents(t, conn)
	h := s.RegisterRoutes()

	rec := doRequest(t, h, http.MethodGet, "/api?year=2025", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("full year status = %d, body = %s", rec.Code, rec.Body.String())
	}
	events := decodeEvents(t, rec.Body.Bytes())
	if len(events) != 4 {
		t.Fatalf("full year events = %d, want 4: %s", len(events), rec.Body.String())
	}
	if events[0]["date"] != "2025-01-01" || events[3]["date"] != "2025-12-25" {
		t.Fatalf("events not ordered by date ASC: %v", events)
	}

	rec = doRequest(t, h, http.MethodGet, "/api?year=2025&month=4", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("month status = %d, body = %s", rec.Code, rec.Body.String())
	}
	events = decodeEvents(t, rec.Body.Bytes())
	if len(events) != 2 {
		t.Fatalf("april events = %d, want 2: %s", len(events), rec.Body.String())
	}
	for _, ev := range events {
		if !strings.HasPrefix(ev["date"].(string), "2025-04-") {
			t.Fatalf("unexpected event in april query: %v", ev)
		}
	}

	rec = doRequest(t, h, http.MethodGet, "/api?year=2030", nil, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty year = %d %q, want 200 []", rec.Code, rec.Body.String())
	}
}

func TestPublicGetEventsValidation(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	targets := []string{
		"/api",
		"/api?year=abc",
		"/api?year=25",
		"/api?year=20255",
		"/api?year=2025&month=13",
		"/api?year=2025&month=0",
		"/api?year=2025&month=abc",
	}
	for _, target := range targets {
		rec := doRequest(t, h, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", target, rec.Code)
		}
	}
}

func TestPublicAvailableYears(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	rec := doRequest(t, h, http.MethodGet, "/api/years", nil, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty years = %d %q, want 200 []", rec.Code, rec.Body.String())
	}

	seedEvents(t, conn)
	rec = doRequest(t, h, http.MethodGet, "/api/years", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("years status = %d", rec.Code)
	}
	var years []string
	if err := json.Unmarshal(rec.Body.Bytes(), &years); err != nil {
		t.Fatalf("decode years: %v", err)
	}
	want := []string{"2026", "2025"}
	if len(years) != len(want) || years[0] != want[0] || years[1] != want[1] {
		t.Fatalf("years = %v, want %v", years, want)
	}
}

func TestAdminFailClosed(t *testing.T) {
	s, _ := setupTestServer(t, "")
	h := s.RegisterRoutes()

	checks := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/admin/api/me"},
		{http.MethodPost, "/admin/api/login"},
		{http.MethodPost, "/admin/api/parse"},
		{http.MethodPut, "/admin/api/events/2025"},
	}
	for _, c := range checks {
		rec := doRequest(t, h, c.method, c.target, strings.NewReader(`{"password":"x"}`), nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503", c.method, c.target, rec.Code)
		}
	}
}

func TestAdminUnauthenticated(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	rec := doRequest(t, h, http.MethodGet, "/admin/api/me", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without auth status = %d, want 401", rec.Code)
	}
	rec = doRequest(t, h, http.MethodPut, "/admin/api/events/2025", strings.NewReader(`{"events":[]}`), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("put without auth status = %d, want 401", rec.Code)
	}
	rec = doRequest(t, h, http.MethodPost, "/admin/api/parse", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("parse without auth status = %d, want 401", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer wrong")
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer status = %d, want 401", rec.Code)
	}
}

func TestAdminCookieLoginFlow(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	rec := doRequest(t, h, http.MethodPost, "/admin/api/login", strings.NewReader(`{"password":"wrong"}`), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", rec.Code)
	}

	rec = doRequest(t, h, http.MethodPost, "/admin/api/login", strings.NewReader(`{"password":"`+testAdminPassword+`"}`), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var loginResp map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &loginResp); err != nil || !loginResp["authenticated"] {
		t.Fatalf("login body = %s", rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	var session *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("missing session cookie")
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.Value == "" {
		t.Fatalf("unexpected session cookie: %+v", session)
	}

	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.AddCookie(session)
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authenticated":true`) {
		t.Fatalf("me with cookie = %d %s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, "/admin/api/logout", nil, func(r *http.Request) {
		r.AddCookie(session)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.AddCookie(session)
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", rec.Code)
	}
}

func TestAdminHeaderAuth(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	rec := doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer status = %d, want 200", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.SetBasicAuth("anyuser", testAdminPassword)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("basic status = %d, want 200", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.SetBasicAuth("anyuser", "wrong")
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic status = %d, want 401", rec.Code)
	}
}

func multipartParseRequest(t *testing.T, filename, content, year string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("year", year); err != nil {
		t.Fatalf("write year: %v", err)
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create file field: %v", err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &buf, mw.FormDataContentType()
}

func TestAdminParseTextPreviewNoDBWrite(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	text := "1 Januari Tahun Baru 2025 Masehi\n18 April Wafat Yesus Kristus\n"
	buf, contentType := multipartParseRequest(t, "holidays.txt", text, "2025")
	rec := doRequest(t, h, http.MethodPost, "/admin/api/parse", buf, func(r *http.Request) {
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("parse status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Year   int                      `json:"year"`
		Events []map[string]interface{} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode parse response: %v", err)
	}
	if resp.Year != 2025 || len(resp.Events) != 2 {
		t.Fatalf("parse response = %+v", resp)
	}

	var count int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 0 {
		t.Fatalf("parse wrote %d events to DB, want 0", count)
	}
}

func TestAdminParsePDFWhenAvailable(t *testing.T) {
	pdfPath := "../../test.pdf"
	if _, err := os.Stat(pdfPath); err != nil {
		t.Skip("test.pdf not present")
	}
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		t.Fatalf("read test.pdf: %v", err)
	}
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	buf, contentType := multipartParseRequest(t, "test.pdf", string(data), "2025")
	rec := doRequest(t, h, http.MethodPost, "/admin/api/parse", buf, func(r *http.Request) {
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("parse pdf status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Year   int                      `json:"year"`
		Events []map[string]interface{} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode pdf parse response: %v", err)
	}
	if resp.Year != 2025 || len(resp.Events) == 0 {
		t.Fatalf("pdf parse returned no events: year=%d count=%d", resp.Year, len(resp.Events))
	}
}

func TestAdminPublishTransactionalReplace(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	seedEvents(t, conn)
	h := s.RegisterRoutes()

	payload := map[string]interface{}{
		"events": []map[string]interface{}{
			{"date": "2025-01-01", "title": "Tahun Baru 2025", "is_national_holiday": true},
			{"date": "2025-05-01", "title": "Hari Buruh Internasional", "is_national_holiday": true},
		},
	}
	body, _ := json.Marshal(payload)
	rec := doRequest(t, h, http.MethodPut, "/admin/api/events/2025", bytes.NewReader(body), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
		r.Header.Set("Content-Type", "application/json")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("publish status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var publishResp struct {
		Year      int                      `json:"year"`
		Published int                      `json:"published"`
		Events    []map[string]interface{} `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &publishResp); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	if publishResp.Year != 2025 || publishResp.Published != 2 || len(publishResp.Events) != 2 {
		t.Fatalf("publish response = %+v", publishResp)
	}

	rec = doRequest(t, h, http.MethodGet, "/api?year=2025", nil, nil)
	if events := decodeEvents(t, rec.Body.Bytes()); len(events) != 2 {
		t.Fatalf("year 2025 has %d events after publish, want 2", len(events))
	}
	rec = doRequest(t, h, http.MethodGet, "/api?year=2026", nil, nil)
	if events := decodeEvents(t, rec.Body.Bytes()); len(events) != 1 {
		t.Fatalf("year 2026 has %d events after 2025 publish, want 1", len(events))
	}

	// Revision replacement: publishing 2025 again replaces old events without touching 2026.
	payload = map[string]interface{}{
		"events": []map[string]interface{}{
			{"date": "2025-08-17", "title": "Proklamasi Kemerdekaan", "is_national_holiday": true},
		},
	}
	body, _ = json.Marshal(payload)
	rec = doRequest(t, h, http.MethodPut, "/admin/api/events/2025", bytes.NewReader(body), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
		r.Header.Set("Content-Type", "application/json")
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("revision publish status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, "/api?year=2025", nil, nil)
	events := decodeEvents(t, rec.Body.Bytes())
	if len(events) != 1 || events[0]["title"] != "Proklamasi Kemerdekaan" {
		t.Fatalf("2025 after revision = %v", events)
	}
	rec = doRequest(t, h, http.MethodGet, "/api?year=2026", nil, nil)
	if events := decodeEvents(t, rec.Body.Bytes()); len(events) != 1 {
		t.Fatalf("2026 affected by 2025 revision: %d events", len(events))
	}
}

func TestAdminPublishValidation(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	bodies := []string{
		`{"events":[{"date":"2025-01-01","title":"   ","is_national_holiday":true}]}`,
		`{"events":[{"date":"2025-13-01","title":"Bad date","is_national_holiday":true}]}`,
		`{"events":[{"date":"2026-01-01","title":"Wrong year","is_national_holiday":true}]}`,
		`{"events":[{"date":"2025-1-1","title":"Bad format","is_national_holiday":true}]}`,
		`not-json`,
	}
	for _, body := range bodies {
		rec := doRequest(t, h, http.MethodPut, "/admin/api/events/2025", strings.NewReader(body), func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+testAdminPassword)
			r.Header.Set("Content-Type", "application/json")
		})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("PUT body %s status = %d, want 400", body, rec.Code)
		}
	}

	rec := doRequest(t, h, http.MethodPut, "/admin/api/events/abc", strings.NewReader(`{"events":[]}`), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid year path status = %d, want 400", rec.Code)
	}
}

func TestPublicRouterExcludesAdminRoutes(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	seedEvents(t, conn)
	h := s.RegisterPublicRoutes()

	for _, target := range []string{"/", "/assets/depth.css", "/api?year=2025", "/api/years"} {
		rec := doRequest(t, h, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", target, rec.Code)
		}
	}

	checks := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/admin"},
		{http.MethodGet, "/admin/"},
		{http.MethodPost, "/admin/api/login"},
		{http.MethodGet, "/admin/api/me"},
		{http.MethodPost, "/admin/api/parse"},
		{http.MethodPut, "/admin/api/events/2025"},
	}
	for _, c := range checks {
		rec := doRequest(t, h, c.method, c.target, strings.NewReader(`{"password":"x"}`), func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+testAdminPassword)
		})
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s status = %d, want 404", c.method, c.target, rec.Code)
		}
	}
}

func TestOperatorRouterServesAdmin(t *testing.T) {
	s, conn := setupTestServer(t, testAdminPassword)
	seedEvents(t, conn)
	h := s.RegisterOperatorRoutes()

	for _, target := range []string{"/", "/admin"} {
		rec := doRequest(t, h, http.MethodGet, target, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", target, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Tanggalan Admin") {
			t.Errorf("GET %s body does not contain operator dashboard", target)
		}
	}

	rec := doRequest(t, h, http.MethodGet, "/admin/api/me", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without auth status = %d, want 401", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/admin/api/me", nil, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+testAdminPassword)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("me with auth status = %d, want 200", rec.Code)
	}
}

func TestEmbeddedWebPages(t *testing.T) {
	s, _ := setupTestServer(t, testAdminPassword)
	h := s.RegisterRoutes()

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/", "Tanggalan"},
		{"/admin", "Tanggalan Admin"},
		{"/admin/", "Tanggalan Admin"},
	} {
		rec := doRequest(t, h, http.MethodGet, tc.path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", tc.path, ct)
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s body missing %q", tc.path, tc.want)
		}
	}

	rec := doRequest(t, h, http.MethodGet, "/assets/depth.css", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/depth.css status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Errorf("GET /assets/depth.css Content-Type = %q, want text/css", ct)
	}
	if !strings.Contains(rec.Body.String(), "--ground") {
		t.Errorf("GET /assets/depth.css body missing --ground")
	}
}
