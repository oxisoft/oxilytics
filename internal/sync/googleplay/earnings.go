package googleplay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient"
	"github.com/oxisoft/oxilytics/internal/storeclient/googleplay"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

// PayoutSource is the payouts_months.source of Play earnings report rows.
const PayoutSource = "play-earnings"

// syncEarnings imports the monthly Play earnings reports
// (earnings/earnings_YYYYMM_<id>-<n>.zip) into payouts_months and replaces
// the 0.85 proceeds estimate of that month's sales rows with what Google
// really paid. A month is read again when one of its files changed or when
// its sales file was re-read in this run (that brought the estimate back).
//
// Payout rows are kept per buyer currency (charge + Google fee and their
// refunds, tax left out), the same basis as the sales rows and as Apple's
// per-currency Financial reports, so the payout check compares like with
// like; the API converts them to the reporting currency.
func (in *Ingester) syncEarnings(ctx context.Context, rc *osync.RunContext, salesMonths map[string]bool, appByPkg map[string]int64) error {
	objs, err := in.c.ListObjects(ctx, "earnings/")
	if err != nil {
		if errors.Is(err, storeclient.ErrForbidden) {
			rc.Log("warn", nil, "payouts: no access to earnings/ (service account needs View financial data in Play Console)")
			return nil
		}
		return fmt.Errorf("list earnings/: %w", err)
	}
	byMonth := map[string][]googleplay.Object{}
	for _, o := range objs {
		if m, ok := googleplay.EarningsReportMonth(o.Name); ok {
			byMonth[m] = append(byMonth[m], o)
		}
	}
	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	sort.Strings(months)
	var read, stored, matched, unmatched int64
	for _, m := range months {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		files := byMonth[m]
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		if rc.Mode != models.SyncFull && !salesMonths[m] {
			changed := false
			for _, o := range files {
				if g, _ := rc.DB.IngestedGeneration(ctx, models.StoreGooglePlay, o.Name); g == "" || g != o.Generation {
					changed = true
					break
				}
			}
			if !changed {
				continue
			}
		}
		var rows []googleplay.EarningRow
		ok := true
		for _, o := range files {
			data, err := in.c.Download(ctx, o.Name)
			if err == nil {
				if rc.Stats != nil {
					rc.Stats.AddBytes(int64(len(data)))
				}
				var part []googleplay.EarningRow
				part, err = googleplay.ParseEarningsReport(data)
				rows = append(rows, part...)
			}
			if err != nil {
				rc.Log("warn", nil, "payouts %s: %v", o.Name, err)
				ok = false
				break
			}
		}
		if !ok {
			continue // a month is only stored whole
		}
		payouts, actual := earningsToPayouts(m, rows, appByPkg)
		ym := m[:4] + "-" + m[4:]
		err = rc.DB.Tx(ctx, func(tx *sql.Tx) error {
			n, err := rc.DB.ReplacePayouts(ctx, tx, PayoutSource, []string{ym}, payouts)
			if err != nil {
				return err
			}
			stored += n
			mt, um, err := rc.DB.CorrectSalesProceeds(ctx, tx, SalesSource, actual)
			if err != nil {
				return err
			}
			matched, unmatched = matched+mt, unmatched+um
			for _, o := range files {
				if err := rc.DB.MarkIngested(ctx, tx, models.StoreGooglePlay, o.Name, o.Generation, o.MD5); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("store earnings %s: %w", m, err)
		}
		read++
	}
	if read > 0 {
		rc.Log("info", nil, "payouts: %d Play earnings months read, %d payout rows, proceeds of %d sales groups set from earnings (%d groups had no sales row)", read, stored, matched, unmatched)
	}
	return nil
}

type earnKey struct {
	app      int64
	day, sku string
	currency string
	refund   bool
}

// earningsToPayouts turns one month's earnings lines into payout rows
// (store-wide total + per known app, per buyer currency) and the actual
// proceeds per sales group. Tax lines and unknown packages count nowhere.
func earningsToPayouts(month string, rows []googleplay.EarningRow, appByPkg map[string]int64) ([]store.Payout, []store.ProceedsActual) {
	days := monthDays(month)
	if len(days) == 0 {
		return nil, nil
	}
	ym := month[:4] + "-" + month[4:]
	var payouts []store.Payout
	acts := map[earnKey]float64{}
	var order []earnKey
	for _, r := range rows {
		if r.Tax {
			continue
		}
		cur := strings.ToUpper(r.BuyerCurrency)
		base := store.Payout{Store: string(models.StoreGooglePlay), Month: ym, PeriodFrom: days[0], PeriodTo: days[len(days)-1],
			Currency: cur, Units: r.Units, Amount: r.BuyerAmount}
		payouts = append(payouts, base)
		id, known := appByPkg[r.Package]
		if !known {
			continue
		}
		app := base
		app.AppID = id
		payouts = append(payouts, app)
		k := earnKey{id, r.Date, r.SKU, cur, r.Refund}
		if _, seen := acts[k]; !seen {
			order = append(order, k)
		}
		acts[k] += r.BuyerAmount
	}
	actual := make([]store.ProceedsActual, 0, len(order))
	for _, k := range order {
		actual = append(actual, store.ProceedsActual{AppID: k.app, Day: k.day, SKU: k.sku, Currency: k.currency,
			Refund: k.refund, Proceeds: math.Round(acts[k]*1e6) / 1e6})
	}
	return payouts, actual
}
