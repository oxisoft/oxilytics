package googleplay

import (
	"errors"
	"testing"
)

// Made-up rows in the documented layout of a Play earnings report (no real data).
const earningsCSV = `Description,Transaction Date,Transaction Time,Tax Type,Transaction Type,Refund Type,Product Title,Product id,Product Type,Sku Id,Hardware,Buyer Country,Buyer State,Buyer Postal Code,Buyer Currency,Amount (Buyer Currency),Currency Conversion Rate,Merchant Currency,Amount (Merchant Currency),Base Plan ID,Offer ID,Group Id,First USD 1M Eligible,Promotion ID,Coupon Value,Discount Rate,Featured Products ID
GPA.1,"Dec 1, 2026",10:00:00 AM PST,,Charge,,Example Pro,com.example.app,inapp,pro_unlock,pixel8,DE,,10115,EUR,4.06,4.25,PLN,17.26,,,,Yes,,,,
GPA.1,"Dec 1, 2026",10:00:00 AM PST,,Google fee,,Example Pro,com.example.app,inapp,pro_unlock,pixel8,DE,,10115,EUR,-0.61,4.25,PLN,-2.59,,,,Yes,,,,
GPA.2,"Dec 2, 2026",10:00:00 AM PST,US state sales tax,Tax,,Example,com.example.paid,paidapp,,pixel8,US,TX,78701,USD,0.08,3.70,PLN,0.30,,,,Yes,,,,
GPA.2,"Dec 2, 2026",10:00:00 AM PST,,Charge,,Example,com.example.paid,paidapp,,pixel8,US,TX,78701,USD,"1,000.00",3.70,PLN,"3,700.00",,,,Yes,,,,
GPA.1,"Dec 4, 2026",10:00:00 AM PST,,Charge refund,Full,Example Pro,com.example.app,inapp,pro_unlock,pixel8,DE,,10115,EUR,-4.06,4.25,PLN,-17.26,,,,Yes,,,,
GPA.1,"Dec 4, 2026",10:00:00 AM PST,,Google fee refund,Full,Example Pro,com.example.app,inapp,pro_unlock,pixel8,DE,,10115,EUR,0.61,4.25,PLN,2.59,,,,Yes,,,,
broken,"not a date",,,Charge,,X,com.example.app,inapp,x,,DE,,,EUR,1.00,1,PLN,4.00,,,,,,,,
`

func TestParseEarningsReport(t *testing.T) {
	rows, err := ParseEarningsReport(zipped(t, "earnings_202612_123-1.csv", earningsCSV))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("rows %d: %+v", len(rows), rows)
	}
	c := rows[0]
	if c.Date != "2026-12-01" || c.Type != "charge" || c.Units != 1 || c.SKU != "pro_unlock" || c.BuyerCurrency != "EUR" ||
		c.BuyerAmount != 4.06 || c.MerchantCurrency != "PLN" || c.MerchantAmount != 17.26 || c.Refund || c.Tax {
		t.Fatalf("charge %+v", c)
	}
	if f := rows[1]; f.Type != "google fee" || f.Units != 0 || f.BuyerAmount != -0.61 {
		t.Fatalf("fee %+v", f)
	}
	if tx := rows[2]; !tx.Tax || tx.Units != 0 {
		t.Fatalf("tax %+v", tx)
	}
	if p := rows[3]; p.SKU != "com.example.paid" || p.BuyerAmount != 1000 || p.MerchantAmount != 3700 {
		t.Fatalf("paid app %+v", p)
	}
	if r := rows[4]; !r.Refund || r.Units != -1 || r.BuyerAmount != -4.06 {
		t.Fatalf("refund %+v", r)
	}
	if r := rows[5]; !r.Refund || r.Units != 0 || r.Tax {
		t.Fatalf("fee refund %+v", r)
	}
	if _, err := ParseEarningsReport([]byte(salesCSV)); !errors.Is(err, ErrNotEarningsReport) {
		t.Fatalf("sales file accepted as earnings: %v", err)
	}
}

func TestEarningsReportMonth(t *testing.T) {
	for name, want := range map[string]string{
		"earnings/earnings_202612_1234567890-1.zip": "202612",
		"earnings/earnings_202601.zip":              "202601",
		"earnings/earnings_2026.zip":                "",
		"sales/salesreport_202612.zip":              "",
		"earnings/earnings_20261x_1.zip":            "",
	} {
		got, ok := EarningsReportMonth(name)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", name, got, ok)
		}
	}
}
