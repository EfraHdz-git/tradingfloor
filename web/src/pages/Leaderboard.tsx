import { useEffect, useState } from "react";
import { getJSON, money, teamName, useStream } from "../api";
import { Empty, Loading, PageHead, Section, Stat } from "../components/Section";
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
  const sub = "The AI teams compared on real money and on paper tests of every idea.";
  const meta = sc ? `${sc.rounds} rounds since ${new Date(sc.since).toLocaleDateString()}` : err ? "Unavailable" : "Loading";
  return (
    <main className="page">
      <PageHead title="Leaderboard" sub={sub} meta={meta} />
      <div className="tabs">
        <button className={tab === "real" ? "on" : ""} onClick={() => setTab("real")}>
          Real money
        </button>
        <button className={tab === "paper" ? "on" : ""} onClick={() => setTab("paper")}>
          Paper tests
        </button>
        {me?.owner && (
          <button className={tab === "human" ? "on" : ""} onClick={() => setTab("human")}>
            My trades
          </button>
        )}
      </div>
      {!sc || !me ? (
        <Section title={tab === "real" ? "Real money" : "Paper tests"}>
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
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark" && ((t.real_trades ?? 0) > 0 || (t.real_open ?? 0) > 0));
  const total = teams.reduce((s, t) => s + (t.real_money ?? 0), 0);
  const trades = teams.reduce((s, t) => s + (t.real_trades ?? 0), 0);
  const won = teams.reduce((s, t) => s + (t.real_won ?? 0), 0);
  return (
    <div className="stack">
      <Section title="All live trades" meta={`${trades} closed`}>
        <div className="grid stats">
          <Stat label="Result" value={money(total, sc.currency, true)} tone={total} large />
          <Stat label="Won" value={`${won} of ${trades}`} sub={trades ? `${Math.round((100 * won) / trades)}% of closed trades` : undefined} />
        </div>
      </Section>
      {teams.length === 0 ? (
        <Section title="By team">
          <Empty hint="Teams appear here once one of their picks trades live.">No live trades yet.</Empty>
        </Section>
      ) : (
        <div className="grid cards">
          {teams.map((t) => (
            <Section key={t.team} title={teamName(t.team)} meta={t.champion ? "Leading" : (t.real_open ?? 0) > 0 ? `${t.real_open} open now` : undefined}>
              <Stat label="Real money" value={money(t.real_money ?? 0, sc.currency, true)} tone={t.real_money ?? 0} />
              <div style={{ marginTop: 12 }}>
                <Sparkline values={t.real_curve ?? []} />
              </div>
              <div className="facts">
                <span>
                  Won <b>{t.real_won ?? 0}</b> of {t.real_trades ?? 0}
                </span>
                {(t.real_open ?? 0) > 0 && <span>{t.real_open} open now</span>}
              </div>
            </Section>
          ))}
        </div>
      )}
    </div>
  );
}

function Paper({ sc }: { sc: Scorecard }) {
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark");
  const bench = (sc.teams ?? []).filter((t) => t.kind === "benchmark");
  return (
    <div className="stack">
      {teams.length === 0 ? (
        <Section title="Teams">
          <Empty hint="Results appear after the first rounds settle.">No paper results yet.</Empty>
        </Section>
      ) : (
        <div className="grid cards">
          {teams.map((t) => (
            <PaperCard key={t.team} t={t} ccy={sc.currency} />
          ))}
        </div>
      )}
      {bench.length > 0 && (
        <>
          <div className="label" style={{ marginTop: 12 }}>
            Without AI, for comparison
          </div>
          <div className="grid cards">
            {bench.map((t) => (
              <PaperCard key={t.team} t={t} ccy={sc.currency} />
            ))}
          </div>
        </>
      )}
    </div>
  );
}

function PaperCard({ t, ccy }: { t: TeamMoney; ccy: string }) {
  return (
    <Section title={teamName(t.team)} meta={t.champion ? "Leading" : t.open > 0 ? `${t.open} running` : undefined}>
      <Stat
        label="Paper result"
        value={money(t.total, ccy, true)}
        tone={t.total}
        sub={
          <>
            This week <span className={t.week >= 0 ? "up" : "down"}>{money(t.week, ccy, true)}</span>
          </>
        }
      />
      <div style={{ marginTop: 12 }}>
        <Sparkline values={t.curve ?? []} />
      </div>
      <div className="facts">
        <span>
          Won <b>{t.won}</b> of {t.settled}
        </span>
        {t.kind !== "benchmark" && t.picked !== undefined && (
          <span>
            Picked <b>{t.picked}</b> {t.picked === 1 ? "time" : "times"}
          </span>
        )}
        {t.open > 0 && <span>{t.open} running</span>}
      </div>
    </Section>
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
  const autopilot = (sc.teams ?? []).filter((t) => t.kind !== "benchmark").reduce((s, t) => s + (t.real_money ?? 0), 0);
  return (
    <div className="stack">
      <Section title="Summary">
        <div className="grid stats">
          <Stat label="My trades" value={money(b.all.money, cur, true)} tone={b.all.money} large />
          <Stat label="AI live" value={money(autopilot, sc.currency, true)} tone={autopilot} />
          <Stat
            label="Account"
            value={money(b.all.money + autopilot, sc.currency, true)}
            tone={b.all.money + autopilot}
          />
        </div>
      </Section>
      <div className="grid cards">
        {[b.all, ...(b.channels ?? []).filter((c) => c.channel !== "HUMAN_UNCLASSIFIED" && c.trades < b.all.trades)].map((c) => (
          <Section key={c.channel} title={channelName[c.channel] ?? c.channel} meta={`${c.closed} closed${c.open ? `, ${c.open} open` : ""}`}>
            <Stat label="Result" value={money(c.money, cur, true)} tone={c.money} />
            <div className="facts">
              <span>
                Won <b>{pct(c.win_rate)}</b>
              </span>
              <span>
                Per trade <b>{c.expectancy === undefined ? "–" : money(c.expectancy, cur, true)}</b>
              </span>
              <span>
                Worst dip <b>{money(-c.max_drawdown, cur)}</b>
              </span>
              <span>
                <b>{c.r_trades ? `${c.cum_r >= 0 ? "+" : ""}${c.cum_r}R` : "No stops"}</b>
              </span>
              <span>
                Within limits <b>{pct(c.compliance_rate)}</b>
              </span>
              {c.intervention_trades > 0 && (
                <span>
                  Against the AI idea{" "}
                  <b>
                    {(c.intervention_r ?? 0) >= 0 ? "+" : ""}
                    {c.intervention_r}R
                  </b>
                </span>
              )}
            </div>
          </Section>
        ))}
      </div>
      <Section title="Trades" meta={`${(b.trades ?? []).length} in total`} flush>
        <table className="table">
          <thead>
            <tr>
              <th>Opened</th>
              <th>Trade</th>
              <th className="r">Result</th>
              <th>Source</th>
              <th>Notes</th>
            </tr>
          </thead>
          <tbody>
            {(b.trades ?? []).map((t) => (
              <tr key={t.ID}>
                <td className="faint num">{new Date(t.OpenedAt).toLocaleDateString()}</td>
                <td>
                  {t.Direction === "SELL" ? "Sell" : "Buy"} {t.Epic} <span className="faint num">{t.Size.toLocaleString()}</span>
                </td>
                <td className={`r num ${t.Status === "closed" && t.PnL != null ? ((t.PnL ?? 0) >= 0 ? "up" : "down") : "muted"}`}>
                  {t.Status === "closed" && t.PnL != null ? money(t.PnL + t.Costs, t.Currency || cur, true) : "Open"}
                </td>
                <td className="faint">{channelName[t.Channel]}</td>
                <td className="faint">
                  {t.Compliance?.compliant === false ? "Outside limits. " : ""}
                  {(t.Notes ?? []).map((n) => n.text).join(" · ")}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </Section>
    </div>
  );
}
