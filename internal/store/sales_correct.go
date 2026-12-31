package store

import (
	"context"
	"database/sql"
	"math"
	"strings"
)

// ProceedsActual is what a store's payout report says one group of sales
// really earned (Play earnings: charge + Google fee, tax left out), in the
// sale's own currency. Refund false = the purchase rows of the group, true =
// its refund rows.
type ProceedsActual struct {
	AppID    int64
	Day      string
	SKU      string
	Currency string
	Refund   bool
	Proceeds float64
}

// CorrectSalesProceeds replaces estimated proceeds of one source's
// sales_days rows with actual amounts: each group's rows are scaled so they
// sum to the actual value (evenly split when their estimate sums to zero).
// Groups with no matching rows are counted as unmatched and stored nowhere.
// proceeds_rc goes stale until the next ApplyFXRates.
func (d *DB) CorrectSalesProceeds(ctx context.Context, tx *sql.Tx, source string, actual []ProceedsActual) (matched, unmatched int64, err error) {
	for _, a := range actual {
		cond := `source=? AND app_id=? AND day=? AND sku=? AND currency=? AND `
		if a.Refund {
			cond += `kind='refund'`
		} else {
			cond += `kind<>'refund'`
		}
		args := []any{source, a.AppID, a.Day, a.SKU, strings.ToUpper(a.Currency)}
		var n int64
		var sum float64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(proceeds),0) FROM sales_days WHERE `+cond, args...).Scan(&n, &sum); err != nil {
			return matched, unmatched, err
		}
		if n == 0 {
			unmatched++
			continue
		}
		v := math.Round(a.Proceeds*1e6) / 1e6
		var q string
		var qa []any
		if math.Abs(sum) < 1e-9 {
			q = `UPDATE sales_days SET proceeds=? WHERE ` + cond
			qa = append([]any{v / float64(n)}, args...)
		} else {
			q = `UPDATE sales_days SET proceeds=proceeds*? WHERE ` + cond
			qa = append([]any{v / sum}, args...)
		}
		if _, err := tx.ExecContext(ctx, q, qa...); err != nil {
			return matched, unmatched, err
		}
		matched++
	}
	return matched, unmatched, nil
}
