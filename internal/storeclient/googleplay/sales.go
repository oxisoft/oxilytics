package googleplay

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Play sales reports (OL-38): sales/salesreport_YYYYMM.zip in the reports
// bucket, one CSV line per order event, rewritten daily while the month is
// open. Only aggregates leave this package: order numbers, buyer city, state
// and postal code are read for classification at most and dropped.

// Sale kinds, the same values as sales_days.kind.
const (
	SaleKindPaidApp    = "paid_app"
	SaleKindInApp      = "iap"
	SaleKindSubStart   = "sub_start"
	SaleKindSubRenewal = "sub_renewal"
	SaleKindRefund     = "refund"
)

// PlayFeeRate is Google's service fee used to estimate proceeds from the
// sales report, which carries buyer prices only. 15% applies to the first
// USD 1M a year and to every subscription; the monthly earnings report
// (payouts) replaces the estimate with what Google actually paid.
const PlayFeeRate = 0.15

// SaleRow is one order event of a Play sales report, aggregated later.
type SaleRow struct {
	Date     string // YYYY-MM-DD (order charged date)
	Package  string // package name = our app's StoreAppID
	SKU      string // SKU id for in-app products, the package for a paid app
	Kind     string
	Country  string
	Currency string  // currency of sale
	Units    int64   // 1 per charge, -1 per refund
	Price    float64 // item price without tax, signed (refunds negative)
	Charged  float64 // what the buyer paid incl. tax, signed
	Proceeds float64 // estimate: Price x (1 - PlayFeeRate), signed
}

// ErrNotSalesReport is returned when the file has no sales report header.
var ErrNotSalesReport = errors.New("googleplay: not a sales report")

// SalesReportMonth returns YYYYMM for "sales/salesreport_202612.zip".
func SalesReportMonth(name string) (string, bool) {
	base := name[strings.LastIndex(name, "/")+1:]
	if !strings.HasPrefix(base, "salesreport_") {
		return "", false
	}
	m := strings.TrimPrefix(base, "salesreport_")
	m = strings.TrimSuffix(strings.TrimSuffix(m, ".zip"), ".csv")
	if len(m) != 6 {
		return "", false
	}
	if _, err := strconv.Atoi(m); err != nil {
		return "", false
	}
	return m, true
}

// Unzip returns the first CSV inside a zip archive; non-zip data passes through.
func Unzip(data []byte) ([]byte, error) {
	if len(data) < 4 || !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return data, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: %w", err)
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".csv") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("zip %s: %w", f.Name, err)
		}
		defer rc.Close()
		// Monthly reports stay small; cap reads anyway.
		return io.ReadAll(io.LimitReader(rc, 256<<20))
	}
	return nil, errors.New("zip: no csv inside")
}

func parseMoney(s string) float64 {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// ParseSalesReport parses a Play sales report (zip or plain CSV). Lines that
// are not money events (e.g. "Cancelled" authorisations) are skipped.
func ParseSalesReport(data []byte) ([]SaleRow, error) {
	csvData, err := Unzip(data)
	if err != nil {
		return nil, err
	}
	hdr, recs, err := readCSV(csvData)
	if err != nil {
		return nil, err
	}
	if hdr == nil {
		return nil, nil
	}
	need := []string{"order charged date", "financial status", "product id", "product type", "currency of sale", "item price"}
	for _, n := range need {
		found := false
		for _, h := range hdr {
			if h == n {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: missing column %q", ErrNotSalesReport, n)
		}
	}
	var out []SaleRow
	for _, rec := range recs {
		status := strings.ToLower(col(hdr, rec, "financial status"))
		r := SaleRow{
			Date:     col(hdr, rec, "order charged date"),
			Package:  col(hdr, rec, "product id"),
			SKU:      col(hdr, rec, "sku id"),
			Country:  strings.ToUpper(col(hdr, rec, "country of buyer")),
			Currency: strings.ToUpper(col(hdr, rec, "currency of sale")),
			Price:    math.Abs(parseMoney(col(hdr, rec, "item price"))),
			Charged:  math.Abs(parseMoney(col(hdr, rec, "charged amount"))),
		}
		if len(r.Date) != 10 || r.Package == "" || r.Currency == "" {
			continue
		}
		if r.SKU == "" {
			r.SKU = r.Package
		}
		ptype := strings.ToLower(col(hdr, rec, "product type"))
		switch {
		case status == "charged":
			r.Units = 1
			switch ptype {
			case "subscription":
				// Renewal orders carry a "..N" suffix on the first order number.
				if strings.Contains(col(hdr, rec, "order number"), "..") {
					r.Kind = SaleKindSubRenewal
				} else {
					r.Kind = SaleKindSubStart
				}
			case "inapp":
				r.Kind = SaleKindInApp
			default:
				r.Kind = SaleKindPaidApp
			}
		case strings.Contains(status, "refund") || status == "chargeback":
			r.Kind, r.Units = SaleKindRefund, -1
			if strings.Contains(status, "partial") {
				r.Units = 0 // money back, the purchase itself stands
			}
			r.Price, r.Charged = -r.Price, -r.Charged
		default:
			continue
		}
		r.Proceeds = math.Round(r.Price*(1-PlayFeeRate)*1e6) / 1e6
		out = append(out, r)
	}
	return out, nil
}
