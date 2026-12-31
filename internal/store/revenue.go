package store

import (
	"context"
	"fmt"
	"strings"
)

// Revenue read queries for the API (OL-38 S2). Every amount here is proceeds
// in the server's reporting currency (proceeds_rc); rows without a known rate
// are left out of the money and counted in Missing, never guessed.
// sales_days is aliased m so bucketExpr works unchanged.

// RevenueTotals is one period's money and units under a scope.
type RevenueTotals struct {
	Proceeds float64 `json:"proceeds"`
	Sales    int64   `json:"sales"`   // units sold (paid apps, in-app, subscriptions)
	Refunds  int64   `json:"refunds"` // refunded units, positive
	Missing  int64   `json:"missing"` // rows without an exchange rate yet
}

const revenueSel = `COALESCE(SUM(m.proceeds_rc),0),
	COALESCE(SUM(CASE WHEN m.kind<>'refund' THEN m.units ELSE 0 END),0),
	COALESCE(-SUM(CASE WHEN m.kind='refund' THEN m.units ELSE 0 END),0),
	COALESCE(SUM(m.proceeds_rc IS NULL),0)`

func (d *DB) SumRevenue(ctx context.Context, sc Scope, from, to string) (RevenueTotals, error) {
	where, args := sc.where("a")
	var t RevenueTotals
	err := d.r.QueryRowContext(ctx, `SELECT `+revenueSel+`
		FROM sales_days m JOIN apps a ON a.id=m.app_id
		WHERE m.day BETWEEN ? AND ? AND `+strings.Join(where, " AND "),
		append([]any{from, to}, args...)...).Scan(&t.Proceeds, &t.Sales, &t.Refunds, &t.Missing)
	return t, err
}

func (d *DB) SumRevenueByPlatform(ctx context.Context, sc Scope, from, to string) (map[string]RevenueTotals, error) {
	where, args := sc.where("a")
	rows, err := d.r.QueryContext(ctx, `SELECT a.platform, `+revenueSel+`
		FROM sales_days m JOIN apps a ON a.id=m.app_id
		WHERE m.day BETWEEN ? AND ? AND `+strings.Join(where, " AND ")+`
		GROUP BY a.platform`, append([]any{from, to}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RevenueTotals{}
	for rows.Next() {
		var p string
		var t RevenueTotals
		if err := rows.Scan(&p, &t.Proceeds, &t.Sales, &t.Refunds, &t.Missing); err != nil {
			return nil, err
		}
		out[p] = t
	}
	return out, rows.Err()
}

// HasSales reports whether any sales row exists at all. The UI shows nothing
// about money until it does, so servers without sales look as before.
func (d *DB) HasSales(ctx context.Context) (bool, error) {
	var n int
	err := d.r.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sales_days)`).Scan(&n)
	return n == 1, err
}

// RevenuePoint is one bucket of a proceeds series.
type RevenuePoint struct {
	Bucket string
	Key    string
	Label  string
	Value  float64
}

func revenueGroup(group string) (keyExpr, labelExpr, join string) {
	switch group {
	case "product":
		return "COALESCE(a.product_id, 0)", "COALESCE(p.name, 'Unassigned')", " LEFT JOIN products p ON p.id=a.product_id"
	case "platform":
		return "a.platform", "a.platform", ""
	case "store":
		return "a.store", "a.store", ""
	case "app":
		return "a.id", "a.name", ""
	case "country":
		return "m.country", "m.country", ""
	case "sku":
		return "m.sku", "m.sku", ""
	case "kind":
		return "m.kind", "m.kind", ""
	}
	return "'total'", "'Total'", ""
}

// ValidRevenueGroup lists the groupings the revenue endpoints accept.
func ValidRevenueGroup(g string) bool {
	switch g {
	case "", "total", "product", "platform", "store", "app", "country", "sku", "kind":
		return true
	}
	return false
}

func (d *DB) RevenueSeries(ctx context.Context, sc Scope, from, to, group, bucket string) ([]RevenuePoint, error) {
	keyExpr, labelExpr, join := revenueGroup(group)
	where, args := sc.where("a")
	q := `SELECT ` + bucketExpr(bucket) + ` AS b, ` + keyExpr + `, ` + labelExpr + `, COALESCE(SUM(m.proceeds_rc),0)
		FROM sales_days m JOIN apps a ON a.id=m.app_id` + join + `
		WHERE m.day BETWEEN ? AND ? AND ` + strings.Join(where, " AND ") + `
		GROUP BY b, ` + keyExpr + ` ORDER BY b`
	rows, err := d.r.QueryContext(ctx, q, append([]any{from, to}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RevenuePoint
	for rows.Next() {
		var p RevenuePoint
		var key any
		if err := rows.Scan(&p.Bucket, &key, &p.Label, &p.Value); err != nil {
			return nil, err
		}
		p.Key = fmt.Sprint(key)
		out = append(out, p)
	}
	return out, rows.Err()
}

// RevenueRow is one line of a breakdown (by SKU, country, app, ...).
type RevenueRow struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	RevenueTotals
}

// RevenueBreakdown groups the period by one dimension, biggest proceeds first.
func (d *DB) RevenueBreakdown(ctx context.Context, sc Scope, from, to, group string) ([]RevenueRow, error) {
	keyExpr, labelExpr, join := revenueGroup(group)
	where, args := sc.where("a")
	q := `SELECT ` + keyExpr + `, ` + labelExpr + `, ` + revenueSel + `
		FROM sales_days m JOIN apps a ON a.id=m.app_id` + join + `
		WHERE m.day BETWEEN ? AND ? AND ` + strings.Join(where, " AND ") + `
		GROUP BY ` + keyExpr + ` ORDER BY 3 DESC, 2`
	rows, err := d.r.QueryContext(ctx, q, append([]any{from, to}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RevenueRow{}
	for rows.Next() {
		var r RevenueRow
		var key any
		if err := rows.Scan(&key, &r.Label, &r.Proceeds, &r.Sales, &r.Refunds, &r.Missing); err != nil {
			return nil, err
		}
		r.Key = fmt.Sprint(key)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaleExportRow is one sales_days row with its app, for the CSV export.
type SaleExportRow struct {
	Day        string   `json:"day"`
	Store      string   `json:"store"`
	Platform   string   `json:"platform"`
	App        string   `json:"app"`
	Product    string   `json:"product"`
	ProductID  int64    `json:"product_id"`
	Country    string   `json:"country"`
	SKU        string   `json:"sku"`
	Kind       string   `json:"kind"`
	Currency   string   `json:"currency"`
	Units      int64    `json:"units"`
	Proceeds   float64  `json:"proceeds"`
	ProceedsRC *float64 `json:"proceeds_rc"`
}

func (d *DB) SaleExportRows(ctx context.Context, sc Scope, from, to string) ([]SaleExportRow, error) {
	where, args := sc.where("a")
	rows, err := d.r.QueryContext(ctx, `SELECT m.day, a.store, a.platform, a.name, COALESCE(p.name,''), COALESCE(a.product_id,0), m.country, m.sku, m.kind, m.currency, m.units, m.proceeds, m.proceeds_rc
		FROM sales_days m JOIN apps a ON a.id=m.app_id LEFT JOIN products p ON p.id=a.product_id
		WHERE m.day BETWEEN ? AND ? AND `+strings.Join(where, " AND ")+`
		ORDER BY m.day, a.name, m.sku, m.country, m.kind`, append([]any{from, to}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SaleExportRow
	for rows.Next() {
		var r SaleExportRow
		if err := rows.Scan(&r.Day, &r.Store, &r.Platform, &r.App, &r.Product, &r.ProductID, &r.Country, &r.SKU, &r.Kind, &r.Currency, &r.Units, &r.Proceeds, &r.ProceedsRC); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
