package main

import (
	"bytes"
	"errors"
	"testing"
)

func fileWidths(t *testing.T, s *Store, photoID int64) map[int]bool {
	t.Helper()
	rows, err := s.db.Query(`SELECT width FROM files WHERE photo_id = $1`, photoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	widths := map[int]bool{}
	for rows.Next() {
		var w int
		if err := rows.Scan(&w); err != nil {
			t.Fatal(err)
		}
		widths[w] = true
	}
	return widths
}

func TestSourceDataOfMissingPhotoIsNotFound(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.sourceData(bg, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.photoData(bg, 999, 100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestDeletingPhotoDeletesItsFiles(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	p := uploadTestPhoto(t, s, page.ID, "gallery")
	if _, err := s.db.Exec(`DELETE FROM photos WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := fileCount(t, s); n != 0 {
		t.Fatalf("%d file rows left", n)
	}
}

func TestPutFileKeepsOneRowPerWidth(t *testing.T) {
	s := newTestStore(t)
	page := mk(t, s, 1, "werk", "P")
	p := uploadTestPhoto(t, s, page.ID, "gallery")
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := s.putFile(bg, tx, p.ID, 0, 1, []byte("x")); err == nil {
		t.Fatal("want error: the source exists already")
	}
	src, err := s.sourceData(bg, p.ID)
	if err != nil || !bytes.HasPrefix(src, []byte("RIFF")) {
		t.Fatalf("source: %v", err)
	}
}
