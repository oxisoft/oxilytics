package googleplay

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient/googleplay"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

const playEarningsHdr = "Description,Transaction Date,Transaction Time,Tax Type,Transaction Type,Refund Type,Product Title,Product id,Product Type,Sku Id,Hardware,Buyer Country,Buyer State,Buyer Postal Code,Buyer Currency,Amount (Buyer Currency),Currency Conversion Rate,Merchant Currency,Amount (Merchant Currency),Base Plan ID,Offer ID,Group Id,First USD 1M Eligible,Promotion ID,Coupon Value,Discount Rate,Featured Products ID\n"

func earnLine(order, date, typ, pkg, sku, amount, merchant string) string {
	return order + ",\"" + date + "\",10:00:00 AM PST,," + typ + ",,Pro," + pkg + ",inapp," + sku + ",p,DE,,,EUR," + amount + ",4.25,PLN," + merchant + ",,,,Yes,,,,\n"
}

func TestSyncEarningsReplacesEstimate(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertApp(ctx, &models.App{Store: models.StoreGooglePlay, StoreAppID: "io.x", Name: "My Notes", Platform: models.PlatformAndroid}); err != nil {
		t.Fatal(err)
	}
	sales := "sales/salesreport_202612.zip"
	earn1 := "earnings/earnings_202612_123-1.zip"
	earn2 := "earnings/earnings_202612_123-2.zip"
	m := &mock{
		objects: map[string][]googleplay.Object{
			"sales/":    {{Name: sales, Generation: "1"}},
			"earnings/": {{Name: earn1, Generation: "1"}, {Name: earn2, Generation: "1"}, {Name: "earnings/README", Generation: "1"}},
		},
		files: map[string]string{
			sales: playSalesHdr +
				"GPA.1,2026-12-01,1,Charged,p,Pro,io.x,inapp,pro,EUR,10.00,2.30,12.30,,,,DE\n" +
				"GPA.2,2026-12-01,1,Charged,p,Pro,io.x,inapp,pro,EUR,10.00,2.30,12.30,,,,DE\n" +
				"GPA.1,2026-12-03,1,Refund,p,Pro,io.x,inapp,pro,EUR,-10.00,-2.30,-12.30,,,,DE\n",
			// Google took 30% here, not the 15% of the estimate; the month comes in two parts.
			earn1: playEarningsHdr +
				earnLine("GPA.1", "Dec 1, 2026", "Charge", "io.x", "pro", "10.00", "42.50") +
				earnLine("GPA.1", "Dec 1, 2026", "Google fee", "io.x", "pro", "-3.00", "-12.75") +
				earnLine("GPA.1", "Dec 1, 2026", "Tax", "io.x", "pro", "2.30", "9.78") +
				earnLine("GPA.2", "Dec 1, 2026", "Charge", "io.x", "pro", "10.00", "42.50") +
				earnLine("GPA.2", "Dec 1, 2026", "Google fee", "io.x", "pro", "-3.00", "-12.75"),
			earn2: playEarningsHdr +
				earnLine("GPA.1", "Dec 3, 2026", "Charge refund", "io.x", "pro", "-10.00", "-42.50") +
				earnLine("GPA.1", "Dec 3, 2026", "Google fee refund", "io.x", "pro", "3.00", "12.75") +
				earnLine("GPA.9", "Dec 5, 2026", "Charge", "io.other", "pro", "5.00", "21.25"),
		},
	}
	var logs []string
	rc := &osync.RunContext{DB: db, Mode: models.SyncDelta, From: "2026-12-01", To: "2026-12-30", OverlapDays: 3,
		Log:     func(l string, _ *int64, f string, a ...any) { logs = append(logs, l+": "+f) },
		AddRows: func(int64, int64) {}, Stats: &osync.Stats{Apps: map[string]*osync.AppStat{}, Steps: map[string]int64{}}}
	ing := New(m)
	check := func(step string) {
		t.Helper()
		tot, err := db.SumSales(ctx, "2026-12-01", "2026-12-31")
		if err != nil {
			t.Fatal(err)
		}
		// 2 x (10.00 - 3.00) - (10.00 - 3.00) = 7.00, not the estimated 8.50.
		if tot.Units != 1 || math.Abs(tot.ByCurrency["EUR"]-7) > 1e-9 {
			t.Fatalf("%s: sales %+v (logs %v)", step, tot, logs)
		}
		ps, err := db.ListPayouts(ctx, "googleplay", "2026-12", "2026-12")
		if err != nil {
			t.Fatal(err)
		}
		var total, app *store.Payout
		for i := range ps {
			if ps[i].AppID == 0 {
				total = &ps[i]
			} else {
				app = &ps[i]
			}
		}
		if len(ps) != 2 || total == nil || app == nil {
			t.Fatalf("%s: payouts %+v", step, ps)
		}
		// Total includes the unknown package's 5.00; tax counts nowhere.
		if total.Currency != "EUR" || math.Abs(total.Amount-12) > 1e-9 || total.Units != 2 ||
			total.PeriodFrom != "2026-12-01" || total.PeriodTo != "2026-12-31" {
			t.Fatalf("%s: total %+v", step, *total)
		}
		if math.Abs(app.Amount-7) > 1e-9 || app.Units != 1 {
			t.Fatalf("%s: app %+v", step, *app)
		}
	}
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	check("first run")
	if !strings.Contains(strings.Join(logs, "\n"), "Play earnings months read") {
		t.Fatalf("no earnings log: %v", logs)
	}
	// Nothing changed: no downloads at all.
	before := m.downloads
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if m.downloads != before {
		t.Fatalf("unchanged files downloaded again (%d)", m.downloads-before)
	}
	// The sales file is rewritten (estimate back): earnings are applied again.
	m.objects["sales/"] = []googleplay.Object{{Name: sales, Generation: "2"}}
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	check("sales rewritten")
	// Only one earnings part changes: the whole month is read and replaced, never added.
	m.objects["earnings/"][1].Generation = "2"
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	check("earnings part rewritten")
}

func TestCorrectSalesProceedsZeroEstimate(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	app, _, err := db.UpsertApp(ctx, &models.App{Store: models.StoreGooglePlay, StoreAppID: "io.x", Name: "N", Platform: models.PlatformAndroid})
	if err != nil {
		t.Fatal(err)
	}
	id := app.ID
	rows := []store.SaleDay{
		{AppID: id, Day: "2026-12-01", Country: "DE", SKU: "pro", Kind: "iap", Currency: "EUR", Units: 1},
		{AppID: id, Day: "2026-12-01", Country: "FR", SKU: "pro", Kind: "iap", Currency: "EUR", Units: 1},
	}
	var matched, unmatched int64
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := db.ReplaceSalesDays(ctx, tx, SalesSource, []string{"2026-12-01"}, rows); err != nil {
			return err
		}
		var err error
		matched, unmatched, err = db.CorrectSalesProceeds(ctx, tx, SalesSource, []store.ProceedsActual{
			{AppID: id, Day: "2026-12-01", SKU: "pro", Currency: "EUR", Proceeds: 6},
			{AppID: id, Day: "2026-12-02", SKU: "pro", Currency: "EUR", Proceeds: 1},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tot, _ := db.SumSales(ctx, "2026-12-01", "2026-12-31")
	if matched != 1 || unmatched != 1 || math.Abs(tot.ByCurrency["EUR"]-6) > 1e-9 {
		t.Fatalf("matched %d unmatched %d %+v", matched, unmatched, tot)
	}
}
