package main

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	// The __Host- prefix keeps a sibling subdomain from setting the cookie. It needs Secure and Path "/".
	ceremonyCookie = "__Host-rahoff_ceremony"
	// openPerAddress bounds the started, unfinished prompts of one address. With maxAddresses
	// it bounds the memory that unauthenticated callers can use.
	openPerAddress = 10
)

type waUser struct {
	User
	creds []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(u.ID))
	return b
}
func (u *waUser) WebAuthnName() string                       { return u.Name }
func (u *waUser) WebAuthnDisplayName() string                { return u.Name }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Store) loadWAUser(ctx context.Context, id int64) (*waUser, error) {
	u := &waUser{}
	if err := s.db.QueryRowContext(ctx, `SELECT id, name FROM users WHERE id = $1 AND NOT disabled`, id).Scan(&u.ID, &u.Name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cred_json FROM credentials WHERE user_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		u.creds = append(u.creds, c)
	}
	return u, rows.Err()
}

func (s *Store) addCredential(ctx context.Context, db execer, userID int64, c *webauthn.Credential, name string) (int64, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return 0, err
	}
	var id int64
	err = db.QueryRowContext(ctx, `INSERT INTO credentials(user_id, cred_json, name, created_at) VALUES ($1, $2, $3, $4) RETURNING id`, userID, string(raw), name, s.now().Unix()).Scan(&id)
	return id, err
}

// updateCredential stores the new sign count after a login.
func (s *Store) updateCredential(ctx context.Context, userID int64, c *webauthn.Credential) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, cred_json FROM credentials WHERE user_id = $1`, userID)
	if err != nil {
		return 0, err
	}
	type row struct {
		id  int64
		raw string
	}
	var all []row
	for rows.Next() {
		var r row
		rows.Scan(&r.id, &r.raw)
		all = append(all, r)
	}
	rows.Close()
	for _, r := range all {
		var old webauthn.Credential
		if json.Unmarshal([]byte(r.raw), &old) == nil && string(old.ID) == string(c.ID) {
			raw, _ := json.Marshal(c)
			_, err := s.db.ExecContext(ctx, `UPDATE credentials SET cred_json = $1, last_used_at = $2 WHERE id = $3`, string(raw), s.now().Unix(), r.id)
			return r.id, err
		}
	}
	return 0, ErrNotFound
}

type ceremony struct {
	kind    string // register, add, login or confirm
	session webauthn.SessionData
	invite  string
	keyName string
	userID  int64
	// A confirmation is bound to one login session, action and target.
	sessionID      int64
	action, target string
	expires        time.Time
	address        string
}

type ceremonies struct {
	mu        sync.Mutex
	m         map[string]ceremony
	byAddress map[string][]string // tokens, oldest first
}

func (c *ceremonies) put(address string, v ceremony) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m, c.byAddress = map[string]ceremony{}, map[string][]string{}
	}
	now := time.Now()
	if _, known := c.byAddress[address]; !known && len(c.byAddress) >= maxAddresses {
		c.dropExpired(now)
		for other := range c.byAddress {
			if len(c.byAddress) < maxAddresses {
				break
			}
			c.forget(other)
		}
	}
	open := c.byAddress[address][:0]
	for _, tok := range c.byAddress[address] {
		if e, ok := c.m[tok]; ok && now.Before(e.expires) {
			open = append(open, tok)
		} else {
			delete(c.m, tok)
		}
	}
	for len(open) >= openPerAddress {
		delete(c.m, open[0])
		open = open[1:]
	}
	tok := newToken()
	v.address, v.expires = address, now.Add(5*time.Minute)
	c.m[tok] = v
	c.byAddress[address] = append(open, tok)
	return tok
}

func (c *ceremonies) forget(address string) {
	for _, tok := range c.byAddress[address] {
		delete(c.m, tok)
	}
	delete(c.byAddress, address)
}

func (c *ceremonies) dropExpired(now time.Time) {
	for address, toks := range c.byAddress {
		// The newest expires last.
		if e, ok := c.m[toks[len(toks)-1]]; !ok || now.After(e.expires) {
			c.forget(address)
		}
	}
}

func (c *ceremonies) take(tok string) (ceremony, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[tok]
	if !ok {
		return ceremony{}, false
	}
	delete(c.m, tok)
	open := slices.DeleteFunc(c.byAddress[v.address], func(t string) bool { return t == tok })
	if len(open) == 0 {
		delete(c.byAddress, v.address)
	} else {
		c.byAddress[v.address] = open
	}
	return v, time.Now().Before(v.expires)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func (a *App) startCeremony(w http.ResponseWriter, r *http.Request, c ceremony) {
	http.SetCookie(w, &http.Cookie{
		Name: ceremonyCookie, Value: a.ceremonies.put(addressKey(clientIP(r)), c), Path: "/", MaxAge: 300,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	})
}

func (a *App) takeCeremony(r *http.Request, kind string) (ceremony, bool) {
	c, err := r.Cookie(ceremonyCookie)
	if err != nil {
		return ceremony{}, false
	}
	v, ok := a.ceremonies.take(c.Value)
	return v, ok && v.kind == kind
}

func (a *App) registerBegin(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		jsonError(w, 400, "bad_request", "Ungültige Anfrage.")
		return
	}
	keyName, ok := passkeyName(w, r, in.Name)
	if !ok {
		return
	}
	inv, err := a.store.peekInvite(r.Context(), in.Token)
	if err == nil && a.userBlocked(r, inv.ID) {
		tooMany(w)
		return
	}
	if err != nil {
		a.refused(r, 0)
		jsonError(w, 400, "invalid_invite", "Der Einladungslink ist ungültig oder abgelaufen.")
		return
	}
	user, err := a.store.loadWAUser(r.Context(), inv.ID)
	if err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	creation, session, err := a.wa.BeginRegistration(user,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(webauthn.Credentials(user.creds).CredentialDescriptors()))
	if err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	a.startCeremony(w, r, ceremony{kind: "register", session: *session, invite: in.Token, userID: inv.ID, keyName: keyName})
	writeJSON(w, 200, creation)
}

func (a *App) registerFinish(w http.ResponseWriter, r *http.Request) {
	c, ok := a.takeCeremony(r, "register")
	if !ok {
		jsonError(w, 400, "no_ceremony", "Die Anmeldung ist abgelaufen. Bitte die Seite neu laden.")
		return
	}
	user, err := a.store.loadWAUser(r.Context(), c.userID)
	if err != nil {
		jsonError(w, 400, "unknown_user", "Der Benutzer existiert nicht mehr.")
		return
	}
	cred, err := a.wa.FinishRegistration(user, c.session, r)
	if err != nil {
		a.refused(r, c.userID)
		jsonError(w, 400, "registration_failed", "Der Passkey konnte nicht gespeichert werden.")
		return
	}
	// One transaction: a failure leaves the invite usable.
	var keyID int64
	_, err = a.store.consumeInvite(r.Context(), c.invite, func(tx *sql.Tx) (err error) {
		keyID, err = a.store.addCredential(r.Context(), tx, c.userID, cred, c.keyName)
		return err
	})
	if errors.Is(err, ErrInvalidInvite) {
		a.refused(r, c.userID)
		jsonError(w, 400, "invalid_invite", "Der Einladungslink ist ungültig oder abgelaufen.")
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	audit("passkey added to %q through an invite link", user.Name)
	a.startSession(w, r, c.userID, keyID)
}

// startSession signs in with the passkey of row keyID.
func (a *App) startSession(w http.ResponseWriter, r *http.Request, userID, keyID int64) {
	tok, sess, err := a.store.newSession(r.Context(), userID, deviceLabel(r.UserAgent()))
	if err == nil {
		_, err = a.store.db.ExecContext(r.Context(), `UPDATE sessions SET address_hash = $1, credential_id = $2 WHERE id = $3`, a.addressHash(r), keyID, sess.ID)
	}
	if err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	a.setSessionCookie(w, tok)
	writeJSON(w, 200, map[string]any{"ok": true, "redirect": "/"})
}

func (a *App) loginBegin(w http.ResponseWriter, r *http.Request) {
	assertion, session, err := a.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	a.startCeremony(w, r, ceremony{kind: "login", session: *session})
	writeJSON(w, 200, assertion)
}

func (a *App) loginFinish(w http.ResponseWriter, r *http.Request) {
	c, ok := a.takeCeremony(r, "login")
	if !ok {
		jsonError(w, 400, "no_ceremony", "Die Anmeldung ist abgelaufen. Bitte die Seite neu laden.")
		return
	}
	// The user is only claimed until the signature is checked, so a block holds for this address only.
	var claimed int64
	blocked := false
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		if len(userHandle) != 8 {
			return nil, errors.New("bad user handle")
		}
		claimed = int64(binary.BigEndian.Uint64(userHandle))
		if blocked = a.userBlocked(r, claimed); blocked {
			return nil, errors.New("too many refused attempts")
		}
		return a.store.loadWAUser(r.Context(), claimed)
	}
	user, cred, err := a.wa.FinishPasskeyLogin(handler, c.session, r)
	if blocked {
		tooMany(w)
		return
	}
	if err != nil {
		a.refused(r, claimed)
		jsonError(w, 401, "login_failed", "Die Anmeldung ist fehlgeschlagen.")
		return
	}
	if cred.Authenticator.CloneWarning {
		log.Printf("login refused: clone warning for user %v", user.WebAuthnName())
		a.refused(r, claimed)
		jsonError(w, 401, "login_failed", "Die Anmeldung ist fehlgeschlagen.")
		return
	}
	u := user.(*waUser)
	keyID, err := a.store.updateCredential(r.Context(), u.ID, cred)
	if err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	a.startSession(w, r, u.ID, keyID)
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	sess, _ := sessionFrom(r.Context())
	if err := a.store.deleteSession(r.Context(), sess.ID); err != nil {
		jsonError(w, 500, "internal", "Es ist ein Fehler aufgetreten.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// sessionInfo reports the session without renewing it: the page asks for it by itself.
func (a *App) sessionInfo(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err == nil {
		if sess, err := a.store.sessionByToken(r.Context(), c.Value, false); err == nil {
			writeJSON(w, 200, map[string]any{"user": sess.UserName, "expires_at": sess.ExpiresAt.Unix()})
			return
		}
	}
	jsonError(w, 401, "login_required", "Bitte erneut anmelden.")
}

const authPageHTML = `<!doctype html>
<html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>%s</title><link rel="stylesheet" href="%s"></head>
<body data-mode="%s"><main><h1>%s</h1><p id="text">%s</p>
%s<p><button id="go" type="button">%s</button></p><p id="msg" role="alert"></p></main>
<script src="%s"></script></body></html>`

func (a *App) authPage(w http.ResponseWriter, r *http.Request, mode string) {
	title, text, button := "Anmelden", "Mit dem Passkey anmelden.", "Mit Passkey anmelden"
	field := ""
	if mode == "register" {
		field = fmt.Sprintf(`<p><label for="passkey-name">Name für diesen Passkey</label><input id="passkey-name" type="text" maxlength="%d" value="%s"></p>`,
			maxPasskeyName, html.EscapeString(deviceLabel(r.UserAgent())))
		title, text, button = "Passkey einrichten", "Bitte einen Passkey speichern, zum Beispiel in Bitwarden. Er ersetzt das Passwort.", "Passkey einrichten"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, authPageHTML, title, staticURL("auth.css"), mode, title, text, field, button, staticURL("auth.js"))
}
