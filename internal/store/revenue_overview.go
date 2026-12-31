package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Revenue overview (OL-39). The dashboard's date range defaults to 30 days,
// and sales of a small portfolio are sparse: a range-bound money block was
// empty most of the time, so it read as "no revenue imported". The overview
// answers the questions that always have an answer: lifetime, the last 12
// months, the last sale, the best month.

// LastSale is the most recent non-refund sales row under a scope.
type LastSale struct {
	Day      string   `json:"day"`
	App      string   `json:"app"`
	Platform string   `json:"platform"`
	Product  string   `json:"product"`
	SKU      string   `json:"sku"`
	Kind     string   `json:"kind"`
	Country  string   `json:"country"`
	Units    int64    `json:"units"`
	Proceeds *float64 `json:"proceeds"` // reporting currency; nil until a rate is known
}

func (d *DB) LastSale(ctx context.Context, sc Scope) (*LastSale, error) {
	where, args := sc.where("a")
	var s LastSale
	err := d.r.QueryRowContext(ctx, `SELECT m.day, a.name, a.platform, COALESCE(p.name,''), m.sku, m.kind, m.country, m.units, m.proceeds_rc
		FROM sales_days m JOIN apps a ON a.id=m.app_id LEFT JOIN products p ON p.id=a.product_id
		WHERE m.kind<>'refund' AND `+strings.Join(where, " AND ")+`
		ORDER BY m.day DESC, m.proceeds_rc DESC LIMIT 1`, args...).
		Scan(&s.Day, &s.App, &s.Platform, &s.Product, &s.SKU, &s.Kind, &s.Country, &s.Units, &s.Proceeds)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// SalesSpan returns the first and last sales day under a scope ("" when none).
func (d *DB) SalesSpan(ctx context.Context, sc Scope) (first, last string, err error) {
	where, args := sc.where("a")
	var f, l sql.NullString
	err = d.r.QueryRowContext(ctx, `SELECT MIN(m.day), MAX(m.day)
		FROM sales_days m JOIN apps a ON a.id=m.app_id WHERE `+strings.Join(where, " AND "), args...).Scan(&f, &l)
	return f.String, l.String, err
}

// MonthTotal is one calendar month's proceeds.
type MonthTotal struct {
	Month    string  `json:"month"` // YYYY-MM
	Proceeds float64 `json:"proceeds"`
	Sales    int64   `json:"sales"`
}

// BestMonth is the calendar month with the highest proceeds ever (nil if none).
func (d *DB) BestMonth(ctx context.Context, sc Scope) (*MonthTotal, error) {
	where, args := sc.where("a")
	var m MonthTotal
	err := d.r.QueryRowContext(ctx, `SELECT substr(m.day,1,7) AS mo, COALESCE(SUM(m.proceeds_rc),0),
			COALESCE(SUM(CASE WHEN m.kind<>'refund' THEN m.units ELSE 0 END),0)
		FROM sales_days m JOIN apps a ON a.id=m.app_id WHERE `+strings.Join(where, " AND ")+`
		GROUP BY mo ORDER BY 2 DESC, mo DESC LIMIT 1`, args...).Scan(&m.Month, &m.Proceeds, &m.Sales)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// RevenueReach counts paying countries and selling SKUs in a period.
func (d *DB) RevenueReach(ctx context.Context, sc Scope, from, to string) (countries, skus int64, err error) {
	where, args := sc.where("a")
	err = d.r.QueryRowContext(ctx, `SELECT COUNT(DISTINCT m.country), COUNT(DISTINCT m.sku)
		FROM sales_days m JOIN apps a ON a.id=m.app_id
		WHERE m.kind<>'refund' AND m.day BETWEEN ? AND ? AND `+strings.Join(where, " AND "),
		append([]any{from, to}, args...)...).Scan(&countries, &skus)
	return
}
