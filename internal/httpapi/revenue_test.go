package httpapi

import (
	"context"
	"database/sql"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
)

// seedSales: one iOS paid app sale in USD and one Android in-app sale in PLN,
// plus a refund, with ECB rates so proceeds_rc is known (EUR).
func seedSales(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := context.Background()
	ios, _, _ := db.UpsertApp(ctx, &models.App{Store: models.StoreAppStore, StoreAppID: "111", Name: "Notes", Platform: models.PlatformIOS})
	and, _, _ := db.UpsertApp(ctx, &models.App{Store: models.StoreGooglePlay, StoreAppID: "io.x", Name: "Notes", Platform: models.PlatformAndroid})
	apple := []store.SaleDay{
		{AppID: ios.ID, Day: "2026-10-05", Country: "US", SKU: "notes", Kind: "paid_app", Currency: "USD", Units: 2, CustomerPrice: 19.98, CustomerCurrency: "USD", Proceeds: 14},
		{AppID: ios.ID, Day: "2026-10-06", Country: "US", SKU: "notes", Kind: "refund", Currency: "USD", Units: -1, CustomerPrice: -9.99, CustomerCurrency: "USD", Proceeds: -7},
	}
	play := []store.SaleDay{
		{AppID: and.ID, Day: "2026-10-05", Country: "PL", SKU: "pro", Kind: "iap", Currency: "PLN", Units: 1, CustomerPrice: 21.5, CustomerCurrency: "PLN", Proceeds: 21.5},
	}
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := db.ReplaceSalesDays(ctx, tx, "apple-sales", []string{"2026-10-05", "2026-10-06"}, apple); err != nil {
			return err
		}
		_, err := db.ReplaceSalesDays(ctx, tx, "play-sales", []string{"2026-10-05"}, play)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// 1 EUR = 1.0 USD and 4.3 PLN keeps the expected sums readable.
	if _, err := db.UpsertFXRates(ctx, []store.FXRate{{Day: "2026-10-05", Currency: "USD", Rate: 1.0}, {Day: "2026-10-05", Currency: "PLN", Rate: 4.3}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ApplyFXRates(ctx, "EUR"); err != nil {
		t.Fatal(err)
	}
}

const revRange = "from=2026-10-01&to=2026-10-31"

func TestRevenueSummaryForAdmin(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)

	code, out := c.do("GET", "/api/revenue/summary?"+revRange, nil)
	if code != 200 {
		t.Fatalf("summary: %d %v", code, out)
	}
	tot := out["totals"].(map[string]any)
	// 14 - 7 USD = 7 EUR, plus 21.5 PLN / 4.3 = 5 EUR.
	if p := tot["proceeds"].(float64); math.Abs(p-12) > 0.001 {
		t.Fatalf("proceeds: want 12, got %v", p)
	}
	if tot["sales"].(float64) != 3 || tot["refunds"].(float64) != 1 || tot["missing"].(float64) != 0 {
		t.Fatalf("units: %v", tot)
	}
	if out["currency"] != "EUR" || out["has_sales"] != true {
		t.Fatalf("currency/has_sales: %v", out)
	}
	bp := out["by_platform"].(map[string]any)
	if a := bp["android"].(map[string]any)["proceeds"].(float64); math.Abs(a-5) > 0.001 {
		t.Fatalf("android proceeds: %v", a)
	}

	code, out = c.do("GET", "/api/revenue/breakdown?group=sku&"+revRange, nil)
	if code != 200 {
		t.Fatalf("breakdown: %d %v", code, out)
	}
	rows := out["rows"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["key"] != "notes" {
		t.Fatalf("breakdown rows (biggest first): %v", rows)
	}

	code, out = c.do("GET", "/api/revenue/series?group=platform&bucket=month&"+revRange, nil)
	if code != 200 || len(out["series"].([]any)) != 2 {
		t.Fatalf("series: %d %v", code, out)
	}
	if code, _ := c.do("GET", "/api/revenue/series?group=bogus", nil); code != 400 {
		t.Fatalf("bad group: want 400, got %d", code)
	}
}

func TestRevenueCSVExport(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/revenue/export.csv?"+revRange, nil)
	req.Header.Set("X-Requested-With", "fetch")
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if resp.StatusCode != 200 || len(lines) != 4 || !strings.HasSuffix(lines[0], "proceeds_EUR") {
		t.Fatalf("csv: %d %q", resp.StatusCode, b)
	}
}

// Existing tokens (the MCP, the mobile app, scripts) must not start seeing
// money: only a token created with the revenue capability may.
func TestRevenueNeedsTokenCapability(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)

	plain := mintToken(t, c, "mcp")
	c2 := &client{t: t, srv: c.srv}
	code, out := c2.withToken("GET", "/api/revenue/summary", plain, nil)
	if code != 403 {
		t.Fatalf("token without capability: want 403, got %d %v", code, out)
	}
	if e, _ := out["error"].(map[string]any); e["code"] != "revenue_capability_required" {
		t.Fatalf("error code: %v", out)
	}
	// The ordinary reads still work for that token.
	if code, _ := c2.withToken("GET", "/api/metrics/summary", plain, nil); code != 200 {
		t.Fatalf("plain token lost its reads: %d", code)
	}

	code, out = c.do("POST", "/api/me/tokens", map[string]any{"name": "finance", "can_view_revenue": true})
	if code != 201 || out["can_view_revenue"] != true {
		t.Fatalf("create revenue token: %d %v", code, out)
	}
	if code, out := c2.withToken("GET", "/api/revenue/summary", out["token"].(string), nil); code != 200 {
		t.Fatalf("revenue token: want 200, got %d %v", code, out)
	}
}

// Viewers see no money until an admin switches it on for them, and cannot
// mint a revenue token before that.
func TestRevenueViewerNeedsAdminGrant(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)
	code, out := c.do("POST", "/api/users/", map[string]any{"email": "v@x.io", "name": "V", "role": "viewer", "password": "viewerpass1"})
	if code != 201 {
		t.Fatalf("create viewer: %d %v", code, out)
	}
	vid := int64(out["id"].(float64))

	v := &client{t: t, srv: c.srv}
	if code, _ := v.do("POST", "/api/auth/login", map[string]string{"email": "v@x.io", "password": "viewerpass1"}); code != 200 {
		t.Fatal("viewer login")
	}
	if code, _ := v.do("GET", "/api/revenue/summary", nil); code != 403 {
		t.Fatalf("viewer without grant: want 403, got %d", code)
	}
	if code, _ := v.do("POST", "/api/me/tokens", map[string]any{"name": "x", "can_view_revenue": true}); code != 422 && code != 400 {
		t.Fatalf("viewer minting revenue token: want field error, got %d", code)
	}

	code, out = c.do("PUT", "/api/users/"+itoa(vid), map[string]any{"view_revenue": true})
	if code != 200 || out["view_revenue"] != true {
		t.Fatalf("grant: %d %v", code, out)
	}
	if code, out := v.do("GET", "/api/revenue/summary", nil); code != 200 {
		t.Fatalf("viewer with grant: want 200, got %d %v", code, out)
	}
	// Switching it off again closes the door.
	c.do("PUT", "/api/users/"+itoa(vid), map[string]any{"view_revenue": false})
	if code, _ := v.do("GET", "/api/revenue/summary", nil); code != 403 {
		t.Fatalf("viewer after revoke: want 403, got %d", code)
	}
}

func TestRevenuePayouts(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)
	ctx := context.Background()
	ios, _ := db.GetAppByStoreID(ctx, models.StoreAppStore, "111")
	rows := []store.Payout{
		{Store: "appstore", Month: "2026-10", PeriodFrom: "2026-09-27", PeriodTo: "2026-10-31", Currency: "USD", Units: 1, Amount: 7},
		{Store: "appstore", Month: "2026-10", PeriodFrom: "2026-09-27", PeriodTo: "2026-10-31", AppID: ios.ID, Currency: "USD", Units: 1, Amount: 7},
	}
	if err := db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := db.ReplacePayouts(ctx, tx, "apple-finance", []string{"2026-10"}, rows)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	code, out := c.do("GET", "/api/revenue/payouts?store=appstore&from=2026-01&to=2026-12", nil)
	if code != 200 {
		t.Fatalf("payouts: %d %v", code, out)
	}
	got := out["rows"].([]any)
	if len(got) != 2 || out["currency"] != "EUR" {
		t.Fatalf("payouts rows: %v", out)
	}
	total := got[0].(map[string]any)
	app := got[1].(map[string]any)
	// Daily sales of the period: 14 - 7 USD = 7, matching the payout; 1 EUR = 1 USD.
	if total["app_id"].(float64) != 0 || total["sales_proceeds"].(float64) != 7 || total["amount_rc"].(float64) != 7 {
		t.Fatalf("total row: %v", total)
	}
	if app["app"] != "Notes" || app["sales_proceeds"].(float64) != 7 {
		t.Fatalf("app row: %v", app)
	}
	checks := out["checks"].(map[string]any)["appstore"].([]any)
	if len(checks) != 1 || checks[0].(map[string]any)["state"] != "match" || checks[0].(map[string]any)["month"] != "2026-10" {
		t.Fatalf("checks: %v", out["checks"])
	}
	for _, bad := range []string{"store=x", "from=2026-13", "to=26-01"} {
		if code, _ := c.do("GET", "/api/revenue/payouts?"+bad, nil); code != 400 {
			t.Fatalf("%s: want 400, got %d", bad, code)
		}
	}
}

func TestRevenueOverviewAndRows(t *testing.T) {
	c, db := newTestServer(t, false)
	seedAdmin(t, db)
	seedSales(t, db)
	login(t, c)

	code, out := c.do("GET", "/api/revenue/overview", nil)
	if code != 200 {
		t.Fatalf("overview: %d %v", code, out)
	}
	if out["has_sales"] != true || out["first_day"] != "2026-10-05" || out["last_day"] != "2026-10-06" {
		t.Fatalf("span: %v", out)
	}
	if p := out["lifetime"].(map[string]any)["proceeds"].(float64); math.Abs(p-12) > 0.001 {
		t.Fatalf("lifetime proceeds: want 12, got %v", p)
	}
	if len(out["months"].([]any)) != 12 {
		t.Fatalf("months: want 12, got %v", out["months"])
	}
	ls := out["last_sale"].(map[string]any)
	// The refund on 10-06 is not a sale; of the two 10-05 rows the bigger one wins.
	if ls["day"] != "2026-10-05" || ls["sku"] != "notes" || ls["platform"] != "ios" {
		t.Fatalf("last sale: %v", ls)
	}
	if bm := out["best_month"].(map[string]any); bm["month"] != "2026-10" {
		t.Fatalf("best month: %v", bm)
	}

	code, out = c.do("GET", "/api/revenue/overview?platform=android", nil)
	if code != 200 || math.Abs(out["lifetime"].(map[string]any)["proceeds"].(float64)-5) > 0.001 {
		t.Fatalf("android overview: %d %v", code, out)
	}

	code, out = c.do("GET", "/api/revenue/rows?"+revRange, nil)
	if code != 200 {
		t.Fatalf("rows: %d %v", code, out)
	}
	rows := out["rows"].([]any)
	if out["total"].(float64) != 3 || len(rows) != 3 || rows[0].(map[string]any)["day"] != "2026-10-06" {
		t.Fatalf("rows (newest first): %v", out)
	}
	if code, _ := c.do("GET", "/api/revenue/rows?"+revRange+"&limit=1", nil); code != 200 {
		t.Fatalf("rows limit: %d", code)
	}
}
