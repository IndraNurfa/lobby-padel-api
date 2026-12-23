package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestRunUpAndVersion(t *testing.T) {
	d := testdb.Open(t, false)
	get := func(k string) string {
		return map[string]string{"APP_ENV": "test", "MIGRATE_DATABASE_URL": d.MigrateURL}[k]
	}
	var out bytes.Buffer
	if err := run(context.Background(), nil, get, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "applied 10 migration(s)") || !strings.Contains(out.String(), "schema version 10 (latest known 10)") {
		t.Fatalf("output: %q", out.String())
	}
	out.Reset()
	if err := run(context.Background(), []string{"version"}, get, &out); err != nil || strings.Contains(out.String(), "applied") {
		t.Fatalf("version: %v %q", err, out.String())
	}
}

func TestRunRefusesWithoutURLAndHidesIt(t *testing.T) {
	get := func(k string) string { return map[string]string{"APP_ENV": "test"}[k] }
	if err := run(context.Background(), nil, get, &bytes.Buffer{}); err == nil {
		t.Fatal("must refuse without MIGRATE_DATABASE_URL")
	}
	get = func(k string) string {
		return map[string]string{"APP_ENV": "test", "MIGRATE_DATABASE_URL": "postgres://u:supersecret@127.0.0.1:1/x?sslmode=disable"}[k]
	}
	err := run(context.Background(), nil, get, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("unreachable database must fail without echoing the URL: %v", err)
	}
	if err := run(context.Background(), []string{"down"}, get, &bytes.Buffer{}); err == nil {
		t.Fatal("unknown command must fail")
	}
}
