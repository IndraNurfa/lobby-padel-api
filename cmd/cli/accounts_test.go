package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestCreateAdminAndDevAccounts(t *testing.T) {
	d := testdb.Open(t, true)
	env := accountEnv(d.AppURL)
	get := func(k string) string { return env[k] }
	admin := d.Connect(t, d.AdminURL)
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(context.Background(), args, get, &out)
		return out.String(), err
	}
	count := func(q string) (n int) {
		t.Helper()
		if err := admin.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	env["ADMIN_PASSWORD"] = "kopi-susu-pagi"
	if _, err := cli("create-admin", "--email", "boss@example.test", "--name", "Boss"); err == nil {
		t.Error("an admin needs a venue first")
	}
	if _, err := cli("seed", "--profile", "init"); err != nil {
		t.Fatal(err)
	}
	if _, err := cli("create-admin", "--email", "boss@example.test", "--name", "Boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := cli("create-admin", "--email", "boss@example.test", "--name", "Boss"); err == nil {
		t.Error("an existing email must be refused")
	}
	env["ADMIN_PASSWORD"] = "password123"
	if _, err := cli("create-admin", "--email", "weak@example.test", "--name", "Weak"); err == nil {
		t.Error("a weak password must be refused")
	}
	if count(`SELECT count(*) FROM users WHERE role='ADMIN' AND status='ACTIVE' AND venue_id IS NOT NULL`) != 1 ||
		count(`SELECT count(*) FROM audit_log WHERE action='user.create_admin' AND actor_label='CLI' AND actor_id IS NULL`) != 1 {
		t.Error("one audited admin expected")
	}

	out, err := cli("seed", "--profile", "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"admin@lobbypadel.test", "player@lobbypadel.test", "password"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %s", want, out)
		}
	}
	if _, err := cli("seed", "--profile", "dev"); err != nil {
		t.Errorf("seeding twice: %v", err)
	}
	if count(`SELECT count(*) FROM users`) != 3 {
		t.Error("boss, dev admin and dev player expected")
	}
	// Two walk-ins and one unpaid hold, once, through the real use cases.
	for q, want := range map[string]int{
		`SELECT count(*) FROM bookings WHERE kind='WALK_IN' AND status='CONFIRMED'`:       2,
		`SELECT count(*) FROM bookings WHERE kind='ONLINE' AND status='PENDING_PAYMENT'`:  1,
		`SELECT count(*) FROM court_claims`:                                               3,
		`SELECT count(*) FROM ledger_entries WHERE entry_type='OFFLINE_PAYMENT_RECORDED'`: 2,
	} {
		if got := count(q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
}

func accountEnv(dbURL string) map[string]string {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	return map[string]string{"APP_ENV": "test", "DATABASE_URL": dbURL, "REDIS_URL": "redis://h",
		"JWT_KEYS": `{"k":"` + key + `"}`, "JWT_ACTIVE_KID": "k", "TOKEN_HMAC_KEY": key, "TOKEN_HMAC_KID": "h",
		"PHONE_ENC_KEYS": `{"1":"` + key + `"}`, "PHONE_ENC_ACTIVE_KID": "1", "MIDTRANS_SERVER_KEY": "x",
		"MIDTRANS_CLIENT_KEY": "x", "SMTP_HOST": "smtp.invalid", "SMTP_PORT": "587", "SMTP_USERNAME": "u",
		"SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.test", "WEB_BASE_URL": "http://localhost:3000"}
}
