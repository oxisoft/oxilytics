// Package fx fetches the European Central Bank's daily euro reference rates
// (OL-38). They are public, free and need no key: the only outbound request
// besides the stores, and it can be switched off with sales.fx_fetch=false.
package fx

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Feed URLs. The 90-day file is enough for the daily sync; the full history
// (back to 1999, about 7 MB) is fetched only when sales predate it.
const (
	URL90d  = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-hist-90d.xml"
	URLHist = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-hist.xml"
)

// Rate is one reference rate: 1 EUR = Rate units of Currency on Day.
type Rate struct {
	Day      string
	Currency string
	Rate     float64
}

type envelope struct {
	Days []struct {
		Time  string `xml:"time,attr"`
		Rates []struct {
			Currency string `xml:"currency,attr"`
			Rate     string `xml:"rate,attr"`
		} `xml:"Cube"`
	} `xml:"Cube>Cube"`
}

// Parse reads an ECB eurofxref XML file (daily, 90-day or full history).
func Parse(r io.Reader) ([]Rate, error) {
	var env envelope
	if err := xml.NewDecoder(r).Decode(&env); err != nil {
		return nil, fmt.Errorf("ecb rates: %w", err)
	}
	var out []Rate
	for _, d := range env.Days {
		if _, err := time.Parse("2006-01-02", d.Time); err != nil {
			return nil, fmt.Errorf("ecb rates: bad day %q", d.Time)
		}
		for _, c := range d.Rates {
			v, err := strconv.ParseFloat(strings.TrimSpace(c.Rate), 64)
			if err != nil || v <= 0 {
				continue
			}
			out = append(out, Rate{Day: d.Time, Currency: strings.ToUpper(c.Currency), Rate: v})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("ecb rates: no rates in feed")
	}
	return out, nil
}

// Fetch downloads and parses one feed. since is the earliest day that needs
// a rate: older than about 85 days picks the full history file.
func Fetch(ctx context.Context, hc *http.Client, since string, now time.Time) ([]Rate, error) {
	u := URL90d
	if s, err := time.Parse("2006-01-02", since); err == nil && now.Sub(s) > 85*24*time.Hour {
		u = URLHist
	}
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OxiLytics (+https://oxilytics.com)")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ecb rates: %s from %s", resp.Status, u)
	}
	rates, err := Parse(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if since != "" {
		kept := rates[:0]
		for _, r := range rates {
			if r.Day >= since {
				kept = append(kept, r)
			}
		}
		rates = kept
	}
	return rates, nil
}
