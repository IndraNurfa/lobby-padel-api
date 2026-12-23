package main

import (
	"bytes"
	"context"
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
