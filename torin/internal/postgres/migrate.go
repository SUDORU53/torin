package postgres

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"regexp"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// migrationFile is one parsed <version>_<name>.<dir>.sql entry.
type migrationFile struct {
	Version int64
	Name    string
	Path    string
}

var migNameRe = regexp.MustCompile(`^(\d+)_([a-z0-9_]+)\.(up|down)\.sql$`)

// ParseMigrationName extracts version and name from a migration filename.
func ParseMigrationName(name string) (version int64, migName string, ok bool) {
	m := migNameRe.FindStringSubmatch(path.Base(name))
	if m == nil {
		return 0, "", false
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || v <= 0 {
		return 0, "", false
	}
	return v, m[2], true
}

// collectMigrations lists ordered up-migrations from fsys and verifies each
// has a matching down file (discipline: no forward-only surprises).
func collectMigrations(fsys fs.FS) ([]migrationFile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}

	ups := make(map[int64]migrationFile, len(entries))
	downs := make(map[int64]bool)

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		v, name, ok := ParseMigrationName(e.Name())
		if !ok {
			continue // unrelated files are ignored
		}
		switch {
		case hasSuffixFold(e.Name(), ".up.sql"):
			if _, dup := ups[v]; dup {
				return nil, fmt.Errorf("duplicate migration version %d", v)
			}
			ups[v] = migrationFile{Version: v, Name: name, Path: e.Name()}
		case hasSuffixFold(e.Name(), ".down.sql"):
			downs[v] = true
		}
	}

	versions := make([]int64, 0, len(ups))
	for v := range ups {
		if !downs[v] {
			return nil, fmt.Errorf("migration %d (%s) is missing its .down.sql pair",
				v, ups[v].Name)
		}
		versions = append(versions, v)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })

	out := make([]migrationFile, len(versions))
	for i, v := range versions {
		out[i] = ups[v]
	}
	return out, nil
}

func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && equalFold(s[len(s)-len(suffix):], suffix)
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// schemaMigrations tracks applied versions. Dirty states are impossible by
// construction because every migration runs inside a single transaction.
const createTrackingTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    BIGINT PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// Migrate brings the database to the latest embedded schema. Each migration
// applies atomically in its own transaction; already-applied versions are
// skipped, so the call is idempotent and safe to run on every startup.
// DB is the minimal pool surface the migrator needs.
type DB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Begin(context.Context) (pgx.Tx, error)
}

func Migrate(ctx context.Context, db DB, fsys fs.FS, log *slog.Logger) error {

	migs, err := collectMigrations(fsys)
	if err != nil {
		return err
	}

	if _, err := db.Exec(ctx, createTrackingTable); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := currentVersion(ctx, db)
	if err != nil {
		return err
	}

	for _, m := range migs {
		if m.Version <= applied {
			continue
		}
		sqlBytes, err := fs.ReadFile(fsys, m.Path)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", m.Path, err)
		}

		tx, err := db.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.Version, err)
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply migration %d_%s: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`,
			m.Version, m.Name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %d: %w", m.Version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.Version, err)
		}
		log.Info("migration applied",
			slog.Int64("version", m.Version), slog.String("name", m.Name))
	}
	return nil
}

func currentVersion(ctx context.Context, db DB) (int64, error) {
	var v int64
	err := db.QueryRow(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("query schema_migrations: %w", err)
	}
	return v, nil
}
