import { Suspense, lazy, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { getJSON, money, teamColor, teamName, useStream } from "../api";

const FloorView = lazy(() => import("../floor/FloorView"));

type TeamMoney = { team: string; kind: string; total: number; week: number; won: number; settled: number; champion?: boolean };
type Scorecard = { currency: string; teams: TeamMoney[] | null; rounds: number };

const STEPS = [
  { icon: "🔭", name: "Scout" },
  { icon: "🏢", name: "Teams" },
  { icon: "📋", name: "Judges" },
  { icon: "⚖️", name: "Committee" },
  { icon: "🚪", name: "Decision" },
];

export default function Landing() {
  const [sc, setSc] = useState<Scorecard | null>(null);
  const load = () => getJSON<Scorecard>("/api/app/scorecard").then(setSc).catch(() => {});
  useEffect(() => {
    load();
  }, []);
  useStream((e) => {
    if (e.type === "round.decided" || e.type === "position.closed") load();
  });
  const teams = (sc?.teams ?? []).filter((t) => t.kind !== "benchmark");
  const mcp = `${window.location.origin}/mcp`;
  return (
    <main>
      <section className="hero">
        <div className="hero-copy">
          <h1>
            Three AI teams.
            <br />
            One trade at a time.
          </h1>
          <p className="muted">Gemini, OpenAI and Anthropic compete live. Watch every decision.</p>
          <div style={{ display: "flex", gap: 10, marginTop: 22 }}>
            <Link className="btn" to="/app/floor">
              Watch the floor
            </Link>
            <Link className="btn ghost" to="/app/leaderboard">
              Leaderboard
            </Link>
          </div>
        </div>
        <Link to="/app/floor" className="hero-floor" aria-label="Open the floor">
          <span className="pill live hero-live">
            <span className="dot pulse" /> LIVE
          </span>
          <Suspense fallback={<div className="center faint">…</div>}>
            <FloorView preview height={300} />
          </Suspense>
        </Link>
      </section>

      <section className="page" style={{ paddingTop: 8 }}>
        <div className="grid strip">
          {teams.map((t) => (
            <Link key={t.team} to="/app/leaderboard" className="panel strip-card" style={{ borderTop: `2px solid ${teamColor(t.team)}` }}>
              <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                <span className="team" style={{ color: "var(--text)", fontWeight: 600 }}>
                  <i style={{ background: teamColor(t.team) }} />
                  {teamName(t.team)}
                </span>
                {t.champion && <span style={{ color: "var(--accent)" }}>★</span>}
              </div>
              <div className={`mid ${t.total >= 0 ? "up" : "down"}`} style={{ marginTop: 6 }}>
                {money(t.total, sc?.currency, true)}
              </div>
              <div className="faint" style={{ fontSize: 12 }}>
                {t.won}/{t.settled}
              </div>
            </Link>
          ))}
        </div>

        <div className="steps">
          {STEPS.map((s, i) => (
            <div key={s.name} className="step">
              <div className="step-icon">{s.icon}</div>
              <div className="step-name">{s.name}</div>
              {i < STEPS.length - 1 && <div className="step-arrow">→</div>}
            </div>
          ))}
        </div>

        <div className="grid guard">
          <div className="panel">
            <div className="guard-icon">🛡️</div>
            <strong>Hard risk limits</strong>
          </div>
          <div className="panel">
            <div className="guard-icon">🔑</div>
            <strong>Passkey for exceptions</strong>
          </div>
          <div className="panel">
            <div className="guard-icon">🔍</div>
            <strong>Every AI call screened</strong>
          </div>
        </div>

        <footer className="foot">
          <a href="/request-access">Request access</a>
          <span className="faint">·</span>
          <span className="mono faint">{mcp}</span>
          <span className="spacer" style={{ flex: 1 }} />
          <span className="faint">Not financial advice</span>
        </footer>
      </section>
    </main>
  );
}
