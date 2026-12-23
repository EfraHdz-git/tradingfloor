import { useEffect, useState } from "react";
import { FloorState } from "./world";

// The floor's heads-up display: today's date and time on the desk's clock,
// whether markets and the entry window are open, and the day's activity.
export default function Hud({ floor }: { floor: FloorState }) {
  const [now, setNow] = useState(new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 15_000);
    return () => clearInterval(t);
  }, []);
  const tz = floor.timezone || "America/Mexico_City";
  const date = new Intl.DateTimeFormat("en-GB", { timeZone: tz, weekday: "short", day: "2-digit", month: "short", year: "numeric" })
    .format(now)
    .toUpperCase();
  const time = new Intl.DateTimeFormat("en-GB", { timeZone: tz, hour: "2-digit", minute: "2-digit" }).format(now);
  let live = 0,
    paper = 0;
  for (const t of floor.teams) for (const p of t.positions ?? []) p.live ? live++ : paper++;
  const last = (floor.recent ?? []).find((r) => !r.running);
  const running = (floor.recent ?? []).filter((r) => r.running).length;
  const ago = last ? Math.max(0, Math.round((now.getTime() - new Date(last.at).getTime()) / 60000)) : 0;
  return (
    <div className="hud">
      <div className="hud-date">
        {date} <b>{time}</b> <span>CDMX</span>
      </div>
      <div className="hud-row">
        <span className={floor.markets_open ? "on" : "off"}>● MARKETS {floor.markets_open ? "OPEN" : "CLOSED"}</span>
        <span className={floor.in_entry_window ? "on" : "off"}>● {floor.in_entry_window ? "LOOKING FOR TRADES" : "NOT LOOKING"}</span>
      </div>
      <div className="hud-row">
        <span>
          ROUNDS <b>{floor.rounds_today ?? 0}</b>
        </span>
        <span>
          OPEN <b>{live + paper}</b>
          {live > 0 && <i> ({live} LIVE)</i>}
        </span>
        {running > 0 && <span className="on">▶ {running} RUNNING</span>}
      </div>
      {last && (
        <div className="hud-row">
          <span>
            LAST <b>{last.epic.replace("NATURALGAS", "NAT GAS").replace("OIL_CRUDE", "CRUDE")}</b> → {last.decision.replace("_", " ")}
            {ago > 0 && <i> · {ago < 60 ? `${ago}m` : `${Math.round(ago / 60)}h`}</i>}
          </span>
        </div>
      )}
    </div>
  );
}
