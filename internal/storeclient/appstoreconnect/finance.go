package appstoreconnect

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/oxisoft/oxilytics/internal/storeclient"
)

// FinanceRow is one line of an Apple Financial report (FINANCIAL, region ZZ):
// what Apple counts as earned for one item, country and currency in one
// Apple fiscal month. Amounts are the line total (Extended Partner Share).
type FinanceRow struct {
	PeriodFrom string // YYYY-MM-DD, first day of the Apple fiscal month
	PeriodTo   string // YYYY-MM-DD, last day
	ItemID     string // Apple Identifier (app or in-app item)
	SKU        string // Vendor Identifier
	Country    string
	Units      int64   // negative for returns
	Amount     float64 // Extended Partner Share, negative for returns
	Currency   string  // Partner Share Currency
	Return     bool    // Sales or Return = R
}

// FiscalMonth is the Apple fiscal month a period belongs to (YYYY-MM). Apple
// fiscal months run from a Sunday to a Saturday 4 or 5 weeks later (April
// 2026 = 03/29..05/02), so neither end names the month reliably; the middle
// of the period always does.
func FiscalMonth(from, to string) string {
	f, err1 := time.Parse("2006-01-02", from)
	t, err2 := time.Parse("2006-01-02", to)
	if err1 != nil || err2 != nil {
		if len(to) >= 7 {
			return to[:7]
		}
		return ""
	}
	return f.Add(t.Sub(f) / 2).Format("2006-01")
}

// ParseFinancialReport parses a decompressed Apple Financial report (tab
// separated). The detail lines end at the "Total_Rows" line; the per-country
// summary after it repeats the same money and is ignored.
func ParseFinancialReport(data []byte) ([]FinanceRow, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = '\t'
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	hdr, err := r.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}
	idx := map[string]int{}
	for i, h := range hdr {
		idx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, need := range []string{"start date", "end date", "quantity", "extended partner share", "partner share currency"} {
		if _, ok := idx[need]; !ok {
			return nil, fmt.Errorf("financial report: missing column %q", need)
		}
	}
	get := func(rec []string, name string) string {
		if i, ok := idx[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	date := func(s string) (string, error) {
		d, err := time.Parse("01/02/2006", s)
		if err != nil {
			return "", fmt.Errorf("financial report: bad date %q", s)
		}
		return d.Format("2006-01-02"), nil
	}
	var rows []FinanceRow
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rows, fmt.Errorf("parse financial report: %w", err)
		}
		if len(rec) > 0 && strings.EqualFold(strings.TrimSpace(rec[0]), "Total_Rows") {
			break
		}
		if len(rec) < 2 || strings.TrimSpace(rec[0]) == "" {
			continue
		}
		units, err := strconv.ParseInt(get(rec, "quantity"), 10, 64)
		if err != nil {
			continue
		}
		amount, err := strconv.ParseFloat(strings.ReplaceAll(get(rec, "extended partner share"), ",", ""), 64)
		if err != nil {
			return rows, fmt.Errorf("financial report: bad amount %q", get(rec, "extended partner share"))
		}
		row := FinanceRow{
			ItemID:   get(rec, "apple identifier"),
			SKU:      get(rec, "vendor identifier"),
			Country:  Territory(get(rec, "country of sale")),
			Units:    units,
			Amount:   amount,
			Currency: strings.ToUpper(get(rec, "partner share currency")),
			Return:   strings.EqualFold(get(rec, "sales or return"), "R"),
		}
		if row.PeriodFrom, err = date(get(rec, "start date")); err != nil {
			return rows, err
		}
		if row.PeriodTo, err = date(get(rec, "end date")); err != nil {
			return rows, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// ErrNoFinanceReport means Apple has no Financial report for that month
// (nothing earned, or not published yet).
var ErrNoFinanceReport = errors.New("no financial report for that month")

// FinanceReport downloads the consolidated (region ZZ) Financial report that
// Apple published for reportMonth (YYYY-MM).
func (c *Client) FinanceReport(ctx context.Context, vendor, reportMonth string) ([]byte, error) {
	q := url.Values{
		"filter[regionCode]":   {"ZZ"},
		"filter[reportType]":   {"FINANCIAL"},
		"filter[vendorNumber]": {vendor},
		"filter[reportDate]":   {reportMonth},
	}
	tok, err := c.jwt()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+"/v1/financeReports?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/a-gzip")
	b, _, err := c.http.Do(ctx, req)
	if err != nil {
		if errors.Is(err, storeclient.ErrNotFound) {
			return nil, ErrNoFinanceReport
		}
		return nil, err
	}
	if len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		return io.ReadAll(io.LimitReader(gz, 64<<20))
	}
	return b, nil
}
