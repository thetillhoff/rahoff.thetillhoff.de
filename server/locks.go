package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"
)

var (
	ErrLocked = errors.New("page is locked by another session")
	ErrNoLock = errors.New("the session holds no lock on this page")
)

type LockInfo struct {
	PageID         int64
	HolderName     string
	SessionStarted time.Time
	SessionEnds    time.Time
	LockCreated    time.Time
	HolderActive   bool
	Mine           bool
}

type LockedError struct{ Info LockInfo }

func (e *LockedError) Error() string        { return ErrLocked.Error() + " (" + e.Info.HolderName + ")" }
func (e *LockedError) Is(target error) bool { return target == ErrLocked }

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// lockInfoQ returns nil when the page is free.
func (s *Store) lockInfoQ(ctx context.Context, q queryRower, pageID, mySession int64) (*LockInfo, error) {
	var holder int64
	var created, started, ends int64
	info := LockInfo{PageID: pageID}
	err := q.QueryRowContext(ctx, `
SELECT l.session_id, u.name, l.created_at, s.created_at, s.expires_at
FROM locks l JOIN sessions s ON s.id = l.session_id JOIN users u ON u.id = s.user_id WHERE l.page_id = $1`, pageID).
		Scan(&holder, &info.HolderName, &created, &started, &ends)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info.LockCreated, info.SessionStarted, info.SessionEnds = time.Unix(created, 0), time.Unix(started, 0), time.Unix(ends, 0)
	info.HolderActive = s.now().Before(info.SessionEnds)
	info.Mine = holder == mySession
	return &info, nil
}

func (s *Store) lockInfo(ctx context.Context, pageID, sessionID int64) (*LockInfo, error) {
	return s.lockInfoQ(ctx, s.db, pageID, sessionID)
}

// acquireLock takes a free lock. A lock of an expired or deleted session is replaced.
func (s *Store) acquireLock(ctx context.Context, pageID, sessionID int64) (LockInfo, error) {
	pg, err := s.page(ctx, pageID)
	if err != nil {
		return LockInfo{}, err
	}
	if pg.DeletedAt != nil {
		return LockInfo{}, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LockInfo{}, err
	}
	defer tx.Rollback()
	cur, err := s.lockInfoQ(ctx, tx, pageID, sessionID)
	if err != nil {
		return LockInfo{}, err
	}
	if cur != nil {
		if cur.Mine {
			return *cur, nil
		}
		if cur.HolderActive {
			return LockInfo{}, &LockedError{Info: *cur}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE page_id = $1`, pageID); err != nil {
			return LockInfo{}, err
		}
	}
	return s.insertLock(ctx, tx, pageID, sessionID)
}

func (s *Store) insertLock(ctx context.Context, tx *sql.Tx, pageID, sessionID int64) (LockInfo, error) {
	if _, err := tx.ExecContext(ctx, `INSERT INTO locks(page_id, session_id, created_at) VALUES ($1, $2, $3)`, pageID, sessionID, s.now().Unix()); err != nil {
		return LockInfo{}, err
	}
	info, err := s.lockInfoQ(ctx, tx, pageID, sessionID)
	if err != nil || info == nil {
		return LockInfo{}, errors.New("lock vanished")
	}
	return *info, tx.Commit()
}

// forceUnlock replaces any lock with a lock of this session. The caller confirmed the risk.
func (s *Store) forceUnlock(ctx context.Context, pageID, sessionID int64) (LockInfo, error) {
	pg, err := s.page(ctx, pageID)
	if err != nil {
		return LockInfo{}, err
	}
	if pg.DeletedAt != nil {
		return LockInfo{}, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LockInfo{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE page_id = $1`, pageID); err != nil {
		return LockInfo{}, err
	}
	return s.insertLock(ctx, tx, pageID, sessionID)
}

func (s *Store) releaseLock(ctx context.Context, pageID, sessionID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM locks WHERE page_id = $1 AND session_id = $2`, pageID, sessionID)
	return err
}

func (s *Store) releaseAllLocks(ctx context.Context, sessionID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM locks WHERE session_id = $1`, sessionID)
	return err
}

// requireLock is the check of every change to a page.
func (s *Store) requireLock(ctx context.Context, pageID, sessionID int64) error {
	info, err := s.lockInfo(ctx, pageID, sessionID)
	if err != nil {
		return err
	}
	switch {
	case info == nil:
		return ErrNoLock
	case !info.Mine:
		return &LockedError{Info: *info}
	}
	return nil
}

// checkSubtreeFree refuses a move or delete while an active other session holds a lock below the page.
func (s *Store) checkSubtreeFree(ctx context.Context, pageID, sessionID int64) error {
	sub, err := s.subtree(ctx, pageID)
	if err != nil {
		return err
	}
	for _, p := range sub {
		info, err := s.lockInfo(ctx, p.ID, sessionID)
		if err != nil {
			return err
		}
		if info != nil && !info.Mine && info.HolderActive {
			return &LockedError{Info: *info}
		}
	}
	return nil
}

func lockJSON(i LockInfo) map[string]any {
	return map[string]any{
		"page_id": i.PageID, "holder": i.HolderName, "mine": i.Mine, "holder_active": i.HolderActive,
		"session_started": i.SessionStarted.Unix(), "session_ends": i.SessionEnds.Unix(), "lock_created": i.LockCreated.Unix(),
	}
}

// writeLockError maps lock errors to the status codes of the API: 423 when another session holds the lock.
func writeLockError(w http.ResponseWriter, err error) bool {
	var le *LockedError
	switch {
	case errors.As(err, &le):
		body := lockJSON(le.Info)
		body["error"], body["message"] = "locked", le.Info.HolderName+" bearbeitet diese Seite."
		writeJSON(w, http.StatusLocked, body)
	case errors.Is(err, ErrNoLock):
		jsonError(w, http.StatusConflict, "no_lock", "Die Seite ist nicht zum Bearbeiten geöffnet.")
	default:
		return false
	}
	return true
}

func pathID(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}

func (a *App) lockRoutes(mux *router) {
	protect := func(f http.HandlerFunc) http.Handler { return a.requireUser(f) }
	acquire := func(force bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, ok := pathID(r, "id")
			sess, _ := sessionFrom(r.Context())
			if !ok {
				jsonError(w, 404, "not_found", "Die Seite wurde nicht gefunden.")
				return
			}
			var info LockInfo
			var err error
			if force {
				info, err = a.store.forceUnlock(r.Context(), id, sess.ID)
			} else {
				info, err = a.store.acquireLock(r.Context(), id, sess.ID)
			}
			switch {
			case err == nil:
				writeJSON(w, 200, lockJSON(info))
			case errors.Is(err, ErrNotFound):
				jsonError(w, 404, "not_found", "Die Seite wurde nicht gefunden.")
			case !writeLockError(w, err):
				jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
			}
		}
	}
	mux.Handle("POST /api/pages/{id}/lock", protect(acquire(false)))
	mux.Handle("POST /api/pages/{id}/lock/force", protect(acquire(true)))
	mux.Handle("POST /api/pages/{id}/lock/release", protect(func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r, "id")
		sess, _ := sessionFrom(r.Context())
		if !ok || a.store.releaseLock(r.Context(), id, sess.ID) != nil {
			jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	// Also the target of sendBeacon when the tab closes.
	mux.Handle("POST /api/locks/release", protect(func(w http.ResponseWriter, r *http.Request) {
		sess, _ := sessionFrom(r.Context())
		if a.store.releaseAllLocks(r.Context(), sess.ID) != nil {
			jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
}
