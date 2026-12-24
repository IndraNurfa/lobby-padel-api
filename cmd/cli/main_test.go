package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/config"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestUsageAndProfileGuards(t *testing.T) {
	env := map[string]string{"APP_ENV": "production"}
	get := func(k string) string { return env[k] }
	for _, args := range [][]string{nil, {"seed"}, {"seed", "--profile", "nope"}, {"other"}} {
		if err := run(context.Background(), args, get, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: err = %v, want usage", args, err)
		}
	}
}

func TestDevProfileGuard(t *testing.T) {
	for env, wantErr := range map[config.Env]bool{
		config.EnvProduction: true, config.EnvStaging: true,
		config.EnvDevelopment: false, config.EnvTest: false,
	} {
		if err := checkDevAllowed(env); (err != nil) != wantErr {
			t.Errorf("%s: err = %v, want error = %v", env, err, wantErr)
		}
	}
}

func TestRunInit(t *testing.T) {
	d := testdb.Open(t, true)
	app := d.Connect(t, d.AppURL)
	var out bytes.Buffer
	if err := runInit(context.Background(), app, &out); err != nil || !strings.Contains(out.String(), "seeded venue") {
		t.Fatalf("first: %v %q", err, out.String())
	}
	out.Reset()
	if err := runInit(context.Background(), app, &out); err != nil || !strings.Contains(out.String(), "nothing to do") {
		t.Fatalf("second: %v %q", err, out.String())
	}
}

func TestEmailPreviewWritesBothBodies(t *testing.T) {
	dir := t.TempDir()
	none := func(string) string { return "" }
	var out bytes.Buffer
	if err := run(context.Background(), []string{"email-preview", "booking_reminder", "--out", dir}, none, &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"booking_reminder.html", "booking_reminder.txt"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || !strings.Contains(string(b), "Court 1") {
			t.Errorf("%s: %v", f, err)
		}
	}
	if err := run(context.Background(), []string{"email-preview", "nope", "--out", dir}, none, &out); err == nil {
		t.Error("unknown template must fail")
	}
}

func TestEmailTestRefusesAnAddressOutsideTheAllowList(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	env := map[string]string{"APP_ENV": "development", "DATABASE_URL": "postgres://h/x", "REDIS_URL": "redis://h",
		"JWT_KEYS": `{"k":"` + key + `"}`, "JWT_ACTIVE_KID": "k", "TOKEN_HMAC_KEY": key, "TOKEN_HMAC_KID": "h",
		"PHONE_ENC_KEYS": `{"1":"` + key + `"}`, "PHONE_ENC_ACTIVE_KID": "1", "MIDTRANS_SERVER_KEY": "x",
		"MIDTRANS_CLIENT_KEY": "x", "SMTP_HOST": "smtp.invalid", "SMTP_PORT": "587", "SMTP_USERNAME": "u",
		"SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.test", "WEB_BASE_URL": "http://localhost:3000",
		"EMAIL_DEV_ALLOWLIST": "me@example.test"}
	err := run(context.Background(), []string{"email-test", "--to", "stranger@example.test"},
		func(k string) string { return env[k] }, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "EMAIL_DEV_ALLOWLIST") {
		t.Errorf("err = %v", err)
	}
}

// Testing the mail account needs the mail settings only, not the database,
// Redis, keys or Midtrans.
func TestEmailTestNeedsOnlyMailSettings(t *testing.T) {
	env := map[string]string{"APP_ENV": "development", "SMTP_HOST": "smtp.invalid", "SMTP_PORT": "587",
		"SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.test"}
	err := run(context.Background(), []string{"email-test", "--to", "stranger@example.test"},
		func(k string) string { return env[k] }, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "EMAIL_DEV_ALLOWLIST") {
		t.Errorf("err = %v, want the allow-list refusal", err)
	}
}
