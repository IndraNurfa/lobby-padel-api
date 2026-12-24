// Command cli runs one-off operator commands (LLD 01 section 1).
//
//	cli seed --profile init   create the venue, hours, court types and courts
//	cli seed --profile dev    development data (arrives with identity in M5)
//	cli email-preview <template> [--out dir]   render a template with sample data
//	cli email-test --to <address>              send one sample email over SMTP
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/IndraNurfa/lobby-padel-api/db/seed"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cli:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	switch {
	case len(args) > 0 && args[0] == "email-preview":
		return emailPreview(args[1:], getenv, out)
	case len(args) > 0 && args[0] == "email-test":
		return emailTest(ctx, args[1:], getenv, out)
	case len(args) == 0 || args[0] != "seed":
		return errors.New("usage: cli seed --profile init|dev | email-preview <template> | email-test --to <address>")
	}
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	profile := fs.String("profile", "", "seed profile: init or dev")
	if err := fs.Parse(args[1:]); err != nil {
		return errors.New("usage: cli seed --profile init|dev")
	}
	switch *profile {
	case "init", "dev":
	default:
		return errors.New("usage: cli seed --profile init|dev")
	}

	cfg, err := config.Load(config.RoleCLI, getenv)
	if err != nil {
		return err
	}
	if *profile == "dev" {
		if err := checkDevAllowed(cfg.Env); err != nil {
			return err
		}
		return errors.New("the dev profile is not available yet (it needs users, M5)")
	}

	connCfg, err := pgx.ParseConfig(cfg.DatabaseURL.Reveal())
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	db := stdlib.OpenDB(*connCfg)
	defer func() { _ = db.Close() }()
	return runInit(ctx, db, out)
}

// checkDevAllowed keeps development data (known passwords) out of shared
// environments.
func checkDevAllowed(env config.Env) error {
	if env == config.EnvStaging || env == config.EnvProduction {
		return fmt.Errorf("the dev profile refuses to run when APP_ENV is %s", env)
	}
	return nil
}

func runInit(ctx context.Context, db *sql.DB, out io.Writer) error {
	res, err := seed.Init(ctx, db)
	if err != nil {
		return err
	}
	if !res.Created {
		_, err := fmt.Fprintln(out, "a venue already exists; nothing to do")
		return err
	}
	_, err = fmt.Fprintf(out, "seeded venue %s with 2 court types and 4 courts\n", res.VenueID)
	return err
}
