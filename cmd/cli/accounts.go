package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/IndraNurfa/lobby-padel-api/internal/app"
	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/identity"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/venue"
)

// accounts opens what account commands need: the store, the venue and the
// identity module.
func accounts(ctx context.Context, cfg *config.Config) (*identity.Service, venue.Settings, func(), error) {
	store, err := db.Open(ctx, cfg.DatabaseURL.Reveal(), db.Options{ApplicationName: "lobby-padel-cli"})
	if err != nil {
		return nil, venue.Settings{}, nil, err
	}
	closeStore := func() { _ = store.Close() }
	clk := clock.System{}
	v, err := venue.NewService(store, nil, clk).Settings(ctx)
	if err != nil {
		closeStore()
		return nil, v, nil, errors.New("no venue yet: run `cli seed --profile init` first")
	}
	hasher, err := crypto.NewPasswordHasher(crypto.DefaultPasswordParams, 1)
	if err != nil {
		closeStore()
		return nil, v, nil, err
	}
	return identity.New(identity.Config{Store: store, Clock: clk, Hasher: hasher, Audit: audit.NewRepository(store)}),
		v, closeStore, nil
}

// adminPassword comes from ADMIN_PASSWORD or a prompt without echo, never from
// the command line, where it would land in the shell history.
func adminPassword(getenv func(string) string, out io.Writer) (string, error) {
	if p := getenv("ADMIN_PASSWORD"); p != "" {
		return p, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("set ADMIN_PASSWORD, or run in a terminal to be asked")
	}
	if _, err := fmt.Fprint(out, "Password: "); err != nil {
		return "", err
	}
	b, err := term.ReadPassword(fd)
	_, _ = fmt.Fprintln(out)
	return string(b), err
}

func createAdmin(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	const usage = "usage: cli create-admin --email <address> --name <name>"
	fs := flag.NewFlagSet("create-admin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	email := fs.String("email", "", "email address")
	name := fs.String("name", "", "full name")
	if err := fs.Parse(args); err != nil || *email == "" || *name == "" {
		return errors.New(usage)
	}
	cfg, err := config.Load(config.RoleCLI, getenv)
	if err != nil {
		return err
	}
	svc, v, closeStore, err := accounts(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeStore()
	password, err := adminPassword(getenv, out)
	if err != nil {
		return err
	}
	if _, err := svc.CreateAdmin(ctx, v.ID, *email, *name, password); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "admin created")
	return err
}

// devAccounts adds a development admin and player with random passwords,
// printed once, and sample bookings.
func devAccounts(ctx context.Context, cfg *config.Config, out io.Writer) error {
	svc, v, closeStore, err := accounts(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeStore()
	for _, a := range []struct{ role, email, name string }{
		{"ADMIN", "admin@lobbypadel.test", "Dev Admin"},
		{"PLAYER", "player@lobbypadel.test", "Dev Player"},
	} {
		password := "dev-" + strings.ToLower(rand.Text()[:12])
		if a.role == "ADMIN" {
			_, err = svc.CreateAdmin(ctx, v.ID, a.email, a.name, password)
		} else {
			_, err = svc.CreatePlayer(ctx, a.email, a.name, password)
		}
		switch {
		case errors.Is(err, identity.ErrEmailTaken):
			_, err = fmt.Fprintf(out, "%s already exists\n", a.email)
		case err == nil:
			_, err = fmt.Fprintf(out, "%s created, password (shown once): %s\n", a.email, password)
		}
		if err != nil {
			return err
		}
	}
	return app.SeedSampleBookings(ctx, cfg, "admin@lobbypadel.test", "player@lobbypadel.test", out)
}
