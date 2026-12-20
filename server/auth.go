package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	sessionCookie = "__Host-rahoff_session"
	maxUserName   = 40
	inviteTTL     = 7 * 24 * time.Hour
	sessionTTL    = 24 * time.Hour // without use
	renewWindow   = 4 * time.Hour
	sessionLimit  = 30 * 24 * time.Hour // since sign-in, also with use (NIST SP 800-63B-4, AAL1)
)

var (
	ErrInvalidInvite = errors.New("invite is invalid, used or expired")
	ErrNameTaken     = errors.New("another user has this name")
	ErrOwnName       = errors.New("own passkeys are added on the account page")
)

type User struct {
	ID   int64
	Name string
}

type Session struct {
	ID, UserID int64
	UserName   string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken: only the hash of a token is stored, so a copy of the database holds no usable token.
func hashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// createInvite makes a one-time link token. An existing user gets another passkey through a new invite.
func (s *Store) createInvite(ctx context.Context, name string) (string, error) {
	return s.invite(ctx, name, 0)
}

// invite with a self ID refuses the own name, and the name of another user who has a passkey or is disabled.
// Zero (the command line) allows every name.
func (s *Store) invite(ctx context.Context, name string, self int64) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", invalid("empty name")
	}
	if utf8.RuneCountInString(name) > maxUserName {
		return "", invalid("the name is too long")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	userID, name, err := findUser(ctx, tx, name)
	if err != nil {
		return "", err
	}
	created := userID == 0
	if created {
		if err := tx.QueryRowContext(ctx, `INSERT INTO users(name, created_at) VALUES ($1, $2) RETURNING id`, name, s.now().Unix()).Scan(&userID); err != nil {
			return "", err
		}
	} else if self != 0 && userID == self {
		return "", ErrOwnName
	} else if self != 0 {
		var taken bool
		if err := tx.QueryRowContext(ctx, `SELECT disabled OR EXISTS(SELECT 1 FROM credentials WHERE user_id = users.id) FROM users WHERE id = $1`, userID).Scan(&taken); err != nil {
			return "", err
		}
		if taken {
			return "", ErrNameTaken
		}
	}
	tok, err := s.insertInvite(ctx, tx, userID)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if created {
		audit("user %q created", name)
	}
	return tok, nil
}

// findUser matches a name regardless of case, also outside ASCII (SQLite folds ASCII only).
// It returns ID 0 and the given name when nobody has it.
func findUser(ctx context.Context, tx *sql.Tx, name string) (int64, string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM users ORDER BY id`)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	var foundID int64
	found := name
	for rows.Next() {
		var id int64
		var have string
		if err := rows.Scan(&id, &have); err != nil {
			return 0, "", err
		}
		if have == name {
			return id, have, nil
		}
		if foundID == 0 && strings.EqualFold(have, name) {
			foundID, found = id, have
		}
	}
	return foundID, found, rows.Err()
}

func (s *Store) insertInvite(ctx context.Context, tx *sql.Tx, userID int64) (string, error) {
	tok := newToken()
	_, err := tx.ExecContext(ctx, `INSERT INTO invites(user_id, token_hash, expires_at) VALUES ($1, $2, $3)`,
		userID, hashToken(tok), s.now().Add(inviteTTL).Unix())
	return tok, err
}

// peekInvite checks an invite without using it.
func (s *Store) peekInvite(ctx context.Context, tok string) (User, error) {
	var u User
	err := s.db.QueryRowContext(ctx, `
SELECT u.id, u.name FROM invites i JOIN users u ON u.id = i.user_id
WHERE i.token_hash = $1 AND i.used_at IS NULL AND i.expires_at > $2 AND NOT u.disabled`, hashToken(tok), s.now().Unix()).Scan(&u.ID, &u.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrInvalidInvite
	}
	return u, err
}

// consumeInvite marks the invite as used and runs the given steps in the same transaction.
// Two parallel calls cannot both succeed.
func (s *Store) consumeInvite(ctx context.Context, tok string, steps ...func(*sql.Tx) error) (User, error) {
	u, err := s.peekInvite(ctx, tok)
	if err != nil {
		return User{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE invites SET used_at = $1 WHERE token_hash = $2 AND used_at IS NULL`, s.now().Unix(), hashToken(tok))
	if err != nil {
		return User{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return User{}, ErrInvalidInvite
	}
	// Another open link of this person would stay a second way into the account.
	if _, err := tx.ExecContext(ctx, `DELETE FROM invites WHERE user_id = $1 AND used_at IS NULL`, u.ID); err != nil {
		return User{}, err
	}
	for _, step := range steps {
		if err := step(tx); err != nil {
			return User{}, err
		}
	}
	return u, tx.Commit()
}

func (s *Store) newSession(ctx context.Context, userID int64, label ...string) (string, Session, error) {
	tok := newToken()
	now := s.now()
	var id int64
	err := s.db.QueryRowContext(ctx, `INSERT INTO sessions(user_id, token_hash, label, created_at, last_used_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		userID, hashToken(tok), strings.Join(label, " "), now.Unix(), now.Unix(), now.Add(sessionTTL).Unix()).Scan(&id)
	if err != nil {
		return "", Session{}, err
	}
	sess, err := s.sessionByID(ctx, id)
	return tok, sess, err
}

func (s *Store) sessionByID(ctx context.Context, id int64) (Session, error) {
	return s.scanSession(s.db.QueryRowContext(ctx, `
SELECT s.id, s.user_id, u.name, s.created_at, s.expires_at FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = $1`, id))
}

func (s *Store) scanSession(r *sql.Row) (Session, error) {
	var sess Session
	var created, expires int64
	err := r.Scan(&sess.ID, &sess.UserID, &sess.UserName, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	sess.CreatedAt, sess.ExpiresAt = time.Unix(created, 0), time.Unix(expires, 0)
	return sess, nil
}

// sessionByToken returns the live session. With renew, a call in the last 4 hours starts a new 24 hours,
// but never past the limit since sign-in.
func (s *Store) sessionByToken(ctx context.Context, tok string, renew bool) (Session, error) {
	sess, err := s.scanSession(s.db.QueryRowContext(ctx, `
SELECT s.id, s.user_id, u.name, s.created_at, s.expires_at FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = $1 AND NOT u.disabled`, hashToken(tok)))
	if err != nil {
		return Session{}, err
	}
	now := s.now()
	limit := sess.CreatedAt.Add(sessionLimit)
	if !now.Before(sess.ExpiresAt) || !now.Before(limit) {
		return Session{}, ErrNotFound
	}
	if renew {
		// At most one write an hour.
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_used_at = $1 WHERE id = $2 AND COALESCE(last_used_at, 0) <= $3`,
			now.Unix(), sess.ID, now.Add(-time.Hour).Unix()); err != nil {
			return Session{}, err
		}
	}
	if renew && sess.ExpiresAt.Sub(now) <= renewWindow {
		sess.ExpiresAt = now.Add(sessionTTL)
		if sess.ExpiresAt.After(limit) {
			sess.ExpiresAt = limit
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET expires_at = $1 WHERE id = $2`, sess.ExpiresAt.Unix(), sess.ID); err != nil {
			return Session{}, err
		}
	}
	return sess, nil
}

func (s *Store) deleteSession(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = $1`, id)
	return err
}

// removeUser deletes the user with passkeys, invites, sessions and (through them) locks.
func (s *Store) removeUser(ctx context.Context, name string) error {
	return s.deleteUser(ctx, `DELETE FROM users WHERE name = $1`, name)
}

func (s *Store) removeUserByID(ctx context.Context, id int64) error {
	return s.deleteUser(ctx, `DELETE FROM users WHERE id = $1`, id)
}

func (s *Store) deleteUser(ctx context.Context, query string, arg any) error {
	res, err := s.db.ExecContext(ctx, query, arg)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type sessionKey struct{}

func sessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(Session)
	return s, ok
}

func (a *App) setSessionCookie(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/", MaxAge: 30 * 86400,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

// requireUser lets a request through only with a live session. It counts as a user action (renews the session).
func (a *App) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil {
			if sess, err := a.store.sessionByToken(r.Context(), c.Value, true); err == nil {
				a.setSessionCookie(w, c.Value)
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess)))
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login_required", "message": "Bitte erneut anmelden."})
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}

// optionalSession adds the session to the context when there is one. It does not renew the session.
func (a *App) optionalSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil {
			if sess, err := a.store.sessionByToken(r.Context(), c.Value, false); err == nil {
				r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sameSiteOnly refuses a state-changing request that a browser marks as cross-site. A request without
// both headers (curl, old browsers) passes: the session cookie is SameSite=Lax and is not sent cross-site on POST.
func (a *App) sameSiteOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				jsonError(w, http.StatusForbidden, "cross_site", "Die Anfrage kommt von einer anderen Webseite.")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != a.cfg.Origin {
				jsonError(w, http.StatusForbidden, "cross_site", "Die Anfrage kommt von einer anderen Webseite.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
