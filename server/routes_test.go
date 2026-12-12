package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// publicRoutes answer without a login. Add a route here only on purpose.
var publicRoutes = map[string]bool{
	"/":                                  true, // the 404 page
	"GET /{$}":                           true,
	"GET /{path...}":                     true,
	"GET /healthz":                       true,
	"GET /static/{ver}/{file...}":        true,
	"GET /robots.txt":                    true,
	"GET /media/{id}/{file}":             true, // checks visibility itself
	"GET /imprint":                       true,
	"GET /privacy":                       true,
	"GET /login":                         true,
	"GET /invite":                        true, // the token is behind "#"
	"GET /api/session":                   true, // answers 401 itself
	"POST /api/webauthn/register/begin":  true, // needs an invite token
	"POST /api/webauthn/register/finish": true,
	"POST /api/webauthn/login/begin":     true,
	"POST /api/webauthn/login/finish":    true,
}

func TestEveryRouteNeedsALoginUnlessListedAsPublic(t *testing.T) {
	a := newAuthApp(t)
	patterns := a.router().patterns
	if len(patterns) < 30 {
		t.Fatalf("only %d routes recorded", len(patterns))
	}
	for _, p := range patterns {
		if publicRoutes[p] {
			continue
		}
		method, path, _ := strings.Cut(p, " ")
		path = strings.NewReplacer("{id}", "1", "{kind}", "page", "{token}", "x").Replace(path)
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
		if rec.Code != 401 && !(rec.Code == 303 && rec.Header().Get("Location") == "/login") {
			t.Errorf("%s answers %d without a login", p, rec.Code)
		}
	}
}
