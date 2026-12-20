package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

type userInfo struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // invited (no passkey yet), active or disabled
	Self  bool   `json:"self"`
}

func (s *Store) users(ctx context.Context) ([]userInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, CASE WHEN disabled THEN 'disabled'
  WHEN EXISTS(SELECT 1 FROM credentials c WHERE c.user_id = users.id) THEN 'active' ELSE 'invited' END
FROM users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []userInfo{}
	for rows.Next() {
		var u userInfo
		if err := rows.Scan(&u.ID, &u.Name, &u.State); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

// setDisabled blocks or allows sign-in and link redemption. Disabling ends the sessions.
func (s *Store) setDisabled(ctx context.Context, id int64, disabled bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE users SET disabled = $1 WHERE id = $2`, disabled, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if disabled {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resetPasskeys removes every way into the account and returns the token of a new invite.
func (s *Store) resetPasskeys(ctx context.Context, id int64) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = $1`, id).Scan(&exists); err != nil {
		return "", err
	}
	if exists == 0 {
		return "", ErrNotFound
	}
	for _, q := range []string{
		`DELETE FROM credentials WHERE user_id = $1`,
		`DELETE FROM sessions WHERE user_id = $1`,
		`DELETE FROM invites WHERE user_id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return "", err
		}
	}
	token, err := s.insertInvite(ctx, tx, id)
	if err != nil {
		return "", err
	}
	return token, tx.Commit()
}

func (a *App) apiUsers(w http.ResponseWriter, r *http.Request, sess Session) {
	list, err := a.store.users(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	for i := range list {
		list[i].Self = list[i].ID == sess.UserID
	}
	writeJSON(w, 200, map[string]any{"users": list})
}

func (a *App) inviteURL(token string) string { return a.cfg.Origin + "/invite#" + token }

func (s *Store) userName(ctx context.Context, id int64) string {
	var name string
	// An unknown ID gives an empty name; the action itself reports it.
	_ = s.db.QueryRowContext(ctx, `SELECT name FROM users WHERE id = $1`, id).Scan(&name)
	return name
}

// confirmBegin starts the passkey prompt for one account action of this session.
func (a *App) confirmBegin(w http.ResponseWriter, r *http.Request, sess Session) {
	var in struct {
		Action string `json:"action"`
		Target string `json:"target"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	user, err := a.store.loadWAUser(r.Context(), sess.UserID)
	if err != nil {
		a.fail(w, err)
		return
	}
	assertion, session, err := a.wa.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		a.fail(w, fmt.Errorf("begin confirmation: %w", err))
		return
	}
	a.startCeremony(w, r, ceremony{kind: "confirm", session: *session, sessionID: sess.ID, action: in.Action, target: in.Target})
	writeJSON(w, 200, assertion)
}

// confirmed checks the signed answer. It is valid once, for this session, action and target.
func (a *App) confirmed(w http.ResponseWriter, r *http.Request, sess Session, action, target string, signed json.RawMessage) bool {
	if a.userBlocked(r, sess.UserID) {
		tooMany(w)
		return false
	}
	err := func() error {
		c, ok := a.takeCeremony(r, "confirm")
		if !ok || c.sessionID != sess.ID || c.action != action || c.target != target {
			return errors.New("no matching confirmation")
		}
		user, err := a.store.loadWAUser(r.Context(), sess.UserID)
		if err != nil {
			return err
		}
		parsed, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(signed))
		if err != nil {
			return err
		}
		// Only a signed answer that fails counts: a missing or expired prompt is no attempt.
		cred, err := a.wa.ValidateLogin(user, c.session, parsed)
		if err != nil {
			a.refused(r, sess.UserID)
			return err
		}
		if cred.Authenticator.CloneWarning {
			a.refused(r, sess.UserID)
			return errors.New("clone warning")
		}
		_, err = a.store.updateCredential(r.Context(), user.ID, cred)
		return err
	}()
	if err != nil {
		jsonError(w, http.StatusForbidden, "confirm_required", "Bitte die Aktion mit dem Passkey bestätigen.")
		return false
	}
	return true
}

type accountRequest struct {
	Name    string          `json:"name"`
	Passkey json.RawMessage `json:"passkey"`
}

func readAccountRequest(w http.ResponseWriter, r *http.Request) accountRequest {
	var in accountRequest
	// An unreadable body has no confirmation, and the check refuses it.
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in)
	return in
}

func (a *App) apiInvite(w http.ResponseWriter, r *http.Request, sess Session) {
	in := readAccountRequest(w, r)
	if !a.confirmed(w, r, sess, "invite", strings.TrimSpace(in.Name), in.Passkey) {
		return
	}
	if utf8.RuneCountInString(strings.Join(strings.Fields(in.Name), " ")) > maxUserName {
		jsonError(w, 400, "bad_name", fmt.Sprintf("Der Name darf höchstens %d Zeichen haben.", maxUserName))
		return
	}
	token, err := a.store.invite(r.Context(), in.Name, sess.UserID)
	if errors.Is(err, ErrOwnName) {
		jsonError(w, 409, "own_name", "Eigene Passkeys bitte unter „Mein Konto“ hinzufügen.")
		return
	}
	if errors.Is(err, ErrNameTaken) {
		jsonError(w, 409, "name_taken", "Diesen Namen gibt es schon. Bei verlorenem Passkey bitte „Passkey zurücksetzen“ verwenden.")
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	audit("invite link for %q created by %q", strings.Join(strings.Fields(in.Name), " "), sess.UserName)
	writeJSON(w, 200, map[string]string{"url": a.inviteURL(token)})
}

// accountAction runs a confirmed action on another user. Nobody acts on their own account,
// so at least one user who can sign in always remains.
func (a *App) accountAction(action string, selfAllowed bool, run func(ctx context.Context, id int64) (map[string]string, error)) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request, sess Session) {
		id, ok := idOr404(w, r)
		if !ok {
			return
		}
		if id == sess.UserID && !selfAllowed {
			jsonError(w, 400, "self", "Das ist für das eigene Konto nicht möglich.")
			return
		}
		in := readAccountRequest(w, r)
		if !a.confirmed(w, r, sess, action, strconv.FormatInt(id, 10), in.Passkey) {
			return
		}
		name := a.store.userName(r.Context(), id)
		out, err := run(r.Context(), id)
		if err != nil {
			a.fail(w, err)
			return
		}
		audit("%s of %q by %q", action, name, sess.UserName)
		writeJSON(w, 200, out)
	}
}

func (a *App) userRoutes(mux *router, h func(handlerFunc) http.Handler) {
	a.accountRoutes(mux, h)
	done := func(err error) (map[string]string, error) { return map[string]string{}, err }
	mux.Handle("GET /api/users", h(a.apiUsers))
	mux.Handle("POST /api/webauthn/confirm", h(a.confirmBegin))
	mux.Handle("POST /api/users/invite", h(a.apiInvite))
	mux.Handle("DELETE /api/users/{id}", h(a.accountAction("remove", false, func(ctx context.Context, id int64) (map[string]string, error) {
		return done(a.store.removeUserByID(ctx, id))
	})))
	mux.Handle("POST /api/users/{id}/disable", h(a.accountAction("disable", false, func(ctx context.Context, id int64) (map[string]string, error) {
		return done(a.store.setDisabled(ctx, id, true))
	})))
	mux.Handle("POST /api/users/{id}/enable", h(a.accountAction("enable", true, func(ctx context.Context, id int64) (map[string]string, error) {
		return done(a.store.setDisabled(ctx, id, false))
	})))
	mux.Handle("POST /api/users/{id}/reset", h(a.accountAction("reset", false, func(ctx context.Context, id int64) (map[string]string, error) {
		token, err := a.store.resetPasskeys(ctx, id)
		return map[string]string{"url": a.inviteURL(token)}, err
	})))
}
