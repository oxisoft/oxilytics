package store

import "testing"

func sm(month string, paid, sales float64) SettleMonth {
	return SettleMonth{Month: month, Paid: map[string]float64{"USD": paid}, Sales: map[string]float64{"USD": sales}}
}

func TestSettleCarriesDifferenceForward(t *testing.T) {
	// The real OxiType case: a Feb 27 sale paid in the April report.
	got := Settle([]SettleMonth{
		sm("2026-04", 14, 7), // given out of order on purpose
		sm("2026-02", 7, 14),
		sm("2026-03", 0, 0),
		sm("2026-05", 3.5, 3.5),
	})
	want := []struct{ month, state, ref string }{
		{"2026-02", CheckPaidLater, "2026-04"},
		{"2026-03", CheckMatch, ""},
		{"2026-04", CheckSettles, "2026-02"},
		{"2026-05", CheckMatch, ""},
	}
	for i, w := range want {
		r := got[i]
		if r.Month != w.month || r.State != w.state || r.Ref != w.ref {
			t.Fatalf("%d: got %+v, want %+v", i, r, w)
		}
	}
	if got[0].Diff["USD"] != 7 || got[0].Open["USD"] != 7 || got[2].Open != nil {
		t.Fatalf("diff/open: %+v / %+v", got[0], got[2])
	}
}

func TestSettleOpenAndMismatch(t *testing.T) {
	got := Settle([]SettleMonth{
		sm("2026-06", 7, 10.5), // 3.50 never paid by any later report
		sm("2026-07", 7, 7),
		sm("2026-08", 0, 2), // latest report: not paid yet
	})
	if got[0].State != CheckMismatch || got[1].State != CheckMatch || got[2].State != CheckOpen {
		t.Fatalf("states: %s %s %s", got[0].State, got[1].State, got[2].State)
	}
	if got[2].Open["USD"] != 5.5 {
		t.Fatalf("open after Aug = %v, want 5.5", got[2].Open)
	}
	// Currencies are independent; the worst state wins for the month.
	two := Settle([]SettleMonth{
		{Month: "2026-01", Paid: map[string]float64{"USD": 7, "EUR": 1}, Sales: map[string]float64{"USD": 7, "EUR": 2}},
		{Month: "2026-02", Paid: map[string]float64{"EUR": 1}, Sales: map[string]float64{}},
	})
	if two[0].State != CheckPaidLater || two[0].Ref != "2026-02" || two[1].State != CheckSettles {
		t.Fatalf("two currencies: %+v", two)
	}
	if Settle(nil) == nil || len(Settle(nil)) != 0 {
		t.Fatal("empty input")
	}
}
