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

// PayoutRow is one payouts_months row as the API shows it: the reported
// amount, the same amount in the reporting currency (rate of the period's
// last day) and, for the comparison, the proceeds the daily sales reports
// summed to over the same days, app and currency.
type PayoutRow struct {
	Store      string   `json:"store"`
	Month      string   `json:"month"`
	PeriodFrom string   `json:"period_from"`
	PeriodTo   string   `json:"period_to"`
	AppID      int64    `json:"app_id"` // 0 = store-wide total
	App        string   `json:"app"`
	Currency   string   `json:"currency"`
	Units      int64    `json:"units"`
	Amount     float64  `json:"amount"`
	AmountRC   *float64 `json:"amount_rc"`
	SalesSum   float64  `json:"sales_proceeds"`
}

// PayoutReport lists payouts of months from..to (YYYY-MM, empty = open) for
// one store ("" = all), totals first within each month, converted to rc.
func (d *DB) PayoutReport(ctx context.Context, st, from, to, rc string) ([]PayoutRow, error) {
	rc = strings.ToUpper(strings.TrimSpace(rc))
	if rc == "" {
		rc = "EUR"
	}
	if to == "" {
		to = "9999-12"
	}
	q := `SELECT p.store, p.month, p.period_from, p.period_to, COALESCE(p.app_id,0), COALESCE(a.name,''),
		p.currency, p.units, p.amount,
		CASE WHEN p.currency=?4 THEN p.amount ELSE p.amount / ` + rateExpr("p.currency", "p.period_to") + ` * ` + rateExpr("?4", "p.period_to") + ` END,
		COALESCE((SELECT SUM(s.proceeds) FROM sales_days s
			WHERE s.source = CASE p.store WHEN 'appstore' THEN 'apple-sales' ELSE 'play-sales' END
			AND s.currency = p.currency AND s.day BETWEEN p.period_from AND p.period_to
			AND (p.app_id IS NULL OR s.app_id = p.app_id)), 0)
		FROM payouts_months p LEFT JOIN apps a ON a.id = p.app_id
		WHERE (?1='' OR p.store=?1) AND p.month BETWEEN ?2 AND ?3
		ORDER BY p.month DESC, p.store, COALESCE(p.app_id,0), p.currency`
	rows, err := d.r.QueryContext(ctx, q, st, from, to, rc)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PayoutRow{}
	for rows.Next() {
		var p PayoutRow
		var amt sql.NullFloat64
		if err := rows.Scan(&p.Store, &p.Month, &p.PeriodFrom, &p.PeriodTo, &p.AppID, &p.App,
			&p.Currency, &p.Units, &p.Amount, &amt, &p.SalesSum); err != nil {
			return nil, err
		}
		if amt.Valid {
			v := amt.Float64
			p.AmountRC = &v
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
