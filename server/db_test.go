package main

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"testing"
	"time"
)

// testDatabaseURL returns the address of a fresh schema on the test Postgres server. `make test` starts the server.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("TEST_DATABASE_URL is not set: run `make test`")
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	schema := "t_" + randHex()
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// newTestStore returns a store on a fresh schema, with a fixed clock.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := openDB(testDatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := newStore(db)
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return s
}

func TestOpenDBMigratesTwiceSafely(t *testing.T) {
	url := testDatabaseURL(t)
	db, err := openDB(url)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = openDB(url)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("migrations recorded: %d, %v", n, err)
	}
}

func TestForeignKeysOn(t *testing.T) {
	s := newTestStore(t)
	_, err := s.db.Exec(`INSERT INTO blocks(page_id, type, position, data) VALUES (999, 'text', 0, '{}')`)
	if err == nil {
		t.Fatal("want foreign key error for a block on a missing page")
	}
}

func TestRootPageExists(t *testing.T) {
	s := newTestStore(t)
	var parent sql.NullInt64
	var visible bool
	err := s.db.QueryRowContext(context.Background(), `SELECT parent_id, visible FROM pages WHERE id = 1`).Scan(&parent, &visible)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Valid || !visible {
		t.Fatalf("root: parent=%v visible=%v", parent, visible)
	}
}
