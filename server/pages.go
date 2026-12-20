package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrCycle     = errors.New("a page cannot move below itself")
	ErrRoot      = errors.New("the start page cannot be moved, hidden or deleted")
	ErrBadSymbol = invalid("the symbol must be one emoji")
	// ErrPageNameTaken: the address (path) of the page is used by another page.
	ErrPageNameTaken = errors.New("a page with this name exists on this level")
)

// reservedTopSlugs are the first path segments that belong to fixed routes.
var reservedTopSlugs = map[string]bool{"edit": true, "api": true, "static": true, "media": true, "login": true, "invite": true, "healthz": true}

const (
	LayoutWerk     = "werk"     // fixed: photos, execution, description
	LayoutCategory = "category" // fixed: text and the subpages
	LayoutFree     = "free"     // blocks in any order
)

// takesSubpages is true for the start page and the categories.
func (p Page) takesSubpages() bool { return p.ID == 1 || p.Layout == LayoutCategory }

// fixedLayout is true when the blocks of the page are not the editor's to add, move or remove.
func (p Page) fixedLayout() bool { return p.Layout == LayoutWerk || p.Layout == LayoutCategory }

type Page struct {
	ID            int64
	ParentID      *int64
	Layout, Title string
	Slug          string
	Path          string // absolute address, unique among live pages
	Icon          string // one emoji for the main menu, or empty
	Position      int
	Visible       bool
	CoverPhotoID  *int64
	UpdatedAt     int64
	DeletedAt     *time.Time
}

type TreeNode struct {
	Page     Page
	Children []TreeNode
}

const pageColumns = `id, parent_id, layout, title, slug, path, position, visible, cover_photo_id, updated_at, deleted_at, icon`

type rowScanner interface{ Scan(dest ...any) error }

func scanPage(r rowScanner) (Page, error) {
	var p Page
	var parent, cover, deleted sql.NullInt64
	if err := r.Scan(&p.ID, &parent, &p.Layout, &p.Title, &p.Slug, &p.Path, &p.Position, &p.Visible, &cover, &p.UpdatedAt, &deleted, &p.Icon); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Page{}, ErrNotFound
		}
		return Page{}, err
	}
	if parent.Valid {
		p.ParentID = &parent.Int64
	}
	if cover.Valid {
		p.CoverPhotoID = &cover.Int64
	}
	if deleted.Valid {
		t := time.Unix(deleted.Int64, 0)
		p.DeletedAt = &t
	}
	return p, nil
}

// requireFreeLayout refuses a change of the block structure of a page with a fixed layout.
func (s *Store) requireFreeLayout(ctx context.Context, pageID int64) error {
	p, err := s.page(ctx, pageID)
	if err != nil {
		return err
	}
	if p.fixedLayout() {
		return invalid("the layout of this page is fixed")
	}
	return nil
}

func (s *Store) pageByPath(ctx context.Context, path string) (Page, error) {
	return scanPage(s.db.QueryRowContext(ctx, `SELECT `+pageColumns+` FROM pages WHERE path = $1 AND deleted_at IS NULL`, path))
}

// childPath is the address of a page with the given title below parent. It refuses a name that a fixed route owns.
func childPath(parent Page, title string) (slug, path string, err error) {
	slug = slugify(title)
	if parent.ID == 1 {
		if reservedTopSlugs[slug] {
			return "", "", ErrPageNameTaken
		}
		return slug, "/" + slug, nil
	}
	return slug, parent.Path + "/" + slug, nil
}

// pathFree fails with ErrPageNameTaken when another live page has the path.
func pathFree(ctx context.Context, tx *sql.Tx, path string, except int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pages WHERE path = $1 AND deleted_at IS NULL AND id <> $2`, path, except).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrPageNameTaken
	}
	return nil
}

// repath sets the path of the page and of every page below it, trashed ones included, from the slugs.
func repath(ctx context.Context, tx *sql.Tx, id int64, path string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET path = $1 WHERE id = $2`, path, id); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, slug FROM pages WHERE parent_id = $1`, id)
	if err != nil {
		return err
	}
	type child struct {
		id   int64
		slug string
	}
	var kids []child
	for rows.Next() {
		var c child
		if err := rows.Scan(&c.id, &c.slug); err != nil {
			rows.Close()
			return err
		}
		kids = append(kids, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range kids {
		if err := repath(ctx, tx, c.id, strings.TrimSuffix(path, "/")+"/"+c.slug); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) page(ctx context.Context, id int64) (Page, error) {
	return scanPage(s.db.QueryRowContext(ctx, `SELECT `+pageColumns+` FROM pages WHERE id = $1`, id))
}

// createPage adds a hidden page at the end of the parent's children.
func (s *Store) createPage(ctx context.Context, parentID int64, layout, title string) (Page, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Page{}, invalid("empty title")
	}
	parent, err := s.page(ctx, parentID)
	if err != nil {
		return Page{}, err
	}
	if parent.DeletedAt != nil {
		return Page{}, ErrNotFound
	}
	if layout != LayoutWerk && layout != LayoutCategory && layout != LayoutFree {
		return Page{}, invalid("unknown layout")
	}
	if !parent.takesSubpages() {
		return Page{}, invalid("only a category takes subpages")
	}
	slug, path, err := childPath(parent, title)
	if err != nil {
		return Page{}, err
	}
	var next int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pages WHERE parent_id = $1 AND deleted_at IS NULL`, parentID).Scan(&next); err != nil {
		return Page{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	if err := pathFree(ctx, tx, path, 0); err != nil {
		return Page{}, err
	}
	var id int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO pages(parent_id, layout, title, slug, path, position, visible, updated_at) VALUES ($1, $2, $3, $4, $5, $6, FALSE, $7) RETURNING id`,
		parentID, layout, title, slug, path, next, s.now().Unix()).Scan(&id)
	if err != nil {
		return Page{}, err
	}
	for _, b := range defaultBlocks(layout) {
		if _, err := s.addBlockTx(ctx, tx, id, b.Type, b.Data); err != nil {
			return Page{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Page{}, err
	}
	return s.page(ctx, id)
}

func (s *Store) children(ctx context.Context, id int64, includeHidden bool) ([]Page, error) {
	q := `SELECT ` + pageColumns + ` FROM pages WHERE parent_id = $1 AND deleted_at IS NULL`
	if !includeHidden {
		q += ` AND visible`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Page
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) touch(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64) error {
	_, err := exec.ExecContext(ctx, `UPDATE pages SET updated_at = $1 WHERE id = $2`, s.now().Unix(), id)
	return err
}

func (s *Store) setVisible(ctx context.Context, id int64, v bool) error {
	if id == 1 {
		return ErrRoot
	}
	res, err := s.db.ExecContext(ctx, `UPDATE pages SET visible = $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`, v, s.now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// setIcon sets the symbol before the name in the main menu. An empty symbol removes it.
func (s *Store) setIcon(ctx context.Context, id int64, icon string) error {
	icon = strings.TrimSpace(icon)
	if utf8.RuneCountInString(icon) > 8 {
		return ErrBadSymbol
	}
	for _, r := range icon {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("<>&\"'", r) {
			return ErrBadSymbol
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE pages SET icon = $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`, icon, s.now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) setTitle(ctx context.Context, id int64, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return invalid("empty title")
	}
	cur, err := s.page(ctx, id)
	if err != nil {
		return err
	}
	if cur.DeletedAt != nil {
		return ErrNotFound
	}
	if id == 1 {
		_, err = s.db.ExecContext(ctx, `UPDATE pages SET title = $1, updated_at = $2 WHERE id = 1`, title, s.now().Unix())
		return err
	}
	parent, err := s.page(ctx, *cur.ParentID)
	if err != nil {
		return err
	}
	slug, path, err := childPath(parent, title)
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
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET title = $1, slug = $2, updated_at = $3 WHERE id = $4`, title, slug, s.now().Unix(), id); err != nil {
		return err
	}
	if err := repath(ctx, tx, id, path); err != nil {
		return err
	}
	return tx.Commit()
}

// ancestors returns the chain from the root down to the parent of id.
func (s *Store) ancestors(ctx context.Context, id int64) ([]Page, error) {
	var chain []Page
	cur, err := s.page(ctx, id)
	if err != nil {
		return nil, err
	}
	for cur.ParentID != nil {
		cur, err = s.page(ctx, *cur.ParentID)
		if err != nil {
			return nil, err
		}
		chain = append([]Page{cur}, chain...)
	}
	return chain, nil
}

// isPublic is true when the page and every ancestor is visible and not in the trash.
func (s *Store) isPublic(ctx context.Context, id int64) (bool, error) {
	cur, err := s.page(ctx, id)
	if err != nil {
		return false, err
	}
	for {
		if !cur.Visible || cur.DeletedAt != nil {
			return false, nil
		}
		if cur.ParentID == nil {
			return cur.ID == 1, nil
		}
		if cur, err = s.page(ctx, *cur.ParentID); err != nil {
			return false, err
		}
	}
}

// subtree returns the page and all its descendants that are not in the trash.
func (s *Store) subtree(ctx context.Context, id int64) ([]Page, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH RECURSIVE sub(id) AS (
  SELECT id FROM pages WHERE id = $1 AND deleted_at IS NULL
  UNION ALL
  SELECT p.id FROM pages p JOIN sub ON p.parent_id = sub.id WHERE p.deleted_at IS NULL
)
SELECT `+pageColumns+` FROM pages WHERE id IN (SELECT id FROM sub) ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Page
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) tree(ctx context.Context) (TreeNode, error) {
	root, err := s.page(ctx, 1)
	if err != nil {
		return TreeNode{}, err
	}
	var build func(p Page) (TreeNode, error)
	build = func(p Page) (TreeNode, error) {
		n := TreeNode{Page: p}
		kids, err := s.children(ctx, p.ID, true)
		if err != nil {
			return n, err
		}
		for _, k := range kids {
			c, err := build(k)
			if err != nil {
				return n, err
			}
			n.Children = append(n.Children, c)
		}
		return n, nil
	}
	return build(root)
}

// movePage re-parents a page and keeps the positions of both parents dense (0..n-1).
func (s *Store) movePage(ctx context.Context, id, newParentID int64, position int) error {
	if id == 1 {
		return ErrRoot
	}
	cur, err := s.page(ctx, id)
	if err != nil {
		return err
	}
	if cur.DeletedAt != nil {
		return ErrNotFound
	}
	np, err := s.page(ctx, newParentID)
	if err != nil {
		return err
	}
	if np.DeletedAt != nil {
		return ErrNotFound
	}
	if !np.takesSubpages() {
		return invalid("only a category takes subpages")
	}
	sub, err := s.subtree(ctx, id)
	if err != nil {
		return err
	}
	for _, p := range sub {
		if p.ID == newParentID {
			return ErrCycle
		}
	}
	path := strings.TrimSuffix(np.Path, "/") + "/" + cur.Slug
	if np.ID == 1 && reservedTopSlugs[cur.Slug] {
		return ErrPageNameTaken
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := pathFree(ctx, tx, path, id); err != nil {
		return err
	}
	siblings, err := childIDs(ctx, tx, newParentID, id)
	if err != nil {
		return err
	}
	if position < 0 {
		position = 0
	}
	if position > len(siblings) {
		position = len(siblings)
	}
	siblings = append(siblings[:position], append([]int64{id}, siblings[position:]...)...)
	if _, err := tx.ExecContext(ctx, `UPDATE pages SET parent_id = $1 WHERE id = $2`, newParentID, id); err != nil {
		return err
	}
	if err := repath(ctx, tx, id, path); err != nil {
		return err
	}
	if err := writePositions(ctx, tx, siblings); err != nil {
		return err
	}
	if cur.ParentID != nil && *cur.ParentID != newParentID {
		old, err := childIDs(ctx, tx, *cur.ParentID, id)
		if err != nil {
			return err
		}
		if err := writePositions(ctx, tx, old); err != nil {
			return err
		}
	}
	if err := s.touch(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// childIDs lists the live children of parent in order, without `except`.
func childIDs(ctx context.Context, tx *sql.Tx, parent, except int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM pages WHERE parent_id = $1 AND deleted_at IS NULL AND id <> $2 ORDER BY position`, parent, except)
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

func writePositions(ctx context.Context, tx *sql.Tx, ids []int64) error {
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE pages SET position = $1 WHERE id = $2`, i, id); err != nil {
			return err
		}
	}
	return nil
}
