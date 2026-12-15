package main

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"strconv"
	"strings"
)

//go:embed web/templates
var templateFiles embed.FS

var templates = func() map[string]*template.Template {
	m := map[string]*template.Template{}
	funcs := template.FuncMap{"static": staticURL, "emailOff": func() template.HTML { return "<!--email_off-->" }, "emailOn": func() template.HTML { return "<!--/email_off-->" }, "table": func(head string, rows []CountRow) *tableData {
		if len(rows) == 0 {
			return nil
		}
		return &tableData{Head: head, Rows: rows}
	}}
	for _, name := range []string{"page", "notfound", "visitors", "trash", "users", "account"} {
		m[name] = template.Must(template.New(name).Funcs(funcs).ParseFS(templateFiles, "web/templates/layout.html", "web/templates/"+name+".html"))
	}
	return m
}()

type tableData struct {
	Head string
	Rows []CountRow
}

const csp = "default-src 'self'; img-src 'self' data: blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"

// securityHeaders sets the headers of every response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

func (a *App) render(w http.ResponseWriter, r *http.Request, status int, name string, d PageData) {
	menu, footer, err := a.menu(r, d.Page)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	d.Menu, d.Footer, d.ContactEmail = menu, footer, a.cfg.ContactEmail
	if d.Mailto == "" {
		d.Mailto = mailtoURL(a.cfg.ContactEmail, "")
	}
	sess, editor := sessionFrom(r.Context())
	d.Editor = editor
	if editor {
		// An ID alone can be used again after a delete.
		d.SessionKey = fmt.Sprintf("%d-%d", sess.ID, sess.CreatedAt.Unix())
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if d.Editor {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	w.WriteHeader(status)
	if err := templates[name].ExecuteTemplate(w, "layout", d); err != nil {
		fmt.Fprintf(os.Stderr, "render %s: %v\n", name, err)
	}
}

// footerPaths are the top-level pages that the footer shows instead of the main menu.
var footerPaths = map[string]bool{"/impressum": true, "/datenschutz": true}

// menu lists the visible top-level pages. The page itself or its top-level ancestor is current.
func (a *App) menu(r *http.Request, current *Page) (menu, footer []MenuItem, err error) {
	top, err := a.store.children(r.Context(), 1, false)
	if err != nil {
		return nil, nil, err
	}
	var currentTop int64
	if current != nil {
		chain, err := a.store.ancestors(r.Context(), current.ID)
		if err != nil {
			return nil, nil, err
		}
		chain = append(chain, *current)
		if len(chain) > 1 {
			currentTop = chain[1].ID
		}
	}
	for _, p := range top {
		item := MenuItem{URL: pagePath(p), Title: p.Title, Icon: p.Icon, Current: p.ID == currentTop}
		if footerPaths[p.Path] {
			footer = append(footer, item)
		} else {
			menu = append(menu, item)
		}
	}
	return menu, footer, nil
}

func (a *App) notFound(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusNotFound, "notfound", PageData{DocTitle: "Seite nicht gefunden – RaHoff", NoIndex: true})
}

func (a *App) rootPage(w http.ResponseWriter, r *http.Request) {
	p, err := a.store.page(r.Context(), 1)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	a.showPage(w, r, p)
}

func (a *App) pageByAddress(w http.ResponseWriter, r *http.Request) {
	// A trailing slash redirects to the canonical path below.
	p, err := a.store.pageByPath(r.Context(), "/"+strings.TrimSuffix(r.PathValue("path"), "/"))
	if errors.Is(err, ErrNotFound) {
		a.notFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	a.showPage(w, r, p)
}

func (a *App) showPage(w http.ResponseWriter, r *http.Request, p Page) {
	ctx := r.Context()
	id := p.ID
	_, editor := sessionFrom(ctx)
	public, err := a.store.isPublic(ctx, id)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	if !public && !editor {
		a.notFound(w, r)
		return
	}
	if want := pagePath(p); r.URL.Path != want {
		http.Redirect(w, r, want, http.StatusMovedPermanently)
		return
	}
	blocks, err := a.store.blockViews(ctx, p, editor)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	for i := range blocks {
		blocks[i].Edit = editor
	}
	crumbs, err := a.store.ancestors(ctx, id)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	d := PageData{
		Page: &p, IsRoot: id == 1, Blocks: blocks, Hidden: !public, Empty: !anyFilled(blocks),
		DocTitle: p.Title + " – RaHoff", Description: excerpt(blocks), NoIndex: !public,
	}
	if !public {
		d.HiddenSelf = !p.Visible
		for i := len(crumbs) - 1; i >= 0; i-- { // from the parent upwards: the nearest one is the first to change
			if !crumbs[i].Visible {
				d.HiddenBy = &MenuItem{URL: pagePath(crumbs[i]), Title: crumbs[i].Title}
				break
			}
		}
	}
	if id == 1 {
		d.DocTitle = "RaHoff"
		d.Mailto = mailtoURL(a.cfg.ContactEmail, "Anfrage")
	} else {
		d.Mailto = mailtoURL(a.cfg.ContactEmail, "Anfrage: "+p.Title)
		for _, c := range crumbs {
			d.Crumbs = append(d.Crumbs, MenuItem{URL: pagePath(c), Title: map[bool]string{true: "Start", false: c.Title}[c.ID == 1]})
		}
	}
	if !editor {
		a.record(r, id)
	}
	a.render(w, r, http.StatusOK, "page", d)
}

// media serves one version of a photo. A photo of a page that visitors cannot see is served to editors only.
func (a *App) media(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	source := r.PathValue("file") == "src.webp"
	width, err2 := strconv.Atoi(strings.TrimSuffix(r.PathValue("file"), ".webp"))
	if source {
		width, err2 = 0, nil
	}
	if err != nil || err2 != nil || !strings.HasSuffix(r.PathValue("file"), ".webp") {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	ph, err := a.store.photo(ctx, id)
	if err != nil || ph.DeletedAt != nil {
		http.NotFound(w, r)
		return
	}
	_, editor := sessionFrom(ctx)
	public, err := a.store.isPublic(ctx, ph.PageID)
	if err != nil || (!public && !editor) {
		http.NotFound(w, r)
		return
	}
	if source && !editor {
		http.NotFound(w, r)
		return
	}
	var rel string
	if source {
		err = a.store.db.QueryRowContext(ctx, `SELECT path FROM files WHERE photo_id = ? AND width = 0 AND state = 'ready'`, id).Scan(&rel)
	} else {
		rel, err = a.store.photoFile(ctx, id, width)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	abs, err := a.store.files.abs(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/webp")
	if !public || source {
		w.Header().Set("Cache-Control", "private, no-store")
	} else {
		// One day, not a year: a CDN or browser keeps a photo of a page that was hidden or trashed for this long.
		w.Header().Set("Cache-Control", "public, max-age=86400")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func robots(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("User-agent: *\nAllow: /\nDisallow: /api/\nDisallow: /login\nDisallow: /invite\nDisallow: /edit/\n"))
}
