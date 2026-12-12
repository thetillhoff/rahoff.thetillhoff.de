package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func importedStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	if err := s.importLegacy(context.Background(), legacyContent()); err != nil {
		t.Fatal(err)
	}
	return s
}

func childByTitle(t *testing.T, s *Store, parent int64, title string) Page {
	t.Helper()
	kids, err := s.children(bg, parent, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range kids {
		if k.Title == title {
			return k
		}
	}
	t.Fatalf("no child %q under %d", title, parent)
	return Page{}
}

func TestImportCreatesTree(t *testing.T) {
	s := importedStore(t)
	schmuck := childByTitle(t, s, 1, "Schmuck")
	ringe := childByTitle(t, s, schmuck.ID, "Ringe")
	rings, _ := s.children(bg, ringe.ID, true)
	if len(rings) != 7 {
		t.Fatalf("%d rings", len(rings))
	}
	for _, r := range rings {
		if !r.Visible || r.Layout != "werk" {
			t.Errorf("%+v", r)
		}
	}
	for _, name := range []string{"Bilder", "Skulpturen", "Elektroauto"} {
		if p := childByTitle(t, s, 1, name); p.Visible {
			t.Errorf("%s must stay hidden: it has no content", name)
		}
	}
	for _, name := range []string{"Anhänger", "Halsketten"} {
		if p := childByTitle(t, s, schmuck.ID, name); p.Visible {
			t.Errorf("%s must stay hidden", name)
		}
	}
	if !schmuck.Visible || !ringe.Visible {
		t.Fatal("Schmuck and Ringe must be visible")
	}
}

func TestImportedRingHasTextAndPhotos(t *testing.T) {
	s := importedStore(t)
	ringe := childByTitle(t, s, childByTitle(t, s, 1, "Schmuck").ID, "Ringe")
	trauer := childByTitle(t, s, ringe.ID, "Silberring Trauer")
	bs, _ := s.blocks(bg, trauer.ID)
	var text string
	for _, b := range bs {
		if b.Type == BlockText {
			var d TextData
			json.Unmarshal(b.Data, &d)
			text += d.HTML
		}
	}
	if !strings.Contains(text, "Massives Silber") || !strings.Contains(text, "<ul>") || !strings.Contains(text, "Trauer") {
		t.Fatalf("text block: %s", text)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM photos WHERE page_id = ? AND role = 'gallery' AND deleted_at IS NULL`, trauer.ID).Scan(&n)
	if n != 5 {
		t.Fatalf("%d photos", n)
	}
}

func TestImportedPhotoVersionsExist(t *testing.T) {
	s := importedStore(t)
	var bad int
	s.db.QueryRow(`SELECT COUNT(*) FROM files WHERE state <> 'ready'`).Scan(&bad)
	var total int
	s.db.QueryRow(`SELECT COUNT(*) FROM files WHERE width > 0`).Scan(&total)
	if bad != 0 || total < 35 {
		t.Fatalf("not ready: %d, versions: %d", bad, total)
	}
}

func TestImportStartPageHasGreetingAndGrid(t *testing.T) {
	s := importedStore(t)
	bs, _ := s.blocks(bg, 1)
	if len(bs) != 2 || !strings.Contains(string(bs[0].Data), "Rainer Hoffmann") || bs[1].Type != BlockGrid {
		t.Fatalf("%+v", bs)
	}
}

func TestImportRefusesNonEmptyDatabase(t *testing.T) {
	s := newTestStore(t)
	mk(t, s, 1, "werk", "Schon da")
	if err := s.importLegacy(context.Background(), legacyContent()); err == nil {
		t.Fatal("want error")
	}
}

func TestImportCommandTwiceFails(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run([]string{"import"}, cliEnv(dir), &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"import"}, cliEnv(dir), &out); err == nil {
		t.Fatal("second import must fail")
	}
}
