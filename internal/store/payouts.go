package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Payout is one payouts_months row: what a store reported as earned for one
// (fiscal) month, per app or store-wide (AppID 0 = NULL = total), in one
// currency.
type Payout struct {
	Store      string
	Month      string // YYYY-MM
	PeriodFrom string // YYYY-MM-DD
	PeriodTo   string
	AppID      int64 // 0 = store-wide total
	Currency   string
	Units      int64
	Amount     float64
}

type payoutKey struct {
	store, month string
	app          int64
	currency     string
}

// ReplacePayouts makes rows the whole truth of one source for the given
// store months: earlier rows of that source and months are deleted first,
// so a corrected report never double counts. Rows sharing a key add up.
func (d *DB) ReplacePayouts(ctx context.Context, tx *sql.Tx, source string, months []string, rows []Payout) (int64, error) {
	if source == "" {
		return 0, errors.New("payouts: empty source")
	}
	for _, m := range months {
		if _, err := tx.ExecContext(ctx, `DELETE FROM payouts_months WHERE source=? AND month=?`, source, m); err != nil {
			return 0, err
		}
	}
	idx := map[payoutKey]int{}
	var agg []Payout
	for _, r := range rows {
		r.Currency = strings.ToUpper(r.Currency)
		k := payoutKey{r.Store, r.Month, r.AppID, r.Currency}
		if i, ok := idx[k]; ok {
			agg[i].Units += r.Units
			agg[i].Amount += r.Amount
			if r.PeriodFrom < agg[i].PeriodFrom {
				agg[i].PeriodFrom = r.PeriodFrom
			}
			if r.PeriodTo > agg[i].PeriodTo {
				agg[i].PeriodTo = r.PeriodTo
			}
			continue
		}
		idx[k] = len(agg)
		agg = append(agg, r)
	}
	ts := fmtTime(now())
	var n int64
	for _, r := range agg {
		var app any
		if r.AppID != 0 {
			app = r.AppID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO payouts_months(store,month,period_from,period_to,app_id,currency,units,amount,source,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, r.Store, r.Month, r.PeriodFrom, r.PeriodTo, app, r.Currency, r.Units, r.Amount, source, ts); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ListPayouts returns payouts of one store (all stores when st is ""),
// months from..to inclusive (YYYY-MM, empty = open), totals and per app.
func (d *DB) ListPayouts(ctx context.Context, st, from, to string) ([]Payout, error) {
	if to == "" {
		to = "9999-12"
	}
	rows, err := d.r.QueryContext(ctx, `SELECT store, month, period_from, period_to, COALESCE(app_id,0), currency, units, amount
		FROM payouts_months WHERE (?1='' OR store=?1) AND month BETWEEN ?2 AND ?3
		ORDER BY month, store, COALESCE(app_id,0), currency`, st, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Payout
	for rows.Next() {
		var p Payout
		if err := rows.Scan(&p.Store, &p.Month, &p.PeriodFrom, &p.PeriodTo, &p.AppID, &p.Currency, &p.Units, &p.Amount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SalesProceedsByCurrency sums sales_days proceeds of one source per
// proceeds currency over a day range: the sales side of a payout check.
func (d *DB) SalesProceedsByCurrency(ctx context.Context, source, from, to string) (map[string]float64, error) {
	rows, err := d.r.QueryContext(ctx, `SELECT currency, SUM(proceeds) FROM sales_days
		WHERE source=? AND day BETWEEN ? AND ? GROUP BY currency`, source, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var c string
		var p float64
		if err := rows.Scan(&c, &p); err != nil {
			return nil, err
		}
		out[c] = p
	}
	return out, rows.Err()
}

// SalesSKUApps maps the SKUs seen in sales_days of one source to their app,
// so payout lines that only name an in-app item can be attributed.
func (d *DB) SalesSKUApps(ctx context.Context, source string) (map[string]int64, error) {
	rows, err := d.r.QueryContext(ctx, `SELECT sku, MIN(app_id) FROM sales_days WHERE source=? GROUP BY sku`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var s string
		var id int64
		if err := rows.Scan(&s, &id); err != nil {
			return nil, err
		}
		out[s] = id
	}
	return out, rows.Err()
}
