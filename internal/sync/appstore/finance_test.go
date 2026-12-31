package appstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/storeclient/appstoreconnect"
)

const finHdr = "Start Date\tEnd Date\tUPC\tISRC/ISBN\tVendor Identifier\tQuantity\tPartner Share\tExtended Partner Share\tPartner Share Currency\tSales or Return\tApple Identifier\tArtist/Show/Developer/Author\tTitle\tLabel/Studio/Network/Developer/Publisher\tGrid\tProduct Type Identifier\tISAN/Other Identifier\tCountry Of Sale\tPre-order Flag\tPromo Code\tCustomer Price\tCustomer Currency\n"

func finLine(from, to, sku, qty, amount, cur, id string) string {
	return strings.Join([]string{from, to, "", "", sku, qty, amount, amount, cur, "S", id, "DEV", "T", "", "", "F1", "", "US", "", "", "9.99", cur}, "\t") + "\n"
}

type financeMock struct {
	reports map[string]string // report month -> body
	calls   map[string]int
}

func (f *financeMock) FinanceReport(ctx context.Context, vendor, month string) ([]byte, error) {
	if vendor != "12345678" {
		return nil, errors.New("unexpected vendor")
	}
	f.calls[month]++
	r, ok := f.reports[month]
	if !ok {
		return nil, appstoreconnect.ErrNoFinanceReport
	}
	return []byte(r), nil
}

func TestSyncPayoutsStoresAndChecks(t *testing.T) {
	m := &salesMock{calls: map[string]int{}, failing: map[string]bool{}, reports: map[string]string{
		"2026-11-03": salesHdr + saleLine("11/03/2026", "NOTES", "F1", "1", "7.00", "USD", "111", "9.99", " "),
		"2026-11-10": salesHdr + saleLine("11/10/2026", "NOTES_PRO", "IA1", "2", "3.50", "USD", "222", "4.99", "NOTES"),
		"2026-12-02": salesHdr + saleLine("12/02/2026", "NOTES", "F1", "1", "7.00", "USD", "111", "9.99", " "),
	}}
	db, ing, rc, logs := salesSetup(t, m, models.SyncDelta)
	fm := &financeMock{calls: map[string]int{}, reports: map[string]string{
		// Apple fiscal November 2026 = 11/01..11/28: app line + in-app line
		// attributed through its SKU. Matches the daily sales (14.00 USD).
		"2026-12": finHdr + finLine("11/01/2026", "11/28/2026", "NOTES", "1", "7.00", "USD", "111") +
			finLine("11/01/2026", "11/28/2026", "NOTES_PRO", "2", "7.00", "USD", "222") + "Total_Rows\t2\n",
		// A fiscal month outside the daily window is stored, not checked.
		"2025-02": finHdr + finLine("12/29/2024", "02/01/2025", "NOTES", "1", "5.00", "EUR", "111") + "Total_Rows\t1\n",
	}}
	ing.Finance = fm
	ctx := context.Background()
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	pays, err := db.ListPayouts(ctx, "appstore", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var total, perApp float64
	months := map[string]bool{}
	for _, p := range pays {
		months[p.Month] = true
		if p.Month != "2026-11" {
			continue
		}
		if p.AppID == 0 {
			total += p.Amount
		} else {
			perApp += p.Amount
		}
		if p.PeriodFrom != "2026-11-01" || p.PeriodTo != "2026-11-28" || p.Currency != "USD" {
			t.Fatalf("payout = %+v", p)
		}
	}
	if total != 14 || perApp != 14 || !months["2025-01"] {
		t.Fatalf("total %.2f per app %.2f months %v (want 14, 14, 2025-01 present)", total, perApp, months)
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "matches daily sales") || strings.Contains(joined, "sales differ") {
		t.Fatalf("check logs:\n%s", joined)
	}

	// Second run: old ingested report months are skipped, the 3 recent
	// ones re-read; a corrected report replaces (never adds) and a gap
	// against daily sales is reported.
	for k := range fm.calls {
		delete(fm.calls, k)
	}
	fm.reports["2026-12"] = finHdr + finLine("11/01/2026", "11/28/2026", "NOTES", "1", "7.00", "USD", "111") + "Total_Rows\t1\n"
	*logs = nil
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	if fm.calls["2025-02"] != 0 || fm.calls["2026-12"] != 1 || len(fm.calls) != payoutRecentMonths {
		t.Fatalf("second run calls = %v", fm.calls)
	}
	pays, _ = db.ListPayouts(ctx, "appstore", "2026-11", "2026-11")
	total = 0
	for _, p := range pays {
		if p.AppID == 0 {
			total += p.Amount
		}
	}
	if total != 7 {
		t.Fatalf("corrected total = %.2f, want 7", total)
	}
	// The latest report short-paid: open, not a warning yet.
	if j := strings.Join(*logs, "\n"); !strings.Contains(j, "not paid yet") || strings.Contains(j, "sales differ") {
		t.Fatalf("expected an open (not paid yet) line:\n%s", j)
	}

	// Third run: the December report pays the missing November sale plus
	// the December one: November is "paid later", December settles it.
	// A full run re-reads every month, so both are logged (the mock logger
	// keeps format strings; store.Settle tests check the months).
	// (mock key: report months are arbitrary here, the period decides)
	fm.reports["2026-11"] = finHdr + finLine("11/29/2026", "12/27/2026", "NOTES", "2", "14.00", "USD", "111") + "Total_Rows\t1\n"
	rc.Mode = models.SyncFull
	*logs = nil
	if err := ing.SyncSales(ctx, rc); err != nil {
		t.Fatal(err)
	}
	j := strings.Join(*logs, "\n")
	if !strings.Contains(j, "the difference was paid later in") ||
		!strings.Contains(j, "includes sales from %s paid in this report") || strings.Contains(j, "sales differ") {
		t.Fatalf("expected paid later / settles lines:\n%s", j)
	}
}
