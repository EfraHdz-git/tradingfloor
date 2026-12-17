package analysis

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// The fixture holds real NATURALGAS hourly candles (Jun–Dec 2025) and what the
// Python backtest code computed from them (ml/src/tradingbud_ml). The Go port
// must produce the same daily bars, indicators and EMA bounces.
type fixture struct {
	Hourly []struct {
		T          string
		O, H, L, C float64
	} `json:"hourly"`
	DailyTimes []string   `json:"daily_times"`
	EMA21      []*float64 `json:"ema21"`
	RSI        []*float64 `json:"rsi"`
	ATR        []*float64 `json:"atr"`
	Bounces    []struct {
		I         int    `json:"i"`
		EMA       string `json:"ema"`
		Direction string `json:"direction"`
	} `json:"bounces"`
}

func loadFixture(t *testing.T) (*fixture, *Series) {
	t.Helper()
	data, err := os.ReadFile("testdata/ng_parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	cs := make([]capital.Candle, len(f.Hourly))
	for i, h := range f.Hourly {
		ts, _ := time.Parse("2006-01-02T15:04:05", h.T)
		cs[i] = capital.Candle{Time: ts, Open: h.O, High: h.H, Low: h.L, Close: h.C}
	}
	return &f, Compute(DailyFromHourly(cs))
}

func TestParityWithPythonBacktest(t *testing.T) {
	f, s := loadFixture(t)
	if len(s.Bars) != len(f.DailyTimes) {
		t.Fatalf("daily bars: go %d, python %d", len(s.Bars), len(f.DailyTimes))
	}
	for i, b := range s.Bars {
		if b.Time.Format("2006-01-02") != f.DailyTimes[i] {
			t.Fatalf("bar %d: go %s, python %s", i, b.Time.Format("2006-01-02"), f.DailyTimes[i])
		}
	}
	check := func(name string, got []float64, want []*float64) {
		for i := range want {
			switch {
			case want[i] == nil && !math.IsNaN(got[i]):
				t.Fatalf("%s[%d]: go %v, python NaN", name, i, got[i])
			case want[i] != nil && math.Abs(got[i]-*want[i]) > 1e-8:
				t.Fatalf("%s[%d]: go %v, python %v", name, i, got[i], *want[i])
			}
		}
	}
	check("EMA21", s.EMA21, f.EMA21)
	check("RSI", s.RSI, f.RSI)
	check("ATR", s.ATR, f.ATR)

	type key struct {
		i        int
		ema, dir string
	}
	want := map[key]bool{}
	for _, b := range f.Bounces {
		want[key{b.I, b.EMA, b.Direction}] = true
	}
	got := map[key]bool{}
	for i := range s.Bars {
		for _, b := range s.Bounces(i) {
			got[key{i, b.EMA, b.Direction}] = true
		}
	}
	if len(got) != len(want) {
		t.Fatalf("bounces: go %d, python %d", len(got), len(want))
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("python bounce %+v missing in go", k)
		}
	}
}

func TestSwings(t *testing.T) {
	_, s := loadFixture(t)
	sw := Swings(s.Bars)
	if len(sw) == 0 {
		t.Fatal("no swings found in 7 months of data")
	}
	for _, p := range sw {
		if p.Kind != "high" && p.Kind != "low" {
			t.Fatalf("bad swing %+v", p)
		}
	}
}
