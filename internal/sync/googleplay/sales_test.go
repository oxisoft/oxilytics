package googleplay

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient/googleplay"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

const playSalesHdr = "Order Number,Order Charged Date,Order Charged Timestamp,Financial Status,Device Model,Product Title,Product ID,Product Type,SKU ID,Currency of Sale,Item Price,Taxes Collected,Charged Amount,City of Buyer,State of Buyer,Postal Code of Buyer,Country of Buyer\n"

func TestSyncSalesPlayReplacesMonth(t *testing.T) {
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
	name := "sales/salesreport_202612.zip"
	m := &mock{
		objects: map[string][]googleplay.Object{"sales/": {{Name: name, Generation: "1"}, {Name: "sales/README.txt", Generation: "1"}}},
		files: map[string]string{name: playSalesHdr +
			"GPA.1,2026-12-01,1,Charged,p,Pro,io.x,inapp,pro,EUR,10.00,2.30,12.30,,,,DE\n" +
			"GPA.2,2026-12-01,1,Charged,p,Pro,io.x,inapp,pro,EUR,10.00,2.30,12.30,,,,DE\n" +
			"GPA.3,2026-12-02,1,Charged,p,Pro,io.other,inapp,pro,EUR,10.00,2.30,12.30,,,,DE\n"},
	}
	var logs []string
	rc := &osync.RunContext{DB: db, Mode: models.SyncDelta, From: "2026-12-01", To: "2026-12-30", OverlapDays: 3,
		Log:     func(l string, _ *int64, f string, a ...any) { logs = append(logs, l+": "+f) },
		AddRows: func(int64, int64) {}, Stats: &osync.Stats{Apps: map[string]*osync.AppStat{}, Steps: map[string]int64{}}}
	ing := New(m)
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	tot, err := db.SumSales(ctx, "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if tot.Units != 2 || tot.ByCurrency["EUR"] != 17 { // 2 x 10.00 x 0.85, unknown package dropped
		t.Fatalf("first import %+v", tot)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "unknown package") {
		t.Fatalf("no unknown-package warning: %v", logs)
	}
	// Same generation: not downloaded again.
	before := m.downloads
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if m.downloads != before {
		t.Fatalf("unchanged file downloaded again")
	}
	// Google rewrites the open month: one order refunded. Rows are replaced, never added.
	m.objects["sales/"] = []googleplay.Object{{Name: name, Generation: "2"}}
	m.files[name] += "GPA.1,2026-12-03,1,Refund,p,Pro,io.x,inapp,pro,EUR,-10.00,-2.30,-12.30,,,,DE\n"
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	tot, _ = db.SumSales(ctx, "2026-12-01", "2026-12-31")
	if tot.Units != 1 || tot.ByCurrency["EUR"] != 8.5 {
		t.Fatalf("after rewrite %+v", tot)
	}
}

func TestMonthDays(t *testing.T) {
	if d := monthDays("202602"); len(d) != 28 || d[0] != "2026-02-01" || d[27] != "2026-02-28" {
		t.Fatalf("%v", d)
	}
	if monthDays("bad") != nil {
		t.Fatal("bad month")
	}
}
