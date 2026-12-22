package database

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// SQLiteStore wraps sqlc-generated queries over a local SQLite connection.
type SQLiteStore struct {
	db *sql.DB
	q  *Queries
}

func NewSQLiteStore(dbConn *sql.DB) *SQLiteStore {
	return &SQLiteStore{
		db: dbConn,
		q:  New(dbConn),
	}
}

func (s *SQLiteStore) InitSchema(ctx context.Context) error {
	migrations, err := defaultMigrations()
	if err != nil {
		return fmt.Errorf("sqlite init schema: %w", err)
	}
	return s.RunMigrations(ctx, migrations)
}

func (s *SQLiteStore) GetEventsByYear(ctx context.Context, year string) ([]Event, error) {
	events, err := s.q.GetEventsByYear(ctx, year)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []Event{}
	}
	return events, nil
}

func (s *SQLiteStore) GetEventsByMonthAndYear(ctx context.Context, year, month string) ([]Event, error) {
	events, err := s.q.GetEventsByMonthAndYear(ctx, GetEventsByMonthAndYearParams{
		Year:  year,
		Month: month,
	})
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []Event{}
	}
	return events, nil
}

func (s *SQLiteStore) GetAvailableYears(ctx context.Context) ([]string, error) {
	rows, err := s.q.GetAvailableYears(ctx)
	if err != nil {
		return nil, err
	}
	years := make([]string, 0, len(rows))
	for _, row := range rows {
		switch v := row.(type) {
		case string:
			years = append(years, v)
		case []byte:
			years = append(years, string(v))
		case nil:
			continue
		default:
			years = append(years, fmt.Sprint(v))
		}
	}
	return years, nil
}

func (s *SQLiteStore) InsertEvent(ctx context.Context, arg InsertEventParams) error {
	return s.q.InsertEvent(ctx, arg)
}

func (s *SQLiteStore) ReplaceYearEvents(ctx context.Context, year string, events []InsertEventParams) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	q := s.q.WithTx(tx)
	if err := q.DeleteEventsByYear(ctx, year); err != nil {
		return err
	}
	for _, ev := range events {
		if err := q.InsertEvent(ctx, ev); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}
