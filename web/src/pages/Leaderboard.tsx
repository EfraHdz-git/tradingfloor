import { useEffect, useState } from "react";
import { getJSON, money, teamName, useStream } from "../api";
import { Logo, Named } from "../components/Logo";
import { Empty, Loading, PageHead, Section, Stat } from "../components/Section";
import Sparkline from "../components/Sparkline";
import { Standing, Standings } from "../components/Standings";
import { StrategyLeague } from "../components/StrategyLeague";
import { ExitVariants, type VariantRow } from "../components/ExitVariants";

type Agent = {
  role: string;
  provider: string;
  model: string;
  effort: string;
  calls: number;
  cost_usd: number;
  measure: string;
  value?: number;
  unit: "R" | "corr";
  sample: number;
  detail?: string;
  note?: string;
};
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
  agents?: Agent[];
};
type Scorecard = { rule_only?: boolean; exit_variants?: VariantRow[] | null; currency: string; teams: TeamMoney[] | null; rounds: number; since: string };
type Me = { signed_in: boolean; owner: boolean };

const plural = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;
const roleName: Record<string, string> = {
  discovery: "Discovery",
  confirmation: "Confirmation",
  judge: "Judge",
  manager: "Manager",
};
const roleWhat: Record<string, string> = {
  discovery: "Finds the trade",
  confirmation: "Checks it before entry",
  judge: "Grades the other teams",
  manager: "Runs the open trade",
};

// The leaderboard: real money (the committee's picks that traded live) and
// paper tests (every team's ideas, as if they had been real), each with the
// teams' agents and models; and the owner's own trades.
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
  const sub = "The AI teams, their agents and models, on real money and on paper tests of every idea.";
  const meta = sc
    ? `${sc.rounds} rounds this season, since ${new Date(sc.since).toLocaleDateString(undefined, { timeZone: "UTC" })}`
    : err
      ? "Unavailable"
      : "Loading";
  return (
    <main className="page">
      <PageHead title="Leaderboard" sub={sub} meta={meta} />
      <div className="tabs">
        <button className={tab === "real" ? "on" : ""} onClick={() => setTab("real")}>
          Live
        </button>
        <button className={tab === "paper" ? "on" : ""} onClick={() => setTab("paper")}>
          Paper
        </button>
        {me?.owner && (
          <button className={tab === "human" ? "on" : ""} onClick={() => setTab("human")}>
            Manual
          </button>
        )}
      </div>
      {!sc || !me ? (
        <Section title={tab === "real" ? "Live" : "Paper"}>
          {err ? <Empty hint="It will try again on the next update.">No results yet.</Empty> : <Loading />}
        </Section>
      ) : tab === "real" ? (
        <Real sc={sc} me={me} />
      ) : tab === "human" ? (
        <Human sc={sc} />
      ) : (
        <Paper sc={sc} />
      )}
    </main>
  );
}

// One team: its result, its curve and record, and its agents.
function TeamCard({
  t,
  rank,
  value,
  ccy,
  curve,
  record,
  leading,
}: {
  t: TeamMoney;
  rank: number;
  value: number;
  ccy: string;
  curve: number[];
  record: string;
  leading: boolean;
}) {
  const meta = [leading ? "Leading" : "", t.champion ? "Champion" : ""].filter(Boolean).join(" · ") || undefined;
  return (
    <section className={`section team-card${leading ? " lead" : ""}`}>
      <div className="section-head">
        <span className="team-rank">{rank}</span>
        <h2>
          <Named of={t.team} size={18}>
            {teamName(t.team)}
          </Named>
        </h2>
        {meta && <span className="meta">{meta}</span>}
      </div>
      <div className="section-body">
        <div className="team-top">
          <div>
            <div className={`value lg ${value > 0 ? "up" : value < 0 ? "down" : ""}`}>{money(value, ccy, true)}</div>
            <div className="sub">{record}</div>
          </div>
          <div className="team-curve">
            {curve.length > 1 ? <Sparkline values={curve} height={56} /> : <span className="faint">No curve yet</span>}
          </div>
        </div>
        <div className="label" style={{ marginTop: 18 }}>
          Agents
        </div>
        {t.agents?.length ? (
          <div className="agents">
            {t.agents.map((a) => (
              <AgentRow key={a.role + a.model} a={a} />
            ))}
          </div>
        ) : (
          <div className="sub" style={{ marginTop: 6 }}>
            {t.kind === "chatgpt"
              ? "Ideas come from ChatGPT in the chat; another provider confirms them before they compete."
              : t.team === "baseline-rule"
                ? "No AI: the screener rule trades in the direction of the move, stop 1 ATR (1h), target 1.5 ATR, 4-hour hold, at your sizes. A shadow manager manages a paper copy of each trade."
                : "No agents recorded for this team."}
          </div>
        )}
      </div>
    </section>
  );
}

function AgentRow({ a }: { a: Agent }) {
  const v = a.value;
  const shown =
    v === undefined || v === null
      ? null
      : a.unit === "corr"
        ? `${v >= 0 ? "+" : "−"}${Math.abs(v).toFixed(2)}`
        : `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;
  return (
    <div className="agent">
      <div className="agent-role">
        <div>{roleName[a.role] ?? a.role}</div>
        <div className="faint">{roleWhat[a.role]}</div>
      </div>
      <div className="agent-model">
        <Logo of={a.provider} size={16} />
        <div>
          <div className="mono">{a.model}</div>
          <div className="faint">
            {a.effort ? `${a.effort} effort` : "from the chat"}{a.calls ? ` · ${plural(a.calls, "call")} · $${a.cost_usd.toFixed(2)}` : ""}
          </div>
        </div>
      </div>
      <div className="agent-value" title={`${a.measure}${a.detail ? ` (${a.detail})` : ""}`}>
        {shown === null ? (
          <span className="faint agent-note">{a.note || "Not enough data yet"}</span>
        ) : (
          <>
            <span className={`num ${a.unit === "R" ? (v! > 0 ? "up" : v! < 0 ? "down" : "") : ""}`}>{shown}</span>
            <div className="faint">{a.sample} settled</div>
          </>
        )}
      </div>
    </div>
  );
}

function Real({ sc, me }: { sc: Scorecard; me: Me }) {
  if (!me.owner)
    return (
      <Section title="Real money">
        <div className="muted">Live results are private to the account owner. Sign in with your passkey to see them.</div>
        <div className="actions">
          <a className="btn" href="/signin?next=/app/leaderboard">
            Sign in with passkey
          </a>
        </div>
      </Section>
    );
  const teams = (sc.teams ?? []).filter((t) => playing(t, sc));
  const ranked = [...teams].sort((a, b) => (b.real_money ?? 0) - (a.real_money ?? 0));
  const total = teams.reduce((s, t) => s + (t.real_money ?? 0), 0);
  const trades = teams.reduce((s, t) => s + (t.real_trades ?? 0), 0);
  const won = teams.reduce((s, t) => s + (t.real_won ?? 0), 0);
  const open = teams.reduce((s, t) => s + (t.real_open ?? 0), 0);
  const top = ranked[0];
  const leads = !!top && (top.real_money ?? 0) > 0 && (ranked.length < 2 || (top.real_money ?? 0) > (ranked[1].real_money ?? 0));
  const rows: Standing[] = ranked.map((t) => ({
    key: t.team,
    name: teamName(t.team),
    logo: t.team,
    value: t.real_money ?? 0,
    label: money(t.real_money ?? 0, sc.currency, true),
    detail: (t.real_trades ?? 0) === 0 && !t.real_open ? "No live trades yet" : `Won ${t.real_won ?? 0} of ${t.real_trades ?? 0} closed`,
    note: t.champion ? "Champion" : undefined,
  }));
  return (
    <div className="stack">
      <Section title="Live trading this season" meta={`${plural(trades, "closed trade")}`}>
        <div className="grid stats">
          <Stat label="Result" value={money(total, sc.currency, true)} tone={total} large />
          <Stat label="Won" value={`${won} of ${trades}`} sub={trades ? `${Math.round((100 * won) / trades)}% of closed trades` : "No closed trades yet"} />
          <Stat label="Open now" value={open} sub="Live trades still running" />
          <Stat
            label="Leading"
            value={leads ? <Named of={top.team} size={20}>{teamName(top.team)}</Named> : "No leader yet"}
            sub={leads ? money(top.real_money, sc.currency, true) : "Nobody is ahead on real money"}
          />
        </div>
      </Section>
      <Standings title="Standings" meta="Real money from each team's live trades" rows={rows} empty={<Empty>No teams yet.</Empty>} />
      <div className="grid two">
        {ranked.map((t, i) => (
          <TeamCard
            key={t.team}
            t={t}
            rank={i + 1}
            value={t.real_money ?? 0}
            ccy={sc.currency}
            curve={t.real_curve ?? []}
            record={
              (t.real_trades ?? 0) === 0
                ? "No live trades yet"
                : `Won ${t.real_won ?? 0} of ${plural(t.real_trades ?? 0, "live trade")}${t.real_open ? ` · ${t.real_open} open` : ""}`
            }
            leading={i === 0 && leads}
          />
        ))}
      </div>
    </div>
  );
}

function Paper({ sc }: { sc: Scorecard }) {
  const teams = (sc.teams ?? []).filter((t) => playing(t, sc));
  const bench = (sc.teams ?? []).filter((t) => t.kind === "benchmark" && t.team !== "baseline-rule");
  const ranked = [...teams].sort((a, b) => b.total - a.total);
  const leads = ranked.length > 0 && ranked[0].total > 0 && (ranked.length < 2 || ranked[0].total > ranked[1].total);
  const rows: Standing[] = ranked.map((t) => ({
    key: t.team,
    name: teamName(t.team),
    logo: t.team,
    value: t.total,
    label: money(t.total, sc.currency, true),
    detail: `Won ${t.won} of ${plural(t.settled, "trade")} · this week ${money(t.week, sc.currency, true)}`,
    note: t.champion ? "Champion" : undefined,
  }));
  return (
    <div className="stack">
      {teams.length === 0 ? (
        <Section title="Teams">
          <Empty hint="Results appear after the first rounds settle.">No paper results yet.</Empty>
        </Section>
      ) : (
        <>
          <Standings
            title="Standings"
            meta="What each team's ideas would have made, at the size the system trades"
            rows={rows}
            empty={<Empty>No teams yet.</Empty>}
          />
          <div className="grid two">
            {ranked.map((t, i) => (
              <TeamCard
                key={t.team}
                t={t}
                rank={i + 1}
                value={t.total}
                ccy={sc.currency}
                curve={t.curve ?? []}
                record={`Won ${t.won} of ${plural(t.settled, "paper trade")}${t.open ? ` · ${t.open} running` : ""} · picked ${plural(t.picked ?? 0, "time")}`}
                leading={i === 0 && leads}
              />
            ))}
          </div>
        </>
      )}
      <StrategyLeague teams={sc.teams as any} />
      <ExitVariants rows={sc.exit_variants} />
      {bench.length > 0 && (
        <Section title="Without AI, for comparison" meta="The same rounds, decided by simple rules" flush>
          <table className="table">
            <thead>
              <tr>
                <th>Comparison</th>
                <th className="r">Trades</th>
                <th className="r">Won</th>
                <th className="r">This week</th>
                <th className="r">Result</th>
              </tr>
            </thead>
            <tbody>
              {[...bench]
                .sort((a, b) => b.total - a.total)
                .map((t) => (
                  <tr key={t.team}>
                    <td>{teamName(t.team)}</td>
                    <td className="r num muted">{t.settled}</td>
                    <td className="r num muted">{t.won}</td>
                    <td className={`r num ${t.week > 0 ? "up" : t.week < 0 ? "down" : ""}`}>{money(t.week, sc.currency, true)}</td>
                    <td className={`r num ${t.total > 0 ? "up" : t.total < 0 ? "down" : ""}`}>{money(t.total, sc.currency, true)}</td>
                  </tr>
                ))}
            </tbody>
          </table>
        </Section>
      )}
    </div>
  );
}

type HumanStats = {
  channel: string;
  trades: number;
  closed: number;
  open: number;
  money: number;
  costs?: number;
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
  HUMAN_MANUAL: "My own ideas",
  HUMAN_AI_ASSISTED: "From AI ideas",
  HUMAN_UNCLASSIFIED: "Not classified yet",
};
const channelOrder = ["HUMAN_MANUAL", "HUMAN_AI_ASSISTED", "HUMAN_UNCLASSIFIED"];
const pct = (v?: number) => (v === undefined || v === null ? "—" : `${Math.round(v * 100)}%`);
const rOf = (c: HumanStats) => (c.r_trades ? `${c.cum_r > 0 ? "+" : c.cum_r < 0 ? "−" : ""}${Math.abs(c.cum_r).toFixed(2)}R` : "—");

// The owner's own trades: apart from the teams, added to them only in the
// account's total.
function Human({ sc }: { sc: Scorecard }) {
  const [b, setB] = useState<HumanBoard | null>(null);
  useEffect(() => {
    getJSON<HumanBoard>("/api/app/human").then(setB).catch(() => setB({ all: null as any, channels: null, trades: null }));
  }, []);
  if (!b)
    return (
      <Section title="My trades">
        <Loading />
      </Section>
    );
  if (!b.all || b.all.trades === 0)
    return (
      <Section title="My trades">
        <Empty hint="Trades you place yourself appear here, apart from the AI teams.">No trades of yours yet.</Empty>
      </Section>
    );
  const cur = b.trades?.find((t) => t.Currency)?.Currency || sc.currency;
  const ai = (sc.teams ?? []).filter((t) => playing(t, sc)).reduce((s, t) => s + (t.real_money ?? 0), 0);
  const all = b.all;
  const channels = [...(b.channels ?? [])].sort((x, y) => channelOrder.indexOf(x.channel) - channelOrder.indexOf(y.channel));
  const unclassified = channels.find((c) => c.channel === "HUMAN_UNCLASSIFIED")?.trades ?? 0;
  const won = all.win_rate !== undefined ? Math.round(all.win_rate * all.closed) : undefined;
  const parts = [
    { name: "My trades", v: all.money },
    { name: "AI live trades", v: ai },
  ];
  const maxPart = Math.max(...parts.map((p) => Math.abs(p.v)), 0);
  return (
    <div className="stack">
      <Section title="My trading" meta={`${plural(all.closed, "closed trade")}${all.open ? ` · ${all.open} open` : ""}`}>
        <div className="grid stats">
          <Stat label="Result" value={money(all.money, cur, true)} tone={all.money} sub={`After ${money(Math.abs(all.costs ?? 0), cur)} of spread, funding and fees`} large />
          <Stat label="Won" value={won !== undefined ? `${won} of ${all.closed}` : "—"} sub={`${pct(all.win_rate)} of closed trades`} />
          <Stat
            label="Per trade"
            value={all.expectancy === undefined ? "—" : money(all.expectancy, cur, true)}
            tone={all.expectancy}
            sub={`${rOf(all)} in risk multiples`}
          />
          <Stat label="Within your limits" value={pct(all.compliance_rate)} sub={`Worst dip ${money(-all.max_drawdown, cur)}`} />
        </div>
      </Section>

      <div className="grid main">
        <Section title="By source" meta="Where each trade's idea came from" flush>
          <table className="table">
            <thead>
              <tr>
                <th>Source</th>
                <th className="r">Closed</th>
                <th className="r">Won</th>
                <th className="r">Per trade</th>
                <th className="r">R</th>
                <th className="r">Within limits</th>
                <th className="r">Result</th>
              </tr>
            </thead>
            <tbody>
              {channels.map((c) => (
                <tr key={c.channel}>
                  <td>
                    {channelName[c.channel] ?? c.channel}
                    {c.open > 0 && <span className="faint"> · {c.open} open</span>}
                  </td>
                  <td className="r num muted">{c.closed}</td>
                  <td className="r num muted">{pct(c.win_rate)}</td>
                  <td className="r num muted">{c.expectancy === undefined ? "—" : money(c.expectancy, cur, true)}</td>
                  <td className="r num muted">{rOf(c)}</td>
                  <td className="r num muted">{pct(c.compliance_rate)}</td>
                  <td className={`r num ${c.money > 0 ? "up" : c.money < 0 ? "down" : ""}`}>{money(c.money, cur, true)}</td>
                </tr>
              ))}
              <tr className="total">
                <td>All my trades</td>
                <td className="r num">{all.closed}</td>
                <td className="r num">{pct(all.win_rate)}</td>
                <td className="r num">{all.expectancy === undefined ? "—" : money(all.expectancy, cur, true)}</td>
                <td className="r num">{rOf(all)}</td>
                <td className="r num">{pct(all.compliance_rate)}</td>
                <td className={`r num ${all.money > 0 ? "up" : all.money < 0 ? "down" : ""}`}>{money(all.money, cur, true)}</td>
              </tr>
            </tbody>
          </table>
          {unclassified > 0 && (
            <div className="section-body sub">
              {plural(unclassified, "trade")} not classified yet: tell the assistant whether it was your own idea or from an AI idea.
            </div>
          )}
        </Section>

        <Section title="The account" meta="Your trades and the AI's live trades">
          {parts.map((p) => (
            <div key={p.name} className="row" style={{ display: "block" }}>
              <div style={{ display: "flex", justifyContent: "space-between" }}>
                <span>{p.name}</span>
                <span className={`num ${p.v > 0 ? "up" : p.v < 0 ? "down" : ""}`}>{money(p.v, cur, true)}</span>
              </div>
              <div className="bar">
                <span className={p.v < 0 ? "hot" : ""} style={{ width: `${maxPart ? (100 * Math.abs(p.v)) / maxPart : 0}%` }} />
              </div>
            </div>
          ))}
          <div className="row">
            <span className="grow">
              <b>Together</b>
            </span>
            <b className={`num ${all.money + ai > 0 ? "up" : all.money + ai < 0 ? "down" : ""}`}>{money(all.money + ai, cur, true)}</b>
          </div>
          {all.intervention_trades > 0 && (
            <div className="sub">
              On {plural(all.intervention_trades, "trade")} from AI ideas, your handling made {all.intervention_r! >= 0 ? "+" : ""}
              {all.intervention_r}R against the AI's own paper trade.
            </div>
          )}
        </Section>
      </div>

      <Section title="Trades" meta={`${(b.trades ?? []).length} in total`} flush>
        <table className="table">
          <thead>
            <tr>
              <th>Opened</th>
              <th>Trade</th>
              <th>Source</th>
              <th>Limits</th>
              <th className="r">R</th>
              <th className="r">Result</th>
            </tr>
          </thead>
          <tbody>
            {(b.trades ?? []).map((t) => (
              <tr key={t.ID}>
                <td className="faint num nowrap">{new Date(t.OpenedAt).toLocaleDateString()}</td>
                <td className="nowrap">
                  {t.Direction === "SELL" ? "Sell" : "Buy"} {t.Epic} <span className="faint num">{t.Size.toLocaleString()}</span>
                  {(t.Notes ?? []).length > 0 && <div className="sub">{(t.Notes ?? []).map((n) => n.text).join(" · ")}</div>}
                </td>
                <td className={t.Channel === "HUMAN_UNCLASSIFIED" ? "faint" : "muted"}>{channelName[t.Channel] ?? t.Channel}</td>
                <td className={t.Compliance?.compliant === false ? "down" : "faint"}>
                  {t.Compliance?.compliant === false ? (t.Compliance.violations ?? []).join(", ") || "Outside limits" : "Within"}
                </td>
                <td className="r num muted">{t.R != null ? `${t.R > 0 ? "+" : t.R < 0 ? "−" : ""}${Math.abs(t.R).toFixed(2)}R` : "—"}</td>
                <td className={`r num ${t.Status === "closed" && t.PnL != null ? (t.PnL + t.Costs >= 0 ? "up" : "down") : "muted"}`}>
                  {t.Status === "closed" && t.PnL != null ? money(t.PnL + t.Costs, t.Currency || cur, true) : "Open"}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </Section>
    </div>
  );
}

// playing: the teams shown in the standings (in rule-only mode only the
// simple rule and ChatGPT trade; the stopped AI teams are hidden).
function playing(t: { team: string; kind?: string }, sc: { rule_only?: boolean } | null | undefined) {
  if (sc?.rule_only) return t.team === "baseline-rule" || t.team === "chatgpt";
  return (t.kind !== "benchmark" && t.kind !== "strategy") || t.team === "baseline-rule";
}
