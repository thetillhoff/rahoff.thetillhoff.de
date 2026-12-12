package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newAuthApp(t *testing.T) *App {
	t.Helper()
	a, err := newAppWithStore(Config{Origin: "http://localhost:8080", ContactEmail: "x@y.de"}, newTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func post(a *App, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	return rec
}

func TestRegisterBeginReturnsChallengeForValidInvite(t *testing.T) {
	a := newAuthApp(t)
	tok, _ := a.store.createInvite(bg, "rainer")
	rec := post(a, "/api/webauthn/register/begin", `{"token":"`+tok+`"}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	json.Unmarshal(rec.Body.Bytes(), &body)
	if len(body.PublicKey.Challenge) < 16 {
		t.Fatalf("no challenge: %s", rec.Body.String())
	}
	if len(rec.Result().Cookies()) == 0 {
		t.Fatal("ceremony cookie missing")
	}
}

func TestRegisterBeginRejectsBadInvite(t *testing.T) {
	a := newAuthApp(t)
	if rec := post(a, "/api/webauthn/register/begin", `{"token":"nope"}`); rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestRegisterFinishWithoutCeremonyFails(t *testing.T) {
	a := newAuthApp(t)
	if rec := post(a, "/api/webauthn/register/finish", `{}`); rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestLoginBeginReturnsChallenge(t *testing.T) {
	a := newAuthApp(t)
	rec := post(a, "/api/webauthn/login/begin", `{}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "challenge") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestLoginFinishWithGarbageIs401(t *testing.T) {
	a := newAuthApp(t)
	begin := post(a, "/api/webauthn/login/begin", `{}`)
	rec := post(a, "/api/webauthn/login/finish", `{"id":"x"}`, begin.Result().Cookies()...)
	if rec.Code != 401 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestInvitePageServed(t *testing.T) {
	a := newAuthApp(t)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/invite", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), staticURL("auth.js")) {
		t.Fatalf("%d", rec.Code)
	}
}

func TestSessionEndpoint(t *testing.T) {
	a := newAuthApp(t)
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/session", nil))
	if rec.Code != 401 {
		t.Fatalf("%d", rec.Code)
	}
}
