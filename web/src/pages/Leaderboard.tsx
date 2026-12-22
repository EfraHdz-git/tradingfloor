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
  real_won?: number;
  real_open?: number;
  real_curve?: number[];
  champion?: boolean;
  curve: number[];
};
type Scorecard = { currency: string; teams: TeamMoney[] | null; rounds: number; since: string };
type Me = { signed_in: boolean; owner: boolean };

// Two boards: real money (the committee's picks that traded live) and paper
// tests (every team's ideas, as if they had been real).
export default function LeaderboardPage() {
  const [sc, setSc] = useState<Scorecard | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [tab, setTab] = useState<"real" | "paper">("paper");
  const [err, setErr] = useState(false);
  const load = () => getJSON<Scorecard>("/api/app/scorecard").then(setSc).catch(() => setErr(true));
  useEffect(() => {
    load();
    getJSON<Me>("/api/app/me")
      .then((m) => {
        setMe(m);
        if (m.owner) setTab("real");
      })
      .catch(() => setMe({ signed_in: false, owner: false }));
  }, []);
  useStream((e) => {
    if (e.type === "round.decided" || e.type === "position.closed" || e.type === "position.opened") load();
  });
  if (err && !sc) return <div className="center muted">No results yet.</div>;
  if (!sc || !me) return <div className="center faint">Loading…</div>;
  return (
    <main className="page">
      <div style={{ display: "flex", alignItems: "center", gap: 16, marginBottom: 18, flexWrap: "wrap" }}>
        <div className="tabs">
          <button className={tab === "real" ? "on" : ""} onClick={() => setTab("real")}>
            Real money
          </button>
          <button className={tab === "paper" ? "on" : ""} onClick={() => setTab("paper")}>
            Paper tests
          </button>
        </div>
        <span className="faint" style={{ fontSize: 12 }}>
          {sc.rounds} rounds since {new Date(sc.since).toLocaleDateString()}
        </span>
      </div>
      {tab === "real" ? <Real sc={sc} me={me} /> : <Paper sc={sc} />}
    </main>
  );
}

function Real({ sc, me }: { sc: Scorecard; me: Me }) {
  if (!me.owner)
    return (
      <div className="panel center" style={{ minHeight: 260 }}>
        <div>
          <div className="mid" style={{ marginBottom: 8 }}>Real money is private</div>
          <p className="muted" style={{ marginBottom: 18 }}>Unlock with your passkey to see what the live trades made.</p>
          <a className="btn" href="/signin?next=/app/leaderboard">Unlock with passkey</a>
        </div>
      </div>
    );
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark" && ((t.real_trades ?? 0) > 0 || (t.real_open ?? 0) > 0));
  const total = teams.reduce((s, t) => s + (t.real_money ?? 0), 0);
  const trades = teams.reduce((s, t) => s + (t.real_trades ?? 0), 0);
  const won = teams.reduce((s, t) => s + (t.real_won ?? 0), 0);
  return (
    <>
      <div className="panel" style={{ marginBottom: 16, display: "flex", gap: 32, alignItems: "baseline", flexWrap: "wrap" }}>
        <div>
          <div className="label">All live trades</div>
          <div className={`big ${total >= 0 ? "up" : "down"}`}>{money(total, sc.currency, true)}</div>
        </div>
        <div className="muted">
          won <strong style={{ color: "var(--text)" }}>{won}</strong> of {trades}
        </div>
      </div>
      {teams.length === 0 ? (
        <div className="panel empty">No live trades have closed yet.</div>
      ) : (
        <section className="grid cards">
          {teams.map((t) => (
            <div key={t.team} className="panel" style={{ borderTop: `2px solid ${teamColor(t.team)}` }}>
              <TeamHead t={t} tag={<span className="pill live">real</span>} />
              <div className={`big ${(t.real_money ?? 0) >= 0 ? "up" : "down"}`} style={{ marginTop: 10 }}>
                {money(t.real_money ?? 0, sc.currency, true)}
              </div>
              <div style={{ height: 8 }} />
              <Sparkline values={t.real_curve ?? []} />
              <div className="muted" style={{ display: "flex", justifyContent: "space-between", marginTop: 10, fontSize: 13 }}>
                <span>
                  won <strong style={{ color: "var(--text)" }}>{t.real_won ?? 0}</strong> of {t.real_trades ?? 0}
                </span>
                {(t.real_open ?? 0) > 0 && <span>{t.real_open} open now</span>}
              </div>
            </div>
          ))}
        </section>
      )}
      <p className="faint" style={{ fontSize: 12, marginTop: 20 }}>
        Only the committee's picks trade with real money; a team appears here once one of its picks has traded live.
      </p>
    </>
  );
}

function Paper({ sc }: { sc: Scorecard }) {
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark");
  const bench = (sc.teams ?? []).filter((t) => t.kind === "benchmark");
  return (
    <>
      <section className="grid cards">
        {teams.map((t) => (
          <PaperCard key={t.team} t={t} ccy={sc.currency} />
        ))}
      </section>
      {bench.length > 0 && (
        <>
          <h3 className="label" style={{ margin: "28px 0 4px", textTransform: "uppercase", letterSpacing: 0.8 }}>
            Without AI, for comparison
          </h3>
          <p className="faint" style={{ fontSize: 12, margin: "0 0 10px" }}>
            Simple rules that trade every round automatically. If the AI teams can't beat these, the AI isn't adding value.
          </p>
          <section className="grid cards">
            {bench.map((t) => (
              <PaperCard key={t.team} t={t} ccy={sc.currency} />
            ))}
          </section>
        </>
      )}
      <p className="faint" style={{ fontSize: 12, marginTop: 24, maxWidth: 680 }}>
        Paper tests show what each idea would have made or lost at the size the system would have traded, after costs.
      </p>
    </>
  );
}

function TeamHead({ t, tag }: { t: TeamMoney; tag: React.ReactNode }) {
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
      <span className="team" style={{ color: "var(--text)", fontWeight: 600, fontSize: 14 }}>
        <i style={{ background: teamColor(t.team) }} />
        {teamName(t.team)}
      </span>
      {t.champion && <span className="pill" style={{ color: "var(--accent)" }}>★ champion</span>}
      <span className="spacer" style={{ flex: 1 }} />
      {tag}
    </div>
  );
}

function PaperCard({ t, ccy }: { t: TeamMoney; ccy: string }) {
  return (
    <div className="panel" style={{ borderTop: `2px solid ${teamColor(t.team)}` }}>
      <TeamHead t={t} tag={<span className="pill">paper</span>} />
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
    </div>
  );
}
