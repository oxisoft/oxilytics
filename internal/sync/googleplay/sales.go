package googleplay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient"
	"github.com/oxisoft/oxilytics/internal/storeclient/googleplay"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

// SalesSource is the sales_days.source of Play sales report rows.
const SalesSource = "play-sales"

// SyncSales implements sync.SalesIngester: it imports the monthly Play sales
// reports (sales/salesreport_YYYYMM.zip). Google rewrites the open month's
// file daily, so a file is read again whenever its generation changes, and
// its rows replace that month's earlier rows. No financial permission or no
// sales yet = no files = nothing to do.
func (in *Ingester) SyncSales(ctx context.Context, rc *osync.RunContext) error {
	objs, err := in.c.ListObjects(ctx, "sales/")
	if err != nil {
		if errors.Is(err, storeclient.ErrForbidden) {
			rc.Log("warn", nil, "sales: no access to sales/ (service account needs View financial data in Play Console)")
			return nil
		}
		return fmt.Errorf("list sales/: %w", err)
	}
	appByPkg := map[string]int64{}
	for _, ignored := range []bool{false, true} {
		known, err := rc.DB.ListApps(ctx, store.AppFilter{Store: models.StoreGooglePlay, Ignored: ignored})
		if err != nil {
			return err
		}
		for _, a := range known {
			appByPkg[a.StoreAppID] = a.ID
		}
	}
	sort.Slice(objs, func(i, j int) bool { return objs[i].Name < objs[j].Name })
	var files, rowsIn int64
	salesMonths := map[string]bool{}
	unknown := map[string]bool{}
	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		month, ok := googleplay.SalesReportMonth(o.Name)
		if !ok {
			continue
		}
		if rc.Mode != models.SyncFull {
			if g, _ := rc.DB.IngestedGeneration(ctx, models.StoreGooglePlay, o.Name); g != "" && g == o.Generation {
				continue
			}
		}
		data, err := in.c.Download(ctx, o.Name)
		if err != nil {
			rc.Log("warn", nil, "sales %s: %v", o.Name, err)
			continue
		}
		if rc.Stats != nil {
			rc.Stats.AddBytes(int64(len(data)))
		}
		rows, err := googleplay.ParseSalesReport(data)
		if err != nil {
			rc.Log("warn", nil, "sales %s: %v", o.Name, err)
			continue
		}
		days := monthDays(month)
		sales := make([]store.SaleDay, 0, len(rows))
		for _, r := range rows {
			id, ok := appByPkg[r.Package]
			if !ok {
				if !unknown[r.Package] {
					unknown[r.Package] = true
					rc.Log("warn", nil, "sales: line for unknown package %q not stored", r.Package)
				}
				continue
			}
			if r.Date[:4]+r.Date[5:7] != month {
				continue // the file is the truth for its own month only
			}
			sales = append(sales, store.SaleDay{AppID: id, Day: r.Date, Country: r.Country, SKU: r.SKU, Kind: r.Kind,
				Currency: r.Currency, Units: r.Units, CustomerPrice: r.Charged, CustomerCurrency: r.Currency, Proceeds: r.Proceeds})
		}
		err = rc.DB.Tx(ctx, func(tx *sql.Tx) error {
			n, err := rc.DB.ReplaceSalesDays(ctx, tx, SalesSource, days, sales)
			if err != nil {
				return err
			}
			rowsIn += n
			return rc.DB.MarkIngested(ctx, tx, models.StoreGooglePlay, o.Name, o.Generation, o.MD5)
		})
		if err != nil {
			return fmt.Errorf("store sales %s: %w", o.Name, err)
		}
		files++
		salesMonths[month] = true
	}
	rc.Log("info", nil, "sales: %d Play sales reports read, %d sales rows stored", files, rowsIn)
	// Earnings after sales: they replace the proceeds estimate of rows that
	// exist by now. A failing earnings step is a warning, never a failed sync.
	if err := in.syncEarnings(ctx, rc, salesMonths, appByPkg); err != nil {
		rc.Log("warn", nil, "payouts: %v", err)
	}
	return nil
}

// monthDays lists every day of YYYYMM as YYYY-MM-DD.
func monthDays(month string) []string {
	t, err := time.Parse("200601", month)
	if err != nil {
		return nil
	}
	var out []string
	for d := t; d.Month() == t.Month(); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}
