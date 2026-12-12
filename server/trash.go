package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
)

const trashRetention = 30 * 24 * time.Hour

type TrashItem struct {
	Kind      string // page, block or photo
	ID        int64
	PageID    int64 // the page itself, or the page of the block or photo
	Title     string
	PageTitle string
	DeletedAt time.Time
	PurgeAt   time.Time
}

type SweepReport struct {
	TrashPurged, FilesRemoved, FilesMissing, ViewsTrimmed, SessionsRemoved int
}

// trashPage moves the page and its whole subtree to the trash and returns the number of pages.
func (s *Store) trashPage(ctx context.Context, id int64) (int, error) {
	if id == 1 {
		return 0, ErrRoot
	}
	p, err := s.page(ctx, id)
	if err != nil {
		return 0, err
	}
	if p.DeletedAt != nil {
		return 0, ErrNotFound
	}
	sub, err := s.subtree(ctx, id)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	for _, sp := range sub {
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET deleted_at = ?, updated_at = ? WHERE id = ?`, now, now, sp.ID); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE page_id = ?`, sp.ID); err != nil {
			return 0, err
		}
	}
	if p.ParentID != nil {
		rest, err := childIDs(ctx, tx, *p.ParentID, id)
		if err != nil {
			return 0, err
		}
		if err := writePositions(ctx, tx, rest); err != nil {
			return 0, err
		}
	}
	return len(sub), tx.Commit()
}

func (s *Store) liveBlockIDs(ctx context.Context, tx *sql.Tx, pageID, except int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM blocks WHERE page_id = ? AND deleted_at IS NULL AND id <> ? ORDER BY position, id`, pageID, except)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func writeBlockPositions(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE blocks SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return nil
}

// densifyPhotos renumbers the live gallery photos of a page from 0.
func densifyPhotos(ctx context.Context, tx *sql.Tx, pageID int64) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM photos WHERE page_id = ? AND role = 'gallery' AND deleted_at IS NULL ORDER BY position, id`, pageID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE photos SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return nil
}

// trashBlock trashes the block. A photos block takes the gallery photos with it, a banner its custom photo.
func (s *Store) trashBlock(ctx context.Context, id int64) error {
	var pageID int64
	var typ, data string
	err := s.db.QueryRowContext(ctx, `SELECT page_id, type, data FROM blocks WHERE id = ? AND deleted_at IS NULL`, id).Scan(&pageID, &typ, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE blocks SET deleted_at = ? WHERE id = ?`, now, id); err != nil {
		return err
	}
	switch typ {
	case BlockPhotos:
		_, err = tx.ExecContext(ctx,
			`UPDATE photos SET deleted_at = ?, deleted_with_block = ? WHERE page_id = ? AND role = 'gallery' AND deleted_at IS NULL`, now, id, pageID)
	case BlockBanner:
		var d BannerData
		if err = json.Unmarshal([]byte(data), &d); err == nil && d.PhotoID > 0 {
			_, err = tx.ExecContext(ctx,
				`UPDATE photos SET deleted_at = ?, deleted_with_block = ? WHERE id = ? AND role = 'custom' AND deleted_at IS NULL`, now, id, d.PhotoID)
		}
	}
	if err != nil {
		return err
	}
	rest, err := s.liveBlockIDs(ctx, tx, pageID, id)
	if err != nil {
		return err
	}
	if err := writeBlockPositions(ctx, tx, rest); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return err
	}
	return tx.Commit()
}

// trashPhoto trashes one photo and clears the cover and the banners that show it.
func (s *Store) trashPhoto(ctx context.Context, id int64) error {
	p, err := s.photo(ctx, id)
	if err != nil {
		return err
	}
	if p.DeletedAt != nil {
		return ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET deleted_at = ? WHERE id = ?`, s.now().Unix(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET cover_photo_id = NULL WHERE cover_photo_id = ?`, id); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, data FROM blocks WHERE page_id = ? AND type = 'banner' AND deleted_at IS NULL`, p.PageID)
	if err != nil {
		return err
	}
	type upd struct {
		id   int64
		data string
	}
	var updates []upd
	for rows.Next() {
		var bid int64
		var data string
		if err := rows.Scan(&bid, &data); err != nil {
			rows.Close()
			return err
		}
		var d BannerData
		if json.Unmarshal([]byte(data), &d) == nil && d.PhotoID == id {
			d.PhotoID = 0
			b, _ := json.Marshal(d)
			updates = append(updates, upd{bid, string(b)})
		}
	}
	rows.Close()
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE blocks SET data = ? WHERE id = ?`, u.data, u.id); err != nil {
			return err
		}
	}
	if err := densifyPhotos(ctx, tx, p.PageID); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, p.PageID); err != nil {
		return err
	}
	return tx.Commit()
}

// trash lists what he can restore. A page that went with its parent is not listed on its own.
func (s *Store) trash(ctx context.Context) ([]TrashItem, error) {
	var items []TrashItem
	add := func(query string, kind string) error {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it TrashItem
			var del int64
			var pageTitle sql.NullString
			if err := rows.Scan(&it.ID, &it.Title, &pageTitle, &del, &it.PageID); err != nil {
				return err
			}
			it.Kind, it.PageTitle = kind, pageTitle.String
			it.DeletedAt = time.Unix(del, 0)
			it.PurgeAt = it.DeletedAt.Add(trashRetention)
			items = append(items, it)
		}
		return rows.Err()
	}
	if err := add(`
SELECT p.id, p.title, par.title, p.deleted_at, p.id FROM pages p LEFT JOIN pages par ON par.id = p.parent_id
WHERE p.deleted_at IS NOT NULL AND (par.id IS NULL OR par.deleted_at IS NULL OR par.deleted_at <> p.deleted_at)`, "page"); err != nil {
		return nil, err
	}
	if err := add(`
SELECT b.id, b.type, pg.title, b.deleted_at, b.page_id FROM blocks b JOIN pages pg ON pg.id = b.page_id
WHERE b.deleted_at IS NOT NULL AND pg.deleted_at IS NULL`, "block"); err != nil {
		return nil, err
	}
	if err := add(`
SELECT ph.id, 'photo', pg.title, ph.deleted_at, ph.page_id FROM photos ph JOIN pages pg ON pg.id = ph.page_id
WHERE ph.deleted_at IS NOT NULL AND ph.deleted_with_block IS NULL AND pg.deleted_at IS NULL`, "photo"); err != nil {
		return nil, err
	}
	for i := 1; i < len(items); i++ { // newest first
		for j := i; j > 0 && items[j].DeletedAt.After(items[j-1].DeletedAt); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
	return items, nil
}

func (s *Store) restore(ctx context.Context, kind string, id int64) error {
	switch kind {
	case "page":
		return s.restorePage(ctx, id)
	case "block":
		return s.restoreBlock(ctx, id)
	case "photo":
		return s.restorePhoto(ctx, id)
	}
	return fmt.Errorf("unknown trash kind %q", kind)
}

func (s *Store) restorePage(ctx context.Context, id int64) error {
	p, err := s.page(ctx, id)
	if err != nil {
		return err
	}
	if p.DeletedAt == nil {
		return ErrNotFound
	}
	del := p.DeletedAt.Unix()
	parentPage, err := s.page(ctx, 1)
	if err != nil {
		return err
	}
	hide := true
	if p.ParentID != nil {
		par, err := s.page(ctx, *p.ParentID)
		if err == nil && par.DeletedAt == nil {
			parentPage, hide = par, false
		}
	}
	parent := parentPage.ID
	_, path, err := childPath(parentPage, p.Title)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := pathFree(ctx, tx, path, id); err != nil {
		return err
	}
	var pos int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pages WHERE parent_id = ? AND deleted_at IS NULL`, parent).Scan(&pos); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET parent_id = ?, position = ? WHERE id = ?`, parent, pos, id); err != nil {
		return err
	}
	if err := repath(ctx, tx, id, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
WITH RECURSIVE sub(id) AS (
  SELECT ? UNION ALL SELECT c.id FROM pages c JOIN sub ON c.parent_id = sub.id WHERE c.deleted_at = ?
) UPDATE pages SET deleted_at = NULL, updated_at = ? WHERE id IN (SELECT id FROM sub)`, id, del, s.now().Unix()); err != nil {
		return err
	}
	if hide {
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET visible = 0 WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) restoreBlock(ctx context.Context, id int64) error {
	var pageID int64
	var pos int
	var del sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT page_id, position, deleted_at FROM blocks WHERE id = ?`, id).Scan(&pageID, &pos, &del)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !del.Valid) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.requireFreeLayout(ctx, pageID); err != nil {
		return err
	}
	pg, err := s.page(ctx, pageID)
	if err != nil {
		return err
	}
	if pg.DeletedAt != nil {
		return invalid("restore the page first")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE blocks SET deleted_at = NULL WHERE id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET deleted_at = NULL, deleted_with_block = NULL WHERE deleted_with_block = ?`, id); err != nil {
		return err
	}
	live, err := s.liveBlockIDs(ctx, tx, pageID, id)
	if err != nil {
		return err
	}
	pos = max(0, min(pos, len(live)))
	live = append(live[:pos], append([]int64{id}, live[pos:]...)...)
	if err := writeBlockPositions(ctx, tx, live); err != nil {
		return err
	}
	if err := densifyPhotos(ctx, tx, pageID); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) restorePhoto(ctx context.Context, id int64) error {
	p, err := s.photo(ctx, id)
	if err != nil {
		return err
	}
	if p.DeletedAt == nil {
		return ErrNotFound
	}
	pg, err := s.page(ctx, p.PageID)
	if err != nil {
		return err
	}
	if pg.DeletedAt != nil {
		return invalid("restore the page first")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE photos SET deleted_at = NULL, deleted_with_block = NULL, position = 1000000 WHERE id = ?`, id); err != nil {
		return err
	}
	if err := densifyPhotos(ctx, tx, p.PageID); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, p.PageID); err != nil {
		return err
	}
	return tx.Commit()
}

// sweep removes expired trash with its files, old visitor details, expired sessions and used invites.
func (s *Store) sweep(ctx context.Context) (SweepReport, error) {
	var rep SweepReport
	now := s.now().Unix()
	cutoff := s.now().Add(-trashRetention).Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	const doomedPhotos = `(SELECT id FROM photos WHERE deleted_at < ?1 OR page_id IN (SELECT id FROM pages WHERE deleted_at < ?1))`
	if _, err := tx.ExecContext(ctx, `UPDATE files SET state = 'deleting' WHERE photo_id IN `+doomedPhotos, cutoff); err != nil {
		return rep, err
	}
	for _, q := range []string{
		`DELETE FROM photos WHERE deleted_at < ?1 OR page_id IN (SELECT id FROM pages WHERE deleted_at < ?1)`,
		`DELETE FROM blocks WHERE deleted_at < ?1`,
		`DELETE FROM pages WHERE deleted_at < ?1`,
	} {
		res, err := tx.ExecContext(ctx, q, cutoff)
		if err != nil {
			return rep, err
		}
		n, _ := res.RowsAffected()
		rep.TrashPurged += int(n)
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE views SET visitor_hash = NULL, referrer = NULL WHERE ts < ? AND (visitor_hash IS NOT NULL OR referrer IS NOT NULL)`,
		now-90*86400)
	if err != nil {
		return rep, err
	}
	n, _ := res.RowsAffected()
	rep.ViewsTrimmed = int(n)
	res, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now)
	if err != nil {
		return rep, err
	}
	n, _ = res.RowsAffected()
	rep.SessionsRemoved = int(n)
	if _, err := tx.ExecContext(ctx, `DELETE FROM invites WHERE used_at IS NOT NULL OR expires_at < ?`, now); err != nil {
		return rep, err
	}
	if err := tx.Commit(); err != nil {
		return rep, err
	}
	rep.FilesRemoved, rep.FilesMissing, err = s.purgeFiles(ctx)
	if err != nil {
		return rep, err
	}
	return rep, s.purgeStalePending(ctx, 24*time.Hour)
}

// startSweeper sweeps once at start, then every `every`. A failed run is logged and the next run tries again.
func (s *Store) startSweeper(ctx context.Context, every time.Duration) {
	run := func() {
		rep, err := s.sweep(ctx)
		if err != nil {
			log.Printf("sweep failed: %v (report so far: %+v)", err, rep)
			return
		}
		log.Printf("sweep: %+v", rep)
	}
	go func() {
		run()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()
}
