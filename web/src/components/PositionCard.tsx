import { useState } from "react";
import { Position, money, teamName } from "../api";
import { useConfirm } from "./Modal";

// One open trade: market, side, team, money, and where the price sits
// between its stop (left), entry (middle) and target (right).
export default function PositionCard({ p, currency, onChanged, selected, onSelect }: { p: Position; currency: string; onChanged?: () => void; selected?: boolean; onSelect?: () => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const confirm = useConfirm();
  async function timeLimit(action: "restart" | "remove") {
    if (
      action === "remove" &&
      !(await confirm({
        title: `Remove the time limit on ${p.name || p.epic}?`,
        body: "The trade then closes only at its stop or target, or when you close it.",
        confirm: "Remove time limit",
      }))
    )
      return;
    setBusy(true);
    setErr("");
    const r = await fetch(`/api/app/positions/${encodeURIComponent(p.deal_id)}/time-limit`, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action }),
    });
    const data = await r.json().catch(() => ({}));
    setBusy(false);
    if (!r.ok) setErr(data.error || `HTTP ${r.status}`);
    else onChanged?.();
  }
  const at = 50 + p.progress * 50; // 0% = stop, 50% = entry, 100% = target
  return (
    <div
      className={`pos${onSelect ? " selectable" : ""}${selected ? " selected" : ""}`}
      onClick={(e) => {
        if (onSelect && !(e.target as HTMLElement).closest("button")) onSelect();
      }}
    >
      <div className="pos-line">
        <span className="pos-name">{p.name || p.epic}</span>
        <span className="pos-side">{p.direction === "SELL" ? "Sell" : "Buy"}</span>
        <span className="pos-team">{teamName(p.team)}</span>
        <span className={`pos-pnl ${p.pnl >= 0 ? "up" : "down"}`}>{money(p.pnl, currency, true)}</span>
      </div>
      {onSelect && <div className="pos-chart">{selected ? "Showing the chart" : "Click for the chart"}</div>}
      <div className="pos-why">
        {p.team === "manual" ? "Your own trade" : p.reason || "Reason not recorded"}
        {p.closes_at && <span className="pos-timer">{closesIn(p.closes_at)}</span>}
        {p.time_limit_removed && <span className="pos-timer">No time limit: stop or target only</span>}
      </div>
      {p.team !== "manual" && (p.closes_at || p.time_limit_removed) && (
        <div className="pos-actions">
          <button className="link-btn" disabled={busy} onClick={() => timeLimit("restart")}>
            {p.time_limit_removed ? "Restore the time limit (from now)" : "Restart timer"}
          </button>
          {!p.time_limit_removed && (
            <button className="link-btn" disabled={busy} onClick={() => timeLimit("remove")}>
              Remove time limit
            </button>
          )}
          {err && <span className="err"> {err}</span>}
        </div>
      )}
      <div className="track" title="stop · entry · target">
        <div className="line" />
        {p.progress < 0 && <div className="loss" style={{ width: `${-p.progress * 50}%` }} />}
        {p.progress > 0 && <div className="gain" style={{ width: `${p.progress * 50}%` }} />}
        <div className="tick" style={{ left: "0%" }} />
        <div className="tick" style={{ left: "50%" }} />
        <div className="tick" style={{ left: "calc(100% - 1px)" }} />
        <div className="marker" style={{ left: `${at}%` }} />
      </div>
      <div className="track-legend num">
        <span>Stop {p.stop !== undefined ? p.stop.toLocaleString() : "—"}</span>
        <span>Entry {p.entry.toLocaleString()}</span>
        <span>Target {p.target !== undefined ? p.target.toLocaleString() : "—"}</span>
      </div>
    </div>
  );
}

// closesIn: the time left before the trade's time limit closes it.
function closesIn(iso: string): string {
  const s = Math.round((new Date(iso).getTime() - Date.now()) / 1000);
  if (s <= 0) return "closing at its time limit";
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  return `Closes in ${h > 0 ? `${h}h ${m}m` : m > 0 ? `${m}m ${s % 60}s` : `${s}s`} unless the stop or target comes first`;
}
