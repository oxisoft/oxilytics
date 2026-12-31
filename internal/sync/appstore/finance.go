package appstore

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient/appstoreconnect"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

// PayoutSource is the payouts_months.source of Apple Financial report rows.
const PayoutSource = "apple-finance"

// FinanceClient is the part of appstoreconnect.Client the payouts step needs.
type FinanceClient interface {
	FinanceReport(ctx context.Context, vendor, reportMonth string) ([]byte, error)
}

// payoutBackfillMonths is how many report months the first run reads.
const payoutBackfillMonths = 24

// payoutRecentMonths are re-read on every run: Apple publishes a month's
// Financial report some weeks after it ends, so "none" there is not final.
const payoutRecentMonths = 3

// syncPayouts imports Apple's monthly Financial reports into payouts_months
// (store-wide total per currency, plus per app where the line can be
// attributed) and checks each fiscal month against the summed daily Sales
// reports of the same days.
func (in *Ingester) syncPayouts(ctx context.Context, rc *osync.RunContext, vendor string, to time.Time, appByAppleID map[string]int64) error {
	fc := in.Finance
	if fc == nil {
		c, ok := in.c.(FinanceClient)
		if !ok {
			return nil
		}
		fc = c
	}
	skuApps, err := rc.DB.SalesSKUApps(ctx, SalesSource)
	if err != nil {
		return err
	}
	first := time.Date(to.Year(), to.Month(), 1, 0, 0, 0, 0, time.UTC)
	var fetched, stored int64
	consecutive := 0
	checked := map[string]bool{}
	for i := payoutBackfillMonths - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		month := first.AddDate(0, -i, 0).Format("2006-01")
		key := "apple-finance/" + month
		if rc.Mode != models.SyncFull && i >= payoutRecentMonths {
			if g, err := rc.DB.IngestedGeneration(ctx, models.StoreAppStore, key); err == nil && g != "" {
				continue
			}
		}
		data, err := fc.FinanceReport(ctx, vendor, month)
		gen := "report"
		switch {
		case errors.Is(err, appstoreconnect.ErrNoFinanceReport):
			data, gen = nil, "none"
		case err != nil:
			consecutive++
			if consecutive >= salesMaxConsecutiveErrors {
				return fmt.Errorf("Apple financial reports failing, stopped at %s: %w", month, err)
			}
			rc.Log("warn", nil, "payouts %s: %v", month, err)
			continue
		}
		consecutive = 0
		fetched++
		if rc.Stats != nil {
			rc.Stats.AddBytes(int64(len(data)))
		}
		lines, err := appstoreconnect.ParseFinancialReport(data)
		if err != nil {
			rc.Log("warn", nil, "payouts %s: %v", month, err)
			continue
		}
		var rows []store.Payout
		monthSet := map[string]bool{}
		for _, l := range lines {
			fm := appstoreconnect.FiscalMonth(l.PeriodFrom, l.PeriodTo)
			monthSet[fm] = true
			p := store.Payout{Store: string(models.StoreAppStore), Month: fm, PeriodFrom: l.PeriodFrom, PeriodTo: l.PeriodTo,
				Currency: l.Currency, Units: l.Units, Amount: l.Amount}
			rows = append(rows, p) // store-wide total
			app, ok := appByAppleID[l.ItemID]
			if !ok {
				app, ok = skuApps[l.SKU]
			}
			if ok {
				p.AppID = app
				rows = append(rows, p)
			}
		}
		months := make([]string, 0, len(monthSet))
		for m := range monthSet {
			months = append(months, m)
		}
		sort.Strings(months)
		sum := md5.Sum(data)
		err = rc.DB.Tx(ctx, func(tx *sql.Tx) error {
			n, err := rc.DB.ReplacePayouts(ctx, tx, PayoutSource, months, rows)
			if err != nil {
				return err
			}
			stored += n
			return rc.DB.MarkIngested(ctx, tx, models.StoreAppStore, key, gen, hex.EncodeToString(sum[:]))
		})
		if err != nil {
			return fmt.Errorf("store payouts %s: %w", month, err)
		}
		for _, m := range months {
			checked[m] = true
		}
	}
	rc.Log("info", nil, "payouts: %d Apple financial reports read, %d payout rows stored", fetched, stored)

	// Check: what Apple reports as earned for a fiscal month should equal
	// the proceeds of the daily Sales reports of the same days. Apple pays
	// on settlement, so a difference that a later report pays is fine: the
	// open balance is carried forward (store.Settle) and only a difference
	// no later report settles is a warning. Only months inside the 365 days
	// of daily reports can be checked; months read in this run are logged.
	oldest := to.AddDate(0, 0, -salesBackfillDays+1).Format("2006-01-02")
	months, results, err := rc.DB.PayoutChecks(ctx, string(models.StoreAppStore), SalesSource, oldest, false)
	if err != nil {
		return err
	}
	for i, r := range results {
		m := months[i]
		if !checked[m.Month] {
			continue
		}
		head := fmt.Sprintf("payouts %s (%s..%s)", m.Month, m.From, m.To)
		switch r.State {
		case store.CheckMatch:
			rc.Log("info", nil, "%s: matches daily sales (%s)", head, fmtAmounts(m.Paid))
		case store.CheckPaidLater:
			rc.Log("info", nil, "%s: %s; the difference was paid later in %s", head, payoutDiff(m.Paid, m.Sales), r.Ref)
		case store.CheckSettles:
			rc.Log("info", nil, "%s: %s; includes sales from %s paid in this report", head, payoutDiff(m.Paid, m.Sales), r.Ref)
		case store.CheckOpen:
			rc.Log("info", nil, "%s: %s; not paid yet, expected in a later report", head, payoutDiff(m.Paid, m.Sales))
		default:
			rc.Log("warn", nil, "%s: Apple financial report and daily sales differ: %s; open after later reports: %s",
				head, payoutDiff(m.Paid, m.Sales), fmtAmounts(r.Open))
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// payoutDiff lists currencies where paid and sales differ by more than a
// cent, "" when they agree.
func payoutDiff(paid, sales map[string]float64) string {
	all := map[string]bool{}
	for c := range paid {
		all[c] = true
	}
	for c := range sales {
		all[c] = true
	}
	var parts []string
	for _, c := range sortedKeys(all) {
		if math.Abs(paid[c]-sales[c]) > 0.005 {
			parts = append(parts, fmt.Sprintf("%s paid %.2f, sales %.2f", c, paid[c], sales[c]))
		}
	}
	return strings.Join(parts, "; ")
}

func fmtAmounts(m map[string]float64) string {
	var parts []string
	for _, c := range sortedKeys(m) {
		parts = append(parts, fmt.Sprintf("%.2f %s", m[c], c))
	}
	return strings.Join(parts, ", ")
}
