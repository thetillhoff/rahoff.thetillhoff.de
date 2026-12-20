package main

import (
	"context"
	"errors"
	"fmt"
	"io"
)

func openStore(cfg Config) (*Store, error) {
	db, err := openDB(cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	return newStore(db), nil
}

// run executes a command. No command means serve.
func run(args []string, getenv func(string) string, stdout io.Writer) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "serve":
		return serve(cfg)
	case "import":
		store, err := openStore(cfg)
		if err != nil {
			return err
		}
		defer store.db.Close()
		if err := store.importLegacy(context.Background(), legacyContent()); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "imported the content of the old website")
		return nil
	case "import-sqlite":
		if len(args) != 3 {
			return errors.New("usage: rahoff import-sqlite <rahoff.db> <files-dir>")
		}
		store, err := openStore(cfg)
		if err != nil {
			return err
		}
		defer store.db.Close()
		if err := store.importSQLite(context.Background(), args[1], args[2]); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "imported the SQLite data")
		return nil
	case "invite", "remove-user":
		if len(args) != 2 {
			return fmt.Errorf("usage: rahoff %s <name>", cmd)
		}
		store, err := openStore(cfg)
		if err != nil {
			return err
		}
		defer store.db.Close()
		if cmd == "remove-user" {
			if err := store.removeUser(context.Background(), args[1]); err != nil {
				return fmt.Errorf("remove user %q: %w", args[1], err)
			}
			fmt.Fprintf(stdout, "removed %s\n", args[1])
			return nil
		}
		tok, err := store.createInvite(context.Background(), args[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, (&App{cfg: cfg}).inviteURL(tok))
		return nil
	}
	return errors.New("unknown command " + cmd + " (serve, invite <name>, remove-user <name>, import-sqlite <db> <files-dir>)")
}
