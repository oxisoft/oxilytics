package appstore

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/settings"
	"github.com/oxisoft/oxilytics/internal/store"
	"github.com/oxisoft/oxilytics/internal/storeclient/appstoreconnect"
	osync "github.com/oxisoft/oxilytics/internal/sync"
)

// SalesSource is the sales_days.source of Apple Sales SUMMARY rows.
const SalesSource = "apple-sales"

// SalesClient is the part of appstoreconnect.Client the sales step needs.
// Kept apart from Client so the many analytics fakes need not implement it.
type SalesClient interface {
	SalesSummary(ctx context.Context, vendor, frequency, date string) ([]byte, error)
}

// salesBackfillDays is how far back daily reports are read. Apple keeps
// DAILY Sales reports for 365 days.
const salesBackfillDays = 365

// salesMaxConsecutiveErrors aborts the sales step when Apple keeps failing
// (bad vendor number, revoked access) instead of trying 365 days in vain.
const salesMaxConsecutiveErrors = 3

// SyncSales implements sync.SalesIngester: it imports Apple's DAILY Sales
// SUMMARY reports into sales_days. Days already imported are skipped, except
// the most recent ones (Apple publishes late and corrects), which are read
// again on every run. A full sync re-reads every day.
func (in *Ingester) SyncSales(ctx context.Context, rc *osync.RunContext) error {
	vendor := rc.Settings[settings.KeyVendorNumber]
	if vendor == "" {
		rc.Log("info", nil, "sales: no Apple vendor number set (Settings), sales import skipped")
		return nil
	}
	to, err := time.Parse("2006-01-02", rc.To)
	if err != nil {
		return fmt.Errorf("bad run range end %q", rc.To)
	}
	appByAppleID, err := in.appleAppIDs(ctx, rc)
	if err != nil {
		return err
	}
	// Daily sales first: the payouts check compares against them. A daily
	// failure does not stop the payouts step, both are reported.
	errDaily := in.syncDailySales(ctx, rc, vendor, to, appByAppleID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	errPay := in.syncPayouts(ctx, rc, vendor, to, appByAppleID)
	return errors.Join(errDaily, errPay)
}

// appleAppIDs maps Apple identifiers to our app ids (ignored apps too: money
// must add up even for an app hidden from the dashboard).
func (in *Ingester) appleAppIDs(ctx context.Context, rc *osync.RunContext) (map[string]int64, error) {
	appByAppleID := map[string]int64{}
	for _, ignored := range []bool{false, true} {
		known, err := rc.DB.ListApps(ctx, store.AppFilter{Store: models.StoreAppStore, Ignored: ignored})
		if err != nil {
			return nil, err
		}
		for _, a := range known {
			appByAppleID[a.StoreAppID] = a.ID
		}
	}
	return appByAppleID, nil
}

func (in *Ingester) syncDailySales(ctx context.Context, rc *osync.RunContext, vendor string, to time.Time, appByAppleID map[string]int64) error {
	sc := in.Sales
	if sc == nil {
		if c, ok := in.c.(SalesClient); ok {
			sc = c
		} else {
			return nil
		}
	}
	recent := rc.OverlapDays + 2
	if recent < 4 {
		recent = 4
	}
	recentFrom := to.AddDate(0, 0, -recent+1).Format("2006-01-02")

	// In-app lines name their parent app by SKU.
	appBySKU := map[string]string{}
	if apps, err := in.c.Apps(ctx); err == nil {
		for _, a := range apps {
			if a.SKU != "" {
				appBySKU[a.SKU] = a.ID
			}
		}
	} else {
		rc.Log("warn", nil, "sales: could not list apps for in-app parents: %v", err)
	}

	var fetched, rowsIn, skipped int64
	unknown := map[string]bool{}
	consecutive := 0
	for i := salesBackfillDays - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		day := to.AddDate(0, 0, -i).Format("2006-01-02")
		key := "apple-sales/DAILY/" + day
		if rc.Mode != models.SyncFull && day < recentFrom {
			if g, err := rc.DB.IngestedGeneration(ctx, models.StoreAppStore, key); err == nil && g != "" {
				skipped++
				continue
			}
		}
		data, err := sc.SalesSummary(ctx, vendor, "DAILY", day)
		gen := "report"
		switch {
		case errors.Is(err, appstoreconnect.ErrNoSalesReport):
			data, gen = nil, "none" // no sales that day (or not published yet)
		case err != nil:
			consecutive++
			if consecutive >= salesMaxConsecutiveErrors {
				return fmt.Errorf("Apple sales reports failing, stopped at %s: %w", day, err)
			}
			rc.Log("warn", nil, "sales %s: %v", day, err)
			continue
		}
		consecutive = 0
		fetched++
		if rc.Stats != nil {
			rc.Stats.AddBytes(int64(len(data)))
		}
		rows, err := appstoreconnect.ParseSalesSummary(data)
		if err != nil {
			rc.Log("warn", nil, "sales %s: %v", day, err)
			continue
		}
		appstoreconnect.ResolveParents(rows, appBySKU)
		days := make([]store.SaleDay, 0, len(rows))
		for _, r := range rows {
			id, ok := appByAppleID[r.AppID]
			if !ok {
				if !unknown[r.AppID+"/"+r.SKU] {
					unknown[r.AppID+"/"+r.SKU] = true
					rc.Log("warn", nil, "sales: line for unknown app (Apple id %q, SKU %q) not stored", r.AppID, r.SKU)
				}
				continue
			}
			days = append(days, store.SaleDay{AppID: id, Day: r.Date, Country: r.Country, SKU: r.SKU, Kind: r.Kind,
				Currency: r.ProceedsCurrency, Units: r.Units, CustomerPrice: r.TotalCustomerPrice(),
				CustomerCurrency: r.CustomerCurrency, Proceeds: r.TotalProceeds()})
		}
		sum := md5.Sum(data)
		err = rc.DB.Tx(ctx, func(tx *sql.Tx) error {
			n, err := rc.DB.ReplaceSalesDays(ctx, tx, SalesSource, []string{day}, days)
			if err != nil {
				return err
			}
			rowsIn += n
			return rc.DB.MarkIngested(ctx, tx, models.StoreAppStore, key, gen, hex.EncodeToString(sum[:]))
		})
		if err != nil {
			return fmt.Errorf("store sales %s: %w", day, err)
		}
	}
	rc.Log("info", nil, "sales: %d Apple daily reports read (%d already imported), %d sales rows stored", fetched, skipped, rowsIn)
	return nil
}
