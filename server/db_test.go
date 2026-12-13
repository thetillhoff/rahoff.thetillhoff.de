package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// newTestStore returns a store on a fresh database and file root, with a fixed clock.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := newStore(db, &FileStore{root: filepath.Join(dir, "files")})
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return s
}

func TestOpenDBMigratesTwiceSafely(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = openDB(path)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != 11 {
		t.Fatalf("migrations recorded: %d, %v", n, err)
	}
}

func TestForeignKeysOn(t *testing.T) {
	s := newTestStore(t)
	_, err := s.db.Exec(`INSERT INTO blocks(page_id, type, position, data) VALUES (999, 'text', 0, '{}')`)
	if err == nil {
		t.Fatal("want foreign key error for a block on a missing page")
	}
}

func TestRootPageExists(t *testing.T) {
	s := newTestStore(t)
	var parent sql.NullInt64
	var visible bool
	err := s.db.QueryRowContext(context.Background(), `SELECT parent_id, visible FROM pages WHERE id = 1`).Scan(&parent, &visible)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Valid || !visible {
		t.Fatalf("root: parent=%v visible=%v", parent, visible)
	}
}
