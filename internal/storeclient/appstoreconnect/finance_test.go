package appstoreconnect

import "testing"

// finHdr is Apple's real FINANCIAL report header; all values are made up.
const finHdr = "Start Date\tEnd Date\tUPC\tISRC/ISBN\tVendor Identifier\tQuantity\tPartner Share\tExtended Partner Share\tPartner Share Currency\tSales or Return\tApple Identifier\tArtist/Show/Developer/Author\tTitle\tLabel/Studio/Network/Developer/Publisher\tGrid\tProduct Type Identifier\tISAN/Other Identifier\tCountry Of Sale\tPre-order Flag\tPromo Code\tCustomer Price\tCustomer Currency\n"

func TestParseFinancialReport(t *testing.T) {
	body := finHdr +
		"08/30/2026\t09/26/2026\t\t\tNOTES\t2\t7.00\t14.00\tUSD\tS\t111\tDEV\tMy Notes\t\t\tF1\t\tUS\t\t\t9.99\tUSD\n" +
		"08/30/2026\t09/26/2026\t\t\tNOTES_PRO\t-1\t-3.50\t-3.50\tEUR\tR\t222\tDEV\tPro\t\t\tIA1\t\tDE\t\t\t4.99\tEUR\n" +
		"Total_Rows\t2\n" +
		"Country Of Sale\tPartner Share Currency\tQuantity\tExtended Partner Share\n" +
		"US\tUSD\t2\t14.00\n"
	rows, err := ParseFinancialReport([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (summary after Total_Rows must be ignored): %+v", len(rows), rows)
	}
	r := rows[0]
	if r.PeriodFrom != "2026-08-30" || r.PeriodTo != "2026-09-26" || r.ItemID != "111" || r.SKU != "NOTES" ||
		r.Units != 2 || r.Amount != 14 || r.Currency != "USD" || r.Country != "US" || r.Return {
		t.Fatalf("row 0 = %+v", r)
	}
	if !rows[1].Return || rows[1].Units != -1 || rows[1].Amount != -3.5 {
		t.Fatalf("row 1 = %+v", rows[1])
	}
	if got, _ := ParseFinancialReport(nil); got != nil {
		t.Fatalf("empty report = %+v", got)
	}
	if _, err := ParseFinancialReport([]byte("Foo\tBar\n1\t2\n")); err == nil {
		t.Fatal("missing columns must fail")
	}
}

func TestFiscalMonth(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{"2026-03-29", "2026-05-02", "2026-04"}, // 5-week Apple April
		{"2026-08-30", "2026-09-26", "2026-09"},
		{"2026-05-31", "2026-06-27", "2026-06"},
		{"2026-02-01", "2026-02-28", "2026-02"},
		{"bad", "2026-07-25", "2026-07"},
	} {
		if got := FiscalMonth(c.from, c.to); got != c.want {
			t.Errorf("FiscalMonth(%s, %s) = %s, want %s", c.from, c.to, got, c.want)
		}
	}
}
