import { useEffect, useRef, useState } from "react";
import { teamName } from "../api";
import { FloorState, Selected, Ticker } from "./world";

export type TeamCard = { team: string; total: number; won: number; settled: number; currency?: string; champion?: boolean };

// What each character says when clicked, in the voice of an old RPG.
function line(s: Selected): string {
  const t = s.team ? teamName(s.team).toUpperCase() : "";
  switch (s.role) {
    case "trader":
      return "BUY! SELL! I just shout and wave slips. The AI teams do the thinking upstairs.";
    case "scout":
      return "From up here I watch all 11 markets. When something moves, I call the courier.";
    case "strategist":
      return "Every 4 hours I read the big picture: trend, bias and the levels that matter.";
    case "discovery":
      return `I'm ${t}'s analyst. I look at the market and decide: buy, sell, wait for a level, or stay out.`;
    case "confirmation":
      return `I'm ${t}'s sceptic. Every idea gets my red pen before it leaves this floor.`;
    case "recheck":
      return `I watch ${t}'s waiting setups. When price reaches the entry, I check the idea again.`;
    case "judge":
      return "I grade the other teams' ideas without knowing whose they are.";
    case "manager":
      return `I trade for ${t}. Once a position is open, I decide when to hold, protect or close it.`;
    case "committee":
      return "Three of us vote every round. One vote counts, and whose it is rotates.";
    case "evaluator":
      return "I audit every decision before the result is known. No team grades itself.";
    case "inspector":
      return "Vertex AI sent me. I grade the winning decision of every round.";
    case "reviewer":
      return "Every Sunday I explain who made money, who didn't, and why.";
    case "visitor":
      return "I bring the setups you send me from the chat. They compete like everyone else.";
    case "courier":
      return `I carry this round's ticket: ${s.model}. Follow me to the decision.`;
  }
  return "...";
}

// Dialog is TradeLab's RPG dialog box: the text types itself; a click
// finishes it, the next click closes.
const short = (e: string) => e.replace("NATURALGAS", "NAT GAS").replace("OIL_CRUDE", "CRUDE");
const hhmm = (iso?: string) =>
  iso ? new Intl.DateTimeFormat("en-GB", { timeZone: "America/Mexico_City", hour: "2-digit", minute: "2-digit" }).format(new Date(iso)) : "--";
const arrow = (r: string) => (r === "trending_up" ? "▲" : r === "trending_down" ? "▼" : r === "range" ? "↔" : r === "volatile" ? "≋" : "·");

// Findings: what the scout, the strategists and the pit know right now.
function Findings({ sel, floor, tickers }: { sel: Selected; floor: FloorState | null; tickers: Ticker[] }) {
  if (!floor) return null;
  if (sel.role === "scout") {
    const hits = floor.scan?.hits ?? [];
    return (
      <div className="rpg-find">
        <div className="rpg-find-head">
          LAST SCAN {hhmm(floor.scan?.at)} · {hits.length} FLAGGED · {floor.rounds_today ?? 0} ROUNDS TODAY
        </div>
        {hits.length === 0 && <div className="rpg-find-row faint">{floor.scan?.note ? floor.scan.note.toUpperCase() : "NOTHING FLAGGED"}</div>}
        {hits.slice(0, 5).map((h) => (
          <div key={h.epic} className="rpg-find-row">
            <b>{short(h.epic)}</b>
            <span>{h.reason}</span>
            {h.picked && <em>ROUND</em>}
          </div>
        ))}
      </div>
    );
  }
  if (sel.role === "strategist") {
    const rs = floor.regimes ?? [];
    return (
      <div className="rpg-find">
        <div className="rpg-find-head">
          REGIME VIEW {hhmm(floor.regime_at)}
          {floor.regime_by && <> · BY {floor.regime_by.split("/")[0].toUpperCase()}</>}
        </div>
        <div className="rpg-grid">
          {rs.slice(0, 12).map((r) => (
            <div key={r.epic} className={`rpg-find-row ${r.bias}`}>
              <b>{short(r.epic)}</b>
              <span>
                {arrow(r.regime)} {r.regime.replace("_", " ").toUpperCase()} · {r.bias.toUpperCase()}
              </span>
            </div>
          ))}
        </div>
      </div>
    );
  }
  if (sel.role === "trader" && tickers.length) {
    const movers = [...tickers].filter((t) => t.bid).sort((a, b) => Math.abs(b.change_pct) - Math.abs(a.change_pct)).slice(0, 4);
    return (
      <div className="rpg-find">
        <div className="rpg-find-head">BIGGEST MOVES TODAY</div>
        {movers.map((t) => (
          <div key={t.epic} className={`rpg-find-row ${t.change_pct >= 0 ? "bullish" : "bearish"}`}>
            <b>{short(t.epic)}</b>
            <span>
              {t.change_pct >= 0 ? "+" : ""}
              {t.change_pct.toFixed(2)}%
            </span>
          </div>
        ))}
      </div>
    );
  }
  return null;
}

export default function Dialog({
  sel,
  team,
  floor,
  tickers,
  money,
  onClose,
}: {
  sel: Selected;
  team?: TeamCard;
  floor: FloorState | null;
  tickers: Ticker[];
  money: (v: number | undefined, c?: string, sign?: boolean) => string;
  onClose: () => void;
}) {
  const full = line(sel);
  const [shown, setShown] = useState("");
  const timer = useRef<ReturnType<typeof setInterval> | null>(null);
  useEffect(() => {
    setShown("");
    let i = 0;
    timer.current = setInterval(() => {
      i++;
      setShown(full.slice(0, i));
      if (i >= full.length && timer.current) clearInterval(timer.current);
    }, 22);
    return () => {
      if (timer.current) clearInterval(timer.current);
    };
  }, [sel.key, full]);
  const done = shown.length >= full.length;
  const click = () => {
    if (!done) {
      if (timer.current) clearInterval(timer.current);
      setShown(full);
    } else onClose();
  };
  const name = sel.role === "trader" ? "FLOOR TRADER" : `${sel.title.toUpperCase()}${sel.team ? " · " + teamName(sel.team).toUpperCase() : ""}`;
  return (
    <div className="rpg-overlay" onClick={click}>
      <div className="rpg-box" onClick={(e) => (e.stopPropagation(), click())}>
        <div className="rpg-head">
          <span className="rpg-name">{name}</span>
          {team?.champion && <span className="rpg-tag gold">★ CHAMPION</span>}
        </div>
        <p className="rpg-text">
          {shown}
          {!done && <span className="rpg-cursor">_</span>}
        </p>
        {done && (sel.model || team) && sel.role !== "trader" && sel.role !== "courier" && (
          <div className="rpg-stats">
            {sel.model && (
              <div>
                <span>MODEL</span>
                <b>{sel.model}</b>
              </div>
            )}
            {sel.effort && (
              <div>
                <span>EFFORT</span>
                <b>{sel.effort.toUpperCase()}</b>
              </div>
            )}
            {team && (
              <>
                <div>
                  <span>TEAM IF REAL</span>
                  <b className={team.total >= 0 ? "up" : "down"}>{money(team.total, team.currency, true)}</b>
                </div>
                <div>
                  <span>WON</span>
                  <b>
                    {team.won}/{team.settled}
                  </b>
                </div>
              </>
            )}
          </div>
        )}
        {done && <Findings sel={sel} floor={floor} tickers={tickers} />}
        {done && <div className="rpg-hint">▼</div>}
      </div>
    </div>
  );
}
