package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

type Config struct {
	Addr         string
	DatabaseURL  string
	DataDir      string // an old SQLite database in it moves to Postgres at start
	Origin       string
	ContactEmail string
	IPHashKey    []byte
}

func loadConfig(getenv func(string) string) (Config, error) {
	or := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	cfg := Config{
		Addr:         or("ADDR", ":80"),
		DatabaseURL:  getenv("DATABASE_URL"),
		DataDir:      getenv("DATA_DIR"),
		Origin:       strings.TrimRight(or("ORIGIN", "https://rahoff.thetillhoff.de"), "/"),
		ContactEmail: or("CONTACT_EMAIL", "rahoff@email.de"),
		IPHashKey:    []byte(getenv("IP_HASH_KEY")),
	}
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.Host == "" {
		return Config{}, fmt.Errorf("invalid ORIGIN %q", cfg.Origin)
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if u.Scheme == "https" && len(cfg.IPHashKey) == 0 {
		return Config{}, errors.New("IP_HASH_KEY is required when ORIGIN is https")
	}
	return cfg, nil
}

type App struct {
	cfg        Config
	store      *Store
	wa         *webauthn.WebAuthn
	ceremonies ceremonies
	// failures counts refused attempts per address, pairFailures per address and user.
	failures     counter
	pairFailures counter
}

func newApp(cfg Config) (*App, error) {
	store, err := openStore(cfg)
	if err != nil {
		return nil, err
	}
	return newAppWithStore(cfg, store)
}

func newAppWithStore(cfg Config, store *Store) (*App, error) {
	u, err := url.Parse(cfg.Origin)
	if err != nil {
		return nil, err
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID: u.Hostname(), RPDisplayName: "RaHoff", RPOrigins: []string{cfg.Origin},
		// A PIN, fingerprint or face, not only a touch.
		AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired},
	})
	if err != nil {
		return nil, err
	}
	return &App{cfg: cfg, store: store, wa: wa}, nil
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Write([]byte("ok"))
}

func (a *App) routes() http.Handler {
	h := securityHeaders(a.limitAuth(a.optionalSession(a.sameSiteOnly(a.router()))))
	// A public site runs behind Cloudflare; a local http origin has no proxy.
	if strings.HasPrefix(a.cfg.Origin, "https://") {
		return onlyCloudflare(h)
	}
	return h
}

func (a *App) router() *router {
	mux := &router{ServeMux: http.NewServeMux()}
	mux.HandleFunc("GET /healthz", healthz)
	mux.Handle("GET /static/{ver}/{file...}", staticHandler())
	mux.HandleFunc("GET /robots.txt", robots)
	mux.HandleFunc("GET /media/{id}/{file}", a.media)
	mux.Handle("GET /edit/visitors", a.requireUser(http.HandlerFunc(a.statsPage)))
	mux.Handle("GET /edit/trash", a.requireUser(http.HandlerFunc(a.trashPage)))
	mux.Handle("GET /edit/users", a.requireUser(http.HandlerFunc(a.usersPage)))
	mux.Handle("GET /edit/account", a.requireUser(http.HandlerFunc(a.accountPage)))
	mux.HandleFunc("GET /{$}", a.rootPage)
	mux.HandleFunc("GET /{path...}", a.pageByAddress)

	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { a.authPage(w, r, "login") })
	// The token follows "#" in the link, so no server or proxy log holds it.
	mux.HandleFunc("GET /invite", func(w http.ResponseWriter, r *http.Request) { a.authPage(w, r, "register") })
	mux.HandleFunc("POST /api/webauthn/register/begin", a.registerBegin)
	mux.HandleFunc("POST /api/webauthn/register/finish", a.registerFinish)
	mux.HandleFunc("POST /api/webauthn/login/begin", a.loginBegin)
	mux.HandleFunc("POST /api/webauthn/login/finish", a.loginFinish)
	mux.HandleFunc("GET /api/session", a.sessionInfo)
	mux.Handle("POST /api/logout", a.requireUser(http.HandlerFunc(a.logout)))
	a.lockRoutes(mux)
	a.apiRoutes(mux)
	// Unknown paths with more than one segment get the German 404 page.
	mux.HandleFunc("/", a.notFound)
	return mux
}

func serve(cfg Config) error {
	app, err := newApp(cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.store.migrateFromSQLite(ctx, cfg.DataDir); err != nil {
		return err
	}
	app.store.startSweeper(ctx, 24*time.Hour)
	srv := &http.Server{Addr: cfg.Addr, Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Printf("listening on %s, origin %s", cfg.Addr, cfg.Origin)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout); err != nil {
		log.Fatal(err)
	}
}
