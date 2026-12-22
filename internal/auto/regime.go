package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
)

// Market regime and directional bias (spec §5: every 4 hours). One model
// call over all markets' daily and 4-hour picture; the result is shown to
// every team in each round's snapshot as the desk's shared context.

const regimeEvery = 4 * time.Hour

type MarketRegime struct {
	Epic      string `json:"epic"`
	Regime    string `json:"regime"` // trending_up, trending_down, range, volatile, quiet
	Bias      string `json:"bias"`   // bullish, bearish, neutral
	KeyLevels string `json:"key_levels"`
	Note      string `json:"note"`
}

type Regimes struct {
	At      time.Time      `json:"at"`
	Model   string         `json:"model"`
	Markets []MarketRegime `json:"markets"`
}

func regimeSchema(markets []string) map[string]any {
	return strict(map[string]any{
		"markets": map[string]any{"type": "array", "items": strict(map[string]any{
			"epic":       enumS(markets...),
			"regime":     enumS("trending_up", "trending_down", "range", "volatile", "quiet"),
			"bias":       enumS("bullish", "bearish", "neutral"),
			"key_levels": strS,
			"note":       strS,
		})},
	})
}

const regimeSystem = `You are the desk's market strategist. For each market, from its daily and 4-hour picture, give the current regime (trending_up, trending_down, range, volatile, quiet), the directional bias for the next day (bullish, bearish, neutral), the key levels (prices from the data only) and a note of at most 160 characters. Use only the data given.`

// regimeSummary is each market's daily and 4-hour closes, ATR and swings.
func regimeSummary(ctx context.Context, b brokers.Client, markets []string) (string, []string) {
	var sb strings.Builder
	var ok []string
	for _, epic := range markets {
		d, err1 := b.Candles(ctx, epic, "DAY", 30)
		h4, err2 := b.Candles(ctx, epic, "HOUR_4", 30)
		if err1 != nil || err2 != nil || len(d) < 10 || len(h4) < 10 {
			continue
		}
		ok = append(ok, epic)
		var dc, hc []string
		for _, c := range d[len(d)-15:] {
			dc = append(dc, num(c.Close))
		}
		for _, c := range h4[len(h4)-18:] {
			hc = append(hc, num(c.Close))
		}
		hi, lo := d[len(d)-20].High, d[len(d)-20].Low
		for _, c := range d[len(d)-20:] {
			hi, lo = max(hi, c.High), min(lo, c.Low)
		}
		fmt.Fprintf(&sb, "%s: 20-day high %s low %s; daily closes %s; 4-hour closes %s\n", epic, num(hi), num(lo),
			strings.Join(dc, " "), strings.Join(hc, " "))
	}
	return sb.String(), ok
}

// UpdateRegimes refreshes the regime view when it is 4 hours old.
func (e *Engine) UpdateRegimes(ctx context.Context, uid string, b brokers.Client, pol Policy, l Lineup) (float64, error) {
	var cur Regimes
	_, _ = e.Store.Setting(ctx, uid, "autopilot_regime", &cur)
	now := e.now().UTC()
	route := l.Regime
	if len(l.Regimes) > 0 {
		route = l.Regimes[int(now.Unix()/int64(regimeEvery.Seconds()))%len(l.Regimes)] // rotate providers per 4-hour slot
	}
	if now.Sub(cur.At) < regimeEvery-time.Minute || !e.AI.Has(route.Provider) {
		return 0, nil
	}
	text, markets := regimeSummary(ctx, b, pol.Markets)
	if len(markets) == 0 {
		return 0, nil
	}
	res, err := e.AI.Call(ctx, route, ai.Request{Agent: "regime", System: regimeSystem, Prompt: text,
		Schema: regimeSchema(markets), MaxTokens: 6000, Timeout: 3 * time.Minute})
	e.record(ctx, uid, "", "regime", "", res, err)
	if err != nil {
		return res.CostUSD, err
	}
	var out Regimes
	if err := json.Unmarshal(res.JSON, &out); err != nil {
		return res.CostUSD, err
	}
	out.At, out.Model = now, route.Provider+"/"+route.Model
	return res.CostUSD, e.Store.PutSetting(ctx, uid, "autopilot_regime", out)
}

// regimeLine is the desk's view of one market for the snapshot.
func (e *Engine) regimeLine(ctx context.Context, uid, epic string) string {
	var cur Regimes
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_regime", &cur); !ok {
		return ""
	}
	for _, m := range cur.Markets {
		if m.Epic == epic {
			return fmt.Sprintf("Desk regime view (%s, as of %s UTC): %s, bias %s; key levels %s. %s\n",
				cur.Model, cur.At.Format("01-02 15:04"), m.Regime, m.Bias, m.KeyLevels, m.Note)
		}
	}
	return ""
}
