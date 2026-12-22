package database

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	sakuDBTimeout   = 15 * time.Second
	sakuDBMaxBatch  = 100
	sakuDBDefaultBr = "main"
	sakuDBQueryPath = "/v1/databases/%s/branches/%s/query"
)

// SakuDBStore implements EventStore against SakuDB's ADR-006 HTTP JSON API.
type SakuDBStore struct {
	baseURL  string
	database string
	branch   string
	token    string
	client   *http.Client
}

// SakuDBError is returned when SakuDB responds with a non-200 status.
type SakuDBError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *SakuDBError) Error() string {
	if e.Code == "" && e.Message == "" {
		return fmt.Sprintf("sakudb: HTTP %d", e.StatusCode)
	}
	if e.RequestID != "" {
		return fmt.Sprintf("sakudb: HTTP %d %s: %s (request_id %s)", e.StatusCode, e.Code, e.Message, e.RequestID)
	}
	return fmt.Sprintf("sakudb: HTTP %d %s: %s", e.StatusCode, e.Code, e.Message)
}

type sakuStatement struct {
	SQL  string        `json:"sql"`
	Args []interface{} `json:"args,omitempty"`
}

type sakuQueryRequest struct {
	Statements []sakuStatement `json:"statements"`
}

type sakuColumn struct {
	Name     string `json:"name"`
	Decltype string `json:"decltype,omitempty"`
}

type sakuValue struct {
	Type  string `json:"type"`
	Value string `json:"value,omitempty"`
}

type sakuResult struct {
	Columns []sakuColumn  `json:"columns"`
	Rows    [][]sakuValue `json:"rows"`
}

type sakuQueryResponse struct {
	Results []sakuResult `json:"results"`
}

type sakuErrorResponse struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

func NewSakuDBStore(baseURL, database, branch, token string) (*SakuDBStore, error) {
	baseURL = strings.TrimSpace(baseURL)
	database = strings.TrimSpace(database)
	token = strings.TrimSpace(token)
	if baseURL == "" {
		return nil, fmt.Errorf("sakudb: base URL is required")
	}
	if database == "" {
		return nil, fmt.Errorf("sakudb: database is required")
	}
	if token == "" {
		return nil, fmt.Errorf("sakudb: token is required")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = sakuDBDefaultBr
	}
	return &SakuDBStore{
		baseURL:  strings.TrimRight(baseURL, "/"),
		database: database,
		branch:   branch,
		token:    token,
		client:   &http.Client{Timeout: sakuDBTimeout},
	}, nil
}

func (s *SakuDBStore) queryPath() string {
	return s.baseURL + fmt.Sprintf(sakuDBQueryPath, url.PathEscape(s.database), url.PathEscape(s.branch))
}

func (s *SakuDBStore) query(ctx context.Context, statements ...sakuStatement) (*sakuQueryResponse, error) {
	if len(statements) == 0 {
		return nil, fmt.Errorf("sakudb: no statements provided")
	}
	if len(statements) > sakuDBMaxBatch {
		return nil, fmt.Errorf("sakudb: batch of %d statements exceeds limit of %d", len(statements), sakuDBMaxBatch)
	}

	payload, err := json.Marshal(sakuQueryRequest{Statements: statements})
	if err != nil {
		return nil, fmt.Errorf("sakudb: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.queryPath(), bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("sakudb: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sakudb: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		sakuErr := &SakuDBError{StatusCode: resp.StatusCode}
		var decoded sakuErrorResponse
		if json.Unmarshal(body, &decoded) == nil {
			sakuErr.Code = decoded.Error.Code
			sakuErr.Message = decoded.Error.Message
			sakuErr.RequestID = decoded.Error.RequestID
		}
		if sakuErr.Code == "" && sakuErr.Message == "" {
			sakuErr.Message = strings.TrimSpace(string(body))
		}
		return nil, sakuErr
	}

	var decoded sakuQueryResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("sakudb: decode response: %w", err)
	}
	return &decoded, nil
}

func (s *SakuDBStore) InitSchema(ctx context.Context) error {
	migrations, err := defaultMigrations()
	if err != nil {
		return fmt.Errorf("sakudb init schema: %w", err)
	}
	return s.RunMigrations(ctx, migrations)
}

func (s *SakuDBStore) GetEventsByYear(ctx context.Context, year string) ([]Event, error) {
	resp, err := s.query(ctx, sakuStatement{
		SQL:  "SELECT id, title, date, is_national_holiday FROM events WHERE strftime('%Y', date) = ? ORDER BY date ASC",
		Args: []interface{}{year},
	})
	if err != nil {
		return nil, err
	}
	if len(resp.Results) == 0 {
		return []Event{}, nil
	}
	return decodeSakuEvents(resp.Results[0])
}

func (s *SakuDBStore) GetEventsByMonthAndYear(ctx context.Context, year, month string) ([]Event, error) {
	resp, err := s.query(ctx, sakuStatement{
		SQL:  "SELECT id, title, date, is_national_holiday FROM events WHERE strftime('%Y', date) = ? AND strftime('%m', date) = ? ORDER BY date ASC",
		Args: []interface{}{year, month},
	})
	if err != nil {
		return nil, err
	}
	if len(resp.Results) == 0 {
		return []Event{}, nil
	}
	return decodeSakuEvents(resp.Results[0])
}

func (s *SakuDBStore) GetAvailableYears(ctx context.Context) ([]string, error) {
	resp, err := s.query(ctx, sakuStatement{
		SQL: "SELECT DISTINCT strftime('%Y', date) AS year FROM events ORDER BY year DESC",
	})
	if err != nil {
		return nil, err
	}
	years := []string{}
	if len(resp.Results) == 0 {
		return years, nil
	}
	for _, row := range resp.Results[0].Rows {
		if len(row) == 0 || row[0].Type == "null" {
			continue
		}
		years = append(years, row[0].Value)
	}
	return years, nil
}

func (s *SakuDBStore) InsertEvent(ctx context.Context, arg InsertEventParams) error {
	_, err := s.query(ctx, sakuStatement{
		SQL:  "INSERT INTO events (title, date, is_national_holiday) VALUES (?, ?, ?) ON CONFLICT(title, date) DO NOTHING",
		Args: []interface{}{arg.Title, arg.Date, arg.IsNationalHoliday},
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *SakuDBStore) ReplaceYearEvents(ctx context.Context, year string, events []InsertEventParams) error {
	if len(events) > sakuDBMaxBatch-1 {
		return fmt.Errorf("sakudb: cannot replace year with %d events: batch limit is %d including delete", len(events), sakuDBMaxBatch)
	}
	statements := make([]sakuStatement, 0, len(events)+1)
	statements = append(statements, sakuStatement{
		SQL:  "DELETE FROM events WHERE strftime('%Y', date) = ?",
		Args: []interface{}{year},
	})
	for _, ev := range events {
		statements = append(statements, sakuStatement{
			SQL:  "INSERT INTO events (title, date, is_national_holiday) VALUES (?, ?, ?) ON CONFLICT(title, date) DO NOTHING",
			Args: []interface{}{ev.Title, ev.Date, ev.IsNationalHoliday},
		})
	}
	_, err := s.query(ctx, statements...)
	if err != nil {
		return err
	}
	return nil
}

func (s *SakuDBStore) Close() error {
	s.client.CloseIdleConnections()
	return nil
}

func decodeSakuEvents(res sakuResult) ([]Event, error) {
	events := make([]Event, 0, len(res.Rows))
	if len(res.Rows) == 0 {
		return events, nil
	}
	index := make(map[string]int, len(res.Columns))
	for i, col := range res.Columns {
		index[col.Name] = i
	}
	idx := func(name string) int {
		if i, ok := index[name]; ok {
			return i
		}
		return -1
	}
	idIdx := idx("id")
	titleIdx := idx("title")
	dateIdx := idx("date")
	holidayIdx := idx("is_national_holiday")

	for _, row := range res.Rows {
		if idIdx < 0 || titleIdx < 0 || dateIdx < 0 || holidayIdx < 0 ||
			idIdx >= len(row) || titleIdx >= len(row) || dateIdx >= len(row) || holidayIdx >= len(row) {
			return nil, fmt.Errorf("sakudb: unexpected result columns or row width")
		}
		id, err := parseSakuInt(row[idIdx])
		if err != nil {
			return nil, fmt.Errorf("sakudb: parse event id: %w", err)
		}
		events = append(events, Event{
			ID:                id,
			Title:             row[titleIdx].Value,
			Date:              row[dateIdx].Value,
			IsNationalHoliday: parseSakuBool(row[holidayIdx]),
		})
	}
	return events, nil
}

func parseSakuInt(v sakuValue) (int64, error) {
	if v.Type == "null" {
		return 0, fmt.Errorf("null integer value")
	}
	if v.Type == "boolean" {
		if parseSakuBool(v) {
			return 1, nil
		}
		return 0, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v.Value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid integer %q: %w", v.Value, err)
	}
	return n, nil
}

func parseSakuBool(v sakuValue) bool {
	switch strings.ToLower(strings.TrimSpace(v.Value)) {
	case "1", "true", "t":
		return true
	case "0", "false", "f", "":
		return false
	default:
		if n, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
			return n != 0
		}
		return false
	}
}
