package database

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"path"
	"sort"
	"strings"
	"time"

	sqlfiles "tanggalan-api/sql"
)

const migrationsTableSQL = `CREATE TABLE IF NOT EXISTS schema_migrations (
  version    TEXT PRIMARY KEY,
  applied_at TEXT NOT NULL
)`

const selectAppliedMigrationsSQL = `SELECT version FROM schema_migrations`

const insertMigrationSQL = `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`

// Migration is a single versioned SQL migration parsed from a goose-format file.
type Migration struct {
	Version    string
	Statements []string
}

// LoadMigrations reads all embedded goose-format migrations sorted by version.
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, "schema")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	migrations := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		content, err := fs.ReadFile(fsys, path.Join("schema", entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		migrations = append(migrations, ParseMigration(entry.Name(), content))
	}
	sortMigrations(migrations)
	return migrations, nil
}

// ParseMigration extracts the goose Up section and splits it into individual
// SQL statements because SakuDB batches require one statement per entry.
func ParseMigration(filename string, content []byte) Migration {
	version := strings.TrimSuffix(path.Base(filename), ".sql")
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")

	var b strings.Builder
	inUp := false
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "--") {
			directive := strings.TrimSpace(strings.TrimPrefix(line, "--"))
			if strings.HasPrefix(directive, "+goose") {
				fields := strings.Fields(directive)
				if len(fields) >= 2 {
					switch fields[1] {
					case "Up":
						inUp = true
					case "Down":
						return Migration{Version: version, Statements: splitSQLStatements(b.String())}
					}
				}
			}
			continue
		}
		if !inUp {
			continue
		}
		b.WriteString(rawLine)
		b.WriteByte('\n')
	}
	return Migration{Version: version, Statements: splitSQLStatements(b.String())}
}

func splitSQLStatements(sqlText string) []string {
	statements := []string{}
	var current strings.Builder
	flush := func() {
		stmt := strings.TrimSpace(current.String())
		if stmt != "" {
			statements = append(statements, stmt)
		}
		current.Reset()
	}
	for _, r := range sqlText {
		if r == ';' {
			flush()
			continue
		}
		current.WriteRune(r)
	}
	flush()
	return statements
}

func sortMigrations(migrations []Migration) {
	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].Version < migrations[j].Version
	})
}

func preparedMigrations(migrations []Migration) []Migration {
	sorted := append([]Migration(nil), migrations...)
	sortMigrations(sorted)
	return sorted
}

func defaultMigrations() ([]Migration, error) {
	migrations, err := LoadMigrations(sqlfiles.SchemaFS)
	if err != nil {
		return nil, fmt.Errorf("load migrations: %w", err)
	}
	return migrations, nil
}

func migrationAppliedAt() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func appliedMigrationError(store string, version string, err error) error {
	return fmt.Errorf("%s apply migration %s: %w", store, version, err)
}

// RunMigrations applies every pending migration atomically and in version order.
func (s *SQLiteStore) RunMigrations(ctx context.Context, migrations []Migration) error {
	if _, err := s.db.ExecContext(ctx, migrationsTableSQL); err != nil {
		return fmt.Errorf("sqlite create schema_migrations: %w", err)
	}

	applied, err := s.sqliteAppliedVersions(ctx)
	if err != nil {
		return err
	}

	for _, migration := range preparedMigrations(migrations) {
		if applied[migration.Version] {
			continue
		}
		if err := s.applySQLiteMigration(ctx, migration); err != nil {
			return appliedMigrationError("sqlite", migration.Version, err)
		}
		log.Printf("applied migration: %s", migration.Version)
		applied[migration.Version] = true
	}
	return nil
}

func (s *SQLiteStore) sqliteAppliedVersions(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, selectAppliedMigrationsSQL)
	if err != nil {
		return nil, fmt.Errorf("sqlite query schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := map[string]bool{}
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("sqlite scan schema_migrations: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlite iterate schema_migrations: %w", err)
	}
	return applied, nil
}

func (s *SQLiteStore) applySQLiteMigration(ctx context.Context, migration Migration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, stmt := range migration.Statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, insertMigrationSQL, migration.Version, migrationAppliedAt()); err != nil {
		return err
	}
	return tx.Commit()
}

// RunMigrations applies every pending migration atomically and in version order.
func (s *SakuDBStore) RunMigrations(ctx context.Context, migrations []Migration) error {
	if _, err := s.query(ctx, sakuStatement{SQL: migrationsTableSQL}); err != nil {
		return fmt.Errorf("sakudb create schema_migrations: %w", err)
	}

	applied, err := s.sakuDBAppliedVersions(ctx)
	if err != nil {
		return err
	}

	for _, migration := range preparedMigrations(migrations) {
		if applied[migration.Version] {
			continue
		}
		if err := s.applySakuDBMigration(ctx, migration); err != nil {
			return appliedMigrationError("sakudb", migration.Version, err)
		}
		log.Printf("applied migration: %s", migration.Version)
		applied[migration.Version] = true
	}
	return nil
}

func (s *SakuDBStore) sakuDBAppliedVersions(ctx context.Context) (map[string]bool, error) {
	resp, err := s.query(ctx, sakuStatement{SQL: selectAppliedMigrationsSQL})
	if err != nil {
		return nil, fmt.Errorf("sakudb query schema_migrations: %w", err)
	}
	applied := map[string]bool{}
	if len(resp.Results) == 0 {
		return applied, nil
	}
	result := resp.Results[0]
	if len(result.Rows) == 0 {
		return applied, nil
	}
	versionIdx := -1
	for i, col := range result.Columns {
		if col.Name == "version" {
			versionIdx = i
			break
		}
	}
	if versionIdx < 0 {
		return nil, fmt.Errorf("sakudb query schema_migrations: response missing version column")
	}
	for _, row := range result.Rows {
		if versionIdx >= len(row) || row[versionIdx].Type == "null" {
			continue
		}
		applied[row[versionIdx].Value] = true
	}
	return applied, nil
}

func (s *SakuDBStore) applySakuDBMigration(ctx context.Context, migration Migration) error {
	statements := make([]sakuStatement, 0, len(migration.Statements)+1)
	for _, stmt := range migration.Statements {
		statements = append(statements, sakuStatement{SQL: stmt})
	}
	statements = append(statements, sakuStatement{
		SQL:  insertMigrationSQL,
		Args: []interface{}{migration.Version, migrationAppliedAt()},
	})
	_, err := s.query(ctx, statements...)
	return err
}
