package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// The schema of the last SQLite release, reduced to the columns the import reads.
const sqliteSchema = `
CREATE TABLE schema_migrations (name TEXT PRIMARY KEY);
INSERT INTO schema_migrations VALUES ('0008_normalize_layouts');
CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT, created_at INTEGER, disabled INTEGER);
CREATE TABLE credentials (id INTEGER PRIMARY KEY, user_id INTEGER, cred_json TEXT, created_at INTEGER, name TEXT, last_used_at INTEGER);
CREATE TABLE invites (id INTEGER PRIMARY KEY, user_id INTEGER, token_hash TEXT, expires_at INTEGER, used_at INTEGER);
CREATE TABLE sessions (id INTEGER PRIMARY KEY, user_id INTEGER, token_hash TEXT, created_at INTEGER, expires_at INTEGER, label TEXT, last_used_at INTEGER, address_hash TEXT, credential_id INTEGER);
CREATE TABLE pages (id INTEGER PRIMARY KEY, parent_id INTEGER, layout TEXT, title TEXT, slug TEXT, path TEXT, position INTEGER, visible INTEGER, cover_photo_id INTEGER, updated_at INTEGER, deleted_at INTEGER, icon TEXT);
CREATE TABLE blocks (id INTEGER PRIMARY KEY, page_id INTEGER, type TEXT, position INTEGER, data TEXT, deleted_at INTEGER);
CREATE TABLE photos (id INTEGER PRIMARY KEY, page_id INTEGER, role TEXT, position INTEGER, rotation INTEGER, crop_json TEXT, deleted_with_block INTEGER, updated_at INTEGER, deleted_at INTEGER);
CREATE TABLE files (id INTEGER PRIMARY KEY, photo_id INTEGER, path TEXT, width INTEGER, height INTEGER, state TEXT, created_at INTEGER);
CREATE TABLE views (id INTEGER PRIMARY KEY, ts INTEGER, page_id INTEGER, path TEXT, client_kind TEXT, client_name TEXT, country TEXT, referrer TEXT, visitor_hash TEXT, ip_version INTEGER);

INSERT INTO users VALUES (1, 'rainer', 10, 0);
INSERT INTO pages VALUES (1, NULL, 'free', 'Start', '', '/', 0, 1, NULL, 0, NULL, '');
INSERT INTO pages VALUES (2, 1, 'werk', 'Ring', 'ring', '/ring', 0, 0, 7, 5, NULL, '');
INSERT INTO pages VALUES (3, 2, 'free', 'Child with a smaller id parent', 'c', '/ring/c', 0, 1, NULL, 5, NULL, '');
INSERT INTO blocks VALUES (1, 1, 'text', 0, '{"html":"<p>hi</p>"}', NULL);
INSERT INTO photos VALUES (7, 2, 'gallery', 0, 0, NULL, NULL, 5, NULL);
INSERT INTO files VALUES (1, 7, 'photos/7/src.webp', 0, 600, 'ready', 5);
INSERT INTO files VALUES (2, 7, 'photos/7/gone.webp', 400, 240, 'ready', 5);
INSERT INTO files VALUES (3, 7, 'photos/7/old.webp', 800, 480, 'deleting', 5);
INSERT INTO views VALUES (1, 100, 2, '/ring', 'person', '', 'DE', NULL, NULL, 4);
`

func TestImportSQLiteCopiesRowsFilesAndSequences(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "rahoff.db")
	lite, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lite.Exec(sqliteSchema); err != nil {
		t.Fatal(err)
	}
	lite.Close()
	if err := os.MkdirAll(filepath.Join(dir, "files/photos/7"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "files/photos/7/src.webp"), []byte("RIFFdata"), 0o644); err != nil {
		t.Fatal(err)
	}

	s := newTestStore(t)
	if err := s.importSQLite(bg, dbFile, filepath.Join(dir, "files")); err != nil {
		t.Fatal(err)
	}
	ring, err := s.page(bg, 2)
	if err != nil || ring.Visible || ring.CoverPhotoID == nil || *ring.CoverPhotoID != 7 || ring.ParentID == nil || *ring.ParentID != 1 {
		t.Fatalf("ring: %+v %v", ring, err)
	}
	if c, err := s.page(bg, 3); err != nil || !c.Visible || *c.ParentID != 2 {
		t.Fatalf("child: %+v %v", c, err)
	}
	if src, err := s.sourceData(bg, 7); err != nil || string(src) != "RIFFdata" {
		t.Fatalf("source: %q %v", src, err)
	}
	if n := fileCount(t, s); n != 1 {
		t.Fatalf("want only the ready file that exists: %d", n)
	}
	// The sequences continue after the copied ids.
	np := mk(t, s, 1, "werk", "Neu")
	if np.ID != 4 {
		t.Fatalf("new page id %d, want 4", np.ID)
	}
	var views int
	s.db.QueryRow(`SELECT COUNT(*) FROM views`).Scan(&views)
	if views != 1 {
		t.Fatalf("views: %d", views)
	}
}

func TestImportSQLiteRefusesNonEmptyTarget(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "rahoff.db")
	lite, _ := sql.Open("sqlite", dbFile)
	lite.Exec(sqliteSchema)
	lite.Close()
	s := newTestStore(t)
	mk(t, s, 1, "werk", "Schon da")
	if err := s.importSQLite(bg, dbFile, dir); err == nil {
		t.Fatal("want error")
	}
}

func TestImportSQLiteRefusesOldSchema(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "rahoff.db")
	lite, _ := sql.Open("sqlite", dbFile)
	lite.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY)`)
	lite.Close()
	if err := newTestStore(t).importSQLite(bg, dbFile, dir); err == nil {
		t.Fatal("want error")
	}
}

func TestMigrateFromSQLiteMovesDataOnceAndRenames(t *testing.T) {
	dir := t.TempDir()
	lite, err := sql.Open("sqlite", filepath.Join(dir, "rahoff.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lite.Exec(sqliteSchema); err != nil {
		t.Fatal(err)
	}
	lite.Close()
	s := newTestStore(t)
	if err := s.migrateFromSQLite(bg, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.page(bg, 2); err != nil {
		t.Fatalf("page 2 not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rahoff.db")); !os.IsNotExist(err) {
		t.Fatalf("the SQLite file must be renamed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rahoff.db.migrated")); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateFromSQLite(bg, dir); err != nil {
		t.Fatalf("a second start must do nothing: %v", err)
	}
}

func TestMigrateFromSQLiteLeavesFileWhenPostgresHasData(t *testing.T) {
	dir := t.TempDir()
	lite, _ := sql.Open("sqlite", filepath.Join(dir, "rahoff.db"))
	lite.Exec(sqliteSchema)
	lite.Close()
	s := newTestStore(t)
	mk(t, s, 1, "werk", "Schon da")
	if err := s.migrateFromSQLite(bg, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rahoff.db")); err != nil {
		t.Fatalf("the file must stay: %v", err)
	}
}

func TestMigrateFromSQLiteWithoutDirOrFileIsANoop(t *testing.T) {
	s := newTestStore(t)
	if err := s.migrateFromSQLite(bg, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateFromSQLite(bg, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
