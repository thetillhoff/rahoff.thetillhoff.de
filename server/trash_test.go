package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const day = 24 * time.Hour

func advance(s *Store, d time.Duration) {
	cur := s.now()
	s.now = func() time.Time { return cur.Add(d) }
}

func TestTrashPageTakesSubtreeAndCounts(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "werk", "B")
	mk(t, s, a.ID, "werk", "C")
	s.setVisible(bg, a.ID, true)
	s.setVisible(bg, b.ID, true)
	n, err := s.trashPage(bg, a.ID)
	if err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	kids, _ := s.children(bg, 1, true)
	if len(kids) != 0 {
		t.Fatalf("root children: %v", ids(kids))
	}
	if pub, _ := s.isPublic(bg, b.ID); pub {
		t.Fatal("trashed page must not be public")
	}
}

func TestTrashRootRefused(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.trashPage(bg, 1); !errors.Is(err, ErrRoot) {
		t.Fatalf("got %v", err)
	}
}

func TestTrashPageKeepsPositionsDense(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "werk", "A")
	mk(t, s, 1, "werk", "B")
	s.trashPage(bg, a.ID)
	kids, _ := s.children(bg, 1, true)
	if len(kids) != 1 || kids[0].Position != 0 {
		t.Fatalf("%+v", kids)
	}
}

func TestRestorePageUnderOldParentWithSubtree(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "category", "B")
	c := mk(t, s, b.ID, "werk", "C")
	s.setVisible(bg, a.ID, true)
	if _, err := s.trashPage(bg, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(bg, "page", b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, b.ID)
	if got.DeletedAt != nil || got.ParentID == nil || *got.ParentID != a.ID {
		t.Fatalf("%+v", got)
	}
	if cc, _ := s.page(bg, c.ID); cc.DeletedAt != nil {
		t.Fatal("subpage must come back with its page")
	}
}

func TestRestorePageWhenParentTrashedOrGone(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "werk", "B")
	s.setVisible(bg, b.ID, true)
	s.trashPage(bg, b.ID)
	advance(s, time.Hour)
	s.trashPage(bg, a.ID)
	if err := s.restore(bg, "page", b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, b.ID)
	if got.ParentID == nil || *got.ParentID != 1 || got.Visible {
		t.Fatalf("parent trashed: want top level and hidden, got %+v", got)
	}

	c := mk(t, s, 1, "category", "C")
	d := mk(t, s, c.ID, "werk", "D")
	s.trashPage(bg, d.ID)
	if _, err := s.db.Exec(`DELETE FROM pages WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(bg, "page", d.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.page(bg, d.ID)
	if got.ParentID == nil || *got.ParentID != 1 || got.Visible {
		t.Fatalf("parent gone: want top level and hidden, got %+v", got)
	}
}

func TestRestoreBlockBringsPhotos(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "free", "P")
	photosBlock, err := s.addBlock(bg, p.ID, BlockPhotos, PhotosData{})
	if err != nil {
		t.Fatal(err)
	}
	a := uploadTestPhoto(t, s, p.ID, "gallery")
	b := uploadTestPhoto(t, s, p.ID, "gallery")
	other := uploadTestPhoto(t, s, p.ID, "gallery")
	s.trashPhoto(bg, other.ID) // trashed on its own: must stay in the trash
	if err := s.trashBlock(bg, photosBlock.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if ph, _ := s.photo(bg, id); ph.DeletedAt == nil {
			t.Fatalf("photo %d must be trashed with its block", id)
		}
	}
	rest, _ := s.blocks(bg, p.ID)
	if len(rest) != 1 || rest[0].Position != 0 {
		t.Fatalf("remaining blocks: %+v", rest)
	}
	if err := s.restore(bg, "block", photosBlock.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if ph, _ := s.photo(bg, id); ph.DeletedAt != nil {
			t.Fatalf("photo %d must be back", id)
		}
	}
	if ph, _ := s.photo(bg, other.ID); ph.DeletedAt == nil {
		t.Fatal("a photo that was trashed on its own must stay in the trash")
	}
	again, _ := s.blocks(bg, p.ID)
	if len(again) != 2 || again[1].Type != BlockPhotos {
		t.Fatalf("block order after restore: %+v", again)
	}
}

func TestTrashBannerWithCustomPhoto(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "free", "P")
	custom := uploadTestPhoto(t, s, p.ID, "custom")
	b, err := s.addBlock(bg, p.ID, BlockBanner, BannerData{PhotoID: custom.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.trashBlock(bg, b.ID); err != nil {
		t.Fatal(err)
	}
	if ph, _ := s.photo(bg, custom.ID); ph.DeletedAt == nil {
		t.Fatal("custom photo goes with its banner")
	}
	if err := s.restore(bg, "block", b.ID); err != nil {
		t.Fatal(err)
	}
	if ph, _ := s.photo(bg, custom.ID); ph.DeletedAt != nil {
		t.Fatal("custom photo must be back")
	}
}

func TestTrashPhotoClearsCoverAndBanner(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	ph := uploadTestPhoto(t, s, p.ID, "gallery")
	s.setCover(bg, p.ID, ph.ID)
	b, _ := s.addBlock(bg, p.ID, BlockBanner, BannerData{PhotoID: ph.ID})
	if err := s.trashPhoto(bg, ph.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, p.ID)
	if got.CoverPhotoID != nil {
		t.Fatal("cover must be cleared")
	}
	bs, _ := s.blocks(bg, p.ID)
	for _, x := range bs {
		if x.ID == b.ID {
			var d BannerData
			json.Unmarshal(x.Data, &d)
			if d.PhotoID != 0 {
				t.Fatalf("banner photo %d", d.PhotoID)
			}
		}
	}
}

func TestTrashListShowsOneItemPerAction(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	mk(t, s, a.ID, "werk", "B")
	s.trashPage(bg, a.ID)
	items, err := s.trash(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != "page" || items[0].Title != "A" {
		t.Fatalf("%+v", items)
	}
	if got := items[0].PurgeAt.Sub(items[0].DeletedAt); got != 30*day {
		t.Fatalf("purge after %v", got)
	}
}

func TestRestoreRefusesBlockOfTrashedPage(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	bs, _ := s.blocks(bg, p.ID)
	s.trashBlock(bg, bs[1].ID)
	s.trashPage(bg, p.ID)
	if err := s.restore(bg, "block", bs[1].ID); err == nil {
		t.Fatal("want error: restore the page first")
	}
	items, _ := s.trash(bg)
	for _, it := range items {
		if it.Kind == "block" {
			t.Fatal("blocks of a trashed page are not listed")
		}
	}
}

func fileCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&n)
	return n
}

func TestSweepRemovesAfter30Days(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	ph := uploadTestPhoto(t, s, p.ID, "gallery")
	var path string
	s.db.QueryRow(`SELECT path FROM files WHERE photo_id = ? AND width = 0`, ph.ID).Scan(&path)
	s.trashPage(bg, p.ID)

	advance(s, 29*day)
	rep, err := s.sweep(bg)
	if err != nil || rep.TrashPurged != 0 {
		t.Fatalf("day 29: %+v %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(s.files.root, path)); err != nil {
		t.Fatalf("file must still exist on day 29: %v", err)
	}

	s.now = func() time.Time { return time.Unix(1_800_000_000, 0).Add(31 * day) }
	rep, err = s.sweep(bg)
	if err != nil || rep.TrashPurged < 1 || rep.FilesRemoved < 2 {
		t.Fatalf("day 31: %+v %v", rep, err)
	}
	if _, err := s.page(bg, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("page row must be gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.files.root, path)); !os.IsNotExist(err) {
		t.Fatalf("file must be gone: %v", err)
	}
	if n := fileCount(t, s); n != 0 {
		t.Fatalf("%d file rows left", n)
	}
}

func TestSweepPurgesSingleTrashedPhoto(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	keep := uploadTestPhoto(t, s, p.ID, "gallery")
	drop := uploadTestPhoto(t, s, p.ID, "gallery")
	s.trashPhoto(bg, drop.ID)
	advance(s, 31*day)
	if _, err := s.sweep(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.photo(bg, drop.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dropped photo row: %v", err)
	}
	if _, err := s.photo(bg, keep.ID); err != nil {
		t.Fatalf("kept photo: %v", err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM files WHERE photo_id = ?`, keep.ID).Scan(&n)
	if n == 0 {
		t.Fatal("kept photo lost its files")
	}
}

func TestSweepSurvivesMissingFile(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "P")
	ph := uploadTestPhoto(t, s, p.ID, "gallery")
	var path string
	s.db.QueryRow(`SELECT path FROM files WHERE photo_id = ? AND width = 0`, ph.ID).Scan(&path)
	os.Remove(filepath.Join(s.files.root, path))
	s.trashPage(bg, p.ID)
	advance(s, 31*day)
	rep, err := s.sweep(bg)
	if err != nil {
		t.Fatalf("sweep must skip a missing file: %v", err)
	}
	if rep.FilesMissing != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestSweepTrimsViewsAfter90Days(t *testing.T) {
	s := newTestStore(t)
	now := s.now().Unix()
	old := now - 91*86400
	for _, ts := range []int64{old, now} {
		if _, err := s.db.Exec(`INSERT INTO views(ts, path, client_kind, referrer, visitor_hash) VALUES (?, '/', 'person', 'example.org', 'h')`, ts); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.sweep(bg)
	if err != nil || rep.ViewsTrimmed != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	var oldHash, newHash *string
	s.db.QueryRow(`SELECT visitor_hash FROM views WHERE ts = ?`, old).Scan(&oldHash)
	s.db.QueryRow(`SELECT visitor_hash FROM views WHERE ts = ?`, now).Scan(&newHash)
	if oldHash != nil || newHash == nil {
		t.Fatalf("old=%v new=%v", oldHash, newHash)
	}
}

func TestSweepRemovesExpiredSessionsAndInvites(t *testing.T) {
	s := newTestStore(t)
	now := s.now().Unix()
	s.db.Exec(`INSERT INTO users(id, name, created_at) VALUES (1, 'u', 0)`)
	s.db.Exec(`INSERT INTO sessions(user_id, token_hash, created_at, expires_at) VALUES (1, 'a', 0, ?)`, now-10)
	s.db.Exec(`INSERT INTO sessions(user_id, token_hash, created_at, expires_at) VALUES (1, 'b', 0, ?)`, now+1000)
	s.db.Exec(`INSERT INTO invites(user_id, token_hash, expires_at) VALUES (1, 'i1', ?)`, now-10)
	s.db.Exec(`INSERT INTO invites(user_id, token_hash, expires_at) VALUES (1, 'i2', ?)`, now+1000)
	rep, err := s.sweep(bg)
	if err != nil || rep.SessionsRemoved != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	var sessions, invites int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	s.db.QueryRow(`SELECT COUNT(*) FROM invites`).Scan(&invites)
	if sessions != 1 || invites != 1 {
		t.Fatalf("sessions=%d invites=%d", sessions, invites)
	}
}
