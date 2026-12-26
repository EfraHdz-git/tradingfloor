import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Account, Dashboard, HttpError, LiveEvent, Position, ago, getJSON, money, teamName, useStream } from "../api";
import PositionCard from "../components/PositionCard";
import { CommitteePanel, CommitteeResults, RecentRounds, TeamResults, useScoreboard } from "../components/Rounds";
import { Empty, Loading, PageHead, Section, Stat } from "../components/Section";

type Status = "loading" | "signin" | "forbidden" | "error" | "ok";

// The owner's money view: the Capital.com account in real time, open trades
// moving between stop and target, today's result and AI spend. Every state
// (loading, signed out, no access) keeps the same sections.
export default function DashboardPage() {
  const [d, setD] = useState<Dashboard | null>(null);
  const [acct, setAcct] = useState<Account | null>(null);
  const [positions, setPositions] = useState<Position[]>([]);
  const [status, setStatus] = useState<Status>("loading");
  const [, tick] = useState(0);
  const board = useScoreboard();
  const [params, setParams] = useSearchParams();
  const [sc, setSc] = useState<Scorecard | null>(null);
  const loadSc = useCallback(() => {
    getJSON<Scorecard>("/api/app/scorecard").then(setSc).catch(() => setSc(null));
  }, []);
  useEffect(loadSc, [loadSc]);
  // Signed out, the paper results are what there is to see.
  const view = params.get("view") ?? (status === "signin" || status === "forbidden" ? "paper" : "live");
  const setView = (v: string) => setParams(v === "live" ? { view: "live" } : { view: v }, { replace: true });
  const tabs = (
    <div className="tabs">
      <button className={view === "live" ? "on" : ""} onClick={() => setView("live")}>
        Live trading
      </button>
      <button className={view === "paper" ? "on" : ""} onClick={() => setView("paper")}>
        Paper tests
      </button>
    </div>
  );
  const paper = (
    <div className="grid main">
      <RecentRounds board={board} limit={20} />
      <div className="stack">
        <TeamResults board={board} />
        <CommitteeResults board={board} />
        <CommitteePanel board={board} />
      </div>
    </div>
  );

  const load = useCallback(() => {
    getJSON<Dashboard>("/api/app/dashboard")
      .then((x) => {
        setD(x);
        setAcct(x.account);
        setPositions(x.positions ?? []);
        setStatus("ok");
      })
      .catch((e) => {
        if (e instanceof HttpError && e.status === 401) setStatus("signin");
        else if (e instanceof HttpError && e.status === 403) setStatus("forbidden");
        else setStatus("error");
      });
  }, []);
  useEffect(load, [load]);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, []);

  const connected = useStream((e: LiveEvent) => {
    if (e.type === "account") {
      const a = e.data as Account;
      setAcct(a);
      // Live money per trade; a new or closed trade reloads the list.
      setPositions((ps) => {
        if (ps.length !== (a.positions ?? []).length) {
          load();
          return ps;
        }
        return ps.map((p) => {
          const x = a.positions.find((q) => q.deal_id === p.deal_id);
          if (!x) return p;
          const price = p.direction === "SELL" ? x.offer : x.bid;
          return { ...p, pnl: x.unrealized_pnl, price, progress: progressOf(p, price) };
        });
      });
    }
    if (e.type === "position.opened" || e.type === "position.closed") {
      load();
      loadSc();
    }
  });

  const sub = "Live trading on your Capital.com account, and the paper tests of every idea.";
  if (status !== "ok" || !d || !acct) {
    const meta = status === "signin" ? "Signed out" : status === "forbidden" ? "No access" : status === "error" ? "Unavailable" : "Loading";
    const note =
      status === "signin" ? (
        <Empty hint="Unlock the dashboard to see it.">Available after sign-in.</Empty>
      ) : status === "forbidden" ? (
        <Empty>Only the account owner can see this.</Empty>
      ) : status === "error" ? (
        <Empty hint="It will try again on the next update.">Couldn't load this right now.</Empty>
      ) : (
        <Loading />
      );
    return (
      <main className="page">
        <PageHead title="Dashboard" sub={sub} meta={view === "paper" ? "Paper tests, settled rounds" : meta} />
        {tabs}
        {view === "paper" ? (
          paper
        ) : (
        <div className="stack">
          {status === "signin" && (
            <Section title="Sign in">
              <div className="muted">Use your passkey to unlock the account, open trades and AI spend. There is no password.</div>
              <div className="actions">
                <a className="btn" href="/signin?next=/app">
                  Sign in with passkey
                </a>
                <a className="btn secondary" href="/request-access">
                  Request access
                </a>
              </div>
              <div className="facts">
                <span>
                  Assistant connector (MCP) <b className="mono">{`${window.location.origin}/mcp`}</b>
                </span>
              </div>
            </Section>
          )}
          <Section title="Account">{note}</Section>
          <div className="grid main">
            <Section title="Open trades">{note}</Section>
            <Section title="AI spend this month">{note}</Section>
          </div>
          <Section title="Live results by team">{note}</Section>
        </div>
        )}
      </main>
    );
  }

  const ccy = acct.currency || "MXN";
  const marginPct = acct.equity > 0 ? (100 * acct.margin_used) / acct.equity : 0;
  const spend = d.ai_spend.filter((s) => s.configured);
  const spent = spend.reduce((t, s) => t + s.spent_this_month_usd, 0);
  const meta = (
    <>
      {d.mode === "LIVE" ? "Live trading" : d.mode === "PAPER" ? "Paper trading" : d.mode}
      <span className="sep">·</span>
      {d.in_entry_window ? "Entry window open" : "Entry window closed"}
      <span className="sep">·</span>
      {acct.error ? `Broker unreachable, last update ${ago(acct.updated_at)}` : `${connected ? "Live, updated" : "Updated"} ${ago(acct.updated_at)}`}
    </>
  );
  return (
    <main className="page">
      <PageHead title="Dashboard" sub={sub} meta={view === "paper" ? "Paper tests, settled rounds" : meta} />
      {tabs}
      {view === "paper" ? (
        paper
      ) : (
      <div className="stack">
        <Section title="Account" meta={ccy}>
          <div className="grid stats">
            <Stat label="Account value" value={money(acct.equity, ccy)} sub={`Balance ${money(acct.balance, ccy)}`} large />
            <Stat
              label="Open trades"
              value={money(acct.open_pnl, ccy, true)}
              tone={acct.open_pnl}
              sub={`${positions.length} open`}
            />
            <Stat
              label="Closed today"
              value={d.today.error ? "—" : money(d.today.realized, ccy, true)}
              tone={d.today.error ? undefined : d.today.realized ?? 0}
              sub={`${d.rounds_today} rounds today`}
            />
            <div>
              <Stat label="Free to trade" value={money(acct.available, ccy)} sub={`${marginPct.toFixed(0)}% of the account in use`} />
              <div className="bar">
                <span className={marginPct > 40 ? "hot" : ""} style={{ width: `${Math.min(100, marginPct)}%` }} />
              </div>
            </div>
          </div>
        </Section>

        <div className="grid main">
          <Section title="Open trades" meta={`${positions.length} open`}>
            {positions.length === 0 ? (
              <Empty hint="New trades appear here as soon as they open.">No open trades.</Empty>
            ) : (
              positions.map((p) => <PositionCard key={p.deal_id} p={p} currency={ccy} />)
            )}
          </Section>
          <Section title="AI spend this month" meta={spend.length ? `$${spent.toFixed(2)} in total` : undefined}>
            {spend.length === 0 ? (
              <Empty>No AI providers configured.</Empty>
            ) : (
              spend.map((s) => {
                const pct = s.monthly_budget_usd > 0 ? (100 * s.spent_this_month_usd) / s.monthly_budget_usd : 0;
                return (
                  <div key={s.provider} className="row" style={{ display: "block" }}>
                    <div style={{ display: "flex", justifyContent: "space-between" }}>
                      <span style={{ textTransform: "capitalize" }}>{s.provider}</span>
                      <span className="num muted">
                        ${s.spent_this_month_usd.toFixed(2)} <span className="faint">of ${s.monthly_budget_usd.toFixed(0)}</span>
                      </span>
                    </div>
                    <div className="bar">
                      <span className={pct > 85 ? "hot" : ""} style={{ width: `${Math.min(100, pct)}%` }} />
                    </div>
                  </div>
                );
              })
            )}
          </Section>
        </div>
        <LiveResults sc={sc} />
      </div>
      )}
    </main>
  );
}

function progressOf(p: Position, price: number): number {
  const sign = p.direction === "SELL" ? -1 : 1;
  const move = (price - p.entry) * sign;
  if (move >= 0 && p.target !== undefined && (p.target - p.entry) * sign > 0) return Math.min(1, move / ((p.target - p.entry) * sign));
  if (move < 0 && p.stop !== undefined && (p.entry - p.stop) * sign > 0) return Math.max(-1, move / ((p.entry - p.stop) * sign));
  return 0;
}

type TeamMoney = { team: string; kind?: string; champion?: boolean; real_money?: number; real_trades?: number; real_won?: number; real_open?: number };
type Scorecard = { currency: string; teams: TeamMoney[] | null };

// Live results by team: real money from the round winners' trades.
function LiveResults({ sc }: { sc: Scorecard | null }) {
  if (!sc)
    return (
      <Section title="Live results by team">
        <Loading />
      </Section>
    );
  const teams = (sc.teams ?? []).filter((t) => t.kind !== "benchmark").sort((a, b) => (b.real_money ?? 0) - (a.real_money ?? 0));
  const total = teams.reduce((s, t) => s + (t.real_money ?? 0), 0);
  const trades = teams.reduce((s, t) => s + (t.real_trades ?? 0), 0);
  return (
    <Section title="Live results by team" meta={`${trades} closed · ${money(total, sc.currency, true)} in total`} flush>
      {teams.length === 0 ? (
        <div className="section-body">
          <Empty hint="A team shows here once one of its picks trades live.">No live trades yet.</Empty>
        </div>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>Team</th>
              <th className="r">Closed trades</th>
              <th className="r">Won</th>
              <th className="r">Open now</th>
              <th className="r">Result</th>
            </tr>
          </thead>
          <tbody>
            {teams.map((t) => {
              const m = t.real_money ?? 0;
              return (
                <tr key={t.team}>
                  <td>
                    {teamName(t.team)}
                    {t.champion && <span className="faint"> · leading on paper</span>}
                  </td>
                  <td className="r num muted">{t.real_trades ?? 0}</td>
                  <td className="r num muted">{t.real_won ?? 0}</td>
                  <td className="r num muted">{t.real_open ?? 0}</td>
                  <td className={`r num ${m > 0 ? "up" : m < 0 ? "down" : ""}`}>{money(m, sc.currency, true)}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
    </Section>
  );
}
