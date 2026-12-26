import { useEffect, useState } from "react";
import { getJSON, teamName } from "../api";
import { Named } from "./Logo";
import { Empty, Loading, Section } from "./Section";

type Route = { provider: string; model: string; effort: string };
type Team = { name: string; discovery: Route; confirmation: Route; judge: Route; manager: Route };
type Review = {
  summary?: string;
  findings?: { topic: string; evidence: string; severity: string }[];
  recommendations?: { action: string; team: string; role: string; detail: string; confidence: string }[];
  sample_size_warning?: string;
};
type PlanOut = {
  summary?: string;
  evidence_quality?: string;
  teams?: { name: string; rationale: string }[];
  dropped?: { team: string; reason: string }[];
  tests_next_season?: string[];
  sample_size_warning?: string;
};
type Plan = {
  season: number;
  review_id?: string;
  review?: Review;
  plan?: PlanOut;
  teams?: Team[];
  committees?: Route[];
  rejected?: string[];
  attempts: number;
  error?: string;
  cost_usd: number;
};

const severity: Record<string, string> = { act: "Act on it", watch: "Watch", info: "Note" };

function RouteCell({ r }: { r: Route }) {
  return (
    <>
      <Named of={r.provider} size={14}>
        {r.model}
      </Named>
      <div className="faint" style={{ fontSize: 12 }}>
        {r.effort} effort
      </div>
    </>
  );
}

// SeasonEnd: shown at the top of the dashboard once a season has ended.
// While the evaluation runs it says what is happening; when it is ready the
// owner reads the review and the proposed lineup and starts the next season
// with the passkey.
export function SeasonEnd({ season, phase, rounds, owner }: { season: number; phase: string; rounds: number; owner: boolean }) {
  const [p, setP] = useState<Plan | null | "none">(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!owner) return;
    getJSON<Plan>("/api/app/season-end")
      .then(setP)
      .catch(() => setP("none"));
  }, [owner, phase]);

  async function start(choice: "proposed" | "current") {
    setErr("");
    setBusy(true);
    try {
      const r = await fetch("/api/app/season/next", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ choice }),
      });
      const data = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(data.error || `HTTP ${r.status}`);
      window.location.href = data.approval_url;
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  }

  const title = `Season ${season} has ended`;
  const intro = `It ended after ${rounds} rounds. No new rounds or live trades start; open trades are still managed by their teams.`;
  if (!owner)
    return (
      <Section title={title}>
        <div className="muted">{intro} The next season starts after the evaluation.</div>
      </Section>
    );
  if (p === null)
    return (
      <Section title={title}>
        <Loading />
      </Section>
    );
  const plan = p === "none" ? null : p;
  const reviewDone = !!plan?.review_id;
  const planDone = !!plan?.plan;
  if (phase !== "ready")
    return (
      <Section title={title} meta="Evaluation in progress">
        <div className="muted">{intro} The evaluation runs by itself, one step at each pass.</div>
        <div className="row" style={{ marginTop: 14 }}>
          <span className="grow">1. Season review: what worked, by team and role</span>
          <span className={reviewDone ? "up" : "faint"}>{reviewDone ? "Done" : "Running"}</span>
        </div>
        <div className="row">
          <span className="grow">2. Next season's lineup: the best models per role, mixed teams allowed</span>
          <span className={planDone ? "up" : "faint"}>{planDone ? "Done" : reviewDone ? "Running" : "Next"}</span>
        </div>
        <div className="row">
          <span className="grow">3. Your approval with the passkey</span>
          <span className="faint">Then</span>
        </div>
        {plan?.error && <div className="sub">Last attempt: {plan.error}. It retries at the next pass.</div>}
      </Section>
    );

  const rv = plan?.review ?? {};
  const po = plan?.plan ?? {};
  const why = (name: string) => po.teams?.find((t) => t.name === name)?.rationale;
  const usable = (plan?.teams?.length ?? 0) >= 2;
  return (
    <div className="stack">
      <Section title={title} meta={`Evaluation ready · AI cost $${(plan?.cost_usd ?? 0).toFixed(2)}`}>
        <div className="muted">{intro}</div>
        {rv.summary && (
          <>
            <div className="label" style={{ marginTop: 16 }}>
              Season review
            </div>
            <div style={{ marginTop: 4 }}>{rv.summary}</div>
          </>
        )}
        {(rv.findings ?? []).map((f, i) => (
          <div key={i} className="row" style={{ display: "block" }}>
            <div>
              <b>{f.topic}</b> <span className="faint">· {severity[f.severity] ?? f.severity}</span>
            </div>
            <div className="sub">{f.evidence}</div>
          </div>
        ))}
        {rv.sample_size_warning && <div className="sub">Sample size: {rv.sample_size_warning}</div>}
      </Section>

      <Section
        title={`Proposed lineup for season ${season + 1}`}
        meta={po.evidence_quality ? `Evidence quality: ${po.evidence_quality}` : undefined}
        flush
      >
        {!usable ? (
          <div className="section-body">
            <Empty hint={plan?.error}>The planner did not produce a usable lineup. You can start the next season with the current one.</Empty>
          </div>
        ) : (
          <>
            {po.summary && <div className="section-body" style={{ paddingBottom: 0 }}>{po.summary}</div>}
            <div className="scroll-x">
              <table className="table">
                <thead>
                  <tr>
                    <th>Team</th>
                    <th>Discovery</th>
                    <th>Confirmation</th>
                    <th>Judge</th>
                    <th>Manager</th>
                  </tr>
                </thead>
                <tbody>
                  {plan!.teams!.map((t) => (
                    <tr key={t.name}>
                      <td>
                        <b>{teamName(t.name)}</b>
                        {why(t.name) && <div className="sub">{why(t.name)}</div>}
                      </td>
                      <td><RouteCell r={t.discovery} /></td>
                      <td><RouteCell r={t.confirmation} /></td>
                      <td><RouteCell r={t.judge} /></td>
                      <td><RouteCell r={t.manager} /></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className="section-body">
              <div className="facts" style={{ marginTop: 0 }}>
                <span>
                  Committee{" "}
                  {(plan!.committees ?? []).map((c, i) => (
                    <b key={i} style={{ marginRight: 12 }}>
                      <Named of={c.provider} size={13}>{c.model}</Named>
                    </b>
                  ))}
                </span>
              </div>
              {(po.dropped ?? []).map((d) => (
                <div key={d.team} className="sub">
                  Dropped {teamName(d.team)}: {d.reason}
                </div>
              ))}
              {(po.tests_next_season ?? []).length > 0 && (
                <div className="sub">To test next season: {po.tests_next_season!.join("; ")}</div>
              )}
              {(plan!.rejected ?? []).length > 0 && <div className="sub">Not usable, left out: {plan!.rejected!.join("; ")}</div>}
              {po.sample_size_warning && <div className="sub">Sample size: {po.sample_size_warning}</div>}
            </div>
          </>
        )}
      </Section>

      <Section title={`Start season ${season + 1}`}>
        <div className="muted">
          Choose the lineup and confirm with your passkey. Rounds and live trades start again, in the current mode, with fresh
          standings. Teams that leave keep managing the trades they still have open.
        </div>
        <div className="actions">
          {usable && (
            <button className="btn" disabled={busy} onClick={() => start("proposed")}>
              Approve the proposed lineup
            </button>
          )}
          <button className={usable ? "btn secondary" : "btn"} disabled={busy} onClick={() => start("current")}>
            Keep the current lineup
          </button>
        </div>
        {err && <div className="err">{err}</div>}
      </Section>
    </div>
  );
}
