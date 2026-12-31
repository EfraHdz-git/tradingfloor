import { Suspense, lazy, useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Account, Dashboard, HttpError, LiveEvent, Position, ago, getJSON, money, teamName, useStream } from "../api";
import PositionCard from "../components/PositionCard";
// The trade chart carries the charting library: loaded when a trade is opened.
const TradeChart = lazy(() => import("../components/TradeChart"));
import { Board, CommitteePanel, CommitteeResults, RecentRounds, useScoreboard } from "../components/Rounds";
import { Standing, Standings } from "../components/Standings";
import { Named } from "../components/Logo";
import { SeasonEnd } from "../components/SeasonEnd";
import { StrategyLeague } from "../components/StrategyLeague";
import { LiveRound } from "../components/LiveRound";
import { useConfirm } from "../components/Modal";
import { Empty, Loading, PageHead, Section, Stat } from "../components/Section";

type Status = "loading" | "signin" | "forbidden" | "error" | "ok";

// The owner's money view: the Capital.com account in real time, open trades
// moving between stop and target, today's result and AI spend. Every state
// (loading, signed out, no access) keeps the same sections.
export default function DashboardPage() {
  const [d, setD] = useState<Dashboard | null>(null);
  const [acct, setAcct] = useState<Account | null>(null);
  const [positions, setPositions] = useState<Position[]>([]);
  // The open trade whose chart is shown next to the list.
  const [sel, setSel] = useState("");
  const chosen = positions.find((p) => p.deal_id === sel) ?? null;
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
        Live
      </button>
      <button className={view === "paper" ? "on" : ""} onClick={() => setView("paper")}>
        Paper
      </button>
    </div>
  );
  const ok = typeof board === "object" && board !== null ? board : null;
  const phase = d?.season?.phase || (ok ? ok.phase : "") || "";
  const ended = phase ? (
    <SeasonEnd
      season={d?.season?.season || (ok ? ok.season : 0)}
      phase={phase}
      rounds={d?.season?.rounds ?? (ok ? ok.rounds : 0)}
      owner={status === "ok"}
    />
  ) : null;
  const paper = (
    <div className="stack">
      <PaperSeason board={ok} season={d?.season ?? null} sc={sc} />
      <Standings
        title="Paper standings"
        meta="What each team's ideas would have made, at the size the system trades"
        rows={sc ? paperRows(ok, sc) : board === "error" ? [] : null}
        empty={<Empty>Couldn't load the standings right now.</Empty>}
      />
      <StrategyLeague teams={sc?.teams as any} />
      <div className="grid main">
        <RecentRounds board={board} limit={16} />
        <div className="stack top">
          <MonthSpend d={d} part="paper" />
          <CommitteeResults board={board} />
          <CommitteePanel board={board} />
        </div>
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
        {ended && <div style={{ marginBottom: 16 }}>{ended}</div>}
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
          <Section title="Live standings">{note}</Section>
          <Section title="Account">{note}</Section>
          <div className="grid main">
            <Section title="Open trades">{note}</Section>
            <Section title="AI spend this month, live trading">{note}</Section>
          </div>
        </div>
        )}
      </main>
    );
  }

  const ccy = acct.currency || "MXN";
  const marginPct = acct.equity > 0 ? (100 * acct.margin_used) / acct.equity : 0;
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
      {ended && <div style={{ marginBottom: 16 }}>{ended}</div>}
      {view === "paper" ? (
        paper
      ) : (
      <div className="stack">
        {d.season && (d.season.structure ?? 0) < 3 && !d.season.phase && <RuleOnlySwitch />}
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
        <div className={chosen ? "grid trade-view" : "grid main"}>
          <Section title="Open trades" meta={`${positions.length} open`}>
            {positions.length === 0 ? (
              <Empty hint="New trades appear here as soon as they open.">No open trades.</Empty>
            ) : (
              positions.map((p) => (
                <PositionCard
                  key={p.deal_id}
                  p={p}
                  currency={ccy}
                  onChanged={load}
                  selected={chosen?.deal_id === p.deal_id}
                  onSelect={() => setSel(chosen?.deal_id === p.deal_id ? "" : p.deal_id)}
                />
              ))
            )}
          </Section>
          {chosen ? (
            <Suspense fallback={<Section title="Chart"><Loading /></Section>}>
              <TradeChart p={chosen} onClose={() => setSel("")} />
            </Suspense>
          ) : (
            <MonthSpend d={d} part="live" />
          )}
        </div>
        {chosen && <MonthSpend d={d} part="live" />}
        <LiveRound />
        <LiveSeason d={d} sc={sc} board={ok} />
        <Standings
          title="Live standings"
          meta="Real money from each team's live trades"
          rows={sc ? liveRows(sc) : null}
          empty={<Empty hint="A team shows here once one of its picks trades live.">No live trades yet.</Empty>}
        />
        {d.interventions && d.interventions.rounds > 0 && <YourInterventions s={d.interventions} />}
        {(d.season?.structure ?? 0) >= 3 && d.shadow_manager && <TradeGuardianCard s={d.shadow_manager} />}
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

type TeamMoney = { team: string; kind?: string; champion?: boolean; total?: number; settled?: number; won?: number; real_money?: number; real_trades?: number; real_won?: number; real_open?: number };
type Scorecard = { rule_only?: boolean; currency: string; teams: TeamMoney[] | null; committee_money?: number; committee_settled?: number; committee_won?: number };

const usd = (v: number | undefined) => (v === undefined ? "—" : `$${v.toFixed(2)}`);
const plural = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;
const fmtR = (v: number) => `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;
const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
const since = (iso?: string, max?: number) =>
  [max ? `Ends after ${max} rounds` : "", iso ? `since ${day(iso)}` : ""].filter(Boolean).join(" · ") || undefined;

// RoundStat: the round count against the season's length, with a bar.
function RoundStat({ n, max, sub }: { n: number | undefined; max?: number; sub: string }) {
  const pct = n !== undefined && max ? Math.min(100, (100 * n) / max) : 0;
  return (
    <div>
      <Stat label="Round" value={n === undefined ? "—" : max ? <>{n} <span className="of">of {max}</span></> : n} sub={sub} large />
      {max ? (
        <div className="bar">
          <span style={{ width: `${pct}%` }} />
        </div>
      ) : null}
    </div>
  );
}

function liveRows(sc: Scorecard): Standing[] {
  return (sc.teams ?? [])
    .filter((t) => playing(t, sc))
    .map((t) => ({
      key: t.team,
      name: teamName(t.team),
      logo: t.team,
      value: t.real_money ?? 0,
      label: money(t.real_money ?? 0, sc.currency, true),
      detail:
        (t.real_trades ?? 0) === 0 && (t.real_open ?? 0) === 0
          ? "No live trades yet"
          : `Won ${t.real_won ?? 0} of ${t.real_trades ?? 0} closed${(t.real_open ?? 0) > 0 ? ` · ${t.real_open} open now` : ""}`,
      note: t.champion ? "Champion" : undefined,
    }));
}

function paperRows(b: Board | null, sc: Scorecard): Standing[] {
  return (sc.teams ?? [])
    .filter((t) => playing(t, sc))
    .map((t) => {
      const r = (b?.teams ?? []).find((x) => x.team === t.team);
      const parts = [
        `Won ${t.won ?? 0} of ${plural(t.settled ?? 0, "trade")}`,
        r ? fmtR(r.total_r) : "",
        r ? `${r.rounds_won} rounds won` : "",
        r ? `AI ${usd(r.cost_usd)}` : "",
      ].filter(Boolean);
      return {
        key: t.team,
        name: teamName(t.team),
        logo: t.team,
        value: t.total ?? 0,
        label: money(t.total ?? 0, sc.currency, true),
        detail: parts.join(" · "),
        note: t.champion ? "Champion" : undefined,
      };
    });
}

// The season at a glance on the live tab: round, who leads, the live result
// and what the AI calls behind live trades cost.
function LiveSeason({ d, sc, board }: { d: Dashboard; sc: Scorecard | null; board: Board | null }) {
  const s = d.season;
  const teams = (sc?.teams ?? []).filter((t) => playing(t, sc));
  const top = [...teams].sort((a, b) => (b.real_money ?? 0) - (a.real_money ?? 0))[0];
  const ccy = sc?.currency ?? "MXN";
  const total = teams.reduce((n, t) => n + (t.real_money ?? 0), 0);
  const closed = teams.reduce((n, t) => n + (t.real_trades ?? 0), 0);
  const won = teams.reduce((n, t) => n + (t.real_won ?? 0), 0);
  const num = s?.season || board?.season;
  return (
    <Section
      title={num ? `Season ${num}` : "Season"}
      meta={
        <>
          {since(s?.started_at || board?.started, s?.max_rounds || board?.max_rounds)}
          {s && !s.phase && <EndSeasonButton rounds={s.rounds} />}
        </>
      }
    >
      <div className="grid stats">
        <RoundStat
          n={s?.rounds}
          max={s?.max_rounds || board?.max_rounds}
          sub={`${d.rounds_today} today · ${s?.rounds_running ? `${s.rounds_running} running now` : "none running now"}`}
        />
        <Stat
          label="Leading live"
          value={top && (top.real_money ?? 0) > 0 ? <Named of={top.team} size={20}>{teamName(top.team)}</Named> : "No leader yet"}
          sub={top && (top.real_money ?? 0) > 0 ? `${money(top.real_money, ccy, true)} from ${plural(top.real_trades ?? 0, "trade")}` : "Nobody is ahead on real money"}
        />
        <Stat label="Live result" value={money(total, ccy, true)} tone={total} sub={`Won ${won} of ${closed} closed trades`} />
        <Stat
          label="AI spend, live trading"
          value={usd(s?.live_usd)}
          sub={s ? `${s.live_rounds} rounds traded live · ${usd(s.total_usd)} all AI this season` : "Unavailable"}
        />
      </div>
    </Section>
  );
}

// The season at a glance on the paper tab, in money: what the ideas would
// have made at the size the system trades (R, the risk multiple, beside it).
function PaperSeason({ board, season, sc }: { board: Board | null; season: Dashboard["season"] | null; sc: Scorecard | null }) {
  if (!board || !sc)
    return (
      <Section title="Season">
        <Loading />
      </Section>
    );
  const ccy = sc.currency;
  const teams = (sc.teams ?? []).filter((t) => playing(t, sc));
  const top = [...teams].sort((a, b) => (b.total ?? 0) - (a.total ?? 0))[0];
  const champ = teams.find((t) => t.champion)?.team;
  const ideas = (board.teams ?? []).reduce((n, t) => n + (t.cost_usd ?? 0), 0);
  const c = board.committee;
  const cm = sc.committee_money ?? 0;
  return (
    <Section title={`Season ${season?.season || board.season}`} meta={since(season?.started_at || board.started, season?.max_rounds || board.max_rounds)}>
      <div className="grid stats">
        <RoundStat
          n={season ? season.rounds : board.rounds}
          max={season?.max_rounds || board.max_rounds}
          sub={c ? `${c.settled_rounds} settled and judged` : "Settled rounds appear after a day"}
        />
        <Stat
          label="Leading on paper"
          value={top && (top.total ?? 0) > 0 ? <Named of={top.team} size={20}>{teamName(top.team)}</Named> : "No leader yet"}
          sub={top ? `${money(top.total ?? 0, ccy, true)} from ${plural(top.settled ?? 0, "trade")}${champ ? ` · champion ${teamName(champ)}` : ""}` : undefined}
        />
        <Stat
          label="Following the committee"
          value={money(cm, ccy, true)}
          tone={cm}
          sub={`Won ${sc.committee_won ?? 0} of ${plural(sc.committee_settled ?? 0, "pick")}${c ? ` · ${fmtR(c.committee_r)}` : ""}`}
        />
        <Stat
          label="AI spend, paper tests"
          value={usd(season ? season.paper_usd : ideas)}
          sub={season ? `This season · plus ${usd(season.other_usd)} scanning and reviews` : "Team ideas this season"}
        />
      </div>
    </Section>
  );
}

// This month's AI spend for one side, per provider. The bar is the
// provider's monthly budget: this side's share, then everything else.
function MonthSpend({ d, part }: { d: Dashboard | null; part: "live" | "paper" }) {
  const title = part === "live" ? "AI spend this month, live trading" : "AI spend this month, paper tests";
  if (!d || !d.season)
    return (
      <Section title={title}>
        <Empty hint="Only the account owner sees AI spend.">Available after sign-in.</Empty>
      </Section>
    );
  const split = d.season.month ?? [];
  const rows = d.ai_spend
    .filter((b) => b.configured)
    .map((b) => {
      const m = split.find((x) => x.provider === b.provider);
      const v = (part === "live" ? m?.live_usd : m?.paper_usd) ?? 0;
      return { b, m, v };
    });
  const total = rows.reduce((n, r) => n + r.v, 0);
  const scanning = split.reduce((n, m) => n + m.other_usd, 0);
  return (
    <Section title={title} meta={`${usd(total)} in total`}>
      {rows.map(({ b, m, v }) => {
        const budget = b.monthly_budget_usd;
        const mine = budget > 0 ? (100 * v) / budget : 0;
        const rest = budget > 0 ? (100 * Math.max(0, b.spent_this_month_usd - v)) / budget : 0;
        return (
          <div key={b.provider} className="row" style={{ display: "block" }}>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
              <Named of={b.provider}>{teamName(b.provider)}</Named>
              <span className="num">{usd(v)}</span>
            </div>
            <div className="bar split">
              <span className={mine + rest > 85 ? "hot" : ""} style={{ width: `${Math.min(100, mine)}%` }} />
              <span className="rest" style={{ width: `${Math.min(100 - Math.min(100, mine), rest)}%` }} />
            </div>
            <div className="sub">
              {part === "live" ? `Paper tests ${usd(m?.paper_usd ?? 0)}` : `Live trading ${usd(m?.live_usd ?? 0)}`} · scanning{" "}
              {usd(m?.other_usd ?? 0)} · {usd(b.spent_this_month_usd)} of ${budget.toFixed(0)} budget used
            </div>
          </div>
        );
      })}
      {part === "paper" && (
        <div className="row">
          <span className="grow">Scanning and reviews, all providers</span>
          <span className="num">{usd(scanning)}</span>
        </div>
      )}
    </Section>
  );
}

// EndSeasonButton ends the season at its current round count; the
// evaluation starts at the next pass.
function EndSeasonButton({ rounds }: { rounds: number }) {
  const [msg, setMsg] = useState("");
  const confirm = useConfirm();
  async function end() {
    if (
      !(await confirm({
        title: `End this season now, after ${rounds} rounds?`,
        body: "New rounds and live trades stop until you approve the next season. Open trades stay managed.",
        confirm: "End season",
        danger: true,
      }))
    )
      return;
    const r = await fetch("/api/app/season/end", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" });
    const data = await r.json().catch(() => ({}));
    setMsg(r.ok ? "Ending: the evaluation starts at the next pass" : data.error || `HTTP ${r.status}`);
  }
  return (
    <>
      <span className="sep">·</span>
      {msg ? <span>{msg}</span> : <button className="link-btn" onClick={end}>End season now</button>}
    </>
  );
}

// RuleOnlySwitch: the owner's passkey switches the season to rule-only trading.
function RuleOnlySwitch() {
  const [err, setErr] = useState("");
  async function go() {
    setErr("");
    const r = await fetch("/api/app/rule-only", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: "{}" });
    const data = await r.json().catch(() => ({}));
    if (r.ok && data.approval_url) window.location.href = data.approval_url;
    else setErr(data.error || `HTTP ${r.status}`);
  }
  return (
    <Section title="Switch to rule-only trading" meta="Your decision, with the passkey">
      <div className="muted">
        The AI teams stop. The screener rule trades live at your sizes for each market, at any market hour (the entry window is
        removed), with no risk-per-trade limit; the daily loss
        limit only stops new trades for the day. A shadow manager manages paper copies of the rule's trades so its calls can be judged.
        ChatGPT's entry orders and your manual trades go on as before.
      </div>
      <div className="actions">
        <button className="btn" onClick={go}>
          Switch with passkey
        </button>
      </div>
      {err && <div className="err">{err}</div>}
    </Section>
  );
}

const actionName: Record<string, string> = {
  closed_early: "Closed early",
  widened_stop: "Widened the stop",
  extended_time: "Extended the time",
  moved_stop: "Moved the stop",
  moved_target: "Moved the target",
  left_alone: "Left it alone",
};

const signedR = (v: number) => `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;

// YourInterventions: what the owner's changes to the rule's live exits were
// worth, against the rule's own paper trade of the same round.
function YourInterventions({ s }: { s: NonNullable<Dashboard["interventions"]> }) {
  return (
    <Section
      title="Your interventions"
      meta={`${s.rounds} ${s.rounds === 1 ? "round" : "rounds"} · ${s.helped} helped · ${s.hurt} hurt`}
      flush
    >
      <table className="table">
        <thead>
          <tr>
            <th>Market</th>
            <th className="r">Your result</th>
            <th className="r">Rule's paper</th>
            <th className="r">Value</th>
          </tr>
        </thead>
        <tbody>
          {(s.recent ?? []).map((i) => (
            <tr key={i.round_id}>
              <td>{i.epic}</td>
              <td className="r num muted">{signedR(i.live_r)}</td>
              <td className="r num muted">{signedR(i.paper_r)}</td>
              <td className={`r num ${i.value_r > 0 ? "up" : i.value_r < 0 ? "down" : ""}`}>{signedR(i.value_r)}</td>
            </tr>
          ))}
          <tr className="total">
            <td>All intervened rounds</td>
            <td />
            <td />
            <td className={`r num ${s.value_r > 0 ? "up" : s.value_r < 0 ? "down" : ""}`}>{signedR(s.value_r)}</td>
          </tr>
        </tbody>
      </table>
      <div className="section-body sub">
        A round counts when the live trade closed differently from the rule's untouched paper trade.
      </div>
    </Section>
  );
}

// TradeGuardianCard: the trade guardian's calls on the paper copies against
// leaving the rule's trades alone, by kind of call.
function TradeGuardianCard({ s }: { s: NonNullable<Dashboard["shadow_manager"]> }) {
  const r = (v: number) => `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`;
  return (
    <Section
      title="Trade guardian (paper)"
      meta={s.promotable ? "Proven: ready for your decision on live trades" : `Paper only · ${s.pairs} of 30 settled pairs needed`}
      flush
    >
      <table className="table">
        <thead>
          <tr>
            <th>Call</th>
            <th className="r">Settled</th>
            <th className="r">Helped</th>
            <th className="r">Value vs leaving it alone</th>
          </tr>
        </thead>
        <tbody>
          {s.actions.map((a) => (
            <tr key={a.action}>
              <td>{actionName[a.action] ?? a.action}</td>
              <td className="r num muted">{a.pairs}</td>
              <td className="r num muted">{a.pairs ? `${Math.round((100 * a.hits) / a.pairs)}%` : "—"}</td>
              <td className={`r num ${a.value_r > 0 ? "up" : a.value_r < 0 ? "down" : ""}`}>{a.pairs ? r(a.value_r) : "—"}</td>
            </tr>
          ))}
          <tr className="total">
            <td>All calls</td>
            <td className="r num">{s.pairs}</td>
            <td className="r num">{s.pairs ? `${Math.round((100 * s.hits) / s.pairs)}%` : "—"}</td>
            <td className={`r num ${s.value_r > 0 ? "up" : s.value_r < 0 ? "down" : ""}`}>{s.pairs ? r(s.value_r) : "—"}</td>
          </tr>
        </tbody>
      </table>
      <div className="section-body sub">
        It watches a paper copy of every rule trade and is asked only near the time limit or the stop; it can hold, extend the
        time once, widen the stop once or close. The live trade keeps its own stop and target. {s.reviews} reviews so far.
      </div>
    </Section>
  );
}

// playing: the teams shown in the standings (in rule-only mode only the
// simple rule and ChatGPT trade; the stopped AI teams are hidden).
function playing(t: { team: string; kind?: string }, sc: { rule_only?: boolean } | null | undefined) {
  if (sc?.rule_only) return t.team === "baseline-rule" || t.team === "chatgpt";
  return (t.kind !== "benchmark" && t.kind !== "strategy") || t.team === "baseline-rule";
}

