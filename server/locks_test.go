package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

// twoSessions makes the users "alice" and "bob" with one session each.
func twoSessions(t *testing.T, s *Store) (alice, bob Session, aliceTok, bobTok string) {
	t.Helper()
	mkUser := func(name string) (string, Session) {
		tok, _ := s.createInvite(bg, name)
		u, err := s.consumeInvite(bg, tok)
		if err != nil {
			t.Fatal(err)
		}
		st, sess, err := s.newSession(bg, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return st, sess
	}
	aliceTok, alice = mkUser("alice")
	bobTok, bob = mkUser("bob")
	return
}

func TestAcquireFree(t *testing.T) {
	s := newTestStore(t)
	a, _, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	info, err := s.acquireLock(bg, p.ID, a.ID)
	if err != nil || !info.Mine || info.HolderName != "alice" {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestAcquireTwiceSameSession(t *testing.T) {
	s := newTestStore(t)
	a, _, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	first, _ := s.acquireLock(bg, p.ID, a.ID)
	second, err := s.acquireLock(bg, p.ID, a.ID)
	if err != nil || !second.Mine || !second.LockCreated.Equal(first.LockCreated) {
		t.Fatalf("%+v %v", second, err)
	}
}

func TestAcquireHeldByActiveSession(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	s.acquireLock(bg, p.ID, a.ID)
	_, err := s.acquireLock(bg, p.ID, b.ID)
	var le *LockedError
	if !errors.Is(err, ErrLocked) || !errors.As(err, &le) {
		t.Fatalf("got %v", err)
	}
	i := le.Info
	if i.HolderName != "alice" || !i.HolderActive || i.Mine || i.SessionStarted.IsZero() || i.SessionEnds.IsZero() || i.LockCreated.IsZero() {
		t.Fatalf("%+v", i)
	}
}

func TestTakeoverWhenHolderExpired(t *testing.T) {
	s := newTestStore(t)
	a, _, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	s.acquireLock(bg, p.ID, a.ID)
	advance(s, 25*time.Hour)
	tok, _ := s.createInvite(bg, "carol")
	u, _ := s.consumeInvite(bg, tok)
	_, c, _ := s.newSession(bg, u.ID)
	info, err := s.acquireLock(bg, p.ID, c.ID)
	if err != nil || !info.Mine || info.HolderName != "carol" {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestTakeoverWhenHolderSessionDeleted(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	s.acquireLock(bg, p.ID, a.ID)
	s.deleteSession(bg, a.ID)
	info, err := s.acquireLock(bg, p.ID, b.ID)
	if err != nil || !info.Mine {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestConcurrentAcquireOnlyOneWins(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, sid := range []int64{a.ID, b.ID} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.acquireLock(bg, p.ID, sid)
		}()
	}
	wg.Wait()
	locked := 0
	for _, e := range errs {
		if errors.Is(e, ErrLocked) {
			locked++
		} else if e != nil {
			t.Fatal(e)
		}
	}
	if locked != 1 {
		t.Fatalf("errors: %v", errs)
	}
}

func TestForceUnlockTakesOver(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	s.acquireLock(bg, p.ID, a.ID)
	info, err := s.forceUnlock(bg, p.ID, b.ID)
	if err != nil || !info.Mine || info.HolderName != "bob" {
		t.Fatalf("%+v %v", info, err)
	}
	if err := s.requireLock(bg, p.ID, a.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("alice must lose the lock: %v", err)
	}
}

func TestRequireLock(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	if err := s.requireLock(bg, p.ID, a.ID); !errors.Is(err, ErrNoLock) {
		t.Fatalf("no lock: %v", err)
	}
	s.acquireLock(bg, p.ID, a.ID)
	if err := s.requireLock(bg, p.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.requireLock(bg, p.ID, b.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("other session: %v", err)
	}
}

func TestCheckSubtreeFree(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	top := mk(t, s, 1, "category", "Top")
	child := mk(t, s, top.ID, "werk", "Child")
	s.acquireLock(bg, child.ID, a.ID)
	if err := s.checkSubtreeFree(bg, top.ID, b.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("other session below: %v", err)
	}
	if err := s.checkSubtreeFree(bg, top.ID, a.ID); err != nil {
		t.Fatalf("own lock below: %v", err)
	}
	advance(s, 25*time.Hour)
	if err := s.checkSubtreeFree(bg, top.ID, b.ID); err != nil {
		t.Fatalf("expired holder must not block: %v", err)
	}
}

func TestReleaseLocks(t *testing.T) {
	s := newTestStore(t)
	a, b, _, _ := twoSessions(t, s)
	p := mk(t, s, 1, "werk", "P")
	q := mk(t, s, 1, "werk", "Q")
	s.acquireLock(bg, p.ID, a.ID)
	s.acquireLock(bg, q.ID, a.ID)
	if err := s.releaseLock(bg, p.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.requireLock(bg, p.ID, a.ID); err != nil {
		t.Fatalf("a foreign release must not free the lock: %v", err)
	}
	if err := s.releaseLock(bg, p.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseAllLocks(bg, a.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM locks`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d locks left", n)
	}
}

func TestLockAPI(t *testing.T) {
	a := newAuthApp(t)
	_, _, aTok, bTok := twoSessions(t, a.store)
	p := mk(t, a.store, 1, "werk", "P")
	call := func(path, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		return rec
	}
	base := "/api/pages/" + strconv.FormatInt(p.ID, 10) + "/lock"
	if rec := call(base, aTok); rec.Code != 200 {
		t.Fatalf("acquire: %d %s", rec.Code, rec.Body.String())
	}
	rec := call(base, bTok)
	if rec.Code != 423 {
		t.Fatalf("locked: %d %s", rec.Code, rec.Body.String())
	}
	var info map[string]any
	json.Unmarshal(rec.Body.Bytes(), &info)
	if info["holder"] != "alice" || info["holder_active"] != true || info["session_started"] == nil || info["lock_created"] == nil {
		t.Fatalf("%v", info)
	}
	if rec := call(base+"/force", bTok); rec.Code != 200 {
		t.Fatalf("force: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("/api/locks/release", bTok); rec.Code != 200 {
		t.Fatalf("release: %d", rec.Code)
	}
	if rec := call(base, aTok); rec.Code != 200 {
		t.Fatalf("acquire after release: %d", rec.Code)
	}
}
