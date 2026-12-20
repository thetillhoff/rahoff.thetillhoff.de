package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestFinishCallsStopReadingAHugeBody(t *testing.T) {
	a := newAuthApp(t)
	begin := post(a, "/api/webauthn/login/begin", `{}`)
	body := &countingReader{r: strings.NewReader(`{"id":"` + strings.Repeat("a", 4<<20))}
	req := httptest.NewRequest("POST", "/api/webauthn/login/finish", body)
	for _, c := range begin.Result().Cookies() {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code < 400 || body.n > 128<<10 {
		t.Fatalf("code %d, read %d bytes", rec.Code, body.n)
	}
}

func TestInviteLinkKeepsTheTokenBehindTheHash(t *testing.T) {
	m := newAdmin(t)
	rec := m.invite(t, "Neu")
	if !strings.Contains(rec.Body.String(), "http://localhost:8080/invite#") {
		t.Fatalf("link: %s", rec.Body)
	}
	if page := get(m.a, "/invite"); page.Code != 200 {
		t.Errorf("invite page: %d", page.Code)
	}
	if old := get(m.a, "/invite/abc"); old.Code != 404 {
		t.Errorf("a token in the path: %d", old.Code)
	}
}

func TestAccountChangesAreLoggedWithoutTheToken(t *testing.T) {
	m := newAdmin(t)
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	token := inviteToken(t, m.invite(t, "Neu"))
	redeem(t, m.a, token)
	m.act(t, "disable", m.users(t)["Neu"].ID)
	got := out.String()
	for _, want := range []string{`user "Neu" created`, `invite link for "Neu" created by "editor"`, `passkey added to "Neu"`, `disable of "Neu" by "editor"`} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, token) {
		t.Error("the log holds the token")
	}
}

func TestNamesThatDifferOnlyInCaseAreOneUser(t *testing.T) {
	m := newAdmin(t)
	enrol(t, m.a, "Änne Muster")
	if rec := m.invite(t, "  änne   muster "); rec.Code != 409 {
		t.Fatalf("second spelling: %d %s", rec.Code, rec.Body)
	}
	if _, err := m.a.store.createInvite(bg, "ÄNNE MUSTER"); err != nil {
		t.Fatal(err)
	}
	if n := len(m.users(t)); n != 2 {
		t.Fatalf("%d users", n)
	}
}

func TestAFailedRedemptionLeavesTheInviteUsable(t *testing.T) {
	a := newAuthApp(t)
	token, _ := a.store.createInvite(bg, "Neu")
	if _, err := a.store.db.Exec(`CREATE FUNCTION no_keys() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'full'; END $$ LANGUAGE plpgsql;
		CREATE TRIGGER no_keys BEFORE INSERT ON credentials FOR EACH ROW EXECUTE FUNCTION no_keys()`); err != nil {
		t.Fatal(err)
	}
	if _, rec := redeem(t, a, token); rec.Code == 200 {
		t.Fatal("redeemed without a stored passkey")
	}
	if _, err := a.store.peekInvite(bg, token); err != nil {
		t.Fatalf("the invite is spent: %v", err)
	}
}

func TestASessionEndsThirtyDaysAfterSignIn(t *testing.T) {
	a := newAuthApp(t)
	start := time.Now()
	now := start
	a.store.now = func() time.Time { return now }
	_, c := enrol(t, a, "editor")
	for now.Sub(start) < 29*24*time.Hour {
		now = now.Add(22 * time.Hour) // inside the renew window every time
		if _, err := a.store.sessionByToken(bg, c.Value, true); err != nil {
			t.Fatalf("after %v: %v", now.Sub(start), err)
		}
	}
	now = start.Add(30*24*time.Hour + time.Minute)
	if _, err := a.store.sessionByToken(bg, c.Value, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after 30 days: %v", err)
	}
}

type accountView struct {
	Passkeys []struct {
		ID   int64
		Name string
	}
	Sessions []struct {
		ID      int64
		Label   string
		Current bool
	}
}

func (m admin) account(t *testing.T) accountView {
	t.Helper()
	rec := get(m.a, "/api/account", m.cookie)
	var v accountView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); rec.Code != 200 || err != nil {
		t.Fatalf("account: %d %v %s", rec.Code, err, rec.Body)
	}
	return v
}

func (m admin) gated(t *testing.T, method, path, action, target string) *httptest.ResponseRecorder {
	t.Helper()
	signed, cookies := m.confirmation(t, action, target)
	return send(m.a, method, path, `{"passkey":`+signed+`}`, cookies...)
}

func (m admin) addPasskey(t *testing.T) *softKey {
	t.Helper()
	signed, cookies := m.confirmation(t, "passkey.add", "")
	begin := send(m.a, "POST", "/api/account/passkeys/begin", `{"passkey":`+signed+`}`, cookies...)
	next := []*http.Cookie{m.cookie}
	for _, c := range begin.Result().Cookies() {
		if c.Name == ceremonyCookie {
			next = append(next, c)
		}
	}
	k := newSoftKey(t)
	if rec := send(m.a, "POST", "/api/account/passkeys/finish", k.create(t, options(t, begin)), next...); rec.Code != 200 {
		t.Fatalf("add finish: %d %s", rec.Code, rec.Body)
	}
	return k
}

func TestAddRenameAndRemoveOwnPasskeys(t *testing.T) {
	m := newAdmin(t)
	if rec := send(m.a, "POST", "/api/account/passkeys/begin", `{}`, m.cookie); rec.Code != 403 {
		t.Fatalf("add without confirmation: %d", rec.Code)
	}
	second := m.addPasskey(t)
	if rec := login(t, m.a, second); rec.Code != 200 {
		t.Fatalf("sign in with the added passkey: %d %s", rec.Code, rec.Body)
	}
	keys := m.account(t).Passkeys
	if len(keys) != 2 || keys[0].Name == "" {
		t.Fatalf("passkeys: %+v", keys)
	}
	path := fmt.Sprintf("/api/account/passkeys/%d", keys[1].ID)
	if rec := send(m.a, "PATCH", path, `{"name":"Tablet"}`, m.cookie); rec.Code != 200 {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	if got := m.account(t).Passkeys[1].Name; got != "Tablet" {
		t.Errorf("name %q", got)
	}
	if rec := send(m.a, "DELETE", path, `{}`, m.cookie); rec.Code != 403 {
		t.Errorf("remove without confirmation: %d", rec.Code)
	}
	if rec := m.gated(t, "DELETE", path, "passkey.remove", fmt.Sprint(keys[1].ID)); rec.Code != 200 {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec := login(t, m.a, second); rec.Code == 200 {
		t.Error("a removed passkey signs in")
	}
	last := m.gated(t, "DELETE", fmt.Sprintf("/api/account/passkeys/%d", keys[0].ID), "passkey.remove", fmt.Sprint(keys[0].ID))
	if last.Code != 409 {
		t.Errorf("remove the last passkey: %d", last.Code)
	}
}

func TestAPasskeyOfAnotherUserIsNotFound(t *testing.T) {
	m := newAdmin(t)
	_, other := enrol(t, m.a, "other")
	theirs := admin{m.a, nil, other}.account(t).Passkeys[0].ID
	path := fmt.Sprintf("/api/account/passkeys/%d", theirs)
	if rec := send(m.a, "PATCH", path, `{"name":"x"}`, m.cookie); rec.Code != 404 {
		t.Errorf("rename: %d", rec.Code)
	}
	if rec := m.gated(t, "DELETE", path, "passkey.remove", fmt.Sprint(theirs)); rec.Code != 404 && rec.Code != 409 {
		t.Errorf("remove: %d", rec.Code)
	}
}

func TestEndOtherSessions(t *testing.T) {
	m := newAdmin(t)
	second := sessionFromResponse(login(t, m.a, m.key))
	third := sessionFromResponse(login(t, m.a, m.key))
	sessions := m.account(t).Sessions
	if len(sessions) != 3 {
		t.Fatalf("sessions: %+v", sessions)
	}
	var current, other int64
	for _, s := range sessions {
		if s.Current {
			current = s.ID
		} else if other == 0 || s.ID < other {
			other = s.ID
		}
	}
	if rec := m.gated(t, "DELETE", fmt.Sprintf("/api/account/sessions/%d", current), "session.end", fmt.Sprint(current)); rec.Code != 400 {
		t.Errorf("end the current session: %d", rec.Code)
	}
	if rec := send(m.a, "DELETE", "/api/account/sessions", `{}`, m.cookie); rec.Code != 403 {
		t.Errorf("without confirmation: %d", rec.Code)
	}
	if rec := m.gated(t, "DELETE", fmt.Sprintf("/api/account/sessions/%d", other), "session.end", fmt.Sprint(other)); rec.Code != 200 {
		t.Fatalf("end one: %d %s", rec.Code, rec.Body)
	}
	if rec := get(m.a, "/api/account", second); rec.Code != 401 {
		t.Errorf("the ended session answers %d", rec.Code)
	}
	if rec := m.gated(t, "DELETE", "/api/account/sessions", "session.end", "others"); rec.Code != 200 {
		t.Fatalf("end others: %d %s", rec.Code, rec.Body)
	}
	if rec := get(m.a, "/api/account", third); rec.Code != 401 {
		t.Errorf("the other session answers %d", rec.Code)
	}
	if n := len(m.account(t).Sessions); n != 1 {
		t.Errorf("%d sessions left", n)
	}
}

func TestAccountPage(t *testing.T) {
	m := newAdmin(t)
	if rec := get(m.a, "/edit/account", m.cookie); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Mein Konto") {
		t.Fatalf("account page: %d", rec.Code)
	}
}
