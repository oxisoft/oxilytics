package httpapi

// Contract tests for the OxiLytics mobile/desktop app (github.com/oxisoft/oxilytics-app,
// lib/api/models.dart). The app calls these endpoints with a read-only Bearer token and
// parses exactly the fields asserted here. Renaming or retyping one of them breaks every
// installed app, so a failure here means: keep the old field, add the new one beside it.

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/oxisoft/oxilytics/internal/models"
	"github.com/oxisoft/oxilytics/internal/store"
)

func (c *client) tokenGet(path, token string) (int, any) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

type shape map[string]string // field -> "string" | "number" | "bool" | "object" | "array" | "time" | "string?" ...

func kindOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	}
	return "?"
}

func checkShape(t *testing.T, where string, v any, want shape) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: want object, got %s (%v)", where, kindOf(v), v)
	}
	for field, kind := range want {
		optional := kind[len(kind)-1] == '?'
		if optional {
			kind = kind[:len(kind)-1]
		}
		got, present := m[field]
		if !present {
			t.Errorf("%s.%s: missing", where, field)
			continue
		}
		k := kindOf(got)
		if k == "null" && optional {
			continue
		}
		if kind == "time" {
			s, isStr := got.(string)
			if !isStr {
				t.Errorf("%s.%s: want RFC 3339 time, got %s", where, field, k)
			} else if _, err := time.Parse(time.RFC3339, s); err != nil {
				t.Errorf("%s.%s: not RFC 3339: %q", where, field, s)
			}
			continue
		}
		if k != kind {
			t.Errorf("%s.%s: want %s, got %s (%v)", where, field, kind, k, got)
		}
	}
	return m
}

func rowsIn(t *testing.T, where string, v any) []any {
	t.Helper()
	if l, ok := v.([]any); ok {
		return l
	}
	if m, ok := v.(map[string]any); ok {
		if l, ok := m["rows"].([]any); ok {
			return l
		}
	}
	t.Fatalf("%s: want a list or {rows: [...]}, got %v", where, v)
	return nil
}

var totalsShape = shape{"downloads": "number", "redownloads": "number", "updates": "number", "uninstalls": "number", "crashes": "number", "anrs": "number"}

func TestAppContract(t *testing.T) {
	admin, _, db, engine := newDataServer(t)
	ctx := context.Background()
	ios, _, _ := db.UpsertApp(ctx, &models.App{Store: models.StoreAppStore, StoreAppID: "111", Name: "Notes", Platform: models.PlatformIOS})
	d := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	body, title := "works great", "Nice"
	_ = db.Tx(ctx, func(tx *sql.Tx) error {
		_, _ = db.UpsertMetricDays(ctx, tx, []models.MetricDay{
			{AppID: ios.ID, Day: d, Country: "*", Downloads: 7, Crashes: 1},
			{AppID: ios.ID, Day: d, Country: "PL", Downloads: 7},
		}, store.MetricCols{Downloads: true, Crashes: true})
		_, err := db.UpsertReviews(ctx, tx, []models.Review{{AppID: ios.ID, StoreReviewID: "r1", Rating: 5, Title: &title, Body: &body, CreatedAt: time.Now().UTC().AddDate(0, 0, -1)}})
		return err
	})
	code, out := admin.do("POST", "/api/products", map[string]any{"name": "Notes"})
	if code != 201 {
		t.Fatalf("create product: %d %v", code, out)
	}
	pid := int64(out["id"].(float64))
	if code, _ := admin.do("POST", "/api/products/"+itoa(pid)+"/apps", map[string]any{"app_id": ios.ID}); code != 204 {
		t.Fatalf("link: %d", code)
	}
	if code, _ := admin.do("POST", "/api/sync/runs", map[string]string{"store": "appstore", "mode": "delta"}); code != 201 {
		t.Fatalf("start sync: %d", code)
	}
	engine.Wait(models.StoreAppStore)

	// The app pairs with a plain read-only token (the "Pair a device" flow).
	tok := mintToken(t, admin, "Alex's iPhone")

	_, v := admin.tokenGet("/api/version", tok)
	checkShape(t, "version", v, shape{"version": "string"})

	_, v = admin.tokenGet("/api/me", tok)
	checkShape(t, "me", v, shape{"name": "string", "email": "string"})

	q := "?from=" + time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02") + "&to=" + time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	code, v = admin.tokenGet("/api/metrics/summary"+q, tok)
	if code != 200 {
		t.Fatalf("summary: %d", code)
	}
	sm := checkShape(t, "summary", v, shape{"from": "string", "to": "string", "totals": "object", "prev": "object", "by_platform": "object", "reviews": "object"})
	checkShape(t, "summary.totals", sm["totals"], totalsShape)
	checkShape(t, "summary.prev", sm["prev"], totalsShape)
	checkShape(t, "summary.by_platform.ios", sm["by_platform"].(map[string]any)["ios"], totalsShape)
	rv := checkShape(t, "summary.reviews", sm["reviews"], shape{"count": "number", "avg": "number?", "histogram": "object", "by_platform": "object"})
	checkShape(t, "summary.reviews.by_platform.ios", rv["by_platform"].(map[string]any)["ios"], shape{"count": "number", "avg": "number?"})
	if sm["totals"].(map[string]any)["downloads"].(float64) != 7 {
		t.Errorf("summary downloads: %v", sm["totals"])
	}

	code, v = admin.tokenGet("/api/metrics/series"+q+"&metric=downloads&group=platform&bucket=day", tok)
	if code != 200 {
		t.Fatalf("series: %d", code)
	}
	se := checkShape(t, "series", v, shape{"buckets": "array", "series": "array"})
	if len(se["series"].([]any)) == 0 {
		t.Fatal("series: no lines")
	}
	line := checkShape(t, "series.series[0]", se["series"].([]any)[0], shape{"key": "string", "label": "string", "values": "array"})
	if len(line["values"].([]any)) != len(se["buckets"].([]any)) {
		t.Errorf("series: %d values for %d buckets", len(line["values"].([]any)), len(se["buckets"].([]any)))
	}

	code, v = admin.tokenGet("/api/metrics/countries"+q+"&limit=6", tok)
	if code != 200 {
		t.Fatalf("countries: %d", code)
	}
	co := checkShape(t, "countries", v, shape{"rows": "array", "total": "number"})
	if len(co["rows"].([]any)) == 0 {
		t.Fatal("countries: no rows")
	}
	checkShape(t, "countries.rows[0]", co["rows"].([]any)[0], shape{"country": "string", "value": "number"})

	code, v = admin.tokenGet("/api/products"+q, tok)
	if code != 200 {
		t.Fatalf("products: %d", code)
	}
	prods := rowsIn(t, "products", v)
	if len(prods) != 1 {
		t.Fatalf("products: want 1, got %d", len(prods))
	}
	pr := checkShape(t, "products[0]", prods[0], shape{"product": "object", "apps": "array", "totals": "object", "prev": "object", "by_platform": "object", "last_review_at": "time?"})
	checkShape(t, "products[0].product", pr["product"], shape{"id": "number", "name": "string", "slug": "string", "icon_url": "string?"})
	checkShape(t, "products[0].totals", pr["totals"], totalsShape)
	checkShape(t, "products[0].apps[0]", pr["apps"].([]any)[0], shape{"id": "number", "store": "string", "name": "string", "platform": "string", "icon_url": "string?", "rating_avg": "number?", "rating_count": "number?"})

	code, v = admin.tokenGet("/api/reviews"+q+"&per_page=50", tok)
	if code != 200 {
		t.Fatalf("reviews: %d", code)
	}
	revs := rowsIn(t, "reviews", v)
	if len(revs) != 1 {
		t.Fatalf("reviews: want 1, got %d", len(revs))
	}
	checkShape(t, "reviews[0]", revs[0], shape{"id": "number", "rating": "number", "title": "string?", "body": "string?", "author": "string?", "country": "string?", "app_version": "string?", "created_at": "time", "app_name": "string", "platform": "string", "store": "string", "developer_reply": "string?"})

	code, v = admin.tokenGet("/api/sync/status", tok)
	if code != 200 {
		t.Fatalf("sync status: %d", code)
	}
	ss := checkShape(t, "sync/status", v, shape{"next_scheduled": "time?", "stores": "object"})
	as := checkShape(t, "sync/status.stores.appstore", ss["stores"].(map[string]any)["appstore"], shape{"configured": "bool", "last": "object?", "running": "object?"})
	runShape := shape{"id": "number", "store": "string", "status": "string", "started_at": "time?", "finished_at": "time?", "apps_done": "number", "apps_total": "number", "rows_metrics": "number", "rows_reviews": "number", "error": "string?"}
	checkShape(t, "sync/status.stores.appstore.last", as["last"], runShape)

	code, v = admin.tokenGet("/api/sync/runs?page=1", tok)
	if code != 200 {
		t.Fatalf("sync runs: %d", code)
	}
	runs := rowsIn(t, "sync/runs", v)
	if len(runs) == 0 {
		t.Fatal("sync/runs: empty")
	}
	checkShape(t, "sync/runs[0]", runs[0], runShape)
}
