package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	cases := []struct{ ua, kind, name string }{
		{"Mozilla/5.0 (compatible; GPTBot/1.1; +https://openai.com/gptbot)", "ai", "GPTBot"},
		{"Mozilla/5.0 (compatible; ClaudeBot/1.0)", "ai", "ClaudeBot"},
		{"Mozilla/5.0 (compatible; Googlebot/2.1)", "bot", "Googlebot"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", "person", ""},
		{"Mozilla/5.0 (Linux; Android 14; CUBOT P80) AppleWebKit/537.36 Chrome/120 Mobile", "person", ""},
		{"curl/8.0 crawler-tool", "bot", "other"},
		{"HeadlessChrome/120", "bot", "other"},
		{"", "bot", "unknown"},
	}
	for _, c := range cases {
		kind, name := classifyClient(c.ua)
		if kind != c.kind || name != c.name {
			t.Errorf("%q: got %s/%s, want %s/%s", c.ua, kind, name, c.kind, c.name)
		}
	}
}

func TestHashIsKeyedAndStable(t *testing.T) {
	a := hashVisitor([]byte("k1"), "203.0.113.5")
	b := hashVisitor([]byte("k1"), "203.0.113.5")
	c := hashVisitor([]byte("k2"), "203.0.113.5")
	if a == "" || a != b || a == c {
		t.Fatalf("%q %q %q", a, b, c)
	}
	if hashVisitor(nil, "203.0.113.5") != "" || hashVisitor([]byte("k"), "") != "" {
		t.Fatal("empty key or ip must give an empty hash")
	}
	if strings.Contains(a, "203.0.113.5") {
		t.Fatal("the hash must not contain the address")
	}
}

func TestClientIPAndCountry(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	if got := clientIP(r); got != "10.0.0.1" {
		t.Fatalf("remote addr: %q", got)
	}
	r.Header.Set("CF-Connecting-IP", "198.51.100.7")
	if got := clientIP(r); got != "198.51.100.7" {
		t.Fatalf("cloudflare header: %q", got)
	}
	r.RemoteAddr = "[2001:db8::1]:443"
	r.Header.Del("CF-Connecting-IP")
	if got := clientIP(r); got != "2001:db8::1" {
		t.Fatalf("ipv6: %q", got)
	}
	for in, want := range map[string]string{"DE": "DE", "XX": "", "": "", "de": "", "DEU": "", "T1": ""} {
		r.Header.Set("CF-IPCountry", in)
		if got := countryOf(r); got != want {
			t.Errorf("country %q: got %q want %q", in, got, want)
		}
	}
}

func TestReferrerIsHostOnly(t *testing.T) {
	for referer, want := range map[string]string{
		"https://example.org/some/path?q=1": "example.org",
		"http://www.bing.com/search?q=ring": "www.bing.com",
		"https://localhost:8080/other":      "",
		"android-app://com.google.android":  "",
		"not a url":                         "",
		"":                                  "",
	} {
		if got := referrerHost(referer, "localhost:8080"); got != want {
			t.Errorf("%q: got %q want %q", referer, got, want)
		}
	}
}

func viewCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM views`).Scan(&n)
	return n
}

func statsApp(t *testing.T) *App {
	a := newAuthApp(t)
	a.cfg.IPHashKey = []byte("test-key")
	return a
}

func TestVisitorViewIsRecorded(t *testing.T) {
	a := statsApp(t)
	p := visible(t, a.store, 1, "werk", "Ring")
	req := httptest.NewRequest("GET", pageURL(p), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 Firefox/140.0")
	req.Header.Set("CF-IPCountry", "DE")
	req.Header.Set("CF-Connecting-IP", "198.51.100.7")
	req.Header.Set("Referer", "https://example.org/x?y=1")
	a.routes().ServeHTTP(httptest.NewRecorder(), req)
	var kind, country, path string
	var ref, hash sql.NullString
	var pageID sql.NullInt64
	err := a.store.db.QueryRow(`SELECT client_kind, country, path, referrer, visitor_hash, page_id FROM views`).Scan(&kind, &country, &path, &ref, &hash, &pageID)
	if err != nil {
		t.Fatal(err)
	}
	if kind != "person" || country != "DE" || path != pageURL(p) || ref.String != "example.org" || len(hash.String) < 16 || pageID.Int64 != p.ID {
		t.Fatalf("%s %s %s %v %v %v", kind, country, path, ref, hash, pageID)
	}
	if strings.Contains(hash.String, "198.51.100.7") {
		t.Fatal("the address must not be stored")
	}
}

func TestEditorViewsNotRecorded(t *testing.T) {
	a := statsApp(t)
	p := visible(t, a.store, 1, "werk", "Ring")
	get(a, pageURL(p), editorCookie(t, a))
	if n := viewCount(t, a.store); n != 0 {
		t.Fatalf("%d views", n)
	}
}

func TestOnlyPageViewsAreRecorded(t *testing.T) {
	a := statsApp(t)
	p := visible(t, a.store, 1, "werk", "Ring")
	ph := uploadTestPhoto(t, a.store, p.ID, "gallery")
	for _, path := range []string{fmt.Sprintf("/media/%d/800.webp", ph.ID), "/healthz", staticURL("site.css"), "/nope/nope", "/999-gibts-nicht", "/robots.txt"} {
		get(a, path)
	}
	if n := viewCount(t, a.store); n != 0 {
		t.Fatalf("%d views for non-page requests", n)
	}
	mk(t, a.store, 1, "werk", "versteckt")
	get(a, "/")
	if n := viewCount(t, a.store); n != 1 {
		t.Fatalf("start page view: %d", n)
	}
}

func TestHiddenPageViewNotRecorded(t *testing.T) {
	a := statsApp(t)
	p := mk(t, a.store, 1, "werk", "Versteckt")
	get(a, pageURL(p))
	if n := viewCount(t, a.store); n != 0 {
		t.Fatalf("%d views", n)
	}
}

func TestStatsReportCounts(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "Ring")
	now := s.now()
	add := func(kind, name, country, ref, hash string, ago time.Duration) {
		_, err := s.db.Exec(`INSERT INTO views(ts, page_id, path, client_kind, client_name, country, referrer, visitor_hash) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''))`,
			now.Add(-ago).Unix(), p.ID, pageURL(p), kind, name, country, ref, hash)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("person", "", "DE", "example.org", "h1", time.Hour)
	add("person", "", "DE", "", "h1", time.Hour)
	add("person", "", "AT", "example.org", "h2", 2*time.Hour)
	add("ai", "GPTBot", "US", "", "h3", time.Hour)
	add("bot", "Googlebot", "US", "", "h4", time.Hour)
	add("person", "", "FR", "", "h5", 40*24*time.Hour) // outside 30 days
	rep, err := s.statsReport(bg, 30)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Persons.Views != 3 || rep.Persons.Visits != 2 || rep.Persons.Visitors != 2 || rep.Kinds[1].Views != 1 || rep.Kinds[2].Views != 1 {
		t.Fatalf("%+v", rep)
	}
	if len(rep.Countries) != 2 || rep.Countries[0].Label != "DE" || rep.Countries[0].N != 2 {
		t.Fatalf("countries %+v", rep.Countries)
	}
	if len(rep.Referrers) != 1 || rep.Referrers[0].Label != "example.org" || rep.Referrers[0].N != 2 {
		t.Fatalf("referrers %+v", rep.Referrers)
	}
	if len(rep.Pages) != 1 || rep.Pages[0].Label != "Ring" || rep.Pages[0].N != 3 {
		t.Fatalf("pages %+v", rep.Pages)
	}
	names := map[string]int{}
	for _, a := range rep.Agents {
		names[a.Label] = a.N
	}
	if names["GPTBot"] != 1 || names["Googlebot"] != 1 {
		t.Fatalf("agents %+v", rep.Agents)
	}
}

func TestStatsPageNeedsLoginAndShowsNumbers(t *testing.T) {
	a := statsApp(t)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/edit/visitors", nil))
	if rec.Code != 303 {
		t.Fatalf("without login: %d", rec.Code)
	}
	p := visible(t, a.store, 1, "werk", "Ring")
	get(a, pageURL(p))
	rec = get(a, "/edit/visitors?tage=7", editorCookie(t, a))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Besucher") || !strings.Contains(body, "Ring") || !strings.Contains(body, "7 Tage") {
		t.Fatalf("%d\n%s", rec.Code, body)
	}
	if rec = get(a, "/edit/visitors?tage=abc", editorCookie(t, a)); rec.Code != 200 || !strings.Contains(rec.Body.String(), "30 Tage") {
		t.Fatalf("invalid range falls back to 30 days: %d", rec.Code)
	}
	_ = http.StatusOK
}

func TestCountViewsSeparatesViewsVisitsAndVisitors(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, siteZone)
	at := func(h, m int) int64 { return time.Date(2026, 12, 12, h, m, 0, 0, siteZone).Unix() }
	rows := []viewRow{
		// anna: three views in one visit, then one after a pause of more than 30 minutes
		{at(9, 0), "anna", "person"}, {at(9, 10), "anna", "person"}, {at(9, 25), "anna", "person"}, {at(11, 0), "anna", "person"},
		{at(10, 0), "ben", "person"},
		{at(10, 0), "", "person"}, // address unknown: a visit of its own, no visitor
		{at(10, 0), "bot1", "bot"},
	}
	kinds, chart := countViews(rows, now, 1)
	p := kinds[0]
	if p.Views != 6 || p.Visits != 4 || p.Visitors != 2 {
		t.Fatalf("persons %+v", p)
	}
	if kinds[2].Views != 1 || kinds[2].Visits != 1 || kinds[3].Views != 7 {
		t.Fatalf("others %+v", kinds)
	}
	if len(chart.Buckets) != 24 {
		t.Fatalf("%d hourly buckets", len(chart.Buckets))
	}
	byHour := map[string]Bucket{}
	for _, b := range chart.Buckets {
		byHour[b.Short] = b
	}
	if b := byHour["09 Uhr"]; b.Views != 3 || b.Visits != 1 {
		t.Fatalf("09 Uhr %+v", b)
	}
	if b := byHour["11 Uhr"]; b.Views != 1 || b.Visits != 1 {
		t.Fatalf("11 Uhr %+v", b)
	}
	_, daily := countViews(rows, now, 7)
	if len(daily.Buckets) != 7 || daily.Buckets[6].Views != 6 || daily.Buckets[6].Visits != 4 || daily.Buckets[0].Views != 0 {
		t.Fatalf("daily %+v", daily.Buckets)
	}
}
