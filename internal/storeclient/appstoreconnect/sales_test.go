package appstoreconnect

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Made-up report in Apple's real Sales SUMMARY 1_0 column layout (the header
// is copied from a live report; every value below is invented).
const salesHdr = "Provider\tProvider Country\tSKU\tDeveloper\tTitle\tVersion\tProduct Type Identifier\tUnits\tDeveloper Proceeds\tBegin Date\tEnd Date\tCustomer Currency\tCountry Code\tCurrency of Proceeds\tApple Identifier\tCustomer Price\tPromo Code\tParent Identifier\tSubscription\tPeriod\tCategory\tCMB\tDevice\tSupported Platforms\tProceeds Reason\tPreserved Pricing\tClient\tOrder Type\n"

func line(sku, pt, units, proceeds, cur, country, pcur, id, price, parent, sub string) string {
	return strings.Join([]string{"APPLE", "US", sku, "DEV", "Title", "1.0", pt, units, proceeds, "03/14/2026", "03/14/2026",
		cur, country, pcur, id, price, " ", parent, sub, " ", "Utilities", "", "iPhone", "iOS", " ", " ", " ", " "}, "\t") + "\n"
}

func sample() []byte {
	return []byte(salesHdr +
		line("APP_A", "1F", "48", "0.00", "EUR", "DE", " ", "111", "0.00", " ", " ") + // free download: dropped
		line("APP_A", "3F", "4", "0.00", "EUR", "DE", "EUR", "111", "0.00", " ", " ") + // update: dropped
		line("APP_B", "F1", "2", "7.00", "USD", "US", "USD", "222", "9.99", " ", " ") + // paid macOS app
		line("pro", "IA1-M", "1", "3.50", "USD", "US", "USD", "333", "4.99", "APP_A", " ") + // IAP of APP_A
		line("sub_m", "IAY", "1", "2.10", "PLN", "PL", "PLN", "444", "12.99", "APP_A", "New") +
		line("sub_m", "IAY", "3", "2.10", "PLN", "PL", "PLN", "444", "12.99", "APP_A", "Renewal") +
		line("APP_B", "F1", "-1", "7.00", "GBP", "United Kingdom", "GBP", "222", "8.99", " ", " ")) // refund
}

func TestParseSalesSummary(t *testing.T) {
	rows, err := ParseSalesSummary(sample())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("want 5 money rows (free + update dropped), got %d: %+v", len(rows), rows)
	}
	want := []struct {
		kind, app, sku, country string
		units                   int64
		proceeds                float64
	}{
		{SaleKindPaidApp, "222", "APP_B", "US", 2, 14.00},
		{SaleKindInApp, "", "pro", "US", 1, 3.50},
		{SaleKindSubStart, "", "sub_m", "PL", 1, 2.10},
		{SaleKindSubRenewal, "", "sub_m", "PL", 3, 6.30},
		{SaleKindRefund, "222", "APP_B", "GB", -1, -7.00},
	}
	for i, w := range want {
		r := rows[i]
		if r.Kind != w.kind || r.AppID != w.app || r.SKU != w.sku || r.Country != w.country || r.Units != w.units ||
			math.Abs(r.TotalProceeds()-w.proceeds) > 1e-9 || r.Date != "2026-03-14" {
			t.Errorf("row %d = %+v (total %.2f), want %+v", i, r, r.TotalProceeds(), w)
		}
	}
	ResolveParents(rows, map[string]string{"APP_A": "111", "APP_B": "222"})
	for i := 1; i <= 3; i++ {
		if rows[i].AppID != "111" {
			t.Errorf("row %d parent not resolved: %q", i, rows[i].AppID)
		}
	}
	if rows[0].CustomerCurrency != "USD" || rows[0].TotalCustomerPrice() != 19.98 {
		t.Errorf("customer price: %+v", rows[0])
	}
}

func TestParseSalesSummaryMissingColumn(t *testing.T) {
	if _, err := ParseSalesSummary([]byte("Provider\tUnits\nAPPLE\t1\n")); err == nil {
		t.Fatal("want error for a report without the money columns")
	}
	if rows, err := ParseSalesSummary(nil); err != nil || rows != nil {
		t.Fatalf("empty report: %v %v", rows, err)
	}
}

func TestSalesSummaryDownload(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(sample())
	w.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/salesReports" || q.Get("filter[vendorNumber]") != "12345678" || q.Get("filter[reportType]") != "SALES" {
			t.Errorf("unexpected request %s", r.URL)
		}
		if q.Get("filter[reportDate]") == "2026-03-15" {
			rw.WriteHeader(404)
			rw.Write([]byte(`{"errors":[{"code":"NOT_FOUND"}]}`))
			return
		}
		rw.Write(gz.Bytes())
	}))
	defer srv.Close()
	c, err := New("K", "I", testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	c.BaseURL = srv.URL
	b, err := c.SalesSummary(context.Background(), "12345678", "DAILY", "2026-03-14")
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := ParseSalesSummary(b); len(rows) != 5 {
		t.Fatalf("downloaded report parsed to %d rows", len(rows))
	}
	if _, err := c.SalesSummary(context.Background(), "12345678", "DAILY", "2026-03-15"); !errors.Is(err, ErrNoSalesReport) {
		t.Fatalf("404 should be ErrNoSalesReport, got %v", err)
	}
}
