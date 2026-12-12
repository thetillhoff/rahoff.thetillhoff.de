package main

import (
	"encoding/json"
	"testing"
	"time"
)

func blockTypes(t *testing.T, s *Store, pageID int64) []string {
	t.Helper()
	bs, err := s.blocks(bg, pageID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range bs {
		out = append(out, b.Type)
	}
	return out
}

func TestDefaultBlocks(t *testing.T) {
	s := newTestStore(t)
	piece := mk(t, s, 1, "werk", "P")
	cat := mk(t, s, 1, "category", "C")
	if got := blockTypes(t, s, piece.ID); len(got) != 3 || got[0] != BlockPhotos || got[1] != BlockText || got[2] != BlockText {
		t.Fatalf("werk: %v", got)
	}
	if got := blockTypes(t, s, cat.ID); len(got) != 2 || got[0] != BlockText || got[1] != BlockGrid {
		t.Fatalf("category: %v", got)
	}
	bs, _ := s.blocks(bg, cat.ID)
	var g GridData
	json.Unmarshal(bs[1].Data, &g)
	if g.Desktop != 3 || g.Phone != 2 || g.Align != "left" || g.Source != "children" {
		t.Fatalf("grid defaults: %+v", g)
	}
}

func TestGridValidation(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "category", "C")
	bad := []GridData{
		{Desktop: 5, Phone: 2, Align: "left", Source: "children"},
		{Desktop: 3, Phone: 3, Align: "left", Source: "children"},
		{Desktop: 3, Phone: 2, Align: "right", Source: "children"},
		{Desktop: 3, Phone: 2, Align: "left", Source: "nothing"},
	}
	for _, g := range bad {
		if _, err := s.addBlock(bg, p.ID, BlockGrid, g); err == nil {
			t.Errorf("want error for %+v", g)
		}
	}
	b, err := s.addBlock(bg, p.ID, BlockGrid, GridData{})
	if err != nil {
		t.Fatal(err)
	}
	var g GridData
	json.Unmarshal(b.Data, &g)
	if g.Desktop != 3 || g.Phone != 2 {
		t.Fatalf("zero values must take defaults: %+v", g)
	}
	if err := s.updateBlock(bg, b.ID, GridData{Desktop: 4, Phone: 1, Align: "center", Source: "picked", PageIDs: []int64{1}}); err != nil {
		t.Fatal(err)
	}
	if err := s.updateBlock(bg, b.ID, GridData{Desktop: 9}); err == nil {
		t.Fatal("want error for desktop 9")
	}
}

func TestUnknownBlockTypeRejected(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	if _, err := s.addBlock(bg, p.ID, "video", map[string]any{}); err == nil {
		t.Fatal("want error")
	}
}

func TestTextBlockIsSanitizedOnSave(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	b, err := s.addBlock(bg, p.ID, BlockText, TextData{HTML: `<p>x</p><script>y</script>`})
	if err != nil {
		t.Fatal(err)
	}
	var td TextData
	json.Unmarshal(b.Data, &td)
	if td.HTML != "<p>x</p>" {
		t.Fatalf("got %q", td.HTML)
	}
}

func TestReorderBlocks(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "free", "P")
	if _, err := s.addBlock(bg, p.ID, BlockPhotos, PhotosData{}); err != nil {
		t.Fatal(err)
	}
	bs, _ := s.blocks(bg, p.ID)
	if err := s.reorderBlocks(bg, p.ID, []int64{bs[1].ID, bs[0].ID}); err != nil {
		t.Fatal(err)
	}
	if got := blockTypes(t, s, p.ID); got[0] != BlockPhotos || got[1] != BlockText {
		t.Fatalf("got %v", got)
	}
}

func TestReorderRejectsForeignIDs(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	q := mk(t, s, 1, "werk", "Q")
	pb, _ := s.blocks(bg, p.ID)
	qb, _ := s.blocks(bg, q.ID)
	if err := s.reorderBlocks(bg, p.ID, []int64{pb[0].ID, qb[0].ID}); err == nil {
		t.Fatal("want error: foreign id")
	}
	if err := s.reorderBlocks(bg, p.ID, []int64{pb[0].ID}); err == nil {
		t.Fatal("want error: missing id")
	}
	if err := s.reorderBlocks(bg, p.ID, []int64{pb[0].ID, pb[0].ID}); err == nil {
		t.Fatal("want error: duplicate id")
	}
}

func TestBlockChangeTouchesPage(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	s.now = func() time.Time { return time.Unix(1_900_000_000, 0) }
	bs, _ := s.blocks(bg, p.ID)
	if err := s.updateBlock(bg, bs[1].ID, TextData{HTML: "<p>new</p>"}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, p.ID)
	if got.UpdatedAt != 1_900_000_000 {
		t.Fatalf("updated_at %d", got.UpdatedAt)
	}
}

func TestNormalizeLayoutsFixesOldPages(t *testing.T) {
	s := newTestStore(t)
	w := mk(t, s, 1, "werk", "Ring")
	cat := mk(t, s, 1, "category", "Schmuck")
	// The state before layouts: one text block with both headings, a stray banner and a second photos block.
	s.db.Exec(`DELETE FROM blocks WHERE page_id IN (?, ?)`, w.ID, cat.ID)
	add := func(page int64, typ, data string) {
		s.db.Exec(`INSERT INTO blocks(page_id, type, position, data) VALUES (?, ?, (SELECT COUNT(*) FROM blocks WHERE page_id = ?), ?)`, page, typ, page, data)
	}
	add(w.ID, BlockPhotos, `{}`)
	add(w.ID, BlockText, `{"html":"<h2>Abgebildete Ausführung</h2><ul><li>Silber</li></ul><h2>Beschreibung</h2><p>Schön</p>"}`)
	add(w.ID, BlockBanner, `{"photo_id":0,"caption":""}`)
	add(w.ID, BlockPhotos, `{}`)
	add(cat.ID, BlockText, `{"html":"<p>Hallo</p>"}`)
	add(cat.ID, BlockCard, `{"page_id":1}`)
	s.db.Exec(`DELETE FROM schema_migrations WHERE name = '0008_normalize_layouts'`)
	if err := normalizeLayouts(s.db); err != nil {
		t.Fatal(err)
	}
	if got := blockTypes(t, s, w.ID); len(got) != 3 || got[0] != BlockPhotos || got[1] != BlockText || got[2] != BlockText {
		t.Fatalf("werk: %v", got)
	}
	bs, _ := s.blocks(bg, w.ID)
	if textOf(bs[1]) != "<ul><li>Silber</li></ul>" || textOf(bs[2]) != "<p>Schön</p>" {
		t.Fatalf("split: %q | %q", textOf(bs[1]), textOf(bs[2]))
	}
	var trashed int
	s.db.QueryRow(`SELECT COUNT(*) FROM blocks WHERE page_id = ? AND deleted_at IS NOT NULL`, w.ID).Scan(&trashed)
	if trashed != 1 {
		t.Fatalf("the banner must be in the trash: %d", trashed)
	}
	if got := blockTypes(t, s, cat.ID); len(got) != 2 || got[0] != BlockText || got[1] != BlockGrid {
		t.Fatalf("category: %v", got)
	}
	cs, _ := s.blocks(bg, cat.ID)
	if textOf(cs[0]) != "<p>Hallo</p>" {
		t.Fatalf("category text: %q", textOf(cs[0]))
	}
}
