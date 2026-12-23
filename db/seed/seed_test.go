package seed_test

import (
	"context"
	"sync"
	"testing"

	"github.com/IndraNurfa/lobby-padel-api/db/seed"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/testdb"
)

func TestInitSeedsOnceAsTheAppRole(t *testing.T) {
	d := testdb.Open(t, true)
	app := d.Connect(t, d.AppURL) // the cli runs with the app role
	ctx := context.Background()

	res, err := seed.Init(ctx, app)
	if err != nil || !res.Created {
		t.Fatalf("first run: %+v %v", res, err)
	}
	count := func(q string) (n int) {
		t.Helper()
		if err := app.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM venues`:      1,
		`SELECT count(*) FROM venue_hours`: 2,
		`SELECT count(*) FROM court_types`: 2,
		`SELECT count(*) FROM courts`:      4,
		`SELECT count(*) FROM users`:       0, // init creates no users
		`SELECT count(*) FROM audit_log WHERE action='SEED_INIT' AND actor_label='CLI'`: 1,
	} {
		if got := count(q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	var open, close, tz string
	if err := app.QueryRow(`SELECT open_time::text, close_time::text FROM venue_hours WHERE day_type='WEEKEND'`).Scan(&open, &close); err != nil {
		t.Fatal(err)
	}
	if open != "07:00:00" || close != "23:00:00" {
		t.Errorf("weekend hours %s-%s", open, close)
	}
	if err := app.QueryRow(`SELECT timezone FROM venues`).Scan(&tz); err != nil || tz != "Asia/Jakarta" {
		t.Errorf("timezone %q %v", tz, err)
	}
	var price int64
	_ = app.QueryRow(`SELECT hourly_price FROM court_types WHERE name='Indoor'`).Scan(&price)
	if price != 350000 {
		t.Errorf("indoor price %d", price)
	}

	// Running again changes nothing, even after an admin edit.
	if _, err := app.Exec(`UPDATE court_types SET hourly_price = 999000 WHERE name='Indoor'`); err != nil {
		t.Fatal(err)
	}
	res, err = seed.Init(ctx, app)
	if err != nil || res.Created {
		t.Fatalf("second run: %+v %v", res, err)
	}
	_ = app.QueryRow(`SELECT hourly_price FROM court_types WHERE name='Indoor'`).Scan(&price)
	if price != 999000 || count(`SELECT count(*) FROM courts`) != 4 {
		t.Errorf("second run overwrote data: price=%d", price)
	}
}

func TestConcurrentInitCreatesOneVenue(t *testing.T) {
	d := testdb.Open(t, true)
	app := d.Connect(t, d.AppURL)
	var wg sync.WaitGroup
	created := make(chan bool, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := seed.Init(context.Background(), app)
			if err != nil {
				t.Error(err)
			}
			created <- res.Created
		}()
	}
	wg.Wait()
	close(created)
	n := 0
	for c := range created {
		if c {
			n++
		}
	}
	var venues int
	_ = app.QueryRow(`SELECT count(*) FROM venues`).Scan(&venues)
	if n != 1 || venues != 1 {
		t.Fatalf("creators=%d venues=%d, want 1 and 1", n, venues)
	}
}
