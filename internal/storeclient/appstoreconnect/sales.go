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

// Sale kinds. They are stored as-is in sales_days.kind, so never rename one.
const (
	SaleKindPaidApp    = "paid_app"    // a paid download of the app itself
	SaleKindInApp      = "iap"         // a non-subscription in-app purchase
	SaleKindSubStart   = "sub_start"   // first charge of an auto-renewable subscription
	SaleKindSubRenewal = "sub_renewal" // a renewal charge
	SaleKindRefund     = "refund"      // any negative-unit line (Apple reports refunds as negative units)
)

// SaleRow is one money-carrying line of an Apple Sales SUMMARY report.
//
// Free downloads, updates and free in-app items are dropped by the parser:
// they carry no money and the download counts already come from the
// analytics reports, so keeping them here would only invite double counting.
type SaleRow struct {
	Date      string // YYYY-MM-DD (Begin Date of the report line)
	AppID     string // Apple Identifier of the app the money belongs to (parent app for in-app items)
	ItemID    string // Apple Identifier of the line itself (app or in-app item)
	SKU       string // SKU of the line (in-app product id for in-app items)
	ParentSKU string // Parent Identifier (the app's SKU) for in-app items, else ""
	Country   string // ISO-3166 alpha-2
	Kind      string // one of the SaleKind* constants
	Units     int64  // negative for refunds

	CustomerPrice    float64 // per unit, in CustomerCurrency
	CustomerCurrency string
	Proceeds         float64 // per unit, in ProceedsCurrency (what Apple pays after commission and tax)
	ProceedsCurrency string
}

// TotalProceeds is Units x per-unit proceeds (negative for refunds).
func (r SaleRow) TotalProceeds() float64 { return float64(r.Units) * r.Proceeds }

// TotalCustomerPrice is Units x per-unit customer price.
func (r SaleRow) TotalCustomerPrice() float64 { return float64(r.Units) * r.CustomerPrice }

// Apple product type identifiers, from "Product Type Identifiers" in the App
// Store Connect help. Only the ones that can carry money matter here; updates
// (7, 7F, 7T, F7, 3F, F3) and anything unknown are free by construction or
// dropped when their price is zero.
var (
	appTypes = map[string]bool{"1": true, "1F": true, "1T": true, "F1": true, "1E": true, "1EP": true, "1EU": true}
	iapTypes = map[string]bool{"IA1": true, "IA9": true, "IA1-M": true, "IA9-M": true, "FI1": true}
	subTypes = map[string]bool{"IAY": true, "IAY-M": true, "IAC": true, "IAC-M": true}
)

// ParseSalesSummary parses a decompressed Apple Sales SUMMARY report
// (tab separated, version 1_0). The header decides the column mapping.
func ParseSalesSummary(data []byte) ([]SaleRow, error) {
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
	for _, need := range []string{"units", "developer proceeds", "apple identifier", "begin date", "product type identifier"} {
		if _, ok := idx[need]; !ok {
			return nil, fmt.Errorf("sales report: missing column %q", need)
		}
	}
	get := func(rec []string, name string) string {
		if i, ok := idx[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	money := func(s string) float64 {
		f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
		if err != nil {
			return 0
		}
		return f
	}

	var rows []SaleRow
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rows, fmt.Errorf("parse sales report: %w", err)
		}
		units, err := strconv.ParseInt(get(rec, "units"), 10, 64)
		if err != nil || units == 0 {
			continue
		}
		row := SaleRow{
			ItemID:           get(rec, "apple identifier"),
			SKU:              get(rec, "sku"),
			ParentSKU:        get(rec, "parent identifier"),
			Country:          Territory(get(rec, "country code")),
			Units:            units,
			CustomerPrice:    money(get(rec, "customer price")),
			CustomerCurrency: strings.ToUpper(get(rec, "customer currency")),
			Proceeds:         money(get(rec, "developer proceeds")),
			ProceedsCurrency: strings.ToUpper(get(rec, "currency of proceeds")),
		}
		if row.CustomerPrice == 0 && row.Proceeds == 0 {
			continue // free download, update or free item: no money
		}
		d, err := time.Parse("01/02/2006", get(rec, "begin date"))
		if err != nil {
			return rows, fmt.Errorf("sales report: bad begin date %q", get(rec, "begin date"))
		}
		row.Date = d.Format("2006-01-02")
		if row.ProceedsCurrency == "" {
			row.ProceedsCurrency = row.CustomerCurrency
		}
		pt := strings.ToUpper(get(rec, "product type identifier"))
		switch {
		case units < 0:
			row.Kind = SaleKindRefund
		case subTypes[pt]:
			// Apple marks the subscription's first period "New" in the
			// Subscription column and every later charge "Renewal".
			if strings.EqualFold(get(rec, "subscription"), "renewal") {
				row.Kind = SaleKindSubRenewal
			} else {
				row.Kind = SaleKindSubStart
			}
		case iapTypes[pt]:
			row.Kind = SaleKindInApp
		case appTypes[pt]:
			row.Kind = SaleKindPaidApp
		default:
			// An unknown type that carries money: an in-app item if it has a
			// parent, else the app itself. Never dropped, money must add up.
			if row.ParentSKU != "" {
				row.Kind = SaleKindInApp
			} else {
				row.Kind = SaleKindPaidApp
			}
		}
		if row.ParentSKU == "" {
			row.AppID = row.ItemID
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// ResolveParents fills AppID of in-app lines from their ParentSKU, using the
// map of app SKU -> Apple Identifier. Lines whose parent is unknown keep an
// empty AppID; the caller reports them instead of guessing.
func ResolveParents(rows []SaleRow, appBySKU map[string]string) {
	for i := range rows {
		if rows[i].AppID == "" && rows[i].ParentSKU != "" {
			rows[i].AppID = appBySKU[rows[i].ParentSKU]
		}
	}
}

// ErrNoSalesReport means Apple has no report for that date: either the day had
// no sales at all, or the report is not published yet.
var ErrNoSalesReport = errors.New("no sales report for that date")

// SalesSummary downloads the Sales SUMMARY report for one period.
// frequency is DAILY (date YYYY-MM-DD) or MONTHLY (date YYYY-MM).
func (c *Client) SalesSummary(ctx context.Context, vendor, frequency, date string) ([]byte, error) {
	q := url.Values{
		"filter[frequency]":     {frequency},
		"filter[reportType]":    {"SALES"},
		"filter[reportSubType]": {"SUMMARY"},
		"filter[vendorNumber]":  {vendor},
		"filter[reportDate]":    {date},
		"filter[version]":       {"1_0"},
	}
	tok, err := c.jwt()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+"/v1/salesReports?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/a-gzip")
	b, _, err := c.http.Do(ctx, req)
	if err != nil {
		if errors.Is(err, storeclient.ErrNotFound) {
			return nil, ErrNoSalesReport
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
