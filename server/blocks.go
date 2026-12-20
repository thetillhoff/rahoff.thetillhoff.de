package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	BlockBanner = "banner"
	BlockText   = "text"
	BlockPhotos = "photos"
	BlockGrid   = "grid"
	BlockCard   = "card"
)

type Block struct {
	ID, PageID int64
	Type       string
	Position   int
	Data       json.RawMessage
	DeletedAt  *time.Time
}

type BannerData struct {
	PhotoID int64  `json:"photo_id"`
	Caption string `json:"caption"`
}

type TextData struct {
	HTML string `json:"html"`
}

type PhotosData struct{}

type GridData struct {
	Desktop int     `json:"desktop"`
	Phone   int     `json:"phone"`
	Align   string  `json:"align"`
	Source  string  `json:"source"`
	PageIDs []int64 `json:"page_ids"`
}

type CardData struct {
	PageID int64 `json:"page_id"`
}

// defaultBlocks are the blocks of a new page. The data is normalised on insert.
// A werk has the blocks photos, execution (text), description (text), in this order. A category has text and a grid of its subpages.
func defaultBlocks(layout string) []Block {
	empty := json.RawMessage(`{}`)
	switch layout {
	case LayoutCategory:
		return []Block{{Type: BlockText, Data: empty}, {Type: BlockGrid, Data: empty}}
	case LayoutWerk:
		return []Block{{Type: BlockPhotos, Data: empty}, {Type: BlockText, Data: empty}, {Type: BlockText, Data: empty}}
	}
	return []Block{{Type: BlockText, Data: empty}}
}

// normalizeBlockData decodes strictly, fills defaults, validates, and returns the canonical JSON.
func normalizeBlockData(typ string, data any) (json.RawMessage, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out any
	switch typ {
	case BlockBanner:
		var d BannerData
		if err := dec.Decode(&d); err != nil {
			return nil, invalid(err.Error())
		}
		d.Caption = strings.TrimSpace(d.Caption)
		if len(d.Caption) > 300 {
			return nil, invalid("caption too long")
		}
		out = d
	case BlockText:
		var d TextData
		if err := dec.Decode(&d); err != nil {
			return nil, invalid(err.Error())
		}
		d.HTML = sanitizeHTML(d.HTML)
		out = d
	case BlockPhotos:
		var d PhotosData
		if err := dec.Decode(&d); err != nil {
			return nil, invalid(err.Error())
		}
		out = d
	case BlockGrid:
		var d GridData
		if err := dec.Decode(&d); err != nil {
			return nil, invalid(err.Error())
		}
		if d.Desktop == 0 {
			d.Desktop = 3
		}
		if d.Phone == 0 {
			d.Phone = 2
		}
		if d.Align == "" {
			d.Align = "left"
		}
		if d.Source == "" {
			d.Source = "children"
		}
		if d.Desktop < 2 || d.Desktop > 4 || d.Phone < 1 || d.Phone > 2 {
			return nil, invalid("invalid grid columns")
		}
		if d.Align != "left" && d.Align != "center" {
			return nil, invalid("invalid grid alignment")
		}
		if d.Source != "children" && d.Source != "picked" && d.Source != "photos" {
			return nil, invalid("invalid grid source")
		}
		out = d
	case BlockCard:
		var d CardData
		if err := dec.Decode(&d); err != nil {
			return nil, invalid(err.Error())
		}
		if d.PageID <= 0 {
			return nil, invalid("card needs a page")
		}
		out = d
	default:
		return nil, invalid(fmt.Sprintf("unknown block type %q", typ))
	}
	return json.Marshal(out)
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) addBlockTx(ctx context.Context, tx execer, pageID int64, typ string, data any) (Block, error) {
	norm, err := normalizeBlockData(typ, data)
	if err != nil {
		return Block{}, err
	}
	var pos int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocks WHERE page_id = $1 AND deleted_at IS NULL`, pageID).Scan(&pos); err != nil {
		return Block{}, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO blocks(page_id, type, position, data) VALUES ($1, $2, $3, $4) RETURNING id`, pageID, typ, pos, string(norm)).Scan(&id); err != nil {
		return Block{}, err
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return Block{}, err
	}
	return Block{ID: id, PageID: pageID, Type: typ, Position: pos, Data: norm}, nil
}

func (s *Store) addBlock(ctx context.Context, pageID int64, typ string, data any) (Block, error) {
	return s.addBlockTx(ctx, s.db, pageID, typ, data)
}

func (s *Store) updateBlock(ctx context.Context, id int64, data any) error {
	var pageID int64
	var typ string
	err := s.db.QueryRowContext(ctx, `SELECT page_id, type FROM blocks WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&pageID, &typ)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	norm, err := normalizeBlockData(typ, data)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE blocks SET data = $1 WHERE id = $2`, string(norm), id); err != nil {
		return err
	}
	return s.touch(ctx, s.db, pageID)
}

func (s *Store) blocks(ctx context.Context, pageID int64) ([]Block, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, page_id, type, position, data FROM blocks WHERE page_id = $1 AND deleted_at IS NULL ORDER BY position`, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Block
	for rows.Next() {
		var b Block
		var data string
		if err := rows.Scan(&b.ID, &b.PageID, &b.Type, &b.Position, &data); err != nil {
			return nil, err
		}
		b.Data = json.RawMessage(data)
		out = append(out, b)
	}
	return out, rows.Err()
}

// reorderBlocks needs exactly the live blocks of the page, each once.
func (s *Store) reorderBlocks(ctx context.Context, pageID int64, ids []int64) error {
	current, err := s.blocks(ctx, pageID)
	if err != nil {
		return err
	}
	if len(ids) != len(current) {
		return invalid("block order must list every block of the page")
	}
	have := map[int64]bool{}
	for _, b := range current {
		have[b.ID] = true
	}
	for _, id := range ids {
		if !have[id] {
			return invalid("block order has an unknown or repeated block")
		}
		delete(have, id)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE blocks SET position = $1 WHERE id = $2`, i, id); err != nil {
			return err
		}
	}
	if err := s.touch(ctx, tx, pageID); err != nil {
		return err
	}
	return tx.Commit()
}
