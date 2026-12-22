package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const eventsSchemaSQL = `CREATE TABLE IF NOT EXISTS events (
  id                  INTEGER PRIMARY KEY AUTOINCREMENT,
  title               TEXT    NOT NULL,
  date                TEXT    NOT NULL,
  is_national_holiday BOOLEAN NOT NULL DEFAULT FALSE,
  UNIQUE(title, date)
)`

type EventStore interface {
	InitSchema(ctx context.Context) error
	GetEventsByYear(ctx context.Context, year string) ([]Event, error)
	GetEventsByMonthAndYear(ctx context.Context, year, month string) ([]Event, error)
	GetAvailableYears(ctx context.Context) ([]string, error)
	InsertEvent(ctx context.Context, arg InsertEventParams) error
	ReplaceYearEvents(ctx context.Context, year string, events []InsertEventParams) error
	Close() error
}

// OpenStoreFromEnv selects SakuDB when SAKUDB_URL is set, otherwise local
// SQLite at DB_PATH. The returned string names the active backend.
func OpenStoreFromEnv(ctx context.Context) (EventStore, string, error) {
	if baseURL := strings.TrimSpace(os.Getenv("SAKUDB_URL")); baseURL != "" {
		store, err := NewSakuDBStore(
			baseURL,
			os.Getenv("SAKUDB_DATABASE"),
			os.Getenv("SAKUDB_BRANCH"),
			os.Getenv("SAKUDB_TOKEN"),
		)
		if err != nil {
			return nil, "", err
		}
		if err := store.InitSchema(ctx); err != nil {
			_ = store.Close()
			return nil, "", fmt.Errorf("init sakudb schema: %w", err)
		}
		return store, "sakudb", nil
	}

	dbPath := strings.TrimSpace(os.Getenv("DB_PATH"))
	if dbPath == "" {
		dbPath = "./data/dev.db"
	}
	if dir := filepath.Dir(dbPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, "", fmt.Errorf("create database directory: %w", err)
		}
	}
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, "", fmt.Errorf("open sqlite: %w", err)
	}
	store := NewSQLiteStore(conn)
	if err := store.InitSchema(ctx); err != nil {
		_ = conn.Close()
		return nil, "", fmt.Errorf("init sqlite schema: %w", err)
	}
	return store, "sqlite", nil
}
