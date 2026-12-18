package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const migrationTableDDL = `
DEFINE TABLE IF NOT EXISTS corvo_migration SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS version ON corvo_migration TYPE int;
DEFINE FIELD IF NOT EXISTS name ON corvo_migration TYPE string;
DEFINE FIELD IF NOT EXISTS checksum ON corvo_migration TYPE string;
DEFINE FIELD IF NOT EXISTS applied_at ON corvo_migration TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS corvo_migration_version_unique ON corvo_migration FIELDS version UNIQUE;
`

//go:embed migrations/*.surql
var migrationFiles embed.FS

type migration struct {
	Version  int
	Name     string
	Checksum string
	SQL      string
}

type appliedMigration struct {
	Version  int
	Name     string
	Checksum string
}

// ApplyMigrations applies all embedded migrations that are not yet recorded in
// corvo_migration. Each migration's schema changes and history record commit in
// one interactive transaction, so a failed migration is never recorded and can
// be safely retried.
func (s *Store) ApplyMigrations(ctx context.Context) error {
	migs, err := loadEmbeddedMigrations()
	if err != nil {
		return err
	}
	return s.applyMigrations(ctx, migs)
}

func loadEmbeddedMigrations() ([]migration, error) {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: open embedded migrations: %w", err)
	}
	return parseMigrations(sub)
}

func parseMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("store: read migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".surql") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	seen := make(map[int]string, len(names))
	migs := make([]migration, 0, len(names))
	for _, name := range names {
		version, err := parseMigrationVersion(name)
		if err != nil {
			return nil, err
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("store: duplicate migration version %d in %q and %q", version, prev, name)
		}
		seen[version] = name
		contents, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("store: read migration %q: %w", name, err)
		}
		sum := sha256.Sum256(contents)
		migs = append(migs, migration{
			Version:  version,
			Name:     strings.TrimSuffix(name, path.Ext(name)),
			Checksum: hex.EncodeToString(sum[:]),
			SQL:      string(contents),
		})
	}
	return migs, nil
}

func parseMigrationVersion(filename string) (int, error) {
	i := 0
	for i < len(filename) && filename[i] >= '0' && filename[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("store: migration filename %q must start with a version number", filename)
	}
	version, err := strconv.Atoi(filename[:i])
	if err != nil || version <= 0 {
		return 0, fmt.Errorf("store: migration filename %q has invalid version", filename)
	}
	return version, nil
}

func validateMigrationList(migs []migration) error {
	seen := make(map[int]string, len(migs))
	for _, m := range migs {
		if m.Version <= 0 {
			return fmt.Errorf("store: migration %q has invalid version %d", m.Name, m.Version)
		}
		if strings.TrimSpace(m.Name) == "" {
			return fmt.Errorf("store: migration version %d has empty name", m.Version)
		}
		if prev, ok := seen[m.Version]; ok {
			return fmt.Errorf("store: duplicate migration version %d in %q and %q", m.Version, prev, m.Name)
		}
		seen[m.Version] = m.Name
	}
	return nil
}

func (s *Store) applyMigrations(ctx context.Context, migs []migration) error {
	if err := validateMigrationList(migs); err != nil {
		return err
	}

	s.migrateMu.Lock()
	defer s.migrateMu.Unlock()

	if err := s.ensureMigrationTable(ctx); err != nil {
		return err
	}

	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		return err
	}

	// Validate checksums for every already-applied migration before applying
	// any pending migration.
	for _, m := range migs {
		if rec, ok := applied[m.Version]; ok && rec.Checksum != m.Checksum {
			return checksumMismatchError(m, rec.Checksum)
		}
	}

	for _, m := range migs {
		if _, ok := applied[m.Version]; ok {
			continue
		}
		if err := s.applyPendingMigration(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

const maxMigrationRetries = 25

func (s *Store) ensureMigrationTable(ctx context.Context) error {
	var lastErr error
	for attempt := 1; attempt <= maxMigrationRetries; attempt++ {
		lastErr = s.Exec(ctx, migrationTableDDL, nil)
		if lastErr == nil {
			return nil
		}
		if !IsConflict(lastErr) {
			return fmt.Errorf("store: create migration table: %w", lastErr)
		}
		delay := time.Duration(attempt)*50*time.Millisecond + time.Duration(rand.Int64N(int64(100*time.Millisecond)))
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}
	return fmt.Errorf("store: create migration table: %w", lastErr)
}

func (s *Store) applyPendingMigration(ctx context.Context, m migration) error {
	var lastErr error
	for attempt := 1; attempt <= maxMigrationRetries; attempt++ {
		// If another Store process already recorded this migration, adopt its
		// result instead of re-running schema DDL.
		if rec, qerr := s.migrationByVersion(ctx, m.Version); qerr == nil && rec != nil {
			if rec.Checksum == m.Checksum {
				return nil
			}
			return checksumMismatchError(m, rec.Checksum)
		}

		lastErr = s.Tx(ctx, func(tx *Tx) error {
			if _, qerr := tx.Query(ctx, m.SQL, nil); qerr != nil {
				return fmt.Errorf("store: apply migration %d (%s): %w", m.Version, m.Name, qerr)
			}
			if _, qerr := tx.Query(ctx,
				`CREATE corvo_migration SET version = $version, name = $name, checksum = $checksum;`,
				map[string]any{
					"version":  m.Version,
					"name":     m.Name,
					"checksum": m.Checksum,
				}); qerr != nil {
				return fmt.Errorf("store: record migration %d (%s): %w", m.Version, m.Name, qerr)
			}
			return nil
		})
		if lastErr == nil {
			return nil
		}

		// Another Store process may have applied this migration concurrently.
		// If the recorded checksum matches, treat it as done; if it differs,
		// report the mismatch instead of retrying.
		rec, qerr := s.migrationByVersion(ctx, m.Version)
		if qerr == nil && rec != nil {
			if rec.Checksum == m.Checksum {
				return nil
			}
			return checksumMismatchError(m, rec.Checksum)
		}
		if !IsConflict(lastErr) {
			return lastErr
		}
		delay := migrationRetryDelay(attempt)
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}
	return lastErr
}

func migrationRetryDelay(attempt int) time.Duration {
	span := int64(time.Duration(attempt) * 100 * time.Millisecond)
	if span > int64(time.Second) {
		span = int64(time.Second)
	}
	if span < int64(50*time.Millisecond) {
		span = int64(50 * time.Millisecond)
	}
	return time.Duration(span/2) + time.Duration(rand.Int64N(max(span/2, int64(time.Millisecond))))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func checksumMismatchError(m migration, appliedChecksum string) error {
	return fmt.Errorf("store: migration %d (%s) checksum mismatch: applied %s, embedded %s",
		m.Version, m.Name, appliedChecksum, m.Checksum)
}

func (s *Store) appliedMigrations(ctx context.Context) (map[int]appliedMigration, error) {
	res, err := s.Query(ctx, `SELECT version, name, checksum FROM corvo_migration ORDER BY version ASC;`, nil)
	if err != nil {
		return nil, fmt.Errorf("store: read migration history: %w", err)
	}
	rows, err := queryResultMaps(res)
	if err != nil {
		return nil, fmt.Errorf("store: decode migration history: %w", err)
	}
	out := make(map[int]appliedMigration, len(rows))
	for _, row := range rows {
		version, ok := intValue(row["version"])
		if !ok {
			return nil, fmt.Errorf("store: decode migration history: invalid version %v", row["version"])
		}
		rec := appliedMigration{
			Version:  version,
			Name:     stringValue(row["name"]),
			Checksum: stringValue(row["checksum"]),
		}
		out[rec.Version] = rec
	}
	return out, nil
}

func (s *Store) migrationByVersion(ctx context.Context, version int) (*appliedMigration, error) {
	res, err := s.Query(ctx, `SELECT version, name, checksum FROM corvo_migration WHERE version = $version;`,
		map[string]any{"version": version})
	if err != nil {
		return nil, err
	}
	rows, err := queryResultMaps(res)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	v, ok := intValue(row["version"])
	if !ok {
		return nil, fmt.Errorf("store: decode migration record: invalid version %v", row["version"])
	}
	return &appliedMigration{
		Version:  v,
		Name:     stringValue(row["name"]),
		Checksum: stringValue(row["checksum"]),
	}, nil
}

func queryResultMaps(res *[]surrealdb.QueryResult[any]) ([]map[string]any, error) {
	if res == nil || len(*res) == 0 {
		return nil, nil
	}
	last := (*res)[len(*res)-1]
	if last.Error != nil {
		return nil, last.Error
	}
	switch value := last.Result.(type) {
	case nil:
		return nil, nil
	case []any:
		rows := make([]map[string]any, 0, len(value))
		for _, item := range value {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("unexpected row type %T", item)
			}
			rows = append(rows, row)
		}
		return rows, nil
	case []map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("unexpected result type %T", last.Result)
	}
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		if float32(int(n)) != n {
			return 0, false
		}
		return int(n), true
	case float64:
		if float64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
