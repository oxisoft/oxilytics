package googleplay

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"
)

// Made-up rows in the layout of a real Play sales report (no real data).
const salesCSV = `Order Number,Order Charged Date,Order Charged Timestamp,Financial Status,Device Model,Product Title,Product ID,Product Type,SKU ID,Currency of Sale,Item Price,Taxes Collected,Charged Amount,City of Buyer,State of Buyer,Postal Code of Buyer,Country of Buyer
GPA.1111-2222-3333-44444,2026-12-01,1764547200,Charged,pixel8,Example Pro (Example),com.example.app,inapp,pro_unlock,EUR,4.06,0.93,4.99,Berlin,,10115,DE
GPA.1111-2222-3333-55555,2026-12-01,1764547300,Charged,pixel8,Example (Example),com.example.paid,paidapp,,USD,"1,000.00",0.00,"1,000.00",Austin,TX,78701,us
GPA.1111-2222-3333-66666,2026-12-02,1764633600,Charged,pixel8,Monthly (Example),com.example.app,subscription,monthly,PLN,8.12,1.87,9.99,Warszawa,,00-001,PL
GPA.1111-2222-3333-66666..0,2026-12-03,1764720000,Charged,pixel8,Monthly (Example),com.example.app,subscription,monthly,PLN,8.12,1.87,9.99,Warszawa,,00-001,PL
GPA.1111-2222-3333-44444,2026-12-04,1764806400,Refund,pixel8,Example Pro (Example),com.example.app,inapp,pro_unlock,EUR,-4.06,-0.93,-4.99,Berlin,,10115,DE
GPA.1111-2222-3333-77777,2026-12-04,1764806500,Partial refund,pixel8,Example Pro (Example),com.example.app,inapp,pro_unlock,EUR,2.00,0.00,2.00,Paris,,75001,FR
GPA.1111-2222-3333-88888,2026-12-05,1764892800,Cancelled,pixel8,Example Pro (Example),com.example.app,inapp,pro_unlock,EUR,4.06,0.93,4.99,Rome,,00100,IT
`

func zipped(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseSalesReport(t *testing.T) {
	rows, err := ParseSalesReport(zipped(t, "salesreport_202612.csv", salesCSV))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 {
		t.Fatalf("want 6 money rows (cancelled skipped), got %d: %+v", len(rows), rows)
	}
	want := []struct {
		kind, sku, country, cur string
		units                   int64
		price                   float64
	}{
		{SaleKindInApp, "pro_unlock", "DE", "EUR", 1, 4.06},
		{SaleKindPaidApp, "com.example.paid", "US", "USD", 1, 1000},
		{SaleKindSubStart, "monthly", "PL", "PLN", 1, 8.12},
		{SaleKindSubRenewal, "monthly", "PL", "PLN", 1, 8.12},
		{SaleKindRefund, "pro_unlock", "DE", "EUR", -1, -4.06},
		{SaleKindRefund, "pro_unlock", "FR", "EUR", 0, -2.00},
	}
	for i, w := range want {
		r := rows[i]
		if r.Kind != w.kind || r.SKU != w.sku || r.Country != w.country || r.Currency != w.cur || r.Units != w.units || r.Price != w.price {
			t.Errorf("row %d = %+v, want %+v", i, r, w)
		}
	}
	if got := rows[0].Proceeds; got != 3.451 {
		t.Errorf("proceeds estimate = %v, want 3.451 (4.06 x 0.85)", got)
	}
	if rows[4].Proceeds >= 0 || rows[4].Charged != -4.99 {
		t.Errorf("refund must be negative: %+v", rows[4])
	}
	if rows[0].Package != "com.example.app" || rows[0].Date != "2026-12-01" {
		t.Errorf("package/date: %+v", rows[0])
	}
}

func TestParseSalesReportPlainAndEmpty(t *testing.T) {
	rows, err := ParseSalesReport([]byte(salesCSV))
	if err != nil || len(rows) != 6 {
		t.Fatalf("plain csv: %d rows, %v", len(rows), err)
	}
	rows, err = ParseSalesReport(nil)
	if err != nil || rows != nil {
		t.Fatalf("empty: %v %v", rows, err)
	}
	if _, err := ParseSalesReport([]byte("Date,Package Name,Daily Device Installs\n2026-12-01,a,1\n")); !errors.Is(err, ErrNotSalesReport) {
		t.Fatalf("stats file must be rejected, got %v", err)
	}
}

func TestSalesReportMonth(t *testing.T) {
	for name, want := range map[string]string{
		"sales/salesreport_202612.zip":   "202612",
		"salesreport_202601.csv":         "202601",
		"sales/salesreport_2026.zip":     "",
		"earnings/earnings_202612_1.zip": "",
	} {
		got, ok := SalesReportMonth(name)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", name, got, ok, want)
		}
	}
}
