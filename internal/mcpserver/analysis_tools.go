package mcpserver

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// now is replaceable in tests.
var now = time.Now

type indicatorsIn struct {
	Epic       string `json:"epic" jsonschema:"market epic or common name, e.g. NATURALGAS"`
	Resolution string `json:"resolution,omitempty" jsonschema:"MINUTE_15, MINUTE_30, HOUR, HOUR_4 or DAY (default HOUR)"`
}

type swingOut struct {
	Time  time.Time `json:"time"`
	Price float64   `json:"price"`
}

type indicatorsOut struct {
	Epic        string     `json:"epic"`
	Resolution  string     `json:"resolution"`
	LastBarTime time.Time  `json:"last_bar_time"`
	Close       float64    `json:"close"`
	EMA9        float64    `json:"ema9"`
	EMA21       float64    `json:"ema21"`
	EMA50       float64    `json:"ema50"`
	RSI14       float64    `json:"rsi14"`
	ATR14       float64    `json:"atr14"`
	ATRPct      float64    `json:"atr_pct_of_price"`
	Trend       string     `json:"trend"`
	SwingHighs  []swingOut `json:"recent_swing_highs"`
	SwingLows   []swingOut `json:"recent_swing_lows"`
}

type setupsIn struct {
	Epic string `json:"epic,omitempty" jsonschema:"market epic or common name (default NATURALGAS)"`
}

type bounceOut struct {
	Date      string  `json:"date"`
	EMA       string  `json:"ema"`
	Direction string  `json:"direction"`
	Close     float64 `json:"close"`
	ATR       float64 `json:"atr"`
}

type planOut struct {
	Direction string  `json:"direction"`
	Entry     float64 `json:"approx_entry"`
	Stop      float64 `json:"stop_1atr"`
	Target    float64 `json:"target_3atr"`
	RiskPts   float64 `json:"risk_points_per_unit"`
}

type setupsOut struct {
	Epic             string      `json:"epic"`
	LastClosedDay    string      `json:"last_closed_day"`
	BouncesLastDay   []bounceOut `json:"bounces_on_last_closed_day"`
	BouncesLast30d   []bounceOut `json:"bounces_last_30_days"`
	StrategySignal   bool        `json:"tested_strategy_signal"`
	Plan             *planOut    `json:"plan,omitempty"`
	StrategyEvidence string      `json:"tested_strategy_evidence"`
	Notes            string      `json:"notes"`
}

type perfIn struct {
	Days int `json:"days,omitempty" jsonschema:"how many days back, today included (default 7, max 365)"`
}

type instrumentPerf struct {
	Instrument string  `json:"instrument"`
	Trades     int     `json:"closed_trades"`
	PnL        float64 `json:"realized_pnl"`
}

type perfOut struct {
	From         string           `json:"from_utc"`
	To           string           `json:"to_utc"`
	Currency     string           `json:"currency"`
	ClosedTrades int              `json:"closed_trades"`
	Wins         int              `json:"wins"`
	Losses       int              `json:"losses"`
	WinRatePct   float64          `json:"win_rate_pct"`
	RealizedPnL  float64          `json:"realized_pnl"`
	GrossWins    float64          `json:"gross_wins"`
	GrossLosses  float64          `json:"gross_losses"`
	BestTrade    float64          `json:"best_trade"`
	WorstTrade   float64          `json:"worst_trade"`
	FundingFees  float64          `json:"overnight_funding"`
	OtherCharges float64          `json:"other_charges"`
	NetResult    float64          `json:"net_result"`
	ByInstrument []instrumentPerf `json:"by_instrument"`
	Note         string           `json:"note"`
}

type historyIn struct {
	Days  int    `json:"days,omitempty" jsonschema:"how many days back (default 30, max 365)"`
	Type  string `json:"type,omitempty" jsonschema:"only this transaction type, e.g. TRADE, SWAP, DEPOSIT (default all)"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum rows, newest first (default 200)"`
}

type historyOut struct {
	Count        int                   `json:"count"`
	Transactions []capital.Transaction `json:"transactions"`
}

const ngEvidence = "NATURALGAS daily EMA21 bounce, stop 1 ATR, target 3 ATR, fixed exit, one position at a time: " +
	"the only strategy that held up in TradingFloor's research (2018–2026 backtest with Capital.com costs): about 11 " +
	"trades a year, average +0.35R per trade, 38% winners (wins are about 3R), profitable in 8 of 9 years. " +
	"Statistically thin (88–98 trades); past results don't guarantee future ones. Daily bars are UTC days built from hourly candles."

func round(x float64, n int) float64 {
	if math.IsNaN(x) {
		return x
	}
	p := math.Pow(10, float64(n))
	return math.Round(x*p) / p
}

func (s *Server) addAnalysisTools(srv *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{Name: "get_indicators", Annotations: readOnly,
		Description: "Latest EMA 9/21/50, RSI(14), ATR(14), trend and recent swing highs/lows for a market and timeframe, " +
			"computed exactly as in TradingFloor's backtests."},
		func(ctx context.Context, req *mcp.CallToolRequest, in indicatorsIn) (*mcp.CallToolResult, *indicatorsOut, error) {
			b, err := s.broker(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			res := strings.ToUpper(strings.TrimSpace(in.Resolution))
			if res == "" {
				res = "HOUR"
			}
			step, ok := capital.Resolutions[res]
			if !ok {
				return toolErr(fmt.Errorf("unknown resolution %q", res)), nil, nil
			}
			epic := normalizeEpic(in.Epic)
			cs, err := b.Candles(ctx, epic, res, 300)
			if err != nil {
				return toolErr(err), nil, nil
			}
			if len(cs) < 60 {
				return toolErr(fmt.Errorf("only %d bars available; need at least 60", len(cs))), nil, nil
			}
			ser := analysis.Compute(analysis.FromCandles(cs, step))
			i := len(cs) - 1
			out := &indicatorsOut{Epic: epic, Resolution: res, LastBarTime: cs[i].Time, Close: cs[i].Close,
				EMA9: round(ser.EMA9[i], 5), EMA21: round(ser.EMA21[i], 5), EMA50: round(ser.EMA50[i], 5),
				RSI14: round(ser.RSI[i], 1), ATR14: round(ser.ATR[i], 5), ATRPct: round(100*ser.ATR[i]/cs[i].Close, 2)}
			switch {
			case ser.EMA9[i] > ser.EMA21[i] && ser.EMA21[i] > ser.EMA50[i]:
				out.Trend = "up: EMA9 > EMA21 > EMA50"
			case ser.EMA9[i] < ser.EMA21[i] && ser.EMA21[i] < ser.EMA50[i]:
				out.Trend = "down: EMA9 < EMA21 < EMA50"
			default:
				out.Trend = "mixed: EMAs not stacked"
			}
			sw := analysis.Swings(ser.Bars)
			for j := len(sw) - 1; j >= 0 && (len(out.SwingHighs) < 3 || len(out.SwingLows) < 3); j-- {
				p := swingOut{Time: sw[j].Time, Price: sw[j].Price}
				if sw[j].Kind == "high" && len(out.SwingHighs) < 3 {
					out.SwingHighs = append(out.SwingHighs, p)
				} else if sw[j].Kind == "low" && len(out.SwingLows) < 3 {
					out.SwingLows = append(out.SwingLows, p)
				}
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "scan_setups", Annotations: readOnly,
		Description: "Check daily EMA 9/21/50 bounces (TradingFloor's tested rule) on the last closed UTC day and the last 30 days. " +
			"For NATURALGAS an EMA21 bounce is the one strategy that held up in research; then a stop/target plan is included. Informational only."},
		func(ctx context.Context, req *mcp.CallToolRequest, in setupsIn) (*mcp.CallToolResult, *setupsOut, error) {
			b, err := s.broker(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			epic := normalizeEpic(in.Epic)
			if epic == "" {
				epic = "NATURALGAS"
			}
			out, err := scanOne(ctx, b, epic)
			return toolErr(err), out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "scan_all_setups", Annotations: readOnly,
		Description: "Run scan_setups on every TradingFloor market (" + strings.Join(marketEpics(), ", ") + ") and list the ones with " +
			"an EMA bounce on the last closed daily bar. Only the NATURALGAS EMA21 bounce is a tested strategy; the rest are " +
			"untested context. Use when the user asks for setups on all or several markets."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *allSetupsOut, error) {
			b, err := s.broker(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			out := &allSetupsOut{Note: "Daily bars are UTC days from hourly candles. " + ngEvidence}
			for _, m := range Markets {
				r, err := scanOne(ctx, b, m.Epic)
				if err != nil {
					out.Unavailable = append(out.Unavailable, m.Epic+": "+err.Error())
					continue
				}
				out.LastClosedDay = r.LastClosedDay
				if len(r.BouncesLastDay) > 0 {
					out.Setups = append(out.Setups, marketSetup{Epic: m.Epic, Name: m.Name, Bounces: r.BouncesLastDay,
						TestedStrategy: r.StrategySignal, Plan: r.Plan})
				} else {
					out.NoSetup = append(out.NoSetup, m.Epic)
				}
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_performance", Annotations: readOnly,
		Description: "The user's realized trading results over the last N days from Capital.com's account history: closed trades, " +
			"wins, losses, win rate, P&L, best/worst trade, overnight funding and other charges, by instrument. Amounts are in the account currency."},
		func(ctx context.Context, req *mcp.CallToolRequest, in perfIn) (*mcp.CallToolResult, *perfOut, error) {
			b, err := s.broker(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			days := clampDays(in.Days, 7)
			to := now().UTC()
			from := to.Add(-time.Duration(days) * 24 * time.Hour)
			txs, err := b.Transactions(ctx, from, to)
			if err != nil {
				return toolErr(err), nil, nil
			}
			out := &perfOut{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339), BestTrade: math.Inf(-1), WorstTrade: math.Inf(1),
				Note: "A trade closed in several parts counts once per part. Funding is the overnight financing charged or credited."}
			if accts, err := b.Accounts(ctx); err == nil {
				for _, a := range accts {
					if a.Preferred || out.Currency == "" {
						out.Currency = a.Currency
					}
				}
			}
			by := map[string]*instrumentPerf{}
			for _, t := range txs {
				switch strings.ToUpper(t.Type) {
				case "TRADE":
					out.ClosedTrades++
					out.RealizedPnL += t.Amount
					if t.Amount > 0 {
						out.Wins++
						out.GrossWins += t.Amount
					} else if t.Amount < 0 {
						out.Losses++
						out.GrossLosses += t.Amount
					}
					out.BestTrade, out.WorstTrade = math.Max(out.BestTrade, t.Amount), math.Min(out.WorstTrade, t.Amount)
					name := t.Instrument
					if name == "" {
						name = "unknown"
					}
					if by[name] == nil {
						by[name] = &instrumentPerf{Instrument: name}
					}
					by[name].Trades++
					by[name].PnL += t.Amount
				case "SWAP":
					out.FundingFees += t.Amount
				case "DEPOSIT", "WITHDRAWAL", "TRANSFER":
				default:
					out.OtherCharges += t.Amount
				}
			}
			if out.ClosedTrades == 0 {
				out.BestTrade, out.WorstTrade = 0, 0
			} else {
				out.WinRatePct = round(100*float64(out.Wins)/float64(out.ClosedTrades), 1)
			}
			out.NetResult = out.RealizedPnL + out.FundingFees + out.OtherCharges
			for _, v := range by {
				v.PnL = round(v.PnL, 2)
				out.ByInstrument = append(out.ByInstrument, *v)
			}
			sort.Slice(out.ByInstrument, func(i, j int) bool { return out.ByInstrument[i].PnL < out.ByInstrument[j].PnL })
			for _, p := range []*float64{&out.RealizedPnL, &out.GrossWins, &out.GrossLosses, &out.FundingFees, &out.OtherCharges, &out.NetResult} {
				*p = round(*p, 2)
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_trade_history", Annotations: readOnly,
		Description: "Raw account history (trades, funding, deposits, fees) from Capital.com for charts and detailed analysis. Newest first."},
		func(ctx context.Context, req *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, *historyOut, error) {
			b, err := s.broker(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			to := now().UTC()
			txs, err := b.Transactions(ctx, to.Add(-time.Duration(clampDays(in.Days, 30))*24*time.Hour), to)
			if err != nil {
				return toolErr(err), nil, nil
			}
			kind := strings.ToUpper(strings.TrimSpace(in.Type))
			out := &historyOut{}
			for _, t := range txs {
				if kind == "" || strings.ToUpper(t.Type) == kind {
					out.Transactions = append(out.Transactions, t)
				}
			}
			sort.Slice(out.Transactions, func(i, j int) bool { return out.Transactions[i].Date > out.Transactions[j].Date })
			limit := in.Limit
			if limit <= 0 || limit > 1000 {
				limit = 200
			}
			if len(out.Transactions) > limit {
				out.Transactions = out.Transactions[:limit]
			}
			out.Count = len(out.Transactions)
			return nil, out, nil
		})
}

func clampDays(d, def int) int {
	if d <= 0 {
		return def
	}
	if d > 365 {
		return 365
	}
	return d
}

type marketSetup struct {
	Epic           string      `json:"epic"`
	Name           string      `json:"name"`
	Bounces        []bounceOut `json:"bounces_last_closed_day"`
	TestedStrategy bool        `json:"tested_strategy_signal"`
	Plan           *planOut    `json:"plan,omitempty"`
}

type allSetupsOut struct {
	LastClosedDay string        `json:"last_closed_day"`
	Setups        []marketSetup `json:"setups"`
	NoSetup       []string      `json:"no_setup"`
	Unavailable   []string      `json:"unavailable,omitempty"`
	Note          string        `json:"note"`
}

// scanOne finds daily EMA bounces on one market.
func scanOne(ctx context.Context, b brokers.Client, epic string) (*setupsOut, error) {
	t := now().UTC()
	cs, err := b.CandlesRange(ctx, epic, "HOUR", t.Add(-150*24*time.Hour), t)
	if err != nil {
		return nil, err
	}
	bars := analysis.ClosedDaily(cs, t)
	if len(bars) < 60 {
		return nil, fmt.Errorf("only %d closed daily bars available; need at least 60", len(bars))
	}
	ser := analysis.Compute(bars)
	last := len(bars) - 1
	out := &setupsOut{Epic: epic, LastClosedDay: bars[last].Time.Format("2006-01-02"), StrategyEvidence: ngEvidence,
		Notes: "Bounce rule: the bar touches a rising (falling) EMA, closes above (below) it within 0.5 ATR and in the upper (lower) half of the bar."}
	for i := last; i >= 0 && bars[i].Time.After(bars[last].Time.Add(-30*24*time.Hour)); i-- {
		for _, bo := range ser.Bounces(i) {
			row := bounceOut{Date: bars[i].Time.Format("2006-01-02"), EMA: bo.EMA, Direction: bo.Direction,
				Close: bars[i].Close, ATR: round(ser.ATR[i], 5)}
			out.BouncesLast30d = append(out.BouncesLast30d, row)
			if i == last {
				out.BouncesLastDay = append(out.BouncesLastDay, row)
				if epic == "NATURALGAS" && bo.EMA == "EMA21" {
					out.StrategySignal = true
					a := ser.ATR[i]
					d := 1.0
					if bo.Direction == "short" {
						d = -1
					}
					entry := bars[i].Close
					out.Plan = &planOut{Direction: bo.Direction, Entry: entry, Stop: round(entry-d*a, 5),
						Target: round(entry+d*3*a, 5), RiskPts: round(a, 5)}
				}
			}
		}
	}
	sort.Slice(out.BouncesLast30d, func(i, j int) bool { return out.BouncesLast30d[i].Date > out.BouncesLast30d[j].Date })
	return out, nil
}
