import { useMemo, useState } from "react";
import type { Position } from "../api";
import { Section } from "./Section";
import { ChartBox, Legend, LiveDot, useLiveChart } from "./TrendChart";

const TFS = [
  { id: "4h", label: "4-hour" },
  { id: "15m", label: "15-minute" },
];

// TradeChart: an open trade's market on the live trend line chart (Tori's
// 4-hour or 15-minute lines), with the trade's entry, stop and target.
export default function TradeChart({ p, onClose }: { p: Position; onClose: () => void }) {
  const [tf, setTf] = useState(() => localStorage.getItem("tl-dash-tf") || "4h");
  const pick = (id: string) => {
    setTf(id);
    try {
      localStorage.setItem("tl-dash-tf", id);
    } catch {
      /* not kept */
    }
  };
  const state = useLiveChart(p.epic, tf);
  const overlay = useMemo(() => ({ direction: p.direction, entry: p.entry, stop: p.stop, target: p.target }), [p.direction, p.entry, p.stop, p.target]);
  return (
    <Section
      title={`${p.name || p.epic} · ${p.direction === "SELL" ? "Sell" : "Buy"}`}
      meta={
        <span className="tc-meta">
          <LiveDot at={state.liveAt} />
          <button className="link-btn" onClick={onClose}>
            Close
          </button>
        </span>
      }
    >
      <div className="seg seg-sm" role="tablist" aria-label="Chart timeframe">
        {TFS.map((x) => (
          <button key={x.id} role="tab" aria-selected={tf === x.id} className={tf === x.id ? "on" : ""} onClick={() => pick(x.id)}>
            {x.label}
          </button>
        ))}
      </div>
      <ChartBox epic={p.epic} tf={tf} state={state} overlay={overlay} />
      <Legend overlay />
    </Section>
  );
}
