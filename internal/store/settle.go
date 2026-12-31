package store

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"time"
)

// Payout check states (OL-38 S3). Stores pay on settlement, not on the sale
// day: a sale late in one fiscal month is often paid in the next report, so
// a month's own difference alone is noise. The check carries the open
// difference (sales minus paid, per currency) forward month by month.
const (
	CheckMatch     = "match"      // paid equals the daily sales of the period
	CheckPaidLater = "paid_later" // the difference was paid in a later report (Ref)
	CheckSettles   = "settles"    // this report also pays sales of earlier months (Ref = first of them)
	CheckOpen      = "open"       // latest report: difference not paid yet, expected later
	CheckMismatch  = "mismatch"   // later reports exist and still do not settle it
)

// SettleMonth is one store-wide fiscal month of a payout check.
type SettleMonth struct {
	Month string             `json:"month"`
	From  string             `json:"from"` // sales range (covers any gap after the previous period)
	To    string             `json:"to"`
	Paid  map[string]float64 `json:"-"`
	Sales map[string]float64 `json:"-"`
}

// SettleResult is the check verdict of one month.
type SettleResult struct {
	Month string             `json:"month"`
	State string             `json:"state"`
	Ref   string             `json:"ref,omitempty"`  // month the difference was paid in / settled from
	Diff  map[string]float64 `json:"diff,omitempty"` // this month's own sales minus paid
	Open  map[string]float64 `json:"open,omitempty"` // carried difference after this month
}

const settleEps = 0.005

var stateRank = map[string]int{CheckMatch: 0, CheckSettles: 1, CheckPaidLater: 2, CheckOpen: 3, CheckMismatch: 4}

// Settle checks months (any order; sorted by Month here) with a running
// per-currency balance. A month whose difference is cleared by a later
// report is paid_later (Ref = that month), the clearing month is settles.
func Settle(months []SettleMonth) []SettleResult {
	ms := append([]SettleMonth(nil), months...)
	sort.Slice(ms, func(i, j int) bool { return ms[i].Month < ms[j].Month })
	cum := map[string]float64{}
	open := make([]map[string]float64, len(ms)) // balance after month i
	diffs := make([]map[string]float64, len(ms))
	runStart := map[string]string{} // currency -> first month of its open run
	starts := make([]map[string]string, len(ms))
	for i, m := range ms {
		d := map[string]float64{}
		for _, c := range currencies(m.Paid, m.Sales) {
			if v := m.Sales[c] - m.Paid[c]; math.Abs(v) > settleEps {
				d[c] = v
			}
		}
		diffs[i] = d
		st := map[string]string{}
		for c, v := range d {
			if math.Abs(cum[c]) <= settleEps {
				runStart[c] = m.Month
			}
			st[c] = runStart[c]
			cum[c] += v
		}
		o := map[string]float64{}
		for c, v := range cum {
			if math.Abs(v) > settleEps {
				o[c] = v
			}
		}
		open[i], starts[i] = o, st
	}
	out := make([]SettleResult, len(ms))
	for i, m := range ms {
		r := SettleResult{Month: m.Month, State: CheckMatch}
		if len(diffs[i]) > 0 {
			r.Diff = diffs[i]
		}
		if len(open[i]) > 0 {
			r.Open = open[i]
		}
		set := func(state, ref string) {
			if stateRank[state] > stateRank[r.State] || (state == r.State && ref > r.Ref) {
				r.State, r.Ref = state, ref
			}
		}
		for c := range diffs[i] {
			if _, still := open[i][c]; !still {
				if starts[i][c] != m.Month {
					set(CheckSettles, starts[i][c])
				}
				continue
			}
			k := i + 1
			for ; k < len(ms); k++ {
				if _, o := open[k][c]; !o {
					break
				}
			}
			switch {
			case k < len(ms):
				set(CheckPaidLater, ms[k].Month)
			case i == len(ms)-1:
				set(CheckOpen, "")
			default:
				set(CheckMismatch, "")
			}
		}
		// A month without its own difference can still carry an earlier
		// open balance; it only matters on the month that created it.
		out[i] = r
	}
	return out
}

func currencies(a, b map[string]float64) []string {
	all := map[string]bool{}
	for c := range a {
		all[c] = true
	}
	for c := range b {
		all[c] = true
	}
	out := make([]string, 0, len(all))
	for c := range all {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// PayoutChecks runs Settle over the store-wide payout months of one store
// whose period starts on or after oldest (the first day daily sales cover).
// With touching, a period only has to end on or after oldest: for callers
// that pass the first sale day, whose period starts earlier.
// Each month's sales range starts the day after the previous period, so a
// month with no payout report at all still has its sales counted.
func (d *DB) PayoutChecks(ctx context.Context, st, salesSource, oldest string, touching bool) ([]SettleMonth, []SettleResult, error) {
	pays, err := d.ListPayouts(ctx, st, "", "")
	if err != nil {
		return nil, nil, err
	}
	byMonth := map[string]*SettleMonth{}
	for _, p := range pays {
		start := p.PeriodFrom
		if touching {
			start = p.PeriodTo
		}
		if p.AppID != 0 || start < oldest {
			continue
		}
		m := byMonth[p.Month]
		if m == nil {
			m = &SettleMonth{Month: p.Month, From: p.PeriodFrom, To: p.PeriodTo, Paid: map[string]float64{}}
			byMonth[p.Month] = m
		}
		m.Paid[p.Currency] += p.Amount
	}
	months := make([]SettleMonth, 0, len(byMonth))
	for _, m := range byMonth {
		months = append(months, *m)
	}
	sort.Slice(months, func(i, j int) bool { return months[i].Month < months[j].Month })
	for i := range months {
		if i > 0 {
			if t, err := time.Parse("2006-01-02", months[i-1].To); err == nil {
				if next := t.AddDate(0, 0, 1).Format("2006-01-02"); next < months[i].From {
					months[i].From = next
				}
			}
		}
		s, err := d.SalesProceedsByCurrency(ctx, salesSource, months[i].From, months[i].To)
		if err != nil {
			return nil, nil, err
		}
		months[i].Sales = s
	}
	return months, Settle(months), nil
}

// SalesFirstDay is the earliest sales_days day of one source ("" = none):
// payout periods before it cannot be checked against daily sales.
func (d *DB) SalesFirstDay(ctx context.Context, source string) (string, error) {
	var day sql.NullString
	err := d.r.QueryRowContext(ctx, `SELECT MIN(day) FROM sales_days WHERE source=?`, source).Scan(&day)
	return day.String, err
}
