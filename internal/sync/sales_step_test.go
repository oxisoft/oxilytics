package sync

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/oxisoft/oxilytics/internal/fx"
	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
)

type salesFake struct {
	fakeIngester
	err error
}

func (s *salesFake) SyncSales(ctx context.Context, rc *RunContext) error {
	app := s.apps[0]
	err := rc.DB.Tx(ctx, func(tx *sql.Tx) error {
		_, err := rc.DB.ReplaceSalesDays(ctx, tx, "test", []string{"2026-12-10"}, []store.SaleDay{
			{AppID: app.ID, Day: "2026-12-10", Country: "US", SKU: "X", Kind: "paid_app", Currency: "USD", Units: 2, Proceeds: 10}})
		return err
	})
	if err != nil {
		return err
	}
	return s.err
}

// A failing sales import is a warning: the download sync still succeeds, and
// rates are fetched and applied to what was stored.
func TestSalesStepNeverFailsRunAndConverts(t *testing.T) {
	f := &salesFake{fakeIngester: fakeIngester{st: models.StoreAppStore}, err: errors.New("apple said no")}
	e, db := newEngine(t, f)
	f.apps = seedApps(t, db, models.StoreAppStore, 1)
	f.perApp = func(ctx context.Context, rc *RunContext, app models.App) error { return nil }
	var since string
	e.FX = func(ctx context.Context, s string, now time.Time) ([]fx.Rate, error) {
		since = s
		return []fx.Rate{{Day: "2026-12-09", Currency: "USD", Rate: 1.25}}, nil
	}
	run, err := e.Start(context.Background(), models.StoreAppStore, models.SyncDelta, models.TriggerManual, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Wait(models.StoreAppStore)
	got, _ := db.GetSyncRun(context.Background(), run.ID)
	if got.Status != models.SyncSucceeded {
		t.Fatalf("run status %s (%v)", got.Status, got.Error)
	}
	logs, _ := db.ListSyncLogs(context.Background(), run.ID, 0, 100)
	warned := false
	for _, l := range logs {
		if l.Level == "warn" && strings.Contains(l.Message, "apple said no") {
			warned = true
		}
	}
	if !warned {
		t.Error("sales failure not logged as a warning")
	}
	if since != "2026-12-10" {
		t.Errorf("fx fetched since %q, want the oldest sale day", since)
	}
	tot, err := db.SumSales(context.Background(), "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	// Friday's rate (the 9th) covers the 10th: 10 USD / 1.25 = 8 EUR
	if tot.MissingRC != 0 || math.Abs(tot.RC-8) > 1e-9 {
		t.Fatalf("converted %+v", tot)
	}
}
