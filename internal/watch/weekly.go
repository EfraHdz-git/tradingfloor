package watch

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/events"
)

// Weekly sends each user with a broker a summary of the last 7 days.
func (w *Watcher) Weekly(ctx context.Context) (int, error) {
	users, err := w.store.BrokerUserIDs(ctx)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, uid := range users {
		text, err := w.weeklyText(ctx, uid)
		if err != nil {
			w.log.Warn("weekly", "err", err)
			continue
		}
		if w.pub != nil {
			w.pub.Publish(ctx, uid, events.Update{Kind: "weekly_summary", Title: "TradingFloor weekly summary", Text: text})
		}
		sent++
	}
	return sent, nil
}

func (w *Watcher) weeklyText(ctx context.Context, uid string) (string, error) {
	b, err := w.brokers.For(ctx, uid)
	if err != nil {
		return "", err
	}
	to := w.now().UTC()
	from := to.Add(-7 * 24 * time.Hour)
	txs, err := b.Transactions(ctx, from, to)
	if err != nil {
		return "", err
	}
	ccy := ""
	if accts, err := b.Accounts(ctx); err == nil {
		for _, a := range accts {
			if a.Preferred || ccy == "" {
				ccy = a.Currency
			}
		}
	}
	var trades, wins, losses int
	var pnl, best, worst, funding float64
	byInst := map[string]float64{}
	for _, t := range txs {
		switch strings.ToUpper(t.Type) {
		case "TRADE":
			trades++
			pnl += t.Amount
			if t.Amount > 0 {
				wins++
			} else if t.Amount < 0 {
				losses++
			}
			if trades == 1 || t.Amount > best {
				best = t.Amount
			}
			if trades == 1 || t.Amount < worst {
				worst = t.Amount
			}
			byInst[t.Instrument] += t.Amount
		case "SWAP":
			funding += t.Amount
		}
	}
	var lines []string
	if trades == 0 {
		lines = append(lines, "No trades closed in the last 7 days.")
	} else {
		lines = append(lines, fmt.Sprintf("Closed trades: %d (%d won, %d lost, win rate %.0f%%). Realized P&L %.2f %s; funding %.2f; net %.2f.",
			trades, wins, losses, 100*float64(wins)/float64(trades), pnl, ccy, funding, pnl+funding),
			fmt.Sprintf("Best trade %.2f, worst %.2f.", best, worst))
		type kv struct {
			k string
			v float64
		}
		var inst []kv
		for k, v := range byInst {
			inst = append(inst, kv{k, v})
		}
		sort.Slice(inst, func(i, j int) bool { return inst[i].v > inst[j].v })
		var parts []string
		for _, x := range inst {
			parts = append(parts, fmt.Sprintf("%s %.2f", x.k, x.v))
		}
		lines = append(lines, "By instrument: "+strings.Join(parts, ", ")+".")
	}
	if ps, err := b.Positions(ctx); err == nil {
		if len(ps) == 0 {
			lines = append(lines, "No open positions.")
		}
		for i := range ps {
			p := &ps[i]
			lines = append(lines, fmt.Sprintf("Open: %s, %+.2f%% from entry, P&L %.2f %s.", describe(p), pct(p), p.UPL, ccy))
		}
	}
	if ws, err := w.List(ctx, uid); err == nil && len(ws) > 0 {
		var es []string
		for _, x := range ws {
			es = append(es, x.Epic)
		}
		lines = append(lines, "Watching: "+strings.Join(es, ", ")+".")
	}
	if w.intel != nil {
		if s, err := w.intel.GasStorage(ctx); err == nil {
			lines = append(lines, fmt.Sprintf("Gas storage (week ending %s): %.0f Bcf, %+.0f on the week, %+.1f%% vs 5-year average.",
				s.WeekEnding, s.Lower48.Bcf, s.Lower48.WeekChange, s.Lower48.VsFiveYrAvgPct))
		}
		if wd, err := w.intel.WeatherDemand(ctx); err == nil {
			lines = append(lines, fmt.Sprintf("Weather demand next 7 days %+.0f%% vs normal, days 8-14 %+.0f%%.",
				wd.Next7.VsNormalPct, wd.Days8_14.VsNormalPct))
		}
	}
	return strings.Join(lines, "\n"), nil
}
