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
  const [tab, setTab] = useState<"real" | "paper" | "human">("paper");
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
          {me.owner && (
            <button className={tab === "human" ? "on" : ""} onClick={() => setTab("human")}>
              Mine
            </button>
          )}
        </div>
        <span className="faint" style={{ fontSize: 12 }}>
          {sc.rounds} rounds since {new Date(sc.since).toLocaleDateString()}
        </span>
      </div>
      {tab === "real" ? <Real sc={sc} me={me} /> : tab === "human" ? <Human sc={sc} /> : <Paper sc={sc} />}
    </main>
  );
}

function Real({ sc, me }: { sc: Scorecard; me: Me }) {
  if (!me.owner)
    return (
      <div className="panel center" style={{ minHeight: 260 }}>
        <div>
          <div className="mid" style={{ marginBottom: 18 }}>Real money</div>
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
        <div className="panel empty">No live trades yet</div>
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
          <h3 className="label" style={{ margin: "28px 0 10px", textTransform: "uppercase", letterSpacing: 0.8 }}>
            Without AI, for comparison
          </h3>
          <section className="grid cards">
            {bench.map((t) => (
              <PaperCard key={t.team} t={t} ccy={sc.currency} />
            ))}
          </section>
        </>
      )}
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
      {t.champion && <span className="pill" style={{ color: "var(--accent)" }} title="champion">★</span>}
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

type HumanStats = {
  channel: string;
  trades: number;
  closed: number;
  open: number;
  money: number;
  win_rate?: number;
  profit_factor?: number;
  expectancy?: number;
  cum_r: number;
  r_trades: number;
  max_drawdown: number;
  compliance_rate?: number;
  intervention_r?: number;
  intervention_trades: number;
};
type HumanTrade = {
  ID: string;
  DealID: string;
  Epic: string;
  Direction: string;
  Size: number;
  PnL?: number | null;
  Costs: number;
  Currency: string;
  R?: number | null;
  Status: string;
  Channel: string;
  OpenedAt: string;
  Compliance?: { compliant?: boolean; violations?: string[] };
  Notes?: { at: string; text: string }[] | null;
};
type HumanBoard = { all: HumanStats; channels: HumanStats[] | null; trades: HumanTrade[] | null };

const channelName: Record<string, string> = {
  ALL: "All mine",
  HUMAN_MANUAL: "My own ideas",
  HUMAN_AI_ASSISTED: "From AI ideas",
  HUMAN_UNCLASSIFIED: "",
};
const pct = (v?: number) => (v === undefined ? "–" : `${Math.round(v * 100)}%`);

// The owner's own trades: apart from the teams, added to them only in the
// account's total.
function Human({ sc }: { sc: Scorecard }) {
  const [b, setB] = useState<HumanBoard | null>(null);
  useEffect(() => {
    getJSON<HumanBoard>("/api/app/human").then(setB).catch(() => setB({ all: null as any, channels: null, trades: null }));
  }, []);
  if (!b) return <div className="center faint">Loading…</div>;
  if (!b.all || b.all.trades === 0) return <div className="panel empty">No trades of yours yet</div>;
  const cur = b.trades?.find((t) => t.Currency)?.Currency || sc.currency;
  const autopilot = (sc.teams ?? []).filter((t) => t.kind !== "benchmark").reduce((s, t) => s + (t.real_money ?? 0), 0);
  return (
    <>
      <div className="panel" style={{ marginBottom: 16, display: "flex", gap: 32, alignItems: "baseline", flexWrap: "wrap" }}>
        <div>
          <div className="label">Mine</div>
          <div className={`big ${b.all.money >= 0 ? "up" : "down"}`}>{money(b.all.money, cur, true)}</div>
        </div>
        <div>
          <div className="label">AI live</div>
          <div className={`mid ${autopilot >= 0 ? "up" : "down"}`}>{money(autopilot, sc.currency, true)}</div>
        </div>
        <div>
          <div className="label">Account</div>
          <div className={`mid ${b.all.money + autopilot >= 0 ? "up" : "down"}`}>{money(b.all.money + autopilot, sc.currency, true)}</div>
        </div>
      </div>
      <section className="grid cards" style={{ marginBottom: 16 }}>
        {[b.all, ...(b.channels ?? []).filter((c) => c.channel !== "HUMAN_UNCLASSIFIED" && c.trades < b.all.trades)].map((c) => (
          <div key={c.channel} className="panel">
            <div className="label">{channelName[c.channel] ?? c.channel}</div>
            <div className={`big ${c.money >= 0 ? "up" : "down"}`} style={{ marginTop: 6 }}>{money(c.money, cur, true)}</div>
            <div className="muted" style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 4, marginTop: 10, fontSize: 13 }}>
              <span>won {pct(c.win_rate)}</span>
              <span>{c.closed} closed{c.open ? `, ${c.open} open` : ""}</span>
              <span>per trade {c.expectancy === undefined ? "–" : money(c.expectancy, cur, true)}</span>
              <span>worst dip {money(-c.max_drawdown, cur)}</span>
              <span>{c.r_trades ? `${c.cum_r >= 0 ? "+" : ""}${c.cum_r}R` : "no stops"}</span>
              <span>within limits {pct(c.compliance_rate)}</span>
              {c.intervention_trades > 0 && (
                <span style={{ gridColumn: "1 / -1" }}>
                  vs AI idea {(c.intervention_r ?? 0) >= 0 ? "+" : ""}
                  {c.intervention_r}R
                </span>
              )}
            </div>
          </div>
        ))}
      </section>
      <div className="panel">
        <table className="table">
          <tbody>
            {(b.trades ?? []).map((t) => (
              <tr key={t.ID}>
                <td className="faint">{new Date(t.OpenedAt).toLocaleDateString()}</td>
                <td>
                  {t.Direction} {t.Epic} <span className="faint">{t.Size.toLocaleString()}</span>
                </td>
                <td className={(t.PnL ?? 0) >= 0 ? "up" : "down"}>
                  {t.Status === "closed" && t.PnL != null ? money(t.PnL + t.Costs, t.Currency || cur, true) : "open"}
                </td>
                <td className="faint">{channelName[t.Channel]}</td>
                <td className="faint">
                  {t.Compliance?.compliant === false ? "⚠ " : ""}
                  {(t.Notes ?? []).map((n) => n.text).join(" · ")}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
