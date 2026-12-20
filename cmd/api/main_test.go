package main

import (
	"strings"
	"testing"
)

// The process must refuse to start without its configuration (fixes H2).
func TestRunRefusesWithoutConfig(t *testing.T) {
	for _, k := range []string{"APP_ENV", "DATABASE_URL", "REDIS_URL", "JWT_KEYS", "TOKEN_HMAC_KEY", "PHONE_ENC_KEYS", "SMTP_PASSWORD"} {
		t.Setenv(k, "")
	}
	err := run()
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("expected a configuration error, got %v", err)
	}
	for _, name := range []string{"APP_ENV", "DATABASE_URL", "REDIS_URL", "JWT_KEYS"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error should name %s", name)
		}
	}
}
