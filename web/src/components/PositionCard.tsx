import { Position, money, teamColor, teamName } from "../api";

// One open trade: market, side, team, money, and where the price sits
// between its stop (left), entry (middle) and target (right).
export default function PositionCard({ p, currency }: { p: Position; currency: string }) {
  const at = 50 + p.progress * 50; // 0% = stop, 50% = entry, 100% = target
  return (
    <div className="pos">
      <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
        <span className={`side ${p.direction}`}>{p.direction}</span>
        <strong>{p.name || p.epic}</strong>
        <span className="team">
          <i style={{ background: teamColor(p.team) }} />
          {teamName(p.team)}
        </span>
      </div>
      <div className={`mid num ${p.pnl >= 0 ? "up" : "down"}`} style={{ textAlign: "right" }}>
        {money(p.pnl, currency, true)}
      </div>
      <div className="track" title="stop · entry · target">
        <div className="line" />
        {p.progress < 0 && <div className="loss" style={{ width: `${-p.progress * 50}%` }} />}
        {p.progress > 0 && <div className="gain" style={{ width: `${p.progress * 50}%` }} />}
        <div className="tick" style={{ left: "0%" }} />
        <div className="tick" style={{ left: "50%" }} />
        <div className="tick" style={{ left: "calc(100% - 2px)" }} />
        <div className="marker" style={{ left: `${at}%` }} />
      </div>
    </div>
  );
}
