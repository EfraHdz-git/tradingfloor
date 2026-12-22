import { useEffect, useRef, useState } from "react";
import { teamName } from "../api";
import { Selected } from "./world";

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
export default function Dialog({
  sel,
  team,
  money,
  onClose,
}: {
  sel: Selected;
  team?: TeamCard;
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
        {done && <div className="rpg-hint">▼</div>}
      </div>
    </div>
  );
}
