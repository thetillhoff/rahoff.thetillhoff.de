package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var errTargetNotEmpty = errors.New("the target database is not empty")

// migrateFromSQLite moves the data of the SQLite release (rahoff.db and files/ in dataDir) into an empty Postgres
// database at start, then renames the SQLite file. Remove it with the sqlite dependency after the move (TODO.md).
func (s *Store) migrateFromSQLite(ctx context.Context, dataDir string) error {
	if dataDir == "" {
		return nil
	}
	dbFile := filepath.Join(dataDir, "rahoff.db")
	if _, err := os.Stat(dbFile); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	switch err := s.importSQLite(ctx, dbFile, filepath.Join(dataDir, "files")); {
	case errors.Is(err, errTargetNotEmpty):
		log.Printf("sqlite: %s found, but Postgres holds data already: left untouched", dbFile)
		return nil
	case err != nil:
		return fmt.Errorf("move from SQLite: %w", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Rename(dbFile+suffix, dbFile+suffix+".migrated"); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	log.Printf("sqlite: data moved to Postgres, %s renamed to rahoff.db.migrated", dbFile)
	return nil
}

// importSQLite copies the data of the last SQLite release into the empty Postgres database: tables, ids and photo files.
func (s *Store) importSQLite(ctx context.Context, dbFile, filesDir string) error {
	src, err := sql.Open("sqlite", "file:"+dbFile+"?mode=ro")
	if err != nil {
		return err
	}
	defer src.Close()
	var layoutDone int
	if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE name = '0008_normalize_layouts'`).Scan(&layoutDone); err != nil || layoutDone == 0 {
		return fmt.Errorf("the SQLite database is not at the last release: start the last SQLite image on it once (%v)", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7240002)`); err != nil {
		return err
	}
	var pages, blocks int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM pages), (SELECT COUNT(*) FROM blocks)`).Scan(&pages, &blocks); err != nil {
		return err
	}
	if pages != 1 || blocks != 2 {
		return fmt.Errorf("%w (%d pages, %d blocks)", errTargetNotEmpty, pages, blocks)
	}
	// The seed rows of the start page come from the source instead.
	if _, err := tx.ExecContext(ctx, `DELETE FROM blocks; DELETE FROM pages`); err != nil {
		return err
	}
	copies := []struct {
		table string
		cols  []string
		bools []string
	}{
		{"users", []string{"id", "name", "created_at", "disabled"}, []string{"disabled"}},
		{"credentials", []string{"id", "user_id", "cred_json", "created_at", "name", "last_used_at"}, nil},
		{"invites", []string{"id", "user_id", "token_hash", "expires_at", "used_at"}, nil},
		{"sessions", []string{"id", "user_id", "token_hash", "created_at", "expires_at", "label", "last_used_at", "address_hash", "credential_id"}, nil},
		// parent_id and cover_photo_id follow below: they point at rows that are not copied yet.
		{"pages", []string{"id", "layout", "title", "slug", "path", "position", "visible", "updated_at", "deleted_at", "icon"}, []string{"visible"}},
		{"blocks", []string{"id", "page_id", "type", "position", "data", "deleted_at"}, nil},
		{"photos", []string{"id", "page_id", "role", "position", "rotation", "crop_json", "deleted_with_block", "updated_at", "deleted_at"}, nil},
		{"views", []string{"id", "ts", "page_id", "path", "client_kind", "client_name", "country", "referrer", "visitor_hash", "ip_version"}, nil},
	}
	for _, c := range copies {
		n, err := copyTable(ctx, src, tx, c.table, c.cols, c.bools)
		if err != nil {
			return fmt.Errorf("copy %s: %w", c.table, err)
		}
		log.Printf("import: %s: %d rows", c.table, n)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET parent_id = NULL`); err != nil {
		return err
	}
	rows, err := src.QueryContext(ctx, `SELECT id, parent_id, cover_photo_id FROM pages`)
	if err != nil {
		return err
	}
	type link struct{ id, parent, cover sql.NullInt64 }
	var links []link
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.id, &l.parent, &l.cover); err != nil {
			rows.Close()
			return err
		}
		links = append(links, l)
	}
	rows.Close()
	for _, l := range links {
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET parent_id = $1, cover_photo_id = $2 WHERE id = $3`, l.parent, l.cover, l.id); err != nil {
			return err
		}
	}
	if err := copyFiles(ctx, src, tx, filesDir); err != nil {
		return err
	}
	for _, t := range []string{"users", "credentials", "invites", "sessions", "pages", "blocks", "photos", "files", "views"} {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(
			`SELECT setval(pg_get_serial_sequence('%[1]s', 'id'), COALESCE(MAX(id), 1), MAX(id) IS NOT NULL) FROM %[1]s`, t)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func copyTable(ctx context.Context, src *sql.DB, tx *sql.Tx, table string, cols, bools []string) (int, error) {
	rows, err := src.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM %s ORDER BY id`, strings.Join(cols, ", "), table))
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	marks := make([]string, len(cols))
	for i := range cols {
		marks[i] = fmt.Sprintf("$%d", i+1)
	}
	insert := fmt.Sprintf(`INSERT INTO %s(%s) VALUES (%s)`, table, strings.Join(cols, ", "), strings.Join(marks, ", "))
	n := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}
		for i, c := range cols {
			for _, b := range bools {
				if c == b {
					v, _ := vals[i].(int64)
					vals[i] = v != 0
				}
			}
		}
		if _, err := tx.ExecContext(ctx, insert, vals...); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// copyFiles reads every ready photo file from disk. A missing file skips that version with a log line.
func copyFiles(ctx context.Context, src *sql.DB, tx *sql.Tx, filesDir string) error {
	rows, err := src.QueryContext(ctx, `SELECT id, photo_id, path, width, height FROM files WHERE state = 'ready' AND photo_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	copied, missing := 0, 0
	for rows.Next() {
		var id, photoID int64
		var path string
		var width, height int
		if err := rows.Scan(&id, &photoID, &path, &width, &height); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(filesDir, filepath.Clean("/"+path)))
		if os.IsNotExist(err) {
			missing++
			log.Printf("import: file missing, version skipped: %s", path)
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO files(id, photo_id, width, height, data) VALUES ($1, $2, $3, $4, $5)`, id, photoID, width, height, data); err != nil {
			return err
		}
		copied++
	}
	log.Printf("import: files: %d copied, %d missing", copied, missing)
	return rows.Err()
}
