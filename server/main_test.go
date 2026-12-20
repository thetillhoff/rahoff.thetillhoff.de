package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"ORIGIN": "http://localhost:8080", "DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":80" || cfg.ContactEmail != "rahoff@email.de" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	cfg, err = loadConfig(env(map[string]string{"IP_HASH_KEY": "k", "DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Origin != "https://rahoff.thetillhoff.de" {
		t.Fatalf("default origin: %q", cfg.Origin)
	}
}

func TestLoadConfigRequiresHashKeyInProduction(t *testing.T) {
	if _, err := loadConfig(env(map[string]string{"ORIGIN": "https://example.org", "DATABASE_URL": "postgres://x"})); err == nil {
		t.Fatal("want error for https origin without IP_HASH_KEY")
	}
	if _, err := loadConfig(env(map[string]string{})); err == nil {
		t.Fatal("want error: default origin is https")
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	healthz(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}
