package googleplay

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Play earnings reports (OL-38): earnings/earnings_YYYYMM_<id>-<n>.zip in the
// reports bucket, written once Google closes a month (a month can come in
// several numbered parts). One CSV line per transaction: the charge, Google's
// fee, tax and their refunds, in the buyer's currency and in the merchant
// (payout) currency. Buyer postal code and state are never read.

// ErrNotEarningsReport is returned when the file has no earnings header.
var ErrNotEarningsReport = errors.New("googleplay: not an earnings report")

// EarningRow is one transaction line of a Play earnings report.
type EarningRow struct {
	Date             string // YYYY-MM-DD (transaction date)
	Package          string // product id = our app's StoreAppID
	SKU              string // SKU id, the package for a paid app
	Country          string
	Type             string // lower case: charge, google fee, tax, charge refund, google fee refund, tax refund
	Refund           bool   // a refund line (charge/fee/tax refund)
	Tax              bool   // a tax line: passed through, not proceeds
	Units            int64  // +1 per charge, -1 per charge refund, else 0
	BuyerCurrency    string
	BuyerAmount      float64 // signed, as reported
	MerchantCurrency string
	MerchantAmount   float64 // signed, as reported
}

// EarningsReportMonth returns YYYYMM for "earnings/earnings_202612_123-1.zip".
func EarningsReportMonth(name string) (string, bool) {
	base := name[strings.LastIndex(name, "/")+1:]
	if !strings.HasPrefix(base, "earnings_") {
		return "", false
	}
	m := strings.TrimPrefix(base, "earnings_")
	if len(m) < 6 {
		return "", false
	}
	m = m[:6]
	if _, err := strconv.Atoi(m); err != nil {
		return "", false
	}
	return m, true
}

// parseEarningsDate accepts Google's "Dec 1, 2026" and ISO "2026-12-01".
func parseEarningsDate(s string) (string, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"Jan 2, 2006", "2006-01-02", "Jan 02, 2006", "2 Jan 2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), true
		}
	}
	return "", false
}

// ParseEarningsReport parses a Play earnings report (zip or plain CSV).
func ParseEarningsReport(data []byte) ([]EarningRow, error) {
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
	need := []string{"transaction date", "transaction type", "product id", "buyer currency", "amount (buyer currency)", "merchant currency", "amount (merchant currency)"}
	for _, n := range need {
		found := false
		for _, h := range hdr {
			if h == n {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: missing column %q", ErrNotEarningsReport, n)
		}
	}
	var out []EarningRow
	for _, rec := range recs {
		day, ok := parseEarningsDate(col(hdr, rec, "transaction date"))
		if !ok {
			continue
		}
		r := EarningRow{
			Date:             day,
			Package:          col(hdr, rec, "product id"),
			SKU:              col(hdr, rec, "sku id"),
			Country:          strings.ToUpper(col(hdr, rec, "buyer country")),
			Type:             strings.ToLower(col(hdr, rec, "transaction type")),
			BuyerCurrency:    strings.ToUpper(col(hdr, rec, "buyer currency")),
			BuyerAmount:      parseMoney(col(hdr, rec, "amount (buyer currency)")),
			MerchantCurrency: strings.ToUpper(col(hdr, rec, "merchant currency")),
			MerchantAmount:   parseMoney(col(hdr, rec, "amount (merchant currency)")),
		}
		if r.Package == "" || r.BuyerCurrency == "" || r.MerchantCurrency == "" || r.Type == "" {
			continue
		}
		if r.SKU == "" {
			r.SKU = r.Package
		}
		r.Refund = strings.Contains(r.Type, "refund")
		r.Tax = strings.HasPrefix(r.Type, "tax")
		switch r.Type {
		case "charge":
			r.Units = 1
		case "charge refund":
			r.Units = -1
		}
		out = append(out, r)
	}
	return out, nil
}
