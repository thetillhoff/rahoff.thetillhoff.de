package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// audit logs a change of accounts, passkeys or sessions. Never pass a token.
func audit(format string, args ...any) { log.Printf("account: "+format, args...) }

// deviceLabel is what a person recognises a passkey or session by: a guess from the user agent.
func deviceLabel(userAgent string) string {
	pick := func(other string, pairs ...[2]string) string {
		for _, p := range pairs {
			if strings.Contains(userAgent, p[0]) {
				return p[1]
			}
		}
		return other
	}
	browser := pick("Unbekannter Browser", [2]string{"Firefox/", "Firefox"}, [2]string{"FxiOS/", "Firefox"}, [2]string{"Edg", "Edge"},
		[2]string{"CriOS/", "Chrome"}, [2]string{"Chrome/", "Chrome"}, [2]string{"Safari/", "Safari"})
	system := pick("unbekanntes Gerät", [2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"}, [2]string{"Android", "Android"},
		[2]string{"Windows", "Windows"}, [2]string{"Mac OS X", "macOS"}, [2]string{"Linux", "Linux"})
	return browser + " auf " + system
}

const maxPasskeyName = 60

// passkeyName cleans a chosen name. Empty means a name from the device.
func passkeyName(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	name := strings.Join(strings.Fields(raw), " ")
	if utf8.RuneCountInString(name) > maxPasskeyName {
		jsonError(w, 400, "bad_name", "Der Name ist zu lang.")
		return "", false
	}
	if name == "" {
		name = deviceLabel(r.UserAgent())
	}
	return name, true
}

type passkeyInfo struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt *int64 `json:"last_used_at"`
	Current    bool   `json:"current"` // this sign-in used it
}

// sessionPasskey is the passkey that the sign-in used, 0 when unknown.
func (s *Store) sessionPasskey(ctx context.Context, sessionID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(credential_id, 0) FROM sessions WHERE id = $1`, sessionID).Scan(&id)
	return id, err
}

type sessionRow struct {
	ID         int64  `json:"id"`
	Label      string `json:"label"`
	Current    bool   `json:"current"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt *int64 `json:"last_used_at"`
}

func (s *Store) passkeys(ctx context.Context, userID int64) ([]passkeyInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, last_used_at FROM credentials WHERE user_id = $1 ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []passkeyInfo{}
	for rows.Next() {
		var p passkeyInfo
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		if p.Name == "" {
			p.Name = "Passkey"
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) sessions(ctx context.Context, userID int64) ([]sessionRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, label, created_at, last_used_at FROM sessions
WHERE user_id = $1 AND expires_at > $2 ORDER BY id DESC`, userID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []sessionRow{}
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(&r.ID, &r.Label, &r.CreatedAt, &r.LastUsedAt); err != nil {
			return nil, err
		}
		if r.Label == "" {
			r.Label = "Unbekanntes Gerät"
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

var errLastPasskey = errors.New("the last passkey stays")

// removePasskey refuses the last one: the account would have no way in.
func (s *Store) removePasskey(ctx context.Context, userID, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count, own int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE id = $1) FROM credentials WHERE user_id = $2`, id, userID).Scan(&count, &own); err != nil {
		return err
	}
	if own == 0 {
		return ErrNotFound
	}
	if count <= 1 {
		return errLastPasskey
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM credentials WHERE id = $1 AND user_id = $2`, id, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// changeOwn runs a statement on a row of the user. No row means not found.
func (s *Store) changeOwn(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (a *App) apiAccount(w http.ResponseWriter, r *http.Request, sess Session) {
	keys, err := a.store.passkeys(r.Context(), sess.UserID)
	if err != nil {
		a.fail(w, err)
		return
	}
	list, err := a.store.sessions(r.Context(), sess.UserID)
	if err != nil {
		a.fail(w, err)
		return
	}
	for i := range list {
		list[i].Current = list[i].ID == sess.ID
	}
	own, err := a.store.sessionPasskey(r.Context(), sess.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	for i := range keys {
		keys[i].Current = keys[i].ID == own
	}
	writeJSON(w, 200, map[string]any{"passkeys": keys, "sessions": list, "device": deviceLabel(r.UserAgent())})
}

func (a *App) addPasskeyBegin(w http.ResponseWriter, r *http.Request, sess Session) {
	in := readAccountRequest(w, r)
	if !a.confirmed(w, r, sess, "passkey.add", "", in.Passkey) {
		return
	}
	name, ok := passkeyName(w, r, in.Name)
	if !ok {
		return
	}
	user, err := a.store.loadWAUser(r.Context(), sess.UserID)
	if err != nil {
		a.fail(w, err)
		return
	}
	creation, session, err := a.wa.BeginRegistration(user,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(webauthn.Credentials(user.creds).CredentialDescriptors()))
	if err != nil {
		a.fail(w, fmt.Errorf("begin registration: %w", err))
		return
	}
	a.startCeremony(w, r, ceremony{kind: "add", session: *session, sessionID: sess.ID, keyName: name})
	writeJSON(w, 200, creation)
}

func (a *App) addPasskeyFinish(w http.ResponseWriter, r *http.Request, sess Session) {
	c, ok := a.takeCeremony(r, "add")
	if !ok || c.sessionID != sess.ID {
		jsonError(w, 400, "no_ceremony", "Der Vorgang ist abgelaufen. Bitte erneut versuchen.")
		return
	}
	user, err := a.store.loadWAUser(r.Context(), sess.UserID)
	if err != nil {
		a.fail(w, err)
		return
	}
	cred, err := a.wa.FinishRegistration(user, c.session, r)
	if err != nil {
		a.refused(r, sess.UserID)
		jsonError(w, 400, "registration_failed", "Der Passkey konnte nicht gespeichert werden.")
		return
	}
	if _, err := a.store.addCredential(r.Context(), a.store.db, sess.UserID, cred, c.keyName); err != nil {
		a.fail(w, err)
		return
	}
	audit("passkey added to %q on the account page", sess.UserName)
	writeJSON(w, 200, map[string]any{})
}

func (a *App) renamePasskey(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.Join(strings.Fields(in.Name), " ")
	if name == "" || utf8.RuneCountInString(name) > maxPasskeyName {
		jsonError(w, 400, "bad_name", "Der Name ist leer oder zu lang.")
		return
	}
	if err := a.store.changeOwn(r.Context(), `UPDATE credentials SET name = $1 WHERE id = $2 AND user_id = $3`, name, id, sess.UserID); err != nil {
		a.fail(w, err)
		return
	}
	audit("passkey %d of %q renamed", id, sess.UserName)
	writeJSON(w, 200, map[string]any{})
}

func (a *App) apiRemovePasskey(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	if !a.confirmed(w, r, sess, "passkey.remove", strconv.FormatInt(id, 10), readAccountRequest(w, r).Passkey) {
		return
	}
	own, err := a.store.sessionPasskey(r.Context(), sess.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	// The sign-ins that used the passkey go with it.
	err = a.store.removePasskey(r.Context(), sess.UserID, id)
	if errors.Is(err, errLastPasskey) {
		jsonError(w, 409, "last_passkey", "Der letzte Passkey kann nicht entfernt werden.")
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	audit("passkey %d of %q removed, with its sign-ins", id, sess.UserName)
	writeJSON(w, 200, map[string]any{"signed_out": id == own})
}

func (a *App) apiEndSession(w http.ResponseWriter, r *http.Request, sess Session) {
	id, ok := idOr404(w, r)
	if !ok {
		return
	}
	if id == sess.ID {
		jsonError(w, 400, "current_session", "Für dieses Gerät bitte „Abmelden“ verwenden.")
		return
	}
	if !a.confirmed(w, r, sess, "session.end", strconv.FormatInt(id, 10), readAccountRequest(w, r).Passkey) {
		return
	}
	if err := a.store.changeOwn(r.Context(), `DELETE FROM sessions WHERE id = $1 AND user_id = $2`, id, sess.UserID); err != nil {
		a.fail(w, err)
		return
	}
	audit("session %d of %q ended", id, sess.UserName)
	writeJSON(w, 200, map[string]any{})
}

func (a *App) apiEndOtherSessions(w http.ResponseWriter, r *http.Request, sess Session) {
	if !a.confirmed(w, r, sess, "session.end", "others", readAccountRequest(w, r).Passkey) {
		return
	}
	if _, err := a.store.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, sess.UserID, sess.ID); err != nil {
		a.fail(w, err)
		return
	}
	audit("all other sessions of %q ended", sess.UserName)
	writeJSON(w, 200, map[string]any{})
}

func (a *App) accountRoutes(mux *router, h func(handlerFunc) http.Handler) {
	mux.Handle("GET /api/account", h(a.apiAccount))
	mux.Handle("POST /api/account/passkeys/begin", h(a.addPasskeyBegin))
	mux.Handle("POST /api/account/passkeys/finish", h(a.addPasskeyFinish))
	mux.Handle("PATCH /api/account/passkeys/{id}", h(a.renamePasskey))
	mux.Handle("DELETE /api/account/passkeys/{id}", h(a.apiRemovePasskey))
	mux.Handle("DELETE /api/account/sessions", h(a.apiEndOtherSessions))
	mux.Handle("DELETE /api/account/sessions/{id}", h(a.apiEndSession))
}
