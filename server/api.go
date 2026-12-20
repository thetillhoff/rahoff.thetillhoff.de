package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

type handlerFunc func(w http.ResponseWriter, r *http.Request, sess Session)

func (a *App) apiRoutes(mux *router) {
	h := func(f handlerFunc) http.Handler {
		return a.requireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, _ := sessionFrom(r.Context())
			f(w, r, sess)
		}))
	}
	mux.Handle("GET /api/tree", h(a.apiTree))
	mux.Handle("POST /api/pages", h(a.apiCreatePage))
	mux.Handle("GET /api/pages/{id}", h(a.apiGetPage))
	mux.Handle("PATCH /api/pages/{id}", h(a.apiPatchPage))
	mux.Handle("POST /api/pages/{id}/move", h(a.apiMovePage))
	mux.Handle("DELETE /api/pages/{id}", h(a.apiDeletePage))
	mux.Handle("GET /api/pages/{id}/subtree", h(a.apiSubtree))
	mux.Handle("POST /api/pages/{id}/blocks", h(a.apiAddBlock))
	mux.Handle("POST /api/pages/{id}/blocks/order", h(a.apiBlockOrder))
	mux.Handle("PATCH /api/blocks/{id}", h(a.apiPatchBlock))
	mux.Handle("DELETE /api/blocks/{id}", h(a.apiDeleteBlock))
	mux.Handle("POST /api/pages/{id}/photos", h(a.apiUploadPhotos))
	mux.Handle("POST /api/pages/{id}/photos/order", h(a.apiPhotoOrder))
	mux.Handle("PATCH /api/photos/{id}", h(a.apiPatchPhoto))
	mux.Handle("DELETE /api/photos/{id}", h(a.apiDeletePhoto))
	a.userRoutes(mux, h)
	mux.Handle("GET /api/trash", h(a.apiTrash))
	mux.Handle("POST /api/trash/{kind}/{id}/restore", h(a.apiRestore))
}

const generic500 = "Es ist ein Fehler aufgetreten. Bitte erneut versuchen."

// fail maps an error to the status codes of the API. Only unknown errors are logged and become 500.
func (a *App) fail(w http.ResponseWriter, err error) {
	switch {
	case writeLockError(w, err):
	case errors.Is(err, ErrNotFound):
		jsonError(w, 404, "not_found", "Das wurde nicht gefunden.")
	case errors.Is(err, ErrRoot):
		jsonError(w, 400, "root", "Die Startseite kann nicht verschoben, unsichtbar gemacht oder gelöscht werden.")
	case errors.Is(err, ErrCycle):
		jsonError(w, 400, "cycle", "Eine Seite kann nicht unter sich selbst liegen.")
	case errors.Is(err, ErrPageNameTaken):
		jsonError(w, 409, "name_taken", "Auf dieser Ebene gibt es schon eine Seite mit diesem Namen.")
	case errors.Is(err, ErrBadSymbol):
		jsonError(w, 400, "bad_symbol", "Bitte ein einzelnes Emoji eingeben, zum Beispiel 💎.")
	case errors.Is(err, ErrInvalid):
		writeJSON(w, 400, map[string]string{"error": "invalid", "message": "Die Eingabe ist ungültig.", "detail": err.Error()})
	default:
		log.Printf("api: %v", err)
		jsonError(w, 500, "internal", generic500)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		jsonError(w, 400, "bad_request", "Die Anfrage ist ungültig.")
		return false
	}
	return true
}

func idOr404(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := pathID(r, "id")
	if !ok {
		jsonError(w, 404, "not_found", "Das wurde nicht gefunden.")
	}
	return id, ok
}

func pageJSON(p Page) map[string]any {
	return map[string]any{
		"id": p.ID, "parent_id": p.ParentID, "layout": p.Layout, "icon": p.Icon, "title": p.Title, "slug": p.Slug, "url": pagePath(p),
		"position": p.Position, "visible": p.Visible, "cover_photo_id": p.CoverPhotoID, "updated_at": p.UpdatedAt,
	}
}

func blockJSON(b Block) map[string]any {
	return map[string]any{"id": b.ID, "page_id": b.PageID, "type": b.Type, "position": b.Position, "data": b.Data}
}

func photoJSON(p Photo) map[string]any {
	return map[string]any{
		"id": p.ID, "page_id": p.PageID, "role": p.Role, "position": p.Position, "rotation": p.Rotation, "crop": p.Crop,
		"updated_at": p.UpdatedAt, "thumb": fmt.Sprintf("/media/%d/400.webp?v=%d", p.ID, p.UpdatedAt),
	}
}

func (s *Store) block(ctx context.Context, id int64) (Block, error) {
	var b Block
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT id, page_id, type, position, data FROM blocks WHERE id = $1 AND deleted_at IS NULL`, id).
		Scan(&b.ID, &b.PageID, &b.Type, &b.Position, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return Block{}, ErrNotFound
	}
	b.Data = json.RawMessage(data)
	return b, err
}

// pageOf finds the page of a block or photo, also when it is in the trash.
func (s *Store) pageOf(ctx context.Context, table string, id int64) (int64, error) {
	var pageID int64
	err := s.db.QueryRowContext(ctx, `SELECT page_id FROM `+table+` WHERE id = $1`, id).Scan(&pageID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return pageID, err
}

// ---- pages

func (a *App) apiGetPage(w http.ResponseWriter, r *http.Request, _ Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	p, err := a.store.page(r.Context(), id)
	if err != nil || p.DeletedAt != nil {
		a.fail(w, ErrNotFound)
		return
	}
	blocks, err := a.store.blocks(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	rows, err := a.store.db.QueryContext(r.Context(), `SELECT id FROM photos WHERE page_id = $1 AND deleted_at IS NULL ORDER BY role, position`, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	var photoIDs []int64
	for rows.Next() {
		var pid int64
		rows.Scan(&pid)
		photoIDs = append(photoIDs, pid)
	}
	rows.Close()
	out := map[string]any{"page": pageJSON(p), "blocks": []map[string]any{}, "photos": []map[string]any{}}
	bl := []map[string]any{}
	for _, b := range blocks {
		bl = append(bl, blockJSON(b))
	}
	ph := []map[string]any{}
	for _, pid := range photoIDs {
		photo, err := a.store.photo(r.Context(), pid)
		if err != nil {
			a.fail(w, err)
			return
		}
		ph = append(ph, photoJSON(photo))
	}
	out["blocks"], out["photos"] = bl, ph
	writeJSON(w, 200, out)
}

func (a *App) apiCreatePage(w http.ResponseWriter, r *http.Request, _ Session) {
	var in struct {
		ParentID int64  `json:"parent_id"`
		Layout   string `json:"layout"`
		Title    string `json:"title"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	p, err := a.store.createPage(r.Context(), in.ParentID, in.Layout, in.Title)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 201, pageJSON(p))
}

func (a *App) apiPatchPage(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Title        *string `json:"title"`
		Visible      *bool   `json:"visible"`
		CoverPhotoID *int64  `json:"cover_photo_id"`
		Icon         *string `json:"icon"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	if err := a.store.requireLock(ctx, id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	cur, err := a.store.page(ctx, id)
	if err != nil || cur.DeletedAt != nil {
		a.fail(w, ErrNotFound)
		return
	}
	if in.Title != nil {
		if err := a.store.setTitle(ctx, id, *in.Title); err != nil {
			a.fail(w, err)
			return
		}
	}
	if in.Icon != nil {
		if err := a.store.setIcon(ctx, id, *in.Icon); err != nil {
			a.fail(w, err)
			return
		}
	}
	if in.Visible != nil {
		if err := a.store.setVisible(ctx, id, *in.Visible); err != nil {
			a.fail(w, err)
			return
		}
	}
	if in.CoverPhotoID != nil {
		if err := a.store.setCover(ctx, id, *in.CoverPhotoID); err != nil {
			a.fail(w, err)
			return
		}
		if cur.CoverPhotoID != nil && *cur.CoverPhotoID != *in.CoverPhotoID {
			if err := a.store.trashCustomIfUnused(ctx, *cur.CoverPhotoID); err != nil {
				a.fail(w, err)
				return
			}
		}
	}
	p, err := a.store.page(ctx, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, pageJSON(p))
}

func (a *App) apiMovePage(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		ParentID int64 `json:"parent_id"`
		Position int   `json:"position"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if id == 1 {
		a.fail(w, ErrRoot)
		return
	}
	if err := a.store.checkSubtreeFree(r.Context(), id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.movePage(r.Context(), id, in.ParentID, in.Position); err != nil {
		a.fail(w, err)
		return
	}
	p, err := a.store.page(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, pageJSON(p))
}

func (a *App) apiDeletePage(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	if id == 1 {
		a.fail(w, ErrRoot)
		return
	}
	if err := a.store.checkSubtreeFree(r.Context(), id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	n, err := a.store.trashPage(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"count": n})
}

// apiSubtree lists what a delete would remove, in tree order, for the confirmation dialog.
func (a *App) apiSubtree(w http.ResponseWriter, r *http.Request, _ Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	top, err := a.store.page(ctx, id)
	if err != nil || top.DeletedAt != nil {
		a.fail(w, ErrNotFound)
		return
	}
	// The path in the dialog starts at the page that is deleted, not at the root.
	items := []map[string]any{}
	var walk func(p Page, path []string) error
	walk = func(p Page, path []string) error {
		path = append(append([]string{}, path...), p.Title)
		var photos int
		if err := a.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM photos WHERE page_id = $1 AND deleted_at IS NULL`, p.ID).Scan(&photos); err != nil {
			return err
		}
		items = append(items, map[string]any{
			"id": p.ID, "title": p.Title, "path": strings.Join(path, " › "), "url": pagePath(p), "photos": photos, "visible": p.Visible,
		})
		kids, err := a.store.children(ctx, p.ID, true)
		if err != nil {
			return err
		}
		for _, k := range kids {
			if err := walk(k, path); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(top, nil); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"pages": items})
}

// ---- tree

func (a *App) apiTree(w http.ResponseWriter, r *http.Request, sess Session) {
	root, err := a.store.tree(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	var conv func(n TreeNode) (map[string]any, error)
	conv = func(n TreeNode) (map[string]any, error) {
		m := pageJSON(n.Page)
		m["locked_by"] = nil
		if info, err := a.store.lockInfo(r.Context(), n.Page.ID, sess.ID); err != nil {
			return nil, err
		} else if info != nil && info.HolderActive {
			m["locked_by"] = info.HolderName
			m["locked_by_me"] = info.Mine
		}
		kids := []map[string]any{}
		for _, c := range n.Children {
			cm, err := conv(c)
			if err != nil {
				return nil, err
			}
			kids = append(kids, cm)
		}
		m["children"] = kids
		return m, nil
	}
	out, err := conv(root)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tree": out})
}

// ---- blocks

// validateBlockRefs checks that a block points only at things that exist: its own photos and live pages.
func (a *App) validateBlockRefs(ctx context.Context, pageID int64, typ string, data json.RawMessage) error {
	live := func(id int64) bool {
		p, err := a.store.page(ctx, id)
		return err == nil && p.DeletedAt == nil
	}
	switch typ {
	case BlockBanner:
		var d BannerData
		if json.Unmarshal(data, &d) != nil || d.PhotoID == 0 {
			return nil
		}
		ph, err := a.store.photo(ctx, d.PhotoID)
		if err != nil || ph.DeletedAt != nil || ph.PageID != pageID {
			return invalid("the banner photo must be a photo of this page")
		}
	case BlockCard:
		var d CardData
		if json.Unmarshal(data, &d) == nil && !live(d.PageID) {
			return invalid("the card points at a page that does not exist")
		}
	case BlockGrid:
		var d GridData
		if json.Unmarshal(data, &d) == nil {
			for _, id := range d.PageIDs {
				if !live(id) {
					return invalid("the grid points at a page that does not exist")
				}
			}
		}
	}
	return nil
}

func (a *App) apiAddBlock(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	if err := a.store.requireLock(ctx, id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.requireFreeLayout(ctx, id); err != nil {
		a.fail(w, err)
		return
	}
	if len(in.Data) == 0 {
		in.Data = json.RawMessage(`{}`)
	}
	if err := a.validateBlockRefs(ctx, id, in.Type, in.Data); err != nil {
		a.fail(w, err)
		return
	}
	b, err := a.store.addBlock(ctx, id, in.Type, in.Data)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 201, blockJSON(b))
}

func (a *App) apiPatchBlock(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Data json.RawMessage `json:"data"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	old, err := a.store.block(ctx, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.requireLock(ctx, old.PageID, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	if old.Type != BlockText {
		if err := a.store.requireFreeLayout(ctx, old.PageID); err != nil {
			a.fail(w, err)
			return
		}
	}
	if err := a.validateBlockRefs(ctx, old.PageID, old.Type, in.Data); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.updateBlock(ctx, id, in.Data); err != nil {
		a.fail(w, err)
		return
	}
	cur, err := a.store.block(ctx, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	if old.Type == BlockBanner {
		var before, after BannerData
		json.Unmarshal(old.Data, &before)
		json.Unmarshal(cur.Data, &after)
		if before.PhotoID > 0 && before.PhotoID != after.PhotoID {
			if err := a.store.trashCustomIfUnused(ctx, before.PhotoID); err != nil {
				a.fail(w, err)
				return
			}
		}
	}
	writeJSON(w, 200, blockJSON(cur))
}

func (a *App) apiBlockOrder(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := a.store.requireLock(r.Context(), id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.requireFreeLayout(r.Context(), id); err != nil {
		a.fail(w, err)
		return
	}
	if err := a.store.reorderBlocks(r.Context(), id, in.IDs); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiDeleteBlock(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	pageID, err := a.store.pageOf(r.Context(), "blocks", id)
	if err == nil {
		err = a.store.requireLock(r.Context(), pageID, sess.ID)
	}
	if err == nil {
		err = a.store.requireFreeLayout(r.Context(), pageID)
	}
	if err == nil {
		err = a.store.trashBlock(r.Context(), id)
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- photos

// trashCustomIfUnused trashes a custom photo that no banner and no page cover shows any more.
func (s *Store) trashCustomIfUnused(ctx context.Context, photoID int64) error {
	ph, err := s.photo(ctx, photoID)
	if err != nil || ph.DeletedAt != nil || ph.Role != "custom" {
		return nil
	}
	var cover int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pages WHERE cover_photo_id = $1 AND deleted_at IS NULL`, photoID).Scan(&cover); err != nil {
		return err
	}
	if cover > 0 {
		return nil
	}
	blocks, err := s.blocks(ctx, ph.PageID)
	if err != nil {
		return err
	}
	for _, b := range blocks {
		var d BannerData
		if b.Type == BlockBanner && json.Unmarshal(b.Data, &d) == nil && d.PhotoID == photoID {
			return nil
		}
	}
	return s.trashPhoto(ctx, photoID)
}

func uploadMessage(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrImageTooBig):
		return "Das Bild ist größer als 25 MB.", true
	case errors.Is(err, ErrImageTooManyPixels):
		return "Das Bild hat zu viele Pixel (mehr als 50 Megapixel).", true
	case errors.Is(err, ErrUnsupportedImage):
		return "Dieses Dateiformat wird nicht unterstützt. Erlaubt sind JPEG, PNG und WebP.", true
	}
	return "", false
}

func (a *App) apiUploadPhotos(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := a.store.requireLock(ctx, id, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	role := r.URL.Query().Get("role")
	if role == "" {
		role = "gallery"
	}
	if role != "gallery" && role != "custom" {
		a.fail(w, invalid("role must be gallery or custom"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 200<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		a.fail(w, invalid("expected a multipart upload"))
		return
	}
	photos := []map[string]any{}
	failures := []map[string]string{}
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() != "files" {
			continue
		}
		ph, err := a.store.addPhoto(ctx, id, role, part)
		if msg, user := uploadMessage(err); user {
			failures = append(failures, map[string]string{"name": part.FileName(), "message": msg})
			continue
		} else if err != nil {
			a.fail(w, err)
			return
		}
		photos = append(photos, photoJSON(ph))
	}
	writeJSON(w, 200, map[string]any{"photos": photos, "errors": failures})
}

func (a *App) apiPatchPhoto(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Rotation int   `json:"rotation"`
		Crop     *Crop `json:"crop"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	pageID, err := a.store.pageOf(ctx, "photos", id)
	if err == nil {
		err = a.store.requireLock(ctx, pageID, sess.ID)
	}
	if err == nil {
		err = a.store.updatePhoto(ctx, id, in.Rotation, in.Crop)
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	ph, err := a.store.photo(ctx, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, photoJSON(ph))
}

func (a *App) apiPhotoOrder(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	err := a.store.requireLock(r.Context(), id, sess.ID)
	if err == nil {
		err = a.store.reorderPhotos(r.Context(), id, in.IDs)
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiDeletePhoto(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	pageID, err := a.store.pageOf(r.Context(), "photos", id)
	if err == nil {
		err = a.store.requireLock(r.Context(), pageID, sess.ID)
	}
	if err == nil {
		err = a.store.trashPhoto(r.Context(), id)
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- trash

func (a *App) apiTrash(w http.ResponseWriter, r *http.Request, _ Session) {
	items, err := a.store.trash(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	out := []map[string]any{}
	for _, it := range items {
		out = append(out, map[string]any{
			"kind": it.Kind, "id": it.ID, "page_id": it.PageID, "title": it.Title, "page_title": it.PageTitle,
			"deleted_at": it.DeletedAt.Unix(), "purge_at": it.PurgeAt.Unix(),
		})
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

func (a *App) apiRestore(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	kind := r.PathValue("kind")
	ctx := r.Context()
	var err error
	switch kind {
	case "page":
		err = a.store.restore(ctx, kind, id)
	case "block", "photo":
		var pageID int64
		if pageID, err = a.store.pageOf(ctx, kind+"s", id); err == nil {
			if err = a.store.requireLock(ctx, pageID, sess.ID); err == nil {
				err = a.store.restore(ctx, kind, id)
			}
		}
	default:
		err = invalid("unknown trash kind")
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
