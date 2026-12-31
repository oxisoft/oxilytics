package httpapi

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/oxisoft/oxilytics/internal/auth"
	"github.com/oxisoft/oxilytics/internal/permissions"
	"github.com/oxisoft/oxilytics/internal/settings"
	"github.com/oxisoft/oxilytics/internal/store"
)

// revenue (OL-38 S2) -----------------------------------------------------------
//
// Money is more sensitive than downloads, so every /revenue route sits behind
// requireRevenue: the user must be allowed to see revenue (admin, or a viewer
// an admin switched it on for) and, when the call comes with an API token,
// the token must have been created with the revenue capability. Existing
// tokens, the MCP and the mobile app therefore keep exactly their old view.

func (a *API) mountRevenue(r chi.Router) {
	r.Route("/revenue", func(r chi.Router) {
		r.Use(a.requireRevenue)
		r.Get("/summary", a.revenueSummary)
		r.Get("/series", a.revenueSeries)
		r.Get("/breakdown", a.revenueBreakdown)
		r.Get("/export.csv", a.revenueExport)
		r.Get("/payouts", a.revenuePayouts)
	})
}

func (a *API) requireRevenue(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !permissions.Can(auth.UserFromContext(r.Context()), permissions.ViewRevenue) {
			forbidden(w)
			return
		}
		if tok, viaToken := auth.TokenFrom(r.Context()); viaToken && !tok.CanViewRevenue {
			writeErr(w, http.StatusForbidden, "revenue_capability_required",
				"this API token was not created with the revenue capability")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) reportingCurrency(r *http.Request) string {
	c, err := a.DB.GetSetting(r.Context(), settings.KeyReportingCurrency)
	if err != nil || c == "" {
		return "EUR"
	}
	return c
}

type revenueSummaryOut struct {
	From       string                         `json:"from"`
	To         string                         `json:"to"`
	Currency   string                         `json:"currency"`
	HasSales   bool                           `json:"has_sales"`
	Totals     store.RevenueTotals            `json:"totals"`
	Prev       store.RevenueTotals            `json:"prev"`
	ByPlatform map[string]store.RevenueTotals `json:"by_platform"`
}

func (a *API) revenueSummary(w http.ResponseWriter, r *http.Request) {
	sc := scopeParams(r)
	from, to, pf, pt := rangeParams(r)
	out := revenueSummaryOut{From: from, To: to, Currency: a.reportingCurrency(r)}
	var err error
	if out.HasSales, err = a.DB.HasSales(r.Context()); err != nil {
		internalErr(w, err)
		return
	}
	if out.Totals, err = a.DB.SumRevenue(r.Context(), sc, from, to); err != nil {
		internalErr(w, err)
		return
	}
	if out.Prev, err = a.DB.SumRevenue(r.Context(), sc, pf, pt); err != nil {
		internalErr(w, err)
		return
	}
	if out.ByPlatform, err = a.DB.SumRevenueByPlatform(r.Context(), sc, from, to); err != nil {
		internalErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type revenueSeriesOut struct {
	Currency string               `json:"currency"`
	Buckets  []string             `json:"buckets"`
	Series   []revenueSeriesEntry `json:"series"`
}

type revenueSeriesEntry struct {
	Key    string    `json:"key"`
	Label  string    `json:"label"`
	Values []float64 `json:"values"`
}

func (a *API) revenueSeries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	group := q.Get("group")
	if !store.ValidRevenueGroup(group) {
		badRequest(w, "unknown group")
		return
	}
	bucket := q.Get("bucket")
	if bucket != "week" && bucket != "month" {
		bucket = "day"
	}
	from, to, _, _ := rangeParams(r)
	pts, err := a.DB.RevenueSeries(r.Context(), scopeParams(r), from, to, group, bucket)
	if err != nil {
		internalErr(w, err)
		return
	}
	buckets := bucketsBetween(from, to, bucket)
	idx := map[string]int{}
	for i, b := range buckets {
		idx[b] = i
	}
	series := map[string]*revenueSeriesEntry{}
	var order []string
	for _, p := range pts {
		s, ok := series[p.Key]
		if !ok {
			s = &revenueSeriesEntry{Key: p.Key, Label: p.Label, Values: make([]float64, len(buckets))}
			series[p.Key] = s
			order = append(order, p.Key)
		}
		if i, ok := idx[p.Bucket]; ok {
			s.Values[i] += p.Value
		}
	}
	out := revenueSeriesOut{Currency: a.reportingCurrency(r), Buckets: buckets, Series: []revenueSeriesEntry{}}
	for _, k := range order {
		out.Series = append(out.Series, *series[k])
	}
	writeJSON(w, http.StatusOK, out)
}

type revenueBreakdownOut struct {
	From     string             `json:"from"`
	To       string             `json:"to"`
	Currency string             `json:"currency"`
	Group    string             `json:"group"`
	Rows     []store.RevenueRow `json:"rows"`
}

func (a *API) revenueBreakdown(w http.ResponseWriter, r *http.Request) {
	group := r.URL.Query().Get("group")
	if group == "" {
		group = "sku"
	}
	if !store.ValidRevenueGroup(group) {
		badRequest(w, "unknown group")
		return
	}
	from, to, _, _ := rangeParams(r)
	rows, err := a.DB.RevenueBreakdown(r.Context(), scopeParams(r), from, to, group)
	if err != nil {
		internalErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revenueBreakdownOut{From: from, To: to, Currency: a.reportingCurrency(r), Group: group, Rows: rows})
}

func (a *API) revenueExport(w http.ResponseWriter, r *http.Request) {
	from, to, _, _ := rangeParams(r)
	rows, err := a.DB.SaleExportRows(r.Context(), scopeParams(r), from, to)
	if err != nil {
		internalErr(w, err)
		return
	}
	rc := a.reportingCurrency(r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="oxilytics-sales-`+from+`-`+to+`.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"day", "store", "platform", "app", "country", "sku", "kind", "units", "proceeds", "currency", "proceeds_" + rc})
	for _, x := range rows {
		rcVal := ""
		if x.ProceedsRC != nil {
			rcVal = strconv.FormatFloat(*x.ProceedsRC, 'f', 2, 64)
		}
		_ = cw.Write([]string{x.Day, x.Store, x.Platform, csvSafe(x.App), x.Country, csvSafe(x.SKU), x.Kind,
			strconv.FormatInt(x.Units, 10), strconv.FormatFloat(x.Proceeds, 'f', 2, 64), x.Currency, rcVal})
	}
	cw.Flush()
}

// csvSafe stops a store-supplied name (app title, SKU) from being read as a
// formula when the export is opened in a spreadsheet.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

type revenuePayoutsOut struct {
	Currency string            `json:"currency"`
	Rows     []store.PayoutRow `json:"rows"`
	// Checks: per store, the carried payout check of each store-wide month
	// (store.Settle): match, paid_later (ref = month it was paid in),
	// settles (ref = first earlier month it pays), open, mismatch.
	Checks map[string][]store.SettleResult `json:"checks"`
}

// revenuePayouts (OL-38 S3) lists what the stores reported as earned per
// month (Apple Financial reports, Play earnings), store-wide and per app,
// next to the daily sales proceeds of the same days so a gap stands out.
// Query: store=appstore|googleplay, from/to = YYYY-MM (both optional).
func (a *API) revenuePayouts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	st := q.Get("store")
	if st != "" && st != "appstore" && st != "googleplay" {
		badRequest(w, "unknown store")
		return
	}
	from, to := q.Get("from"), q.Get("to")
	for _, m := range []string{from, to} {
		if m != "" && !validMonth(m) {
			badRequest(w, "from/to must be YYYY-MM")
			return
		}
	}
	rc := a.reportingCurrency(r)
	rows, err := a.DB.PayoutReport(r.Context(), st, from, to, rc)
	if err != nil {
		internalErr(w, err)
		return
	}
	out := revenuePayoutsOut{Currency: rc, Rows: rows, Checks: map[string][]store.SettleResult{}}
	for _, s := range []struct{ store, source string }{{"appstore", "apple-sales"}, {"googleplay", "play-sales"}} {
		if st != "" && st != s.store {
			continue
		}
		first, err := a.DB.SalesFirstDay(r.Context(), s.source)
		if err != nil {
			internalErr(w, err)
			return
		}
		if first == "" {
			continue
		}
		_, res, err := a.DB.PayoutChecks(r.Context(), s.store, s.source, first, true)
		if err != nil {
			internalErr(w, err)
			return
		}
		out.Checks[s.store] = res
	}
	writeJSON(w, http.StatusOK, out)
}

func validMonth(m string) bool {
	if len(m) != 7 || m[4] != '-' {
		return false
	}
	for i, c := range m {
		if i != 4 && (c < '0' || c > '9') {
			return false
		}
	}
	return m[5:] >= "01" && m[5:] <= "12"
}
