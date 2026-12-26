import { useCallback, useEffect, useState } from "react";
import { Account, Dashboard, HttpError, LiveEvent, Position, ago, getJSON, money, useStream } from "../api";
import PositionCard from "../components/PositionCard";

// The owner's money view: the Capital.com account in real time, open trades
// moving between stop and target, today's result and AI spend.
export default function DashboardPage() {
  const [d, setD] = useState<Dashboard | null>(null);
  const [acct, setAcct] = useState<Account | null>(null);
  const [positions, setPositions] = useState<Position[]>([]);
  const [status, setStatus] = useState<"loading" | "signin" | "forbidden" | "error" | "ok">("loading");
  const [, tick] = useState(0);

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
    if (e.type === "position.opened" || e.type === "position.closed") load();
  });

  if (status === "signin")
    return (
      <div className="center">
        <div>
          <div className="mid" style={{ marginBottom: 18 }}>Your money, live</div>
          <a className="btn" href="/signin?next=/app">Unlock with passkey</a>
          <div className="foot" style={{ justifyContent: "center", borderTop: 0, marginTop: 24 }}>
            <a href="/request-access">Request access</a>
            <span className="faint">·</span>
            <span className="mono faint">{`${window.location.origin}/mcp`}</span>
          </div>
        </div>
      </div>
    );
  if (status === "forbidden") return <div className="center muted">Only the account owner can see the dashboard.</div>;
  if (status === "error") return <div className="center muted">Couldn't load the dashboard. Retrying soon.</div>;
  if (!d || !acct) return <div className="center faint">Loading…</div>;

  const ccy = acct.currency || "MXN";
  const marginPct = acct.equity > 0 ? (100 * acct.margin_used) / acct.equity : 0;
  return (
    <main className="page">
      <div style={{ display: "flex", alignItems: "center", gap: 10, marginBottom: 16 }}>
        <span className={`pill ${d.mode === "LIVE" ? "live" : "paused"}`}>
          <span className="dot" /> {d.mode}
        </span>
        <span className="pill">{d.in_entry_window ? "Looking for trades" : "Not looking for new trades"}</span>
        <div className="spacer" style={{ flex: 1 }} />
        <span className="faint" style={{ fontSize: 12 }}>
          <span className={`dot ${connected ? "pulse" : ""}`} style={{ display: "inline-block", color: connected ? "var(--up)" : "var(--faint)", marginRight: 6 }} />
          {acct.error ? "broker unreachable · last good " : "updated "}
          {ago(acct.updated_at)}
        </span>
      </div>

      <section className="grid tiles">
        <div className="panel">
          <div className="label">Account value</div>
          <div className="big">{money(acct.equity, ccy)}</div>
          <div className="faint num" style={{ fontSize: 12 }}>balance {money(acct.balance, ccy)}</div>
        </div>
        <div className="panel">
          <div className="label">Open trades now</div>
          <div className={`mid ${acct.open_pnl >= 0 ? "up" : "down"}`}>{money(acct.open_pnl, ccy, true)}</div>
          <div className="faint" style={{ fontSize: 12 }}>{positions.length} open</div>
        </div>
        <div className="panel">
          <div className="label">Closed today</div>
          <div className={`mid ${(d.today.realized ?? 0) >= 0 ? "up" : "down"}`}>
            {d.today.error ? "—" : money(d.today.realized, ccy, true)}
          </div>
          <div className="faint" style={{ fontSize: 12 }}>{d.rounds_today} rounds today</div>
        </div>
        <div className="panel">
          <div className="label">Free to trade</div>
          <div className="mid">{money(acct.available, ccy)}</div>
          <div className="bar" style={{ marginTop: 10 }} title={`${marginPct.toFixed(0)}% of the account in use`}>
            <span style={{ width: `${Math.min(100, marginPct)}%`, background: marginPct > 40 ? "var(--down)" : "var(--accent)" }} />
          </div>
        </div>
      </section>

      <section className="grid two" style={{ marginTop: 16 }}>
        <div className="panel">
          <h3>Open trades</h3>
          {positions.length === 0 ? (
            <div className="empty">No open trades</div>
          ) : (
            positions.map((p) => <PositionCard key={p.deal_id} p={p} currency={ccy} />)
          )}
        </div>
        <div className="panel">
          <h3>AI spend this month</h3>
          {d.ai_spend
            .filter((s) => s.configured)
            .map((s) => {
              const pct = s.monthly_budget_usd > 0 ? (100 * s.spent_this_month_usd) / s.monthly_budget_usd : 0;
              return (
                <div key={s.provider} style={{ marginBottom: 14 }}>
                  <div style={{ display: "flex", justifyContent: "space-between", fontSize: 13 }}>
                    <span style={{ textTransform: "capitalize" }}>{s.provider}</span>
                    <span className="num muted">
                      ${s.spent_this_month_usd.toFixed(2)} <span className="faint">/ ${s.monthly_budget_usd.toFixed(0)}</span>
                    </span>
                  </div>
                  <div className="bar" style={{ marginTop: 6 }}>
                    <span style={{ width: `${Math.min(100, pct)}%`, background: pct > 85 ? "var(--down)" : "var(--accent)" }} />
                  </div>
                </div>
              );
            })}
        </div>
      </section>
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
