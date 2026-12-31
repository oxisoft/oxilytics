package appstore

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/settings"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient/appstoreconnect"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

// salesHdr is Apple's real Sales SUMMARY 1_0 header; all values are made up.
const salesHdr = "Provider\tProvider Country\tSKU\tDeveloper\tTitle\tVersion\tProduct Type Identifier\tUnits\tDeveloper Proceeds\tBegin Date\tEnd Date\tCustomer Currency\tCountry Code\tCurrency of Proceeds\tApple Identifier\tCustomer Price\tPromo Code\tParent Identifier\tSubscription\tPeriod\tCategory\tCMB\tDevice\tSupported Platforms\tProceeds Reason\tPreserved Pricing\tClient\tOrder Type\n"

func saleLine(date, sku, pt, units, proceeds, cur, id, price, parent string) string {
	return strings.Join([]string{"APPLE", "US", sku, "DEV", "Title", "1.0", pt, units, proceeds, date, date,
		cur, "US", cur, id, price, " ", parent, " ", " ", "Utilities", "", "iPhone", "iOS", " ", " ", " ", " "}, "\t") + "\n"
}

type salesMock struct {
	mock
	reports map[string]string // day -> report body; missing = no report (404)
	failing map[string]bool   // day -> transport error
	calls   map[string]int
}

func (m *salesMock) Apps(ctx context.Context) ([]appstoreconnect.App, error) {
	return []appstoreconnect.App{{ID: "111", Name: "My Notes", BundleID: "io.x.notes", SKU: "NOTES"}}, nil
}

func (m *salesMock) SalesSummary(ctx context.Context, vendor, freq, date string) ([]byte, error) {
	if vendor != "12345678" || freq != "DAILY" {
		return nil, errors.New("unexpected request")
	}
	m.calls[date]++
	if m.failing[date] {
		return nil, errors.New("HTTP 500")
	}
	r, ok := m.reports[date]
	if !ok {
		return nil, appstoreconnect.ErrNoSalesReport
	}
	return []byte(r), nil
}

func salesSetup(t *testing.T, m *salesMock, mode models.SyncMode) (*store.DB, *Ingester, *osync.RunContext, *[]string) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertApp(ctx, &models.App{Store: models.StoreAppStore, StoreAppID: "111", Name: "My Notes", Platform: models.PlatformIOS}); err != nil {
		t.Fatal(err)
	}
	var logs []string
	rc := &osync.RunContext{DB: db, Mode: mode, From: "2026-12-01", To: "2026-12-30", OverlapDays: 3,
		Settings: map[string]string{settings.KeyVendorNumber: "12345678"},
		Log: func(l string, _ *int64, f string, a ...any) {
			logs = append(logs, l+": "+f)
		}, AddRows: func(int64, int64) {}, Stats: &osync.Stats{Apps: map[string]*osync.AppStat{}, Steps: map[string]int64{}}}
	return db, New(m), rc, &logs
}

func TestSyncSalesImportsAndSkipsOldDays(t *testing.T) {
	m := &salesMock{calls: map[string]int{}, failing: map[string]bool{}, reports: map[string]string{
		"2026-12-10": salesHdr +
			saleLine("12/10/2026", "NOTES", "1F", "40", "0.00", "USD", "111", "0.00", " ") + // free: dropped
			saleLine("12/10/2026", "NOTES", "1", "2", "7.00", "USD", "111", "9.99", " ") + // paid app
			saleLine("12/10/2026", "pro", "IA1", "1", "3.50", "USD", "333", "4.99", "NOTES") + // IAP via parent SKU
			saleLine("12/10/2026", "OTHER", "1", "1", "1.00", "USD", "999", "1.49", " "), // unknown app: warned
		"2026-12-29": salesHdr + saleLine("12/29/2026", "NOTES", "1", "1", "7.00", "USD", "111", "9.99", " "),
	}}
	db, ing, rc, logs := salesSetup(t, m, models.SyncDelta)
	ctx := context.Background()
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != salesBackfillDays {
		t.Fatalf("first run read %d days, want %d", len(m.calls), salesBackfillDays)
	}
	tot, err := db.SumSales(ctx, "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	// 2 x 7.00 + 3.50 on the 10th, 7.00 on the 29th; the unknown app is not stored
	if tot.Units != 4 || tot.ByCurrency["USD"] != 24.5 {
		t.Fatalf("totals %+v", tot)
	}
	if !strings.Contains(strings.Join(*logs, "\n"), "unknown app") {
		t.Fatalf("no unknown-app warning: %v", *logs)
	}

	// Second delta run: only the recent days (overlap+2 = 5) are read again;
	// a corrected report for the 29th replaces, never adds.
	m.calls = map[string]int{}
	m.reports["2026-12-29"] = salesHdr + saleLine("12/29/2026", "NOTES", "1", "2", "7.00", "USD", "111", "9.99", " ")
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 5 || m.calls["2026-12-26"] != 1 || m.calls["2026-12-25"] != 0 {
		t.Fatalf("second run read %v", m.calls)
	}
	tot, _ = db.SumSales(ctx, "2026-12-29", "2026-12-29")
	if tot.Units != 2 || tot.ByCurrency["USD"] != 14 {
		t.Fatalf("corrected day %+v", tot)
	}

	// Full sync reads every day again.
	m.calls = map[string]int{}
	rc.Mode = models.SyncFull
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != salesBackfillDays {
		t.Fatalf("full run read %d days", len(m.calls))
	}
}

func TestSyncSalesNoVendorIsSkipped(t *testing.T) {
	m := &salesMock{calls: map[string]int{}, failing: map[string]bool{}, reports: map[string]string{}}
	_, ing, rc, _ := salesSetup(t, m, models.SyncDelta)
	rc.Settings = map[string]string{}
	if err := ing.SyncSales(context.Background(), rc); err != nil || len(m.calls) != 0 {
		t.Fatalf("err %v, calls %d", err, len(m.calls))
	}
}

func TestSyncSalesStopsAfterRepeatedErrors(t *testing.T) {
	m := &salesMock{calls: map[string]int{}, failing: map[string]bool{}, reports: map[string]string{}}
	_, ing, rc, _ := salesSetup(t, m, models.SyncDelta)
	// The window starts 2025-12-31 (no report); the next three days fail in a
	// row: stop there, do not hammer Apple 365 times.
	for _, d := range []string{"2026-01-01", "2026-01-02", "2026-01-03"} {
		m.failing[d] = true
	}
	err := ing.SyncSales(context.Background(), rc)
	if err == nil || len(m.calls) != 4 || !strings.Contains(err.Error(), "2026-01-03") {
		t.Fatalf("err %v after %d calls", err, len(m.calls))
	}
}
