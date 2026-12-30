import { useEffect, useState } from "react";
import { getJSON, teamName } from "../api";
import { Named } from "./Logo";
import { Empty, Loading, Section } from "./Section";

// The public scoreboard (no sign-in): recent settled rounds and each team's
// paper results, in R (multiples of the risk at the initial stop).
type Round = { date: string; market: string; trigger: string; winner?: string; teams: Record<string, string> };
export type Team = { team: string; rounds_won: number; closed_paper: number; total_r: number; win_rate_pct: number; abstentions: number; cost_usd: number };
type Panel = { provider: string; model: string; rounds_it_decided: number; picks_r: number; no_trade_picks: number };
type Committee = { panel?: Panel[]; settled_rounds: number; picks: number; committee_r: number; random_pick_r: number; follow_champion_r: number; best_single_team_r: number };
export type Board = { season: number; started: string; max_rounds?: number; phase?: string; recent_rounds: Round[]; teams: Team[]; rounds: number; updated_at: string; committee?: Committee };

const COLS = ["anthropic", "openai", "gemini", "baseline-rule"];

export function useScoreboard() {
  const [b, setB] = useState<Board | null | "error">(null);
  useEffect(() => {
    getJSON<Board>("/scoreboard.json")
      .then(setB)
      .catch(() => setB("error"));
  }, []);
  return b;
}

function outcome(s: string | undefined) {
  if (!s) return <span className="faint">—</span>;
  if (s === "no trade") return <span className="faint">No trade</span>;
  const m = s.match(/^(BUY|SELL)\s+([+-]?\d+(?:\.\d+)?)R$/);
  if (!m) {
    const x = s.match(/^(BUY|SELL)\s+(.*)$/);
    return <span className="muted">{x ? `${x[1] === "BUY" ? "Buy" : "Sell"}, ${x[2]}` : s}</span>;
  }
  const r = parseFloat(m[2]);
  return (
    <span className="num">
      <span className="muted">{m[1] === "BUY" ? "Buy" : "Sell"} </span>
      <span className={r > 0 ? "up" : r < 0 ? "down" : ""}>
        {r > 0 ? "+" : r < 0 ? "−" : ""}
        {Math.abs(r).toFixed(2)}R
      </span>
    </span>
  );
}

const r = (v: number) => (
  <span className={`num ${v > 0 ? "up" : v < 0 ? "down" : ""}`}>
    {v > 0 ? "+" : v < 0 ? "−" : ""}
    {Math.abs(v).toFixed(2)}R
  </span>
);

export function RecentRounds({ board, limit = 12 }: { board: ReturnType<typeof useScoreboard>; limit?: number }) {
  if (board === null || board === "error")
    return (
      <Section title="Recent rounds">
        {board === null ? <Loading /> : <Empty hint="It will be back on the next visit.">Couldn't load the rounds right now.</Empty>}
      </Section>
    );
  const rows = (board.recent_rounds ?? []).slice(0, limit);
  return (
    <Section title="Recent rounds" meta={`${board.rounds} settled in total`} flush>
      {rows.length === 0 ? (
        <div className="section-body">
          <Empty hint="Rounds appear once settled and at least a day old.">No settled rounds yet.</Empty>
        </div>
      ) : (
        <div className="scroll-x">
          <table className="table tight">
            <thead>
              <tr>
                <th>Date</th>
                <th>Market</th>
                <th>Winner</th>
                {COLS.map((c) => (
                  <th key={c}>
                    <Named of={c} size={13}>{teamName(c)}</Named>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((x, i) => (
                <tr key={i}>
                  <td className="num muted nowrap">{x.date}</td>
                  <td className="nowrap">{x.market}</td>
                  <td className="nowrap">{x.winner ? <Named of={x.winner} size={14}>{teamName(x.winner)}</Named> : <span className="faint">None</span>}</td>
                  {COLS.map((c) => (
                    <td key={c} className="nowrap">
                      {outcome(x.teams[c])}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  );
}

export function TeamResults({ board }: { board: ReturnType<typeof useScoreboard> }) {
  if (board === null || board === "error")
    return (
      <Section title="Team results">
        {board === null ? <Loading /> : <Empty>Couldn't load the results right now.</Empty>}
      </Section>
    );
  const teams = [...(board.teams ?? [])].sort((a, b) => b.total_r - a.total_r);
  return (
    <Section title="Team results" meta="Paper trades, in R" flush>
      <table className="table">
        <thead>
          <tr>
            <th>Team</th>
            <th className="r">Won</th>
            <th className="r">Trades</th>
            <th className="r">Total</th>
          </tr>
        </thead>
        <tbody>
          {teams.map((t) => (
            <tr key={t.team}>
              <td>{teamName(t.team)}</td>
              <td className="r num muted">{t.rounds_won}</td>
              <td className="r num muted">{t.closed_paper}</td>
              <td className="r">{r(t.total_r)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Section>
  );
}

// Committee: the panel that picks one team's idea per round, against simple
// alternatives over the same settled rounds.
export function CommitteeResults({ board }: { board: ReturnType<typeof useScoreboard> }) {
  if (board === null || board === "error" || !board.committee)
    return (
      <Section title="Committee">
        {board === null ? <Loading /> : <Empty>No committee results yet.</Empty>}
      </Section>
    );
  const c = board.committee;
  const rows: [string, number][] = [
    ["Committee picks", c.committee_r],
    ["Random pick", c.random_pick_r],
    ["Follow the champion", c.follow_champion_r],
    ["Best single team", c.best_single_team_r],
  ];
  return (
    <Section title="Committee" meta={`${c.picks} picks in ${c.settled_rounds} rounds`}>
      {rows.map(([k, v]) => (
        <div className="row" key={k}>
          <span className="grow">{k}</span>
          {r(v)}
        </div>
      ))}
    </Section>
  );
}

// The models on the committee panel: how many rounds each one decided and
// what its picks made.
export function CommitteePanel({ board }: { board: ReturnType<typeof useScoreboard> }) {
  if (board === null || board === "error" || !board.committee?.panel?.length)
    return (
      <Section title="Committee panel">
        {board === null ? <Loading /> : <Empty>No panel results yet.</Empty>}
      </Section>
    );
  return (
    <Section title="Committee panel" meta="Rounds decided, picks in R" flush>
      <table className="table">
        <thead>
          <tr>
            <th>Model</th>
            <th className="r">Decided</th>
            <th className="r">Picks</th>
          </tr>
        </thead>
        <tbody>
          {board.committee.panel.map((m) => (
            <tr key={m.provider + m.model}>
              <td>
                <Named of={m.provider}>{teamName(m.provider)}</Named>
                <div className="faint mono" style={{ fontSize: 12 }}>
                  {m.model}
                </div>
              </td>
              <td className="r num muted">{m.rounds_it_decided}</td>
              <td className="r">{r(m.picks_r)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Section>
  );
}
