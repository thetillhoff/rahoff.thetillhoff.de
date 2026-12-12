package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type apiEnv struct {
	t        *testing.T
	a        *App
	alice    Session
	bob      Session
	aliceTok string
	bobTok   string
}

func newAPIEnv(t *testing.T) *apiEnv {
	a := newAuthApp(t)
	al, bo, at, bt := twoSessions(t, a.store)
	return &apiEnv{t: t, a: a, alice: al, bob: bo, aliceTok: at, bobTok: bt}
}

// call sends a JSON request as the given session token and decodes the JSON answer.
func (e *apiEnv) call(tok, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	var rd *bytes.Reader
	if body == nil {
		rd = bytes.NewReader(nil)
	} else {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	e.a.routes().ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func (e *apiEnv) piece(title string) Page {
	e.t.Helper()
	return mk(e.t, e.a.store, 1, "werk", title)
}

func (e *apiEnv) free(title string) Page {
	e.t.Helper()
	return mk(e.t, e.a.store, 1, "free", title)
}

func (e *apiEnv) lock(p Page, s Session) {
	e.t.Helper()
	if _, err := e.a.store.acquireLock(bg, p.ID, s.ID); err != nil {
		e.t.Fatal(err)
	}
}

func idPath(format string, ids ...int64) string {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return fmt.Sprintf(format, args...)
}

func TestChangeWithoutLockIs409(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	rec, body := e.call(e.aliceTok, "PATCH", idPath("/api/pages/%d", p.ID), map[string]any{"title": "Neu"})
	if rec.Code != 409 || body["error"] != "no_lock" {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

func TestChangeWithOtherSessionLockIs423(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	rec, body := e.call(e.bobTok, "PATCH", idPath("/api/pages/%d", p.ID), map[string]any{"title": "Neu"})
	if rec.Code != 423 || body["holder"] != "alice" {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

func TestPatchPageTitleVisibleCover(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	ph := uploadTestPhoto(t, e.a.store, p.ID, "gallery")
	rec, body := e.call(e.aliceTok, "PATCH", idPath("/api/pages/%d", p.ID),
		map[string]any{"title": "Neu & Schön", "visible": true, "cover_photo_id": ph.ID})
	if rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	got, _ := e.a.store.page(bg, p.ID)
	if got.Title != "Neu & Schön" || !got.Visible || got.CoverPhotoID == nil || *got.CoverPhotoID != ph.ID {
		t.Fatalf("%+v", got)
	}
	if rec, _ := e.call(e.aliceTok, "PATCH", idPath("/api/pages/%d", p.ID), map[string]any{"title": "  "}); rec.Code != 400 {
		t.Fatalf("empty title: %d", rec.Code)
	}
}

func TestCreatePage(t *testing.T) {
	e := newAPIEnv(t)
	rec, body := e.call(e.aliceTok, "POST", "/api/pages", map[string]any{"parent_id": 1, "layout": "werk", "title": "Ring"})
	if rec.Code != 201 || body["visible"] != false || body["title"] != "Ring" {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if rec, _ := e.call(e.aliceTok, "POST", "/api/pages", map[string]any{"parent_id": 1, "layout": "wolke", "title": "X"}); rec.Code != 400 {
		t.Fatalf("bad kind: %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", "/api/pages", map[string]any{"parent_id": 99999, "layout": "werk", "title": "X"}); rec.Code != 404 {
		t.Fatalf("missing parent: %d", rec.Code)
	}
}

func TestMoveCycleIs400(t *testing.T) {
	e := newAPIEnv(t)
	a := mk(t, e.a.store, 1, "category", "A")
	b := mk(t, e.a.store, a.ID, "category", "B")
	rec, body := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/move", a.ID), map[string]any{"parent_id": b.ID, "position": 0})
	if rec.Code != 400 || body["error"] != "cycle" {
		t.Fatalf("%d %v", rec.Code, body)
	}
	rec, _ = e.call(e.aliceTok, "POST", "/api/pages/1/move", map[string]any{"parent_id": a.ID, "position": 0})
	if rec.Code != 400 {
		t.Fatalf("root: %d", rec.Code)
	}
	rec, _ = e.call(e.aliceTok, "POST", idPath("/api/pages/%d/move", b.ID), map[string]any{"parent_id": 1, "position": 0})
	if rec.Code != 200 {
		t.Fatalf("valid move: %d", rec.Code)
	}
}

func TestMoveBlockedByOtherSessionLockBelow(t *testing.T) {
	e := newAPIEnv(t)
	a := mk(t, e.a.store, 1, "category", "A")
	child := mk(t, e.a.store, a.ID, "werk", "Kind")
	e.lock(child, e.alice)
	rec, body := e.call(e.bobTok, "POST", idPath("/api/pages/%d/move", a.ID), map[string]any{"parent_id": 1, "position": 0})
	if rec.Code != 423 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	rec, _ = e.call(e.bobTok, "DELETE", idPath("/api/pages/%d", a.ID), nil)
	if rec.Code != 423 {
		t.Fatalf("delete: %d", rec.Code)
	}
}

func TestDeleteRootIs400(t *testing.T) {
	e := newAPIEnv(t)
	rec, body := e.call(e.aliceTok, "DELETE", "/api/pages/1", nil)
	if rec.Code != 400 || body["error"] != "root" {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

func TestDeleteReturnsCountAndSubtreeListsPages(t *testing.T) {
	e := newAPIEnv(t)
	a := mk(t, e.a.store, 1, "category", "Ringe")
	b := mk(t, e.a.store, a.ID, "werk", "Trauer")
	uploadTestPhoto(t, e.a.store, b.ID, "gallery")
	uploadTestPhoto(t, e.a.store, b.ID, "gallery")
	rec, body := e.call(e.aliceTok, "GET", idPath("/api/pages/%d/subtree", a.ID), nil)
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	items := body["pages"].([]any)
	if len(items) != 2 {
		t.Fatalf("%v", body)
	}
	second := items[1].(map[string]any)
	if second["title"] != "Trauer" || second["path"] != "Ringe › Trauer" || second["photos"].(float64) != 2 || second["url"] != pageURL(b) {
		t.Fatalf("%v", second)
	}
	rec, body = e.call(e.aliceTok, "DELETE", idPath("/api/pages/%d", a.ID), nil)
	if rec.Code != 200 || body["count"].(float64) != 2 {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

func TestBlockLifecycleAndSanitizing(t *testing.T) {
	e := newAPIEnv(t)
	p := e.free("P")
	e.lock(p, e.alice)
	rec, body := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks", p.ID),
		map[string]any{"type": "text", "data": map[string]any{"html": "<p>x</p><script>y</script>"}})
	if rec.Code != 201 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	data := body["data"].(map[string]any)
	if data["html"] != "<p>x</p>" {
		t.Fatalf("sanitize: %v", data)
	}
	id := int64(body["id"].(float64))
	rec, _ = e.call(e.aliceTok, "PATCH", idPath("/api/blocks/%d", id), map[string]any{"data": map[string]any{"html": "<p>neu</p>"}})
	if rec.Code != 200 {
		t.Fatalf("patch %d", rec.Code)
	}
	bs, _ := e.a.store.blocks(bg, p.ID)
	order := []int64{}
	for i := len(bs) - 1; i >= 0; i-- {
		order = append(order, bs[i].ID)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks/order", p.ID), map[string]any{"ids": order}); rec.Code != 200 {
		t.Fatalf("order %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks/order", p.ID), map[string]any{"ids": []int64{1}}); rec.Code != 400 {
		t.Fatalf("bad order %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "DELETE", idPath("/api/blocks/%d", id), nil); rec.Code != 200 {
		t.Fatalf("delete %d", rec.Code)
	}
	// without the lock another session cannot touch the block
	if rec, _ := e.call(e.bobTok, "PATCH", idPath("/api/blocks/%d", bs[0].ID), map[string]any{"data": map[string]any{"html": "x"}}); rec.Code != 423 {
		t.Fatalf("bob %d", rec.Code)
	}
}

func TestInvalidBlocksAre400(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	path := idPath("/api/pages/%d/blocks", p.ID)
	for name, body := range map[string]map[string]any{
		"bad grid":     {"type": "grid", "data": map[string]any{"desktop": 9}},
		"unknown type": {"type": "video", "data": map[string]any{}},
		"card nowhere": {"type": "card", "data": map[string]any{"page_id": 99999}},
		"picked ghost": {"type": "grid", "data": map[string]any{"source": "picked", "page_ids": []int64{99999}}},
		"banner photo": {"type": "banner", "data": map[string]any{"photo_id": 99999}},
	} {
		if rec, b := e.call(e.aliceTok, "POST", path, body); rec.Code != 400 {
			t.Errorf("%s: %d %v", name, rec.Code, b)
		}
	}
}

func multipartBody(t *testing.T, files map[string][]byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for name, data := range files {
		fw, err := w.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(data)
	}
	w.Close()
	return &buf, w.FormDataContentType()
}

func (e *apiEnv) upload(tok, path string, files map[string][]byte) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	body, ct := multipartBody(e.t, files)
	req := httptest.NewRequest("POST", path, body)
	req.Header.Set("Content-Type", ct)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	e.a.routes().ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestUploadTwoPhotosReturnsThem(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	fill(img, img.Bounds(), white)
	data := jpegBytes(t, img)
	rec, body := e.upload(e.aliceTok, idPath("/api/pages/%d/photos", p.ID), map[string][]byte{"a.jpg": data, "b.jpg": data})
	if rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	photos := body["photos"].([]any)
	if len(photos) != 2 || len(body["errors"].([]any)) != 0 {
		t.Fatalf("%v", body)
	}
	first := photos[0].(map[string]any)
	if first["role"] != "gallery" || !strings.HasPrefix(first["thumb"].(string), "/media/") {
		t.Fatalf("%v", first)
	}
}

func TestUploadErrorsAreGermanAndPartial(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	img := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	good := jpegBytes(t, img)
	rec, body := e.upload(e.aliceTok, idPath("/api/pages/%d/photos", p.ID), map[string][]byte{
		"ok.jpg": good, "huge.jpg": append(append([]byte{}, good...), make([]byte, maxUploadBytes+10)...), "doc.txt": []byte("kein Bild"),
	})
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	if len(body["photos"].([]any)) != 1 {
		t.Fatalf("one photo must succeed: %v", body)
	}
	msgs := map[string]string{}
	for _, x := range body["errors"].([]any) {
		m := x.(map[string]any)
		msgs[m["name"].(string)] = m["message"].(string)
	}
	if msgs["huge.jpg"] != "Das Bild ist größer als 25 MB." || !strings.HasPrefix(msgs["doc.txt"], "Dieses Dateiformat wird nicht unterstützt") {
		t.Fatalf("%v", msgs)
	}
}

func TestUploadNeedsLock(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	rec, _ := e.upload(e.aliceTok, idPath("/api/pages/%d/photos", p.ID), map[string][]byte{"a.jpg": {1}})
	if rec.Code != 409 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestPhotoPatchOrderDelete(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	a := uploadTestPhoto(t, e.a.store, p.ID, "gallery")
	b := uploadTestPhoto(t, e.a.store, p.ID, "gallery")
	rec, _ := e.call(e.aliceTok, "PATCH", idPath("/api/photos/%d", a.ID), map[string]any{"rotation": 90, "crop": map[string]any{"x": 0, "y": 0, "w": 0.5, "h": 0.5}})
	if rec.Code != 200 {
		t.Fatalf("patch %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "PATCH", idPath("/api/photos/%d", a.ID), map[string]any{"rotation": 45}); rec.Code != 400 {
		t.Fatalf("bad rotation %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/photos/order", p.ID), map[string]any{"ids": []int64{b.ID, a.ID}}); rec.Code != 200 {
		t.Fatalf("order %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "DELETE", idPath("/api/photos/%d", a.ID), nil); rec.Code != 200 {
		t.Fatalf("delete %d", rec.Code)
	}
}

func TestReplacedCustomBannerPhotoGoesToTrash(t *testing.T) {
	e := newAPIEnv(t)
	p := e.free("P")
	e.lock(p, e.alice)
	c1 := uploadTestPhoto(t, e.a.store, p.ID, "custom")
	c2 := uploadTestPhoto(t, e.a.store, p.ID, "custom")
	rec, body := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks", p.ID), map[string]any{"type": "banner", "data": map[string]any{"photo_id": c1.ID}})
	if rec.Code != 201 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	id := int64(body["id"].(float64))
	rec, _ = e.call(e.aliceTok, "PATCH", idPath("/api/blocks/%d", id), map[string]any{"data": map[string]any{"photo_id": c2.ID}})
	if rec.Code != 200 {
		t.Fatalf("patch %d", rec.Code)
	}
	if ph, _ := e.a.store.photo(bg, c1.ID); ph.DeletedAt == nil {
		t.Fatal("the replaced custom photo must be in the trash")
	}
	if ph, _ := e.a.store.photo(bg, c2.ID); ph.DeletedAt != nil {
		t.Fatal("the new custom photo must stay")
	}
}

func TestBannerPhotoFromOtherPageIs400(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	q := e.piece("Q")
	e.lock(p, e.alice)
	foreign := uploadTestPhoto(t, e.a.store, q.ID, "gallery")
	rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks", p.ID), map[string]any{"type": "banner", "data": map[string]any{"photo_id": foreign.ID}})
	if rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestTrashListAndRestore(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.call(e.aliceTok, "DELETE", idPath("/api/pages/%d", p.ID), nil)
	rec, body := e.call(e.aliceTok, "GET", "/api/trash", nil)
	items := body["items"].([]any)
	if rec.Code != 200 || len(items) != 1 || items[0].(map[string]any)["kind"] != "page" {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/trash/page/%d/restore", p.ID), nil); rec.Code != 200 {
		t.Fatalf("restore %d", rec.Code)
	}
	if got, _ := e.a.store.page(bg, p.ID); got.DeletedAt != nil {
		t.Fatal("page must be back")
	}
	if rec, _ := e.call(e.aliceTok, "POST", "/api/trash/wolke/1/restore", nil); rec.Code != 400 {
		t.Fatalf("bad kind %d", rec.Code)
	}
}

func TestRestoreBlockNeedsLock(t *testing.T) {
	e := newAPIEnv(t)
	p := e.free("P")
	e.lock(p, e.alice)
	bs, _ := e.a.store.blocks(bg, p.ID)
	e.call(e.aliceTok, "DELETE", idPath("/api/blocks/%d", bs[0].ID), nil)
	if rec, _ := e.call(e.bobTok, "POST", idPath("/api/trash/block/%d/restore", bs[0].ID), nil); rec.Code != 423 {
		t.Fatalf("bob %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/trash/block/%d/restore", bs[0].ID), nil); rec.Code != 200 {
		t.Fatalf("alice %d", rec.Code)
	}
}

func TestTreeShowsLockHolder(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	e.lock(p, e.alice)
	rec, body := e.call(e.bobTok, "GET", "/api/tree", nil)
	if rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	root := body["tree"].(map[string]any)
	kids := root["children"].([]any)
	if len(kids) != 1 || kids[0].(map[string]any)["locked_by"] != "alice" {
		t.Fatalf("%v", body)
	}
}

func TestGetPageReturnsBlocksAndPhotos(t *testing.T) {
	e := newAPIEnv(t)
	p := e.piece("P")
	uploadTestPhoto(t, e.a.store, p.ID, "gallery")
	rec, body := e.call(e.aliceTok, "GET", idPath("/api/pages/%d", p.ID), nil)
	if rec.Code != 200 || len(body["blocks"].([]any)) != 3 || len(body["photos"].([]any)) != 1 || body["page"].(map[string]any)["updated_at"] == nil {
		t.Fatalf("%d %v", rec.Code, body)
	}
}

func TestAPIRequiresLogin(t *testing.T) {
	e := newAPIEnv(t)
	for _, path := range []string{"/api/tree", "/api/trash", "/api/pages/1"} {
		rec := httptest.NewRecorder()
		e.a.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 401 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

func TestFixedLayoutsRefuseBlockStructureChanges(t *testing.T) {
	e := newAPIEnv(t)
	w := e.piece("Werk")
	e.lock(w, e.alice)
	bs, _ := e.a.store.blocks(bg, w.ID)
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks", w.ID), map[string]any{"type": "text"}); rec.Code != 400 {
		t.Fatalf("add: %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "DELETE", idPath("/api/blocks/%d", bs[1].ID), nil); rec.Code != 400 {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", idPath("/api/pages/%d/blocks/order", w.ID), map[string]any{"ids": []int64{bs[2].ID, bs[1].ID, bs[0].ID}}); rec.Code != 400 {
		t.Fatalf("order: %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "PATCH", idPath("/api/blocks/%d", bs[1].ID), map[string]any{"data": map[string]any{"html": "<p>ok</p>"}}); rec.Code != 200 {
		t.Fatalf("text change: %d", rec.Code)
	}
	cat := mk(t, e.a.store, 1, "category", "Kat")
	e.lock(cat, e.alice)
	cb, _ := e.a.store.blocks(bg, cat.ID)
	if rec, _ := e.call(e.aliceTok, "PATCH", idPath("/api/blocks/%d", cb[1].ID), map[string]any{"data": map[string]any{"desktop": 2}}); rec.Code != 400 {
		t.Fatalf("grid of a category: %d", rec.Code)
	}
	if rec, _ := e.call(e.aliceTok, "POST", "/api/pages", map[string]any{"parent_id": w.ID, "layout": "werk", "title": "X"}); rec.Code != 400 {
		t.Fatalf("subpage below a werk: %d", rec.Code)
	}
}
