package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInviteWorksOnce(t *testing.T) {
	s := newTestStore(t)
	tok, err := s.createInvite(bg, "rainer")
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.peekInvite(bg, tok)
	if err != nil || u.Name != "rainer" {
		t.Fatalf("peek: %+v %v", u, err)
	}
	if _, err := s.consumeInvite(bg, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := s.consumeInvite(bg, tok); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("second use: %v", err)
	}
	if _, err := s.peekInvite(bg, tok); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("peek after use: %v", err)
	}
}

func TestInviteExpiresAfter7Days(t *testing.T) {
	s := newTestStore(t)
	tok, _ := s.createInvite(bg, "rainer")
	base := s.now()
	s.now = func() time.Time { return base.Add(7*day - time.Second) }
	if _, err := s.peekInvite(bg, tok); err != nil {
		t.Fatalf("day 7 minus 1s: %v", err)
	}
	s.now = func() time.Time { return base.Add(7*day + time.Second) }
	if _, err := s.peekInvite(bg, tok); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("after 7 days: %v", err)
	}
}

func TestInviteForExistingUserKeepsUser(t *testing.T) {
	s := newTestStore(t)
	t1, _ := s.createInvite(bg, "rainer")
	u1, _ := s.peekInvite(bg, t1)
	t2, err := s.createInvite(bg, "rainer")
	if err != nil {
		t.Fatal(err)
	}
	u2, _ := s.peekInvite(bg, t2)
	if u1.ID != u2.ID {
		t.Fatal("a second invite must belong to the same user")
	}
}

func TestInviteRejectsEmptyName(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.createInvite(bg, "  "); err == nil {
		t.Fatal("want error")
	}
}

func newTestUser(t *testing.T, s *Store) User {
	t.Helper()
	tok, _ := s.createInvite(bg, "rainer")
	u, err := s.consumeInvite(bg, tok)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSessionExpiresAfter24h(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, _, err := s.newSession(bg, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := s.now()
	s.now = func() time.Time { return base.Add(24 * time.Hour) }
	if _, err := s.sessionByToken(bg, tok, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("at 24h: %v", err)
	}
}

func TestSessionRenewsInLast4Hours(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, sess, _ := s.newSession(bg, u.ID)
	base := s.now()

	s.now = func() time.Time { return base.Add(19*time.Hour + 59*time.Minute + 59*time.Second) }
	got, err := s.sessionByToken(bg, tok, true)
	if err != nil || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("at 19h59m59s no renewal: %v %v", got.ExpiresAt, err)
	}

	at20 := base.Add(20 * time.Hour)
	s.now = func() time.Time { return at20 }
	got, err = s.sessionByToken(bg, tok, true)
	if err != nil || !got.ExpiresAt.Equal(at20.Add(24*time.Hour)) {
		t.Fatalf("at 20h renewal to now+24h: %v %v", got.ExpiresAt, err)
	}
}

func TestSessionNotRenewedWithoutAction(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, sess, _ := s.newSession(bg, u.ID)
	base := s.now()
	s.now = func() time.Time { return base.Add(22 * time.Hour) }
	got, err := s.sessionByToken(bg, tok, false)
	if err != nil || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("renew=false must not renew: %v %v", got.ExpiresAt, err)
	}
}

func TestUnknownTokenIsNotFound(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.sessionByToken(bg, "nope", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyTokenHashIsStored(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, _, _ := s.newSession(bg, u.ID)
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token_hash = $1`, tok).Scan(&n)
	if n != 0 {
		t.Fatal("the raw token must not be stored")
	}
}

func TestRemoveUserKillsSessionsAndLocks(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, sess, _ := s.newSession(bg, u.ID)
	p := mk(t, s, 1, "werk", "P")
	s.db.Exec(`INSERT INTO locks(page_id, session_id, created_at) VALUES ($1, $2, 0)`, p.ID, sess.ID)
	if err := s.removeUser(bg, "rainer"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sessionByToken(bg, tok, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session: %v", err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM locks`).Scan(&n)
	if n != 0 {
		t.Fatal("locks must go with the user")
	}
	if err := s.removeUser(bg, "rainer"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove: %v", err)
	}
}

func TestLogoutDeletesSession(t *testing.T) {
	s := newTestStore(t)
	u := newTestUser(t, s)
	tok, sess, _ := s.newSession(bg, u.ID)
	if err := s.deleteSession(bg, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sessionByToken(bg, tok, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func okHandler(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFrom(r.Context())
	w.Write([]byte("hello " + sess.UserName))
}

func TestAPIWithoutSessionIs401JSON(t *testing.T) {
	a := &App{store: newTestStore(t)}
	rec := httptest.NewRecorder()
	a.requireUser(http.HandlerFunc(okHandler)).ServeHTTP(rec, httptest.NewRequest("GET", "/api/pages", nil))
	if rec.Code != 401 {
		t.Fatalf("code %d", rec.Code)
	}
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "login_required" || !strings.Contains(rec.Header().Get("Content-Type"), "json") {
		t.Fatalf("%q %v", rec.Body.String(), rec.Header())
	}
}

func TestPageWithoutSessionRedirectsToLogin(t *testing.T) {
	a := &App{store: newTestStore(t)}
	rec := httptest.NewRecorder()
	a.requireUser(http.HandlerFunc(okHandler)).ServeHTTP(rec, httptest.NewRequest("GET", "/edit/visitors", nil))
	if rec.Code != 303 || rec.Header().Get("Location") != "/login" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRequireUserWithCookie(t *testing.T) {
	s := newTestStore(t)
	a := &App{store: s, cfg: Config{Origin: "https://example.org"}}
	u := newTestUser(t, s)
	tok, _, _ := s.newSession(bg, u.ID)
	req := httptest.NewRequest("GET", "/api/pages", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	a.requireUser(http.HandlerFunc(okHandler)).ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "hello rainer" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	c := rec.Result().Cookies()
	if len(c) != 1 || !c[0].HttpOnly || !c[0].Secure || c[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags: %+v", c)
	}
}

func TestCrossSitePostRejected(t *testing.T) {
	a := newAuthApp(t)
	for name, h := range map[string]map[string]string{
		"fetch metadata": {"Sec-Fetch-Site": "cross-site"},
		"origin":         {"Origin": "https://evil.example"},
	} {
		req := httptest.NewRequest("POST", "/api/logout", nil)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("%s: code %d", name, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/api/webauthn/login/begin", strings.NewReader("{}"))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", a.cfg.Origin)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("same-origin POST: %d", rec.Code)
	}
}
