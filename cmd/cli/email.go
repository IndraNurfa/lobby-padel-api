package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/IndraNurfa/lobby-padel-api/internal/notification"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
)

const defaultWebURL = "http://localhost:3000"

// emailPreview renders a template to files. It needs no configuration.
func emailPreview(args []string, getenv func(string) string, out io.Writer) error {
	const usage = "usage: cli email-preview <template> [--out dir]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	name := args[0]
	fs := flag.NewFlagSet("email-preview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("out", os.TempDir(), "output directory")
	if err := fs.Parse(args[1:]); err != nil {
		return errors.New(usage)
	}
	web := getenv("WEB_BASE_URL")
	if web == "" {
		web = defaultWebURL
	}
	data, ok := notification.Samples(web)[name]
	if !ok {
		return fmt.Errorf("unknown template %q", name)
	}
	m, err := notification.Render(data)
	if err != nil {
		return err
	}
	for ext, body := range map[string]string{"html": m.HTML, "txt": m.Text} {
		path := filepath.Join(*dir, name+"."+ext)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil { //nolint:gosec // operator-chosen directory; name is a known template
			return err
		}
		if _, err := fmt.Fprintln(out, "wrote", path); err != nil {
			return err
		}
	}
	return nil
}

// emailTest sends one sample through the configured SMTP account, to check the
// credentials. The development allow-list applies as it does in the worker.
func emailTest(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	fs := flag.NewFlagSet("email-test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "recipient")
	name := fs.String("template", "booking_reminder", "template")
	if err := fs.Parse(args); err != nil || *to == "" {
		return errors.New("usage: cli email-test --to <address> [--template name]")
	}
	cfg, err := config.Load(config.RoleMail, getenv)
	if err != nil {
		return err
	}
	data, ok := notification.Samples(cfg.WebBaseURL)[*name]
	if !ok {
		return fmt.Errorf("unknown template %q", *name)
	}
	m, err := notification.Render(data)
	if err != nil {
		return err
	}
	m.To = *to
	smtp := notification.NewSMTP(notification.SMTPOptions{Host: cfg.SMTPHost, Port: cfg.SMTPPort,
		Username: cfg.SMTPUser, Password: cfg.SMTPPass.Reveal(), From: cfg.SMTPFrom})
	mailer := notification.Guard(smtp, cfg.Env == config.EnvProduction, cfg.EmailDevAllowlist)
	if err := mailer.Send(ctx, m); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "sent")
	return err
}
