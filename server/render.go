package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

type PhotoView struct {
	URL, Srcset, Large, Alt, Sizes string
	W, H                           int
	ID                             int64
	MaxW                           int // width of the largest version, for the banner size hint
}

type CardView struct {
	ID               int64
	URL, Title, Meta string
	Hidden           bool // only ever set for editors
	Cover            *PhotoView
}

type GridView struct {
	Classes string
	Cards   []CardView
	Photos  []PhotoView
}

type BlockView struct {
	ID     int64
	Edit   bool // set for editors: the block gets a wrapper with data attributes
	Type   string
	Banner *PhotoView
	// Caption belongs to the banner.
	Caption string
	Text    template.HTML
	Photos  []PhotoView
	Grid    *GridView
	Card    *CardView
}

// Filled is true when the block shows something to a visitor.
func (b BlockView) Filled() bool {
	switch b.Type {
	case BlockBanner:
		return b.Banner != nil
	case BlockText:
		return hasText(string(b.Text))
	case BlockPhotos:
		return len(b.Photos) > 0
	case BlockGrid:
		return b.Grid != nil && (len(b.Grid.Cards) > 0 || len(b.Grid.Photos) > 0)
	case BlockCard:
		return b.Card != nil
	}
	return false
}

func hasText(markup string) bool {
	z := html.NewTokenizer(strings.NewReader(markup))
	for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
		if tt == html.TextToken && strings.TrimSpace(string(z.Text())) != "" {
			return true
		}
	}
	return false
}

func anyFilled(blocks []BlockView) bool {
	for _, b := range blocks {
		if b.Filled() {
			return true
		}
	}
	return false
}

type MenuItem struct {
	URL, Title, Icon string
	Current          bool
}

type PageData struct {
	DocTitle, Description string
	NoIndex               bool
	Menu                  []MenuItem
	Footer                []MenuItem
	Crumbs                []MenuItem
	Page                  *Page
	IsRoot                bool
	Blocks                []BlockView
	Hidden                bool
	HiddenSelf            bool      // the page itself is set to invisible
	HiddenBy              *MenuItem // the nearest invisible page above it
	Empty                 bool      // a visible page without content: the page says so
	Mailto                template.URL
	ContactEmail          string
	Editor                bool
	SessionKey            string
	Stats                 *StatsReport
}

func pagePath(p Page) string {
	return p.Path
}

func mailtoURL(email, subject string) template.URL {
	if subject == "" {
		return template.URL("mailto:" + mailtoAddr(email))
	}
	return template.URL("mailto:" + mailtoAddr(email) + "?subject=" + strings.ReplaceAll(url.QueryEscape(subject), "+", "%20"))
}

// photoView builds the tag data for one photo from its ready versions. sizes tells the browser how wide it will be shown.
func (s *Store) photoView(ctx context.Context, photoID int64, alt, sizes string) (*PhotoView, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT f.width, f.height, p.updated_at FROM files f JOIN photos p ON p.id = f.photo_id
WHERE f.photo_id = ? AND f.state = 'ready' AND f.width > 0 AND p.deleted_at IS NULL ORDER BY f.width`, photoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type ver struct{ w, h int }
	var vers []ver
	var v int64
	for rows.Next() {
		var x ver
		if err := rows.Scan(&x.w, &x.h, &v); err != nil {
			return nil, err
		}
		vers = append(vers, x)
	}
	if len(vers) == 0 {
		return nil, rows.Err()
	}
	u := func(w int) string { return fmt.Sprintf("/media/%d/%d.webp?v=%d", photoID, w, v) }
	pick := func(min int) ver {
		for _, x := range vers {
			if x.w >= min {
				return x
			}
		}
		return vers[len(vers)-1]
	}
	var srcset []string
	for _, x := range vers {
		srcset = append(srcset, fmt.Sprintf("%s %dw", u(x.w), x.w))
	}
	def := pick(800)
	return &PhotoView{
		URL: u(def.w), Srcset: strings.Join(srcset, ", "), Large: u(pick(1600).w),
		Alt: alt, Sizes: sizes, W: def.w, H: def.h, ID: photoID, MaxW: vers[len(vers)-1].w,
	}, nil
}

func (s *Store) galleryViews(ctx context.Context, pageID int64, title, sizes string) ([]PhotoView, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM photos WHERE page_id = ? AND role = 'gallery' AND deleted_at IS NULL ORDER BY position`, pageID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	var out []PhotoView
	for i, id := range ids {
		pv, err := s.photoView(ctx, id, fmt.Sprintf("%s, Foto %d von %d", title, i+1, len(ids)), sizes)
		if err != nil {
			return nil, err
		}
		if pv != nil {
			out = append(out, *pv)
		}
	}
	return out, nil
}

// coverView finds the picture of a card: the chosen cover, else the first photo, else the cover of the first visible subpage.
func (s *Store) coverView(ctx context.Context, p Page, depth int, sizes string) (*PhotoView, error) {
	if p.CoverPhotoID != nil {
		if pv, err := s.photoView(ctx, *p.CoverPhotoID, "", sizes); err != nil || pv != nil {
			return pv, err
		}
	}
	var first int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM photos WHERE page_id = ? AND role = 'gallery' AND deleted_at IS NULL ORDER BY position LIMIT 1`, p.ID).Scan(&first)
	if err == nil {
		if pv, err := s.photoView(ctx, first, "", sizes); err != nil || pv != nil {
			return pv, err
		}
	}
	if p.Layout == LayoutCategory && depth < 3 {
		kids, err := s.children(ctx, p.ID, false)
		if err != nil {
			return nil, err
		}
		for _, k := range kids {
			if pv, err := s.coverView(ctx, k, depth+1, sizes); err != nil || pv != nil {
				return pv, err
			}
		}
	}
	return nil, nil
}

func (s *Store) countPieces(ctx context.Context, p Page) (int, error) {
	kids, err := s.children(ctx, p.ID, false)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range kids {
		if k.Layout == LayoutWerk {
			n++
			continue
		}
		c, err := s.countPieces(ctx, k)
		if err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

func (s *Store) cardView(ctx context.Context, p Page, sizes string) (CardView, error) {
	c := CardView{ID: p.ID, URL: pagePath(p), Title: p.Title}
	var err error
	if c.Cover, err = s.coverView(ctx, p, 0, sizes); err != nil {
		return c, err
	}
	if p.Layout == LayoutCategory {
		n, err := s.countPieces(ctx, p)
		if err != nil {
			return c, err
		}
		if n == 1 {
			c.Meta = "1 Werk"
		} else if n > 1 {
			c.Meta = fmt.Sprintf("%d Werke", n)
		}
	}
	return c, nil
}

func gridSizes(d, p int) string {
	return fmt.Sprintf("(min-width: 44rem) calc(min(100vw, 72rem) / %d), calc(100vw / %d)", d, p)
}

func (s *Store) blockViews(ctx context.Context, p Page, editor bool) ([]BlockView, error) {
	blocks, err := s.blocks(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	var out []BlockView
	for _, b := range blocks {
		bv := BlockView{ID: b.ID, Type: b.Type}
		switch b.Type {
		case BlockBanner:
			var d BannerData
			json.Unmarshal(b.Data, &d)
			bv.Caption = d.Caption
			if d.PhotoID > 0 {
				if bv.Banner, err = s.photoView(ctx, d.PhotoID, firstNonEmpty(d.Caption, p.Title), "100vw"); err != nil {
					return nil, err
				}
			}
		case BlockText:
			var d TextData
			json.Unmarshal(b.Data, &d)
			bv.Text = template.HTML(sanitizeHTML(d.HTML)) // sanitized again: the data may predate a stricter rule
		case BlockPhotos:
			if bv.Photos, err = s.galleryViews(ctx, p.ID, p.Title, "8rem"); err != nil {
				return nil, err
			}
		case BlockGrid:
			var d GridData
			json.Unmarshal(b.Data, &d)
			g := &GridView{Classes: fmt.Sprintf("grid--d%d grid--p%d grid--%s", d.Desktop, d.Phone, d.Align)}
			sizes := gridSizes(d.Desktop, d.Phone)
			switch d.Source {
			case "photos":
				if g.Photos, err = s.galleryViews(ctx, p.ID, p.Title, sizes); err != nil {
					return nil, err
				}
			case "picked":
				for _, id := range d.PageIDs {
					c, ok, err := s.shownCard(ctx, id, sizes, editor)
					if err != nil {
						return nil, err
					}
					if ok {
						g.Cards = append(g.Cards, c)
					}
				}
			default:
				kids, err := s.children(ctx, p.ID, editor)
				if err != nil {
					return nil, err
				}
				for _, k := range kids {
					if footerPaths[k.Path] {
						continue
					}
					c, err := s.cardView(ctx, k, sizes)
					if err != nil {
						return nil, err
					}
					c.Hidden = !k.Visible
					g.Cards = append(g.Cards, c)
				}
			}
			bv.Grid = g
		case BlockCard:
			var d CardData
			json.Unmarshal(b.Data, &d)
			c, ok, err := s.shownCard(ctx, d.PageID, "(min-width: 44rem) 33vw, 100vw", editor)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			bv.Card = &c
		}
		out = append(out, bv)
	}
	return out, nil
}

// shownCard returns the card of a page that the reader may see: visitors only public pages, editors all.
func (s *Store) shownCard(ctx context.Context, id int64, sizes string, editor bool) (CardView, bool, error) {
	pg, err := s.page(ctx, id)
	if err != nil {
		return CardView{}, false, nil
	}
	pub, err := s.isPublic(ctx, id)
	if err != nil || (!pub && (!editor || pg.DeletedAt != nil)) {
		return CardView{}, false, err
	}
	c, err := s.cardView(ctx, pg, sizes)
	c.Hidden = !pub
	return c, err == nil, err
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// excerpt is the plain text of the first text block, cut for the meta description.
func excerpt(blocks []BlockView) string {
	for _, b := range blocks {
		if b.Type != BlockText {
			continue
		}
		var sb strings.Builder
		z := html.NewTokenizer(strings.NewReader(string(b.Text)))
		for tt := z.Next(); tt != html.ErrorToken; tt = z.Next() {
			if tt == html.TextToken {
				sb.WriteString(" " + string(z.Text()))
			}
		}
		text := strings.Join(strings.Fields(sb.String()), " ")
		if r := []rune(text); len(r) > 160 {
			text = strings.TrimSpace(string(r[:160])) + "…"
		}
		if text != "" {
			return text
		}
	}
	return ""
}

// Cloudflare rewrites a literal address in a mailto link to a script-decoded link, and the content security policy blocks that script.
func mailtoAddr(email string) string {
	return strings.ReplaceAll(email, "@", "%40")
}
