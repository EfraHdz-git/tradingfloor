import { Empty, Section } from "./Section";

// The paper-only rule-strategy league, ranked by total R (risk multiples):
// classic strategies tried on every market, compared with the screener rule.
type Card = { team: string; kind?: string; open?: number; r_trades?: number; r_won?: number; total_r?: number };

const names: Record<string, string> = {
  "strat-trend_pullback": "Trend pullback",
  "strat-donchian20": "Donchian 20-hour breakout",
  "strat-rsi_extremes": "RSI extremes",
  "strat-opening_range": "Opening-range breakout",
  "strat-connors_rsi2": "Connors RSI(2)",
  "strat-nr7_breakout": "NR7 breakout",
  "strat-bollinger_squeeze": "Bollinger squeeze breakout",
  "strat-ema9_bounce": "9 EMA bounce",
  "strat-ema50_bounce": "50 EMA bounce",
  "strat-bos": "Break of structure",
  "strat-ema_cross": "EMA 20/50 cross (trend)",
  "strat-supertrend": "Supertrend flip (trend)",
  "strat-tori_trendline": "Tori trend line (4h)",
  "strat-tori_trendline_15m": "Tori trend line (15m)",
  "baseline-rule": "Screener rule (live)",
};

const r = (v: number) => `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;

export function StrategyLeague({ teams }: { teams: Card[] | null | undefined }) {
  const rows = (teams ?? [])
    .filter((t) => t.kind === "strategy" || t.team === "baseline-rule")
    .sort((a, b) => (b.total_r ?? 0) - (a.total_r ?? 0));
  return (
    <Section title="Rule strategies (paper)" meta="Every market, every scan · same stop, target and hold · in R" flush>
      {rows.filter((t) => t.kind === "strategy").length === 0 ? (
        <div className="section-body">
          <Empty hint="Each strategy checks every market at every scan; its first paper trades appear here.">No strategy trades yet.</Empty>
        </div>
      ) : (
        <div className="scroll-x">
          <table className="table">
            <thead>
              <tr>
                <th>#</th>
                <th>Strategy</th>
                <th className="r">Closed</th>
                <th className="r">Won</th>
                <th className="r">Open</th>
                <th className="r">Per trade</th>
                <th className="r">Total</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((t, i) => {
                const n = t.r_trades ?? 0;
                const tot = t.total_r ?? 0;
                return (
                  <tr key={t.team} className={t.team === "baseline-rule" ? "total" : ""}>
                    <td className="num faint">{i + 1}</td>
                    <td>{names[t.team] ?? t.team}</td>
                    <td className="r num muted">{n}</td>
                    <td className="r num muted">{n ? `${Math.round((100 * (t.r_won ?? 0)) / n)}%` : "—"}</td>
                    <td className="r num muted">{t.open ?? 0}</td>
                    <td className="r num muted">{n ? r(tot / n) : "—"}</td>
                    <td className={`r num ${tot > 0 ? "up" : tot < 0 ? "down" : ""}`}>{n ? r(tot) : "—"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}
