package main

import (
	"bytes"
	"strings"
	"testing"
)

func cliEnv(t *testing.T) func(string) string {
	return env(map[string]string{"DATABASE_URL": testDatabaseURL(t), "ORIGIN": "http://localhost:8080"})
}

func TestInviteCommandPrintsURL(t *testing.T) {
	environ := cliEnv(t)
	var out bytes.Buffer
	if err := run([]string{"invite", "rainer"}, environ, &out); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(out.String())
	prefix := "http://localhost:8080/invite#"
	if !strings.HasPrefix(line, prefix) || len(line) < len(prefix)+20 {
		t.Fatalf("output %q", line)
	}
	// The token works in a fresh store on the same database.
	db, err := openDB(environ("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newStore(db)
	if _, err := s.peekInvite(bg, strings.TrimPrefix(line, prefix)); err != nil {
		t.Fatalf("token does not validate: %v", err)
	}
}

func TestRemoveUserCommand(t *testing.T) {
	environ := cliEnv(t)
	var out bytes.Buffer
	if err := run([]string{"invite", "rainer"}, environ, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"remove-user", "rainer"}, environ, &out); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"remove-user", "rainer"}, environ, &out); err == nil {
		t.Fatal("want error for an unknown user")
	}
}

func TestUnknownCommandFails(t *testing.T) {
	if err := run([]string{"frobnicate"}, cliEnv(t), &bytes.Buffer{}); err == nil {
		t.Fatal("want error")
	}
	if err := run([]string{"invite"}, cliEnv(t), &bytes.Buffer{}); err == nil {
		t.Fatal("want error: invite needs a name")
	}
}
