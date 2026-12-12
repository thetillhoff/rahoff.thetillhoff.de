package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

const (
	executionHeading   = "<h2>Abgebildete Ausführung</h2>"
	descriptionHeading = "<h2>Beschreibung</h2>"
)

// normalizeLayouts brings the blocks of every page with a fixed layout into that layout. It runs once, after
// the migration that introduced layouts. Blocks that do not fit go to the trash, so the editor can still read them.
func normalizeLayouts(db *sql.DB) error {
	const name = "0008_normalize_layouts"
	var done int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, name).Scan(&done); err != nil || done > 0 {
		return err
	}
	ctx := context.Background()
	s := newStore(db, nil)
	rows, err := db.Query(`SELECT ` + pageColumns + ` FROM pages ORDER BY id`)
	if err != nil {
		return err
	}
	var pages []Page
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			rows.Close()
			return err
		}
		pages = append(pages, p)
	}
	rows.Close()
	for _, p := range pages {
		if p.fixedLayout() {
			if err := s.normalizePageBlocks(ctx, p); err != nil {
				return err
			}
		}
	}
	_, err = db.Exec(`INSERT INTO schema_migrations(name) VALUES (?)`, name)
	return err
}

func textOf(b Block) string {
	var d TextData
	json.Unmarshal(b.Data, &d)
	return d.HTML
}

func (s *Store) normalizePageBlocks(ctx context.Context, p Page) error {
	blocks, err := s.blocks(ctx, p.ID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keepType := BlockGrid
	if p.Layout == LayoutWerk {
		keepType = BlockPhotos
	}
	var texts []string
	var keep *Block
	var order []int64
	for i := range blocks {
		b := blocks[i]
		switch {
		case b.Type == BlockText:
			texts = append(texts, textOf(b))
			if len(texts) == 1 {
				order = append(order, b.ID)
			} else if _, err := tx.ExecContext(ctx, `DELETE FROM blocks WHERE id = ?`, b.ID); err != nil { // its text lives on in the kept blocks
				return err
			}
		case b.Type == keepType && keep == nil:
			keep = &blocks[i]
		case b.Type == BlockPhotos: // no data of its own: the photos belong to the page
			if _, err := tx.ExecContext(ctx, `DELETE FROM blocks WHERE id = ?`, b.ID); err != nil {
				return err
			}
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE blocks SET deleted_at = ? WHERE id = ?`, s.now().Unix(), b.ID); err != nil {
				return err
			}
		}
	}
	empty := json.RawMessage(`{}`)
	var first, second string
	if p.Layout == LayoutWerk {
		first, second = splitWerkText(strings.Join(texts, ""))
		if len(texts) >= 2 && !strings.Contains(texts[0]+texts[1], descriptionHeading) {
			first, second = texts[0], strings.Join(texts[1:], "")
		}
	} else {
		first = strings.Join(texts, "")
	}
	setText := func(id int64, html string) error {
		norm, err := normalizeBlockData(BlockText, TextData{HTML: html})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE blocks SET data = ? WHERE id = ?`, string(norm), id)
		return err
	}
	ensure := func(typ string) (int64, error) {
		b, err := s.addBlockTx(ctx, tx, p.ID, typ, empty)
		return b.ID, err
	}
	var seq []int64
	if p.Layout == LayoutWerk {
		var photosID int64
		if keep != nil {
			photosID = keep.ID
		} else if photosID, err = ensure(BlockPhotos); err != nil {
			return err
		}
		t1, err := ensureText(order, 0, ensure)
		if err != nil {
			return err
		}
		t2, err := ensure(BlockText)
		if err != nil {
			return err
		}
		if err := setText(t1, first); err != nil {
			return err
		}
		if err := setText(t2, second); err != nil {
			return err
		}
		seq = []int64{photosID, t1, t2}
	} else {
		t1, err := ensureText(order, 0, ensure)
		if err != nil {
			return err
		}
		if err := setText(t1, first); err != nil {
			return err
		}
		var gridID int64
		norm, _ := normalizeBlockData(BlockGrid, GridData{})
		if keep != nil {
			gridID = keep.ID
			if _, err := tx.ExecContext(ctx, `UPDATE blocks SET data = ? WHERE id = ?`, string(norm), gridID); err != nil {
				return err
			}
		} else if gridID, err = ensure(BlockGrid); err != nil {
			return err
		}
		seq = []int64{t1, gridID}
	}
	if err := writeBlockPositions(ctx, tx, seq); err != nil {
		return err
	}
	return tx.Commit()
}

func ensureText(order []int64, i int, ensure func(string) (int64, error)) (int64, error) {
	if i < len(order) {
		return order[i], nil
	}
	return ensure(BlockText)
}

// splitWerkText splits the text of an old werk page at the heading "Beschreibung" and drops the two headings: the layout prints them.
func splitWerkText(all string) (execution, description string) {
	before, after, found := strings.Cut(all, descriptionHeading)
	if !found {
		return "", strings.TrimPrefix(all, executionHeading)
	}
	return strings.TrimPrefix(before, executionHeading), after
}
