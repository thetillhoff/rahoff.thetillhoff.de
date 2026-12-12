package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// seedPhoto inserts a page and a photo row directly and returns the photo id.
func seedPhoto(t *testing.T, s *Store) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO pages(parent_id, layout, title, slug, path, position, updated_at) VALUES (1, 'werk', 'T', 't', '/t', 0, 0)`)
	if err != nil {
		t.Fatal(err)
	}
	pageID, _ := res.LastInsertId()
	res, err = s.db.Exec(`INSERT INTO photos(page_id, role, position, updated_at) VALUES (?, 'gallery', 0, 0)`, pageID)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func fileState(t *testing.T, s *Store, rel string) (string, bool) {
	t.Helper()
	var state string
	err := s.db.QueryRow(`SELECT state FROM files WHERE path = ?`, rel).Scan(&state)
	return state, err == nil
}

func reserve(t *testing.T, s *Store, photoID int64, rel string) int64 {
	t.Helper()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.reserveFile(context.Background(), tx, photoID, 0, rel)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

func markDeleting(t *testing.T, s *Store, photoID int64) {
	t.Helper()
	tx, _ := s.db.Begin()
	if err := s.markFilesDeleting(context.Background(), tx, []int64{photoID}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestReserveThenWrite(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	id := reserve(t, s, photo, "photos/1/src.webp")
	if st, ok := fileState(t, s, "photos/1/src.webp"); !ok || st != "pending" {
		t.Fatalf("state %q %v", st, ok)
	}
	if err := s.files.write("photos/1/src.webp", strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if err := s.markReady(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if st, _ := fileState(t, s, "photos/1/src.webp"); st != "ready" {
		t.Fatalf("state %q", st)
	}
	if b, err := os.ReadFile(filepath.Join(s.files.root, "photos/1/src.webp")); err != nil || string(b) != "data" {
		t.Fatalf("file: %q %v", b, err)
	}
}

func TestWriteRejectsPathEscape(t *testing.T) {
	s := newTestStore(t)
	for _, rel := range []string{"../x", "/etc/x", "a/../../x"} {
		if err := s.files.write(rel, strings.NewReader("x")); err == nil {
			t.Fatalf("want error for %q", rel)
		}
	}
}

func TestPurgeRemovesFileThenRow(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	id := reserve(t, s, photo, "photos/1/a.webp")
	s.files.write("photos/1/a.webp", strings.NewReader("x"))
	s.markReady(context.Background(), id)
	markDeleting(t, s, photo)
	removed, missing, err := s.purgeFiles(context.Background())
	if err != nil || removed != 1 || missing != 0 {
		t.Fatalf("removed=%d missing=%d err=%v", removed, missing, err)
	}
	if _, ok := fileState(t, s, "photos/1/a.webp"); ok {
		t.Fatal("row still exists")
	}
	if _, err := os.Stat(filepath.Join(s.files.root, "photos/1/a.webp")); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
}

func TestPurgeSkipsMissingFile(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	reserve(t, s, photo, "photos/1/gone.webp")
	markDeleting(t, s, photo)
	removed, missing, err := s.purgeFiles(context.Background())
	if err != nil || missing != 1 || removed != 0 {
		t.Fatalf("removed=%d missing=%d err=%v", removed, missing, err)
	}
	if _, ok := fileState(t, s, "photos/1/gone.webp"); ok {
		t.Fatal("row still exists")
	}
}

func TestPurgeStopsOnOtherError(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	reserve(t, s, photo, "photos/dir")
	os.MkdirAll(filepath.Join(s.files.root, "photos/dir/inner"), 0o755)
	markDeleting(t, s, photo)
	if _, _, err := s.purgeFiles(context.Background()); err == nil {
		t.Fatal("want error for a non-empty directory")
	}
	if st, ok := fileState(t, s, "photos/dir"); !ok || st != "deleting" {
		t.Fatalf("row must stay: %q %v", st, ok)
	}
}

func TestCrashBetweenReserveAndWrite(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	reserve(t, s, photo, "photos/1/half.webp") // created_at is the fixed clock
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0).Add(25 * time.Hour) }
	if err := s.purgeStalePending(context.Background(), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, ok := fileState(t, s, "photos/1/half.webp"); ok {
		t.Fatal("stale pending row still exists")
	}
}

func TestFreshPendingStays(t *testing.T) {
	s := newTestStore(t)
	photo := seedPhoto(t, s)
	reserve(t, s, photo, "photos/1/new.webp")
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0).Add(time.Hour) }
	if err := s.purgeStalePending(context.Background(), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if st, ok := fileState(t, s, "photos/1/new.webp"); !ok || st != "pending" {
		t.Fatalf("fresh pending row changed: %q %v", st, ok)
	}
}
