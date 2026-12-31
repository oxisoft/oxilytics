package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Same shape as the real eurofxref-hist-90d.xml, made-up numbers.
const sample = `<?xml version="1.0" encoding="UTF-8"?>
<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
	<gesmes:subject>Reference rates</gesmes:subject>
	<gesmes:Sender><gesmes:name>European Central Bank</gesmes:name></gesmes:Sender>
	<Cube>
		<Cube time="2026-10-02">
			<Cube currency="USD" rate="1.1200"/>
			<Cube currency="PLN" rate="4.2000"/>
			<Cube currency="JPY" rate="bad"/>
		</Cube>
		<Cube time="2026-10-01">
			<Cube currency="usd" rate="1.1000"/>
		</Cube>
	</Cube>
</gesmes:Envelope>`

func TestParse(t *testing.T) {
	rates, err := Parse(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(rates) != 3 {
		t.Fatalf("want 3 rates (bad one skipped), got %+v", rates)
	}
	if rates[0] != (Rate{"2026-10-02", "USD", 1.12}) || rates[2] != (Rate{"2026-10-01", "USD", 1.1}) {
		t.Errorf("rates = %+v", rates)
	}
	if _, err := Parse(strings.NewReader(`<Envelope><Cube></Cube></Envelope>`)); err == nil {
		t.Error("empty feed must be an error")
	}
	if _, err := Parse(strings.NewReader(`<Envelope><Cube><Cube time="x"><Cube currency="USD" rate="1"/></Cube></Cube></Envelope>`)); err == nil {
		t.Error("bad day must be an error")
	}
}

func TestFetchPicksFeedAndFilters(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	hc := srv.Client()
	hc.Transport = rewrite{srv.URL, hc.Transport}
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

	rates, err := Fetch(context.Background(), hc, "2026-10-02", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "eurofxref-hist-90d.xml") || len(rates) != 2 {
		t.Errorf("recent since: path %s, %d rates", got, len(rates))
	}
	if _, err := Fetch(context.Background(), hc, "2025-01-01", now); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "eurofxref-hist.xml") {
		t.Errorf("old since must use the full history, got %s", got)
	}
}

// rewrite sends every request to the test server, keeping the path.
type rewrite struct {
	base string
	next http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	nu, _ := http.NewRequest(req.Method, r.base+u.Path, nil)
	nu = nu.WithContext(req.Context())
	return r.next.RoundTrip(nu)
}
