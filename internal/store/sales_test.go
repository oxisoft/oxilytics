package store

import (
	"context"
	"database/sql"
	"math"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAggregateSales(t *testing.T) {
	in := []SaleDay{
		{AppID: 1, Day: "2026-10-05", Country: "US", SKU: "app", Kind: "paid_app", Currency: "USD", Units: 1, CustomerPrice: 9.99, CustomerCurrency: "USD", Proceeds: 7},
		{AppID: 1, Day: "2026-10-05", Country: "US", SKU: "app", Kind: "paid_app", Currency: "USD", Units: 2, CustomerPrice: 9.98, CustomerCurrency: "USD", Proceeds: 7},
		{AppID: 1, Day: "2026-10-05", Country: "US", SKU: "app", Kind: "refund", Currency: "USD", Units: -1, Proceeds: -3.5},
		{AppID: 1, Day: "2026-10-05", Country: "US", SKU: "pro", Kind: "iap", Currency: "USD", Units: 1, CustomerPrice: 4, CustomerCurrency: "USD", Proceeds: 3.5},
		{AppID: 1, Day: "2026-10-05", Country: "US", SKU: "pro", Kind: "iap", Currency: "USD", Units: 1, CustomerPrice: 3, CustomerCurrency: "CAD", Proceeds: 2},
	}
	out := AggregateSales(in)
	if len(out) != 3 {
		t.Fatalf("want 3 rows, got %d: %+v", len(out), out)
	}
	if out[0].Units != 3 || !near(out[0].Proceeds, 14) || !near(out[0].CustomerPrice, 19.97) {
		t.Errorf("paid_app merged wrong: %+v", out[0])
	}
	if out[1].Kind != "refund" || out[1].Units != -1 {
		t.Errorf("refund must stay its own row: %+v", out[1])
	}
	if out[2].Units != 2 || !near(out[2].Proceeds, 5.5) || out[2].CustomerCurrency != "" || out[2].CustomerPrice != 0 {
		t.Errorf("mixed customer currency must blank the customer total: %+v", out[2])
	}
}

func TestReplaceSalesDaysIsIdempotent(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	a := seedApp(t, d, models.StoreAppStore, "111", "My Notes", models.PlatformIOS)
	rows := []SaleDay{
		{AppID: a.ID, Day: "2026-10-05", Country: "us", SKU: "app", Kind: "paid_app", Currency: "usd", Units: 1, CustomerPrice: 9.99, CustomerCurrency: "usd", Proceeds: 7},
		{AppID: a.ID, Day: "2026-10-06", Country: "PL", SKU: "app", Kind: "paid_app", Currency: "PLN", Units: 1, CustomerPrice: 39.99, CustomerCurrency: "PLN", Proceeds: 27},
	}
	ingest := func(days []string, rs []SaleDay) {
		t.Helper()
		if err := d.Tx(ctx, func(tx *sql.Tx) error {
			_, err := d.ReplaceSalesDays(ctx, tx, "apple-sales", days, rs)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	ingest([]string{"2026-10-05", "2026-10-06"}, rows)
	ingest([]string{"2026-10-05", "2026-10-06"}, rows) // same report again
	tot, err := d.SumSales(ctx, "2026-10-01", "2026-10-31")
	if err != nil {
		t.Fatal(err)
	}
	if tot.Units != 2 || !near(tot.ByCurrency["USD"], 7) || !near(tot.ByCurrency["PLN"], 27) {
		t.Fatalf("re-ingest double counted or lost rows: %+v", tot)
	}
	// A corrected report for 10-06 that has no money lines empties that day only.
	ingest([]string{"2026-10-06"}, nil)
	tot, _ = d.SumSales(ctx, "2026-10-01", "2026-10-31")
	if tot.Units != 1 || tot.ByCurrency["PLN"] != 0 {
		t.Fatalf("empty report must clear its day: %+v", tot)
	}
	// Another source on the same day is untouched by apple-sales replaces.
	ingest2 := func() error {
		return d.Tx(ctx, func(tx *sql.Tx) error {
			_, err := d.ReplaceSalesDays(ctx, tx, "", nil, nil)
			return err
		})
	}
	if ingest2() == nil {
		t.Error("empty source must be refused")
	}
}

func TestApplyFXRates(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	a := seedApp(t, d, models.StoreAppStore, "111", "My Notes", models.PlatformIOS)
	rows := []SaleDay{
		// Saturday: must use Friday's rate.
		{AppID: a.ID, Day: "2026-10-03", Country: "US", SKU: "app", Kind: "paid_app", Currency: "USD", Units: 1, Proceeds: 7},
		{AppID: a.ID, Day: "2026-10-03", Country: "DE", SKU: "app", Kind: "paid_app", Currency: "EUR", Units: 1, Proceeds: 6},
		{AppID: a.ID, Day: "2026-10-03", Country: "JP", SKU: "app", Kind: "paid_app", Currency: "JPY", Units: 1, Proceeds: 900},
		// Before any USD rate: stays NULL.
		{AppID: a.ID, Day: "2026-09-01", Country: "US", SKU: "app", Kind: "paid_app", Currency: "USD", Units: 1, Proceeds: 7},
	}
	if err := d.Tx(ctx, func(tx *sql.Tx) error {
		_, err := d.ReplaceSalesDays(ctx, tx, "apple-sales", []string{"2026-10-03", "2026-09-01"}, rows)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpsertFXRates(ctx, []FXRate{
		{Day: "2026-10-01", Currency: "USD", Rate: 1.10},
		{Day: "2026-10-02", Currency: "USD", Rate: 1.12},
		{Day: "2026-10-02", Currency: "PLN", Rate: 4.20},
		{Day: "2026-10-02", Currency: "EUR", Rate: 9},    // ignored: EUR is 1 by definition
		{Day: "2026-10-05", Currency: "USD", Rate: 2.00}, // after the sale: must not be used
	}); err != nil {
		t.Fatal(err)
	}
	if day, _ := d.LatestFXDay(ctx); day != "2026-10-05" {
		t.Errorf("latest fx day = %q", day)
	}
	_, missing, err := d.ApplyFXRates(ctx, "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if missing != 2 { // JPY has no rate, USD on 09-01 predates every rate
		t.Errorf("missing = %d, want 2", missing)
	}
	tot, _ := d.SumSales(ctx, "2026-10-03", "2026-10-03")
	if want := 7/1.12 + 6; !near(tot.RC, want) || tot.MissingRC != 1 {
		t.Errorf("EUR total = %v (missing %d), want %v", tot.RC, tot.MissingRC, want)
	}
	// Reporting currency PLN: USD -> EUR -> PLN, EUR -> PLN.
	if _, _, err := d.ApplyFXRates(ctx, "pln"); err != nil {
		t.Fatal(err)
	}
	tot, _ = d.SumSales(ctx, "2026-10-03", "2026-10-03")
	if want := 7/1.12*4.2 + 6*4.2; !near(tot.RC, want) {
		t.Errorf("PLN total = %v, want %v", tot.RC, want)
	}
	cur, err := d.SalesCurrencies(ctx)
	if err != nil || cur["USD"] != "2026-09-01" || cur["JPY"] != "2026-10-03" {
		t.Errorf("currencies = %v, %v", cur, err)
	}
}
