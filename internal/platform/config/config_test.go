package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func b64(n int, fill byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, n))
}

func keysJSON(t *testing.T, m map[string]string) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// validEnv returns a complete, valid environment built from test-only values.
func validEnv(t *testing.T) map[string]string {
	return map[string]string{
		"APP_ENV":              "development",
		"DATABASE_URL":         "postgres://app:pw@localhost:5432/lobby",
		"MIGRATE_DATABASE_URL": "postgres://mig:pw@localhost:5432/lobby",
		"REDIS_URL":            "redis://localhost:6379/0",
		"JWT_KEYS":             keysJSON(t, map[string]string{"k1": b64(32, 1)}),
		"JWT_ACTIVE_KID":       "k1",
		"TOKEN_HMAC_KEY":       b64(32, 2),
		"TOKEN_HMAC_KID":       "h1",
		"PHONE_ENC_KEYS":       keysJSON(t, map[string]string{"1": b64(32, 3)}),
		"PHONE_ENC_ACTIVE_KID": "1",
		"MIDTRANS_SERVER_KEY":  "test-server-key",
		"MIDTRANS_CLIENT_KEY":  "test-client-key",
		"SMTP_HOST":            "smtp.example.test",
		"SMTP_PORT":            "587",
		"SMTP_USERNAME":        "mailer@example.test",
		"SMTP_PASSWORD":        "test-smtp-password",
		"SMTP_FROM":            "Lobby <mailer@example.test>",
		"WEB_BASE_URL":         "http://localhost:3000/",
	}
}

func load(role Role, env map[string]string) (*Config, error) {
	return Load(role, func(k string) string { return env[k] })
}

func TestLoadValid(t *testing.T) {
	c, err := load(RoleAPI, validEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" || c.MetricsAddr != ":9090" || c.LogLevel != "info" {
		t.Errorf("defaults wrong: %q %q", c.HTTPAddr, c.LogLevel)
	}
	if c.MidtransBase != "https://app.sandbox.midtrans.com" {
		t.Errorf("midtrans default: %q", c.MidtransBase)
	}
	if c.WebBaseURL != "http://localhost:3000" {
		t.Errorf("trailing slash must be trimmed: %q", c.WebBaseURL)
	}
	if c.SMTPPort != 587 || c.JWT.ActiveID != "k1" || c.PhoneEnc.ActiveID != "1" {
		t.Errorf("parsed values wrong: %+v", c)
	}
}

func TestMissingRequiredReportedTogether(t *testing.T) {
	env := validEnv(t)
	for _, k := range []string{"DATABASE_URL", "REDIS_URL", "JWT_KEYS", "SMTP_PASSWORD", "MIDTRANS_SERVER_KEY"} {
		delete(env, k)
	}
	_, err := load(RoleAPI, env)
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, k := range []string{"DATABASE_URL", "REDIS_URL", "JWT_KEYS", "SMTP_PASSWORD", "MIDTRANS_SERVER_KEY"} {
		if !strings.Contains(err.Error(), k+": required") {
			t.Errorf("error should mention %s: %v", k, err)
		}
	}
}

func TestEmptyEnvironmentRefused(t *testing.T) {
	for _, role := range []Role{RoleAPI, RoleWorker, RoleScheduler, RoleMigrate, RoleCLI} {
		if _, err := load(role, map[string]string{}); err == nil {
			t.Errorf("role %s must refuse an empty environment", role)
		}
	}
}

func TestMigrateOnlyNeedsItsOwnURL(t *testing.T) {
	env := map[string]string{
		"APP_ENV":              "production",
		"MIGRATE_DATABASE_URL": "postgres://mig:pw@db:5432/lobby",
	}
	c, err := load(RoleMigrate, env)
	if err != nil {
		t.Fatal(err)
	}
	if c.MigrateDatabaseURL.IsZero() {
		t.Error("migrate url not loaded")
	}
	delete(env, "MIGRATE_DATABASE_URL")
	if _, err := load(RoleMigrate, env); err == nil {
		t.Error("migrate must require MIGRATE_DATABASE_URL")
	}
}

func TestInvalidValues(t *testing.T) {
	tests := []struct {
		name, key, val, want string
	}{
		{"bad env", "APP_ENV", "prod", "APP_ENV: must be one of"},
		{"bad log level", "LOG_LEVEL", "verbose", "LOG_LEVEL: must be one of"},
		{"db scheme", "DATABASE_URL", "mysql://u:p@h/db", "DATABASE_URL: must be a URL"},
		{"db no host", "DATABASE_URL", "postgres://", "DATABASE_URL: must be a URL"},
		{"redis scheme", "REDIS_URL", "http://localhost", "REDIS_URL: must be a URL"},
		{"port text", "SMTP_PORT", "abc", "SMTP_PORT: must be a port"},
		{"port range", "SMTP_PORT", "70000", "SMTP_PORT: must be a port"},
		{"web url", "WEB_BASE_URL", "localhost:3000", "WEB_BASE_URL: must be an http"},
		{"proxies", "TRUSTED_PROXIES", "10.0.0.0/8,nope", "TRUSTED_PROXIES: contains an invalid CIDR"},
		{"swagger bool", "SWAGGER_ENABLED", "maybe", "SWAGGER_ENABLED: must be a boolean"},
		{"jwt json", "JWT_KEYS", "not-json", "JWT_KEYS: must be a non-empty JSON"},
		{"hmac short", "TOKEN_HMAC_KEY", b64(16, 9), "TOKEN_HMAC_KEY: must be at least 32 bytes"},
		{"hmac b64", "TOKEN_HMAC_KEY", "%%%", "TOKEN_HMAC_KEY: is not valid base64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := validEnv(t)
			env[tt.key] = tt.val
			_, err := load(RoleAPI, env)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want error containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestKeyringRules(t *testing.T) {
	t.Run("jwt key too short", func(t *testing.T) {
		env := validEnv(t)
		env["JWT_KEYS"] = keysJSON(t, map[string]string{"k1": b64(31, 1)})
		if _, err := load(RoleAPI, env); err == nil || !strings.Contains(err.Error(), "at least 32 bytes") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("active kid missing", func(t *testing.T) {
		env := validEnv(t)
		env["JWT_ACTIVE_KID"] = "other"
		if _, err := load(RoleAPI, env); err == nil || !strings.Contains(err.Error(), "JWT_ACTIVE_KID") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("rotation keeps old key", func(t *testing.T) {
		env := validEnv(t)
		env["JWT_KEYS"] = keysJSON(t, map[string]string{"k1": b64(32, 1), "k2": b64(40, 4)})
		env["JWT_ACTIVE_KID"] = "k2"
		c, err := load(RoleAPI, env)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.JWT.Keys) != 2 || c.JWT.ActiveID != "k2" {
			t.Errorf("unexpected keyring: %v %s", len(c.JWT.Keys), c.JWT.ActiveID)
		}
	})
	t.Run("phone key must be exactly 32 bytes", func(t *testing.T) {
		env := validEnv(t)
		env["PHONE_ENC_KEYS"] = keysJSON(t, map[string]string{"1": b64(33, 3)})
		if _, err := load(RoleAPI, env); err == nil || !strings.Contains(err.Error(), "must be 32 bytes") {
			t.Fatalf("got %v", err)
		}
	})
	for _, kid := range []string{"0", "256", "abc", "-1"} {
		t.Run("phone kid "+kid, func(t *testing.T) {
			env := validEnv(t)
			env["PHONE_ENC_KEYS"] = keysJSON(t, map[string]string{kid: b64(32, 3)})
			env["PHONE_ENC_ACTIVE_KID"] = kid
			if _, err := load(RoleAPI, env); err == nil || !strings.Contains(err.Error(), "from 1 to 255") {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestSwaggerForcedOffInProduction(t *testing.T) {
	env := validEnv(t)
	env["SWAGGER_ENABLED"] = "true"
	c, err := load(RoleAPI, env)
	if err != nil || !c.SwaggerEnabled {
		t.Fatalf("development should allow swagger: %v", err)
	}
	env["APP_ENV"] = "production"
	c, err = load(RoleAPI, env)
	if err != nil || c.SwaggerEnabled {
		t.Fatalf("production must force swagger off: %v", err)
	}
}

func TestErrorsNeverEchoSecretValues(t *testing.T) {
	env := validEnv(t)
	env["DATABASE_URL"] = "mysql://user:hunter2-secret@host/db"
	env["TOKEN_HMAC_KEY"] = b64(8, 7)
	_, err := load(RoleAPI, env)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, leak := range []string{"hunter2-secret", env["TOKEN_HMAC_KEY"]} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks a secret value: %v", err)
		}
	}
}

func TestSecretIsRedacted(t *testing.T) {
	c, err := load(RoleAPI, validEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	pw := "test-smtp-password"
	outs := []string{
		fmt.Sprint(c.SMTPPass),
		fmt.Sprintf("%v %+v %#v", c.SMTPPass, c.SMTPPass, c.SMTPPass),
		fmt.Sprintf("%+v", c.DatabaseURL),
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "smtp", c.SMTPPass, "db", c.DatabaseURL)
	outs = append(outs, buf.String())
	j, _ := json.Marshal(struct{ P Secret }{c.SMTPPass})
	outs = append(outs, string(j))
	for _, o := range outs {
		if strings.Contains(o, pw) || strings.Contains(o, "localhost:5432") {
			t.Errorf("secret leaked: %s", o)
		}
		if !strings.Contains(o, "REDACTED") {
			t.Errorf("expected redaction marker in %s", o)
		}
	}
	if c.SMTPPass.Reveal() != pw {
		t.Error("Reveal must return the value")
	}
}

func TestUnknownRole(t *testing.T) {
	if _, err := load("bogus", validEnv(t)); err == nil {
		t.Fatal("unknown role must fail")
	}
}

func TestEmailAllowList(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			switch k {
			case "APP_ENV":
				return "test"
			case "EMAIL_DEV_ALLOWLIST":
				return v
			}
			return ""
		}
	}
	// The other required variables are missing here; only the list matters.
	c := &loader{get: env(" A@example.test, b+x@example.test ,")}
	got := c.emails("EMAIL_DEV_ALLOWLIST")
	if len(c.errs) != 0 || len(got) != 2 || got[0] != "a@example.test" || got[1] != "b+x@example.test" {
		t.Errorf("list = %q, errs %v", got, c.errs)
	}
	for _, bad := range []string{"@example.test", "Dewi <d@example.test>", "nope"} {
		c := &loader{get: env(bad)}
		c.emails("EMAIL_DEV_ALLOWLIST")
		if len(c.errs) != 1 || strings.Contains(c.errs[0].Error(), bad) {
			t.Errorf("%q: errs = %v (values must not be echoed)", bad, c.errs)
		}
	}
}

// Port 465 expects TLS from the first byte; the mailer only does STARTTLS.
func TestSMTPPort465IsRefusedWithAReason(t *testing.T) {
	vars := map[string]string{"APP_ENV": "development", "SMTP_HOST": "smtp.example.test", "SMTP_PORT": "465",
		"SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.test"}
	_, err := Load(RoleMail, func(k string) string { return vars[k] })
	if err == nil || !strings.Contains(err.Error(), "587") {
		t.Errorf("err = %v", err)
	}
}

func TestMidtransSignatureKey(t *testing.T) {
	env := validEnv(t)
	c, err := load(RoleAPI, env)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.MidtransSignature.Reveal(); got != "test-server-key" {
		t.Errorf("unset: got %q, want the server key (accounts from before the split)", got)
	}
	env["MIDTRANS_SIGNATURE_KEY"] = "test-signature-key"
	if c, err = load(RoleAPI, env); err != nil {
		t.Fatal(err)
	}
	if got := c.MidtransSignature.Reveal(); got != "test-signature-key" {
		t.Errorf("set: got %q", got)
	}
}
