import { useEffect, useState } from "react";
import { getJSON, money, teamColor, teamName, useStream } from "../api";
import Sparkline from "../components/Sparkline";

type TeamMoney = {
  team: string;
  kind: "team" | "chatgpt" | "benchmark";
  week: number;
  month: number;
  total: number;
  settled: number;
  won: number;
  open: number;
  picked: number;
  real_money?: number;
  real_trades?: number;
  champion?: boolean;
  curve: number[];
};
type Scorecard = { currency: string; teams: TeamMoney[] | null; rounds: number; since: string };

// Each team in plain money: what its ideas would have made or lost had they
// been real, and the real money of the picks that traded live.
export default function LeaderboardPage() {
  const [sc, setSc] = useState<Scorecard | null>(null);
  const [err, setErr] = useState(false);
  const load = () => getJSON<Scorecard>("/api/app/scorecard").then(setSc).catch(() => setErr(true));
  useEffect(() => {
    load();
  }, []);
  useStream((e) => {
    if (e.type === "round.decided" || e.type === "position.closed") load();
  });
  if (err && !sc) return <div className="center muted">No results yet.</div>;
  if (!sc) return <div className="center faint">Loading…</div>;
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark");
  const bench = (sc.teams ?? []).filter((t) => t.kind === "benchmark");
  return (
    <main className="page">
      <div style={{ display: "flex", alignItems: "baseline", gap: 12, marginBottom: 18 }}>
        <div className="mid">Who's making money</div>
        <span className="faint" style={{ fontSize: 12 }}>
          {sc.rounds} rounds since {new Date(sc.since).toLocaleDateString()}
        </span>
      </div>
      <section className="grid" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(270px, 1fr))" }}>
        {teams.map((t) => (
          <Card key={t.team} t={t} ccy={sc.currency} />
        ))}
      </section>
      {bench.length > 0 && (
        <>
          <h3 className="label" style={{ margin: "28px 0 10px", textTransform: "uppercase", letterSpacing: 0.8 }}>
            Without AI, for comparison
          </h3>
          <section className="grid" style={{ gridTemplateColumns: "repeat(auto-fill, minmax(270px, 1fr))" }}>
            {bench.map((t) => (
              <Card key={t.team} t={t} ccy={sc.currency} />
            ))}
          </section>
        </>
      )}
      <p className="faint" style={{ fontSize: 12, marginTop: 24, maxWidth: 680 }}>
        "If real" is what a team's ideas would have made or lost at the size the system would have traded, after costs.
        Only the committee's picks trade with real money.
      </p>
    </main>
  );
}

function Card({ t, ccy }: { t: TeamMoney; ccy: string }) {
  const color = teamColor(t.team);
  return (
    <div className="panel" style={{ borderTop: `2px solid ${color}` }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
        <span className="team" style={{ color: "var(--text)", fontWeight: 600, fontSize: 14 }}>
          <i style={{ background: color }} />
          {teamName(t.team)}
        </span>
        {t.champion && <span className="pill" style={{ color: "var(--accent)" }}>★ champion</span>}
        <span className="spacer" style={{ flex: 1 }} />
        <span className="pill" title="What its ideas would have made had they been real">if real</span>
      </div>
      <div className={`big ${t.total >= 0 ? "up" : "down"}`} style={{ marginTop: 10 }}>
        {money(t.total, ccy, true)}
      </div>
      <div className="faint num" style={{ fontSize: 12, marginBottom: 8 }}>
        this week <span className={t.week >= 0 ? "up" : "down"}>{money(t.week, ccy, true)}</span>
      </div>
      <Sparkline values={t.curve} />
      <div style={{ display: "flex", justifyContent: "space-between", marginTop: 10, fontSize: 13 }} className="muted">
        <span>
          won <strong style={{ color: "var(--text)" }}>{t.won}</strong> of {t.settled}
        </span>
        {t.kind !== "benchmark" && <span>picked {t.picked}×</span>}
        {t.open > 0 && <span>{t.open} running</span>}
      </div>
      {t.real_trades ? (
        <div style={{ marginTop: 10, paddingTop: 10, borderTop: "1px solid var(--line-soft)", display: "flex", justifyContent: "space-between" }}>
          <span className="pill live">real</span>
          <span className={`num ${t.real_money! >= 0 ? "up" : "down"}`}>
            {money(t.real_money, ccy, true)} <span className="faint">· {t.real_trades} trades</span>
          </span>
        </div>
      ) : null}
    </div>
  );
}
