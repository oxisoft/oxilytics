package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SaleDay is one aggregated sales_days row (OL-38). Amounts are totals for
// the row in its own currency; refunds are their own rows with negative units.
type SaleDay struct {
	AppID            int64
	Day              string // YYYY-MM-DD
	Country          string
	SKU              string
	Kind             string // paid_app | iap | sub_start | sub_renewal | refund
	Currency         string // proceeds currency
	Units            int64
	CustomerPrice    float64 // total, in CustomerCurrency
	CustomerCurrency string
	Proceeds         float64 // total, in Currency
}

type saleKey struct {
	app                               int64
	day, country, sku, kind, currency string
}

// AggregateSales merges rows that share the sales_days primary key (the same
// SKU can appear on several report lines a day, e.g. two price tiers). Units
// and amounts add up; the customer currency of the first line is kept, or
// blanked when lines disagree (the customer total is then not meaningful).
func AggregateSales(rows []SaleDay) []SaleDay {
	idx := map[saleKey]int{}
	var out []SaleDay
	for _, r := range rows {
		k := saleKey{r.AppID, r.Day, r.Country, r.SKU, r.Kind, r.Currency}
		i, ok := idx[k]
		if !ok {
			idx[k] = len(out)
			out = append(out, r)
			continue
		}
		o := &out[i]
		o.Units += r.Units
		o.Proceeds += r.Proceeds
		if o.CustomerCurrency == r.CustomerCurrency {
			o.CustomerPrice += r.CustomerPrice
		} else {
			o.CustomerCurrency = ""
			o.CustomerPrice = 0
		}
	}
	return out
}

// ReplaceSalesDays makes rows the whole truth of one source for the given
// days: earlier rows of that source on those days are deleted first, so a
// re-ingested or corrected report never double counts. Rows are aggregated
// on the primary key; days without rows end up empty (a report with no money
// lines). proceeds_rc is left NULL: ApplyFXRates fills it.
func (d *DB) ReplaceSalesDays(ctx context.Context, tx *sql.Tx, source string, days []string, rows []SaleDay) (int64, error) {
	if source == "" {
		return 0, errors.New("sales: empty source")
	}
	for _, day := range days {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sales_days WHERE source=? AND day=?`, source, day); err != nil {
			return 0, err
		}
	}
	rows = AggregateSales(rows)
	if len(rows) == 0 {
		return 0, nil
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO sales_days(app_id,day,country,sku,kind,currency,units,customer_price,customer_currency,proceeds,proceeds_rc,source,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,NULL,?,?)
		ON CONFLICT(app_id,day,country,sku,kind,currency) DO UPDATE SET
		units=excluded.units, customer_price=excluded.customer_price, customer_currency=excluded.customer_currency,
		proceeds=excluded.proceeds, proceeds_rc=NULL, source=excluded.source, updated_at=excluded.updated_at`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	ts := fmtTime(now())
	var n int64
	for _, r := range rows {
		if _, err := stmt.ExecContext(ctx, r.AppID, r.Day, strings.ToUpper(r.Country), r.SKU, r.Kind, strings.ToUpper(r.Currency),
			r.Units, r.CustomerPrice, strings.ToUpper(r.CustomerCurrency), r.Proceeds, source, ts); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// FXRate is one ECB reference rate: 1 EUR = Rate units of Currency on Day.
type FXRate struct {
	Day      string
	Currency string
	Rate     float64
}

// UpsertFXRates stores rates (EUR itself is implicit and skipped).
func (d *DB) UpsertFXRates(ctx context.Context, rates []FXRate) (int64, error) {
	if len(rates) == 0 {
		return 0, nil
	}
	var n int64
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO fx_rates(day,currency,rate) VALUES(?,?,?)
			ON CONFLICT(day,currency) DO UPDATE SET rate=excluded.rate`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rates {
			c := strings.ToUpper(r.Currency)
			if c == "EUR" || r.Rate <= 0 {
				continue
			}
			if _, err := stmt.ExecContext(ctx, r.Day, c, r.Rate); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// LatestFXDay is the newest day with a stored rate, "" when none.
func (d *DB) LatestFXDay(ctx context.Context) (string, error) {
	var s sql.NullString
	err := d.r.QueryRowContext(ctx, `SELECT MAX(day) FROM fx_rates`).Scan(&s)
	return s.String, err
}

// CountFXRatesUpTo counts stored rates on or before day (within a week, so a
// rate from years earlier does not count as covering day).
func (d *DB) CountFXRatesUpTo(ctx context.Context, day string) (int64, error) {
	var n int64
	err := d.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM fx_rates WHERE day<=?1 AND day>=date(?1,'-7 days')`, day).Scan(&n)
	return n, err
}

// rateExpr is the EUR rate of currency column col on day column day: the
// latest ECB rate on or before that day (no rates on weekends and holidays),
// 1 for EUR, NULL when the currency has no rate yet.
func rateExpr(col, day string) string {
	return `(CASE WHEN ` + col + `='EUR' THEN 1.0 ELSE (SELECT f.rate FROM fx_rates f WHERE f.currency=` + col +
		` AND f.day<=` + day + ` ORDER BY f.day DESC LIMIT 1) END)`
}

// ApplyFXRates (re)computes proceeds_rc for every row in the reporting
// currency rc: proceeds / rate(currency) x rate(rc). Rows whose currency (or
// rc) has no rate on or before their day stay NULL and are counted in the
// returned missing number, so the caller can warn instead of guessing.
func (d *DB) ApplyFXRates(ctx context.Context, rc string) (updated, missing int64, err error) {
	rc = strings.ToUpper(strings.TrimSpace(rc))
	if rc == "" {
		rc = "EUR"
	}
	q := `UPDATE sales_days SET proceeds_rc = CASE WHEN currency=?1 THEN proceeds ELSE proceeds / ` +
		rateExpr("sales_days.currency", "sales_days.day") + ` * ` + rateExpr("?1", "sales_days.day") + ` END`
	res, err := d.w.ExecContext(ctx, q, rc)
	if err != nil {
		return 0, 0, err
	}
	updated, _ = res.RowsAffected()
	err = d.r.QueryRowContext(ctx, `SELECT COUNT(*) FROM sales_days WHERE proceeds_rc IS NULL`).Scan(&missing)
	return updated, missing, err
}

// SalesCurrencies lists the distinct proceeds currencies in sales_days and
// the earliest day each appears, so the FX fetch knows how far back to go.
func (d *DB) SalesCurrencies(ctx context.Context) (map[string]string, error) {
	rows, err := d.r.QueryContext(ctx, `SELECT currency, MIN(day) FROM sales_days GROUP BY currency`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var c, day string
		if err := rows.Scan(&c, &day); err != nil {
			return nil, err
		}
		out[c] = day
	}
	return out, rows.Err()
}

// SalesTotal is the proceeds sum of a day range, per proceeds currency and in
// the reporting currency. Used by tests now and by the S2 API later.
type SalesTotal struct {
	Units      int64
	ByCurrency map[string]float64
	RC         float64
	MissingRC  int64 // rows without a rate, not in RC
}

func (d *DB) SumSales(ctx context.Context, from, to string) (SalesTotal, error) {
	t := SalesTotal{ByCurrency: map[string]float64{}}
	rows, err := d.r.QueryContext(ctx, `SELECT currency, SUM(units), SUM(proceeds), COALESCE(SUM(proceeds_rc),0), SUM(proceeds_rc IS NULL)
		FROM sales_days WHERE day BETWEEN ? AND ? GROUP BY currency`, from, to)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		var u, miss int64
		var p, prc float64
		if err := rows.Scan(&c, &u, &p, &prc, &miss); err != nil {
			return t, err
		}
		t.Units += u
		t.ByCurrency[c] = p
		t.RC += prc
		t.MissingRC += miss
	}
	return t, rows.Err()
}
