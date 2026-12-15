package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func get(a *App, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	return rec
}

func pageURL(p Page) string { return p.Path }

func visible(t *testing.T, s *Store, parent int64, kind, title string) Page {
	t.Helper()
	p := mk(t, s, parent, kind, title)
	if err := s.setVisible(bg, p.ID, true); err != nil {
		t.Fatal(err)
	}
	p, _ = s.page(bg, p.ID)
	return p
}

func editorCookie(t *testing.T, a *App) *http.Cookie {
	t.Helper()
	tok, _ := a.store.createInvite(bg, "editor")
	u, err := a.store.consumeInvite(bg, tok)
	if err != nil {
		t.Fatal(err)
	}
	st, _, err := a.store.newSession(bg, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: st}
}

func TestRootRenders(t *testing.T) {
	a := newAuthApp(t)
	visible(t, a.store, 1, "category", "Schmuck")
	rec := get(a, "/")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "<title>RaHoff</title>") || !strings.Contains(body, `lang="de"`) {
		t.Fatalf("%d\n%s", rec.Code, body)
	}
	if !strings.Contains(body, ">Schmuck</a>") || !strings.Contains(body, `href="mailto:x@y.de?subject=Anfrage"`) {
		t.Fatalf("menu or contact link missing:\n%s", body)
	}
}

func TestPageAddressIsItsPath(t *testing.T) {
	a := newAuthApp(t)
	schmuck := visible(t, a.store, 1, "category", "Schmuck")
	ringe := visible(t, a.store, schmuck.ID, "category", "Ringe")
	p := visible(t, a.store, ringe.ID, "werk", "Silberring Trauer")
	if p.Path != "/schmuck/ringe/silberring-trauer" {
		t.Fatalf("path %q", p.Path)
	}
	if rec := get(a, p.Path); rec.Code != 200 {
		t.Fatalf("canonical: %d", rec.Code)
	}
	if rec := get(a, p.Path+"/"); rec.Code != 301 || rec.Header().Get("Location") != p.Path {
		t.Fatalf("trailing slash: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	for _, old := range []string{fmt.Sprintf("/%d-silberring-trauer", p.ID), "/silberring-trauer", "/ringe/silberring-trauer"} {
		if rec := get(a, old); rec.Code == 200 {
			t.Fatalf("%s: %d", old, rec.Code)
		}
	}
}

func TestHiddenPageIs404ForVisitor(t *testing.T) {
	a := newAuthApp(t)
	p := mk(t, a.store, 1, "werk", "Geheim")
	if rec := get(a, pageURL(p)); rec.Code != 404 || !strings.Contains(rec.Body.String(), "Seite nicht gefunden") {
		t.Fatalf("%d", rec.Code)
	}
}

func TestHiddenParentHidesChildDirectURL(t *testing.T) {
	a := newAuthApp(t)
	parent := mk(t, a.store, 1, "category", "Eltern")
	child := visible(t, a.store, parent.ID, "werk", "Kind")
	if rec := get(a, pageURL(child)); rec.Code != 404 {
		t.Fatalf("child of hidden parent: %d", rec.Code)
	}
}

func TestHiddenPageVisibleForEditor(t *testing.T) {
	a := newAuthApp(t)
	p := mk(t, a.store, 1, "werk", "Geheim")
	rec := get(a, pageURL(p), editorCookie(t, a))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "unsichtbar") {
		t.Fatalf("%d", rec.Code)
	}
}

func TestTrashedPageIs404ForEditor(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Weg")
	a.store.trashPage(bg, p.ID)
	if rec := get(a, pageURL(p), editorCookie(t, a)); rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestMenuSkipsHidden(t *testing.T) {
	a := newAuthApp(t)
	visible(t, a.store, 1, "category", "Sichtbar")
	mk(t, a.store, 1, "category", "Verborgen")
	body := get(a, "/").Body.String()
	if !strings.Contains(body, ">Sichtbar</a>") || strings.Contains(body, "Verborgen") {
		t.Fatalf("menu:\n%s", body)
	}
}

func TestGridRespectsColumnsAndAlign(t *testing.T) {
	a := newAuthApp(t)
	cat := visible(t, a.store, 1, "category", "Ringe")
	bs, _ := a.store.blocks(bg, cat.ID)
	if err := a.store.updateBlock(bg, bs[1].ID, GridData{Desktop: 4, Phone: 1, Align: "center", Source: "children"}); err != nil {
		t.Fatal(err)
	}
	visible(t, a.store, cat.ID, "werk", "Eins")
	body := get(a, pageURL(cat)).Body.String()
	for _, class := range []string{"grid--d4", "grid--p1", "grid--center"} {
		if !strings.Contains(body, class) {
			t.Fatalf("%s missing:\n%s", class, body)
		}
	}
}

func TestGridListsVisibleChildrenWithCount(t *testing.T) {
	a := newAuthApp(t)
	cat := visible(t, a.store, 1, "category", "Ringe")
	sub := visible(t, a.store, cat.ID, "category", "Silber")
	visible(t, a.store, sub.ID, "werk", "Ring A")
	visible(t, a.store, sub.ID, "werk", "Ring B")
	mk(t, a.store, sub.ID, "werk", "Ring versteckt")
	body := get(a, pageURL(cat)).Body.String()
	if !strings.Contains(body, `href="`+pageURL(sub)+`"`) {
		t.Fatalf("child card missing:\n%s", body)
	}
	if !strings.Contains(body, "2 Werke") {
		t.Fatalf("count of visible pieces missing:\n%s", body)
	}
	if strings.Contains(body, "Ring versteckt") {
		t.Fatal("hidden page leaked")
	}
}

func TestGridShowsHiddenPagesToEditorsOnly(t *testing.T) {
	a := newAuthApp(t)
	cat := visible(t, a.store, 1, "category", "Ringe")
	mk(t, a.store, cat.ID, "werk", "Entwurf")
	if body := get(a, pageURL(cat), editorCookie(t, a)).Body.String(); !strings.Contains(body, `class="card-hidden"`) {
		t.Fatalf("editor must see the hidden card:\n%s", body)
	}
	if body := get(a, pageURL(cat)).Body.String(); strings.Contains(body, "Entwurf") {
		t.Fatalf("hidden page leaked:\n%s", body)
	}
}

func TestPickedGridAndCard(t *testing.T) {
	a := newAuthApp(t)
	one := visible(t, a.store, 1, "werk", "Eins")
	two := mk(t, a.store, 1, "werk", "Versteckt")
	root := 1
	bs, _ := a.store.blocks(bg, int64(root))
	var textID int64
	for _, b := range bs {
		if b.Type == BlockText {
			textID = b.ID
		}
	}
	_ = textID
	if _, err := a.store.addBlock(bg, 1, BlockGrid, GridData{Source: "picked", PageIDs: []int64{one.ID, two.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.addBlock(bg, 1, BlockCard, CardData{PageID: one.ID}); err != nil {
		t.Fatal(err)
	}
	body := get(a, "/").Body.String()
	if strings.Count(body, `href="`+pageURL(one)+`"`) < 3 { // menu + grid + card
		t.Fatalf("picked grid or card missing:\n%s", body)
	}
	if strings.Contains(body, "Versteckt") {
		t.Fatal("hidden picked page leaked")
	}
}

func TestMailtoSubjectEncoded(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Ring & Co")
	body := get(a, pageURL(p)).Body.String()
	if !strings.Contains(body, "subject=Anfrage%3A%20Ring%20%26%20Co") {
		t.Fatalf("mailto subject:\n%s", body)
	}
}

func TestTextBlockSanitizedOnRender(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Text")
	bs, _ := a.store.blocks(bg, p.ID)
	// A value that bypassed validation, for example from an older version of the program.
	if _, err := a.store.db.Exec(`UPDATE blocks SET data = ? WHERE id = ?`, `{"html":"<p>ok</p><script>alert(1)</script><img src=x onerror=y>"}`, bs[1].ID); err != nil {
		t.Fatal(err)
	}
	body := get(a, pageURL(p)).Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "onerror") || !strings.Contains(body, "<p>ok</p>") {
		t.Fatalf("unsanitized:\n%s", body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	a := newAuthApp(t)
	h := get(a, "/").Header()
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
	} {
		if h.Get(k) != want {
			t.Errorf("%s = %q", k, h.Get(k))
		}
	}
	csp := h.Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, part) {
			t.Errorf("CSP lacks %q: %s", part, csp)
		}
	}
	if !strings.Contains(h.Get("Strict-Transport-Security"), "max-age") {
		t.Error("HSTS missing")
	}
}

func TestMediaCacheAndVisibility(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Foto")
	ph := uploadTestPhoto(t, a.store, p.ID, "gallery")
	url := fmt.Sprintf("/media/%d/800.webp", ph.ID)
	rec := get(a, url)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "public, max-age=86400" || rec.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	a.store.setVisible(bg, p.ID, false)
	if rec := get(a, url); rec.Code != 404 {
		t.Fatalf("hidden page photo for a visitor: %d", rec.Code)
	}
	if rec := get(a, url, editorCookie(t, a)); rec.Code != 200 {
		t.Fatalf("hidden page photo for an editor: %d", rec.Code)
	}
	if rec := get(a, "/media/999999/800.webp"); rec.Code != 404 {
		t.Fatalf("unknown photo: %d", rec.Code)
	}
	if rec := get(a, "/media/abc/800.webp"); rec.Code != 404 {
		t.Fatalf("bad id: %d", rec.Code)
	}
}

func TestImageHasSizeSrcsetAndAlt(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Foto")
	uploadTestPhoto(t, a.store, p.ID, "gallery")
	body := get(a, pageURL(p)).Body.String()
	img := regexp.MustCompile(`<img[^>]+>`).FindAllString(body, -1)
	var found bool
	for _, tag := range img {
		if strings.Contains(tag, "/media/") {
			found = true
			for _, attr := range []string{"width=", "height=", "srcset=", "sizes=", "alt="} {
				if !strings.Contains(tag, attr) {
					t.Errorf("%s missing in %s", attr, tag)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no photo in page:\n%s", body)
	}
}

func TestOldRoutesAre404(t *testing.T) {
	a := newAuthApp(t)
	for _, path := range []string{"/Schmuck", "/Schmuck/Ringe", "/Bilder", "/Elektroauto/", "/nope/nope"} {
		if rec := get(a, path); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

// The migration seeds the legal pages only on a site that already has pages.
func TestLegalPagesMigration(t *testing.T) {
	a := newAuthApp(t)
	if get(a, "/impressum").Code != 404 {
		t.Fatal("an empty site has no legal pages")
	}
	mk(t, a.store, 1, "free", "Schmuck")
	sql, err := migrationFS.ReadFile("migrations/0010_legal_pages.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.db.Exec(string(sql)); err != nil {
		t.Fatal(err)
	}
	imp := get(a, "/impressum")
	if imp.Code != 200 || !strings.Contains(imp.Body.String(), "§ 5 DDG") || !strings.Contains(imp.Body.String(), "Rainer Hoffmann") {
		t.Fatalf("impressum %d", imp.Code)
	}
	dsg := get(a, "/datenschutz")
	if dsg.Code != 200 || !strings.Contains(dsg.Body.String(), "Cloudflare") || !strings.Contains(dsg.Body.String(), "90 Tage") {
		t.Fatalf("datenschutz %d", dsg.Code)
	}
	body := get(a, "/").Body.String()
	if !strings.Contains(body, `<a href="/impressum">Impressum</a>`) || strings.Contains(body, `<li><a href="/impressum"`) {
		t.Fatal("impressum must be in the footer only")
	}
	if strings.Count(body, `href="/impressum"`) != 1 || strings.Count(body, `href="/datenschutz"`) != 1 {
		t.Fatalf("legal pages must not be cards in the start grid:\n%s", body)
	}
}

func TestRobots(t *testing.T) {
	a := newAuthApp(t)
	rec := get(a, "/robots.txt")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Disallow: /api/") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestPagesCarryLangAndViewport(t *testing.T) {
	a := newAuthApp(t)
	body := get(a, "/").Body.String()
	for _, want := range []string{`<meta name="viewport"`, `<main id="main"`, `href="#main"`} {
		if !strings.Contains(body, want) {
			t.Errorf("%s missing", want)
		}
	}
}

func TestEditControlsOnlyWithSession(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Ring")
	visitor := get(a, pageURL(p)).Body.String()
	for _, hidden := range []string{"admin-menu", "edit/main.js", "edit/admin.js", "data-block-id", "data-page-id"} {
		if strings.Contains(visitor, hidden) {
			t.Errorf("visitor page contains %q", hidden)
		}
	}
	editor := get(a, pageURL(p), editorCookie(t, a)).Body.String()
	for _, want := range []string{`class="admin-menu"`, `id="logout"`, staticURL("edit/admin.js"), staticURL("edit/main.js"), "data-block-id=", fmt.Sprintf(`data-page-id="%d"`, p.ID), "data-updated="} {
		if !strings.Contains(editor, want) {
			t.Errorf("editor page lacks %q", want)
		}
	}
}

func TestMediaSourceOnlyForEditors(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Foto")
	ph := uploadTestPhoto(t, a.store, p.ID, "gallery")
	url := fmt.Sprintf("/media/%d/src.webp", ph.ID)
	if rec := get(a, url); rec.Code != 404 {
		t.Fatalf("visitor: %d", rec.Code)
	}
	rec := get(a, url, editorCookie(t, a))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/webp" || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("editor: %d %v", rec.Code, rec.Header())
	}
}

func TestToolPagesNeedLogin(t *testing.T) {
	a := newAuthApp(t)
	for _, path := range []string{"/edit/trash", "/edit/visitors", "/edit/users"} {
		rec := get(a, path)
		if rec.Code != 303 || rec.Header().Get("Location") != "/login" {
			t.Errorf("%s: %d", path, rec.Code)
		}
		rec = get(a, path, editorCookie(t, a))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `class="admin-menu"`) {
			t.Errorf("%s with login: %d", path, rec.Code)
		}
	}
}

func TestGalleryShowsFirstPhotoInStageAndAllAsThumbnails(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Foto")
	first := uploadTestPhoto(t, a.store, p.ID, "gallery")
	uploadTestPhoto(t, a.store, p.ID, "gallery")
	body := get(a, pageURL(p)).Body.String()
	stage := body[strings.Index(body, `class="viewer-stage"`):]
	stage = stage[:strings.Index(stage, "</a>")]
	if !strings.Contains(stage, fmt.Sprintf("/media/%d/", first.ID)) || !strings.Contains(stage, "width=") || !strings.Contains(stage, "height=") {
		t.Fatalf("stage does not show the first photo with its size:\n%s", stage)
	}
	if n := strings.Count(body, `data-srcset=`); n != 2 {
		t.Fatalf("%d thumbnails, want 2", n)
	}
}

func TestEmptyVisiblePageSaysSo(t *testing.T) {
	a := newAuthApp(t)
	const notice = "Hier gibt es bisher noch keine Inhalte."
	p := visible(t, a.store, 1, "werk", "Leer")
	if body := get(a, pageURL(p)).Body.String(); !strings.Contains(body, notice) {
		t.Fatalf("an empty page must say so:\n%s", body)
	}
	bs, _ := a.store.blocks(bg, p.ID)
	if err := a.store.updateBlock(bg, bs[2].ID, TextData{HTML: "<p>Text</p>"}); err != nil {
		t.Fatal(err)
	}
	if body := get(a, pageURL(p)).Body.String(); strings.Contains(body, notice) {
		t.Fatal("a page with text must not say it is empty")
	}
}

func TestMenuShowsSymbolOnlyThere(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "category", "Schmuck")
	a.store.setIcon(bg, p.ID, "💎")
	home := get(a, "/").Body.String()
	if !strings.Contains(home, `<span class="menu-icon" aria-hidden="true">💎</span>Schmuck`) {
		t.Fatalf("menu entry has no symbol:\n%s", home)
	}
	page := get(a, pageURL(p)).Body.String()
	h1 := page[strings.Index(page, "<h1"):]
	h1 = h1[:strings.Index(h1, "</h1>")]
	if strings.Contains(h1, "💎") {
		t.Fatalf("the symbol must not show on the page: %s", h1)
	}
}

func TestAssetsAreVersioned(t *testing.T) {
	a := newAuthApp(t)
	body := get(a, "/").Body.String()
	if !strings.Contains(body, `href="`+staticURL("site.css")+`"`) || strings.Contains(body, `"/static/site.css"`) {
		t.Fatalf("the page must link the versioned style:\n%s", body)
	}
	rec := get(a, staticURL("site.css"))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("versioned asset: %d %v", rec.Code, rec.Header())
	}
	for _, old := range []string{"/static/site.css", "/static/0000000000/site.css"} {
		if rec := get(a, old); rec.Code == 200 {
			t.Errorf("%s must not be served, got %d", old, rec.Code)
		}
	}
}

func TestHiddenNoticeNamesTheReason(t *testing.T) {
	a := newAuthApp(t)
	top := mk(t, a.store, 1, "category", "Oben")
	mid := mk(t, a.store, top.ID, "category", "Mitte")
	leaf := mk(t, a.store, mid.ID, "werk", "Blatt")
	a.store.setVisible(bg, leaf.ID, true)
	cookie := editorCookie(t, a)
	body := get(a, pageURL(leaf), cookie).Body.String()
	if !strings.Contains(body, `Die übergeordnete Seite <a href="`+mid.Path+`">Mitte</a> ist unsichtbar`) {
		t.Fatalf("the nearest invisible parent must be named and linked:\n%s", body)
	}
	if strings.Contains(body, "Sie ist auf unsichtbar gestellt") {
		t.Fatal("the page itself is visible")
	}
	a.store.setVisible(bg, mid.ID, true)
	body = get(a, pageURL(leaf), cookie).Body.String()
	if !strings.Contains(body, `<a href="`+top.Path+`">Oben</a> ist unsichtbar`) {
		t.Fatalf("the next invisible parent must follow:\n%s", body)
	}
	a.store.setVisible(bg, top.ID, true)
	a.store.setVisible(bg, leaf.ID, false)
	body = get(a, pageURL(leaf), cookie).Body.String()
	if !strings.Contains(body, "Sie ist auf unsichtbar gestellt") || strings.Contains(body, "übergeordnete Seite") {
		t.Fatalf("own switch only:\n%s", body)
	}
}

func TestMailtoLinksExcludedFromCloudflareRewrite(t *testing.T) {
	a := newAuthApp(t)
	p := visible(t, a.store, 1, "werk", "Ring")
	body := get(a, pageURL(p)).Body.String()
	if strings.Count(body, "<!--email_off-->") != 2 || strings.Count(body, "<!--/email_off-->") != 2 {
		t.Fatalf("both mailto links need the email_off markers:\n%s", body)
	}
}
