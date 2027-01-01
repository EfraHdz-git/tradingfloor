import { useState } from "react";
import { Dashboard } from "../api";
import { useConfirm } from "./Modal";
import { Section } from "./Section";

// The browser's time zone, e.g. America/Mexico_City.
const myZone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

// offsetMin: how many minutes the zone is ahead of UTC at the instant t.
function offsetMin(zone: string, t: number): number {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: zone, hourCycle: "h23", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit",
  }).formatToParts(new Date(t));
  const n = (k: string) => Number(parts.find((p) => p.type === k)?.value);
  return (Date.UTC(n("year"), n("month") - 1, n("day"), n("hour"), n("minute")) - Math.floor(t / 60000) * 60000) / 60000;
}

// convert turns today's HH:MM in one zone into HH:MM in another (DST-correct
// for today).
export function convert(hhmm: string, from: string, to: string): string {
  const [h, m] = hhmm.split(":").map(Number);
  if (!Number.isFinite(h) || !Number.isFinite(m)) return "";
  const now = new Date();
  const guess = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate(), h, m);
  let t = guess - offsetMin(from, guess) * 60000;
  t = guess - offsetMin(from, t) * 60000; // second pass settles a DST edge
  return new Intl.DateTimeFormat("en-GB", { timeZone: to, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date(t));
}

const modeText: Record<string, string> = {
  LIVE: "Trading live",
  PAPER: "Paper only: no real orders, paper tests running",
  PAUSED: "Paused: no new trades",
};

// TradingScheduleCard: pause or resume the autopilot, and the hours it may
// open trades, entered in the owner's own time zone. The server stores the
// window with that zone and checks it there; UTC is shown for reference.
export function TradingScheduleCard({ d }: { d: Dashboard }) {
  const p = d.policy!;
  const savedZone = p.timezone || "America/Mexico_City";
  const hasWindow = !!(p.entry_window_start && p.entry_window_end);
  const [allHours, setAllHours] = useState(!hasWindow);
  const [start, setStart] = useState(hasWindow ? convert(p.entry_window_start!, savedZone, myZone) : "09:00");
  const [end, setEnd] = useState(hasWindow ? convert(p.entry_window_end!, savedZone, myZone) : "17:00");
  const [mode, setMode] = useState(d.mode);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const confirm = useConfirm();

  async function send(path: string, body: unknown) {
    setErr("");
    setBusy(true);
    try {
      const r = await fetch(path, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) return setErr(data.error || `HTTP ${r.status}`);
      if (data.approval_url) window.location.href = data.approval_url;
      else if (data.mode) setMode(data.mode);
    } finally {
      setBusy(false);
    }
  }
  function saveWindow() {
    if (allHours) return send("/api/app/trading/schedule", { start: "", end: "", timezone: myZone });
    if (!start || !end) return setErr("Pick a start and an end time.");
    if (start === end) return setErr("Start and end can't be the same.");
    send("/api/app/trading/schedule", { start, end, timezone: myZone });
  }

  const saved = hasWindow
    ? `${p.entry_window_start} to ${p.entry_window_end} (${savedZone})` +
      (savedZone !== myZone ? `, ${convert(p.entry_window_start!, savedZone, myZone)} to ${convert(p.entry_window_end!, savedZone, myZone)} your time` : "")
    : "All market hours";
  const overnight = !allHours && start > end;

  return (
    <Section title="Trading schedule" meta={`Your time zone: ${myZone}`}>
      <div className="row sched-row">
        <span className="grow">
          {modeText[mode] ?? mode}
          {mode === "PAUSED" && d.mode_reason && (
            <span className="sub" style={{ display: "block" }}>
              {d.mode_reason}
            </span>
          )}
        </span>
        <span className="actions sched-btns" style={{ margin: 0 }}>
          {mode !== "LIVE" && (
            <button className="btn" disabled={busy} onClick={() => send("/api/app/trading/resume", { mode: "LIVE" })}>
              Resume live, with passkey
            </button>
          )}
          {mode !== "PAPER" && (
            <button
              className="btn secondary"
              disabled={busy}
              onClick={async () => {
                if (
                  await confirm({
                    title: "Switch to paper only?",
                    body: "No new real trades. The rule, the strategies and Tori's trend lines keep trading on paper. Open real trades stay open with their stops and targets. Going back to live needs your passkey.",
                    confirm: "Paper only",
                  })
                )
                  send("/api/app/trading/paper", {});
              }}
            >
              Paper only
            </button>
          )}
          {mode !== "PAUSED" && (
            <button
              className="btn secondary"
              disabled={busy}
              onClick={async () => {
                if (
                  await confirm({
                    title: "Pause everything now?",
                    body: "No new trades at all, real or paper. Open trades stay open with their stops and targets. Resuming needs your passkey.",
                    confirm: "Pause everything",
                    danger: true,
                  })
                )
                  send("/api/app/trading/pause", {});
              }}
            >
              Pause everything
            </button>
          )}
        </span>
      </div>
      <div className="sub">
        Paper only stops real orders but keeps every paper test running. Pause stops everything. Both take effect at once; going live needs your passkey.
      </div>

      <div className="row" style={{ marginTop: 16 }}>
        <span className="grow">
          Trading hours
          <span className="sub" style={{ display: "block" }}>
            Now: {saved}
            {d.in_entry_window ? " · open now" : " · closed now"}
          </span>
        </span>
      </div>
      <label className="row" style={{ cursor: "pointer" }}>
        <input type="radio" checked={allHours} onChange={() => setAllHours(true)} />
        <span className="grow">All market hours (Sunday evening to Friday, broker hours)</span>
      </label>
      <label className="row sched-row" style={{ cursor: "pointer" }}>
        <input type="radio" checked={!allHours} onChange={() => setAllHours(false)} />
        <span className="grow">Only between</span>
        <input className="limit-input time-input" type="time" value={start} disabled={allHours} onChange={(e) => setStart(e.target.value)} />
        <span>and</span>
        <input className="limit-input time-input" type="time" value={end} disabled={allHours} onChange={(e) => setEnd(e.target.value)} />
      </label>
      {!allHours && start && end && (
        <div className="sub">
          Your time ({myZone}): {start} to {end}
          {overnight ? ", overnight" : ""} · server time (UTC): {convert(start, myZone, "UTC")} to {convert(end, myZone, "UTC")} today.
          Stored in your time zone, so daylight saving never shifts it. Broker hours and the daily maintenance break still apply.
        </div>
      )}
      <div className="actions">
        <button className="btn" disabled={busy} onClick={saveWindow}>
          Save hours with passkey
        </button>
      </div>
      {err && <div className="err">{err}</div>}
    </Section>
  );
}
