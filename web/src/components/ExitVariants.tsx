import { Empty, Section } from "./Section";

// The screener rule's exit variants on paper: the same entries as the rule's
// trades with other stops, targets or holds, compared with the rule's own exits.
export type VariantRow = { variant: string; trades: number; won: number; total_r: number; open: number };

const names: Record<string, string> = {
  rule: "Rule's own exits",
  stop_1_5atr: "Stop 1.5 ATR · target 2.25 ATR",
  stop_2atr: "Stop 2 ATR · target 3 ATR",
  stop_beyond_swing: "Stop beyond the swing · target 1.5×",
  hold_8h: "Rule's levels · 8-hour hold",
};

const r = (v: number) => `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;

export function ExitVariants({ rows }: { rows: VariantRow[] | null | undefined }) {
  const list = rows ?? [];
  return (
    <Section title="Rule exit variants (paper)" meta="Same entries as the screener rule · other exits · hourly ATR · in R" flush>
      {list.length === 0 ? (
        <div className="section-body">
          <Empty hint="Every screener-rule trade opens paper copies with other exits; they appear here.">No exit variants yet.</Empty>
        </div>
      ) : (
        <div className="scroll-x">
          <table className="table">
            <thead>
              <tr>
                <th>Exit</th>
                <th className="r">Closed</th>
                <th className="r">Won</th>
                <th className="r">Open</th>
                <th className="r">Per trade</th>
                <th className="r">Total</th>
              </tr>
            </thead>
            <tbody>
              {list.map((v) => (
                <tr key={v.variant} className={v.variant === "rule" ? "total" : ""}>
                  <td>{names[v.variant] ?? v.variant}</td>
                  <td className="r num muted">{v.trades}</td>
                  <td className="r num muted">{v.trades ? `${Math.round((100 * v.won) / v.trades)}%` : "—"}</td>
                  <td className="r num muted">{v.open}</td>
                  <td className="r num muted">{v.trades ? r(v.total_r / v.trades) : "—"}</td>
                  <td className={`r num ${v.total_r > 0 ? "up" : v.total_r < 0 ? "down" : ""}`}>{v.trades ? r(v.total_r) : "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}
