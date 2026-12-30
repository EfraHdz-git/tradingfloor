import { useCallback, useEffect, useRef, useState } from "react";
import { HttpError, LiveEvent, RoundDetail, RoundStep, getJSON, liveOutcome, teamName, useStream } from "../api";
import { Logo, Named } from "./Logo";
import { Empty, Loading, Section } from "./Section";

// useRound reads a round's flow, and reads it again each time one of its
// agents finishes (from the live stream), while it is running.
export function useRound(id: string | null) {
  const [d, setD] = useState<RoundDetail | null>(null);
  const [err, setErr] = useState<number | null>(null);
  const timer = useRef<number | null>(null);
  const load = useCallback(() => {
    if (!id) return;
    getJSON<RoundDetail>(`/api/app/rounds/${id}`)
      .then((x) => {
        setD(x);
        setErr(null);
      })
      .catch((e) => setErr(e instanceof HttpError ? e.status : 0));
  }, [id]);
  useEffect(() => {
    setD(null);
    load();
  }, [load]);
  const running = d?.round.status === "running";
  // A fallback poll while running, in case an event is missed.
  useEffect(() => {
    if (!running) return;
    const t = window.setInterval(load, 8000);
    return () => window.clearInterval(t);
  }, [running, load]);
  useStream((e: LiveEvent) => {
    if (!id || e.data?.round_id !== id) return;
    if (timer.current) window.clearTimeout(timer.current);
    timer.current = window.setTimeout(load, 500);
  });
  return { d, err, reload: load };
}

const stages = [
  { role: "discovery", label: "Discovery", what: "Finds the trade" },
  { role: "confirmation", label: "Confirmation", what: "Checks it" },
  { role: "judge", label: "Judge", what: "Grades the others" },
];

const clock = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
const secs = (ms: number) => (ms >= 1000 ? `${(ms / 1000).toFixed(1)} s` : `${ms} ms`);
const short = (s: string) => s.split(" · ")[0];

function stepOf(steps: RoundStep[], team: string, role: string) {
  let found: RoundStep | undefined;
  for (const s of steps) if (s.team === team && s.role === role) found = s;
  return found;
}

function Cell({ step, state }: { step?: RoundStep; state: "working" | "skip" | "idle" }) {
  if (step) {
    const tone =
      step.status !== "ok"
        ? "down"
        : step.result === "REJECT"
          ? "down"
          : step.result === "CONFIRM" || step.result === "ADJUST"
            ? "up"
            : "";
    return (
      <div className="flow-cell done" title={`${step.summary}\n${step.model}${step.effort ? ` · ${step.effort}` : ""} · ${secs(step.latency_ms)}`}>
        <div className={`flow-main ${tone}`}>{short(step.summary) || "Done"}</div>
        <div className="flow-sub">
          {step.model} · {secs(step.latency_ms)}
        </div>
      </div>
    );
  }
  if (state === "working")
    return (
      <div className="flow-cell working">
        <span className="pulse" /> Working
      </div>
    );
  return <div className="flow-cell idle">{state === "skip" ? "Not needed" : "—"}</div>;
}

// RoundFlow: the round as a board (teams by stage) and a timeline.
export function RoundFlow({ d, compact }: { d: RoundDetail; compact?: boolean }) {
  const steps = d.steps ?? [];
  const props = d.proposals ?? [];
  const running = d.round.status === "running";
  const teams = d.teams ?? [];
  const teamProp = (t: string) => props.find((p) => p.team === t && (p.kind === "team" || p.kind === "" || p.kind === "rule"));
  const allProposed = teams.every((t) => {
    const disc = stepOf(steps, t, "discovery");
    if (!disc) return t === "baseline-rule" || t === "chatgpt";
    return disc.result === "NONE" || !!stepOf(steps, t, "confirmation");
  });
  const committees = steps.filter((s) => s.role === "committee");
  const stateOf = (t: string, role: string): "working" | "skip" | "idle" => {
    if (t === "baseline-rule") return "skip";
    const disc = stepOf(steps, t, "discovery");
    if (role === "discovery") return running ? "working" : "idle";
    if (role === "confirmation") {
      if (disc?.result === "NONE") return "skip";
      return running && disc ? "working" : "idle";
    }
    if (role === "judge") return running && allProposed && committees.length === 0 ? "working" : "idle";
    return "idle";
  };
  const winner = d.round.winner_team;
  const outcome = (t: string) => {
    const p = teamProp(t);
    if (!p) return "—";
    if (p.action === "NONE") return "No trade";
    const r = p.r;
    switch (p.paper_status) {
      case "closed":
        return r != null ? `Closed ${r > 0 ? "+" : r < 0 ? "−" : ""}${Math.abs(r).toFixed(2)}R` : "Closed";
      case "open":
        return "Open on paper";
      case "waiting":
        return "Waiting for entry";
      case "missed":
        return "Entry missed";
    }
    return p.valid === false ? "Invalid" : "—";
  };
  const timeline = [...steps].filter((s) => s.role !== "evaluator");
  if (d.round.trigger === "chatgpt_direct") {
    const p = props.find((x) => x.team === "chatgpt");
    return (
      <Section title="ChatGPT trade" meta="Direct, outside rounds">
        <div className="muted">
          ChatGPT's own setup: {p ? `${p.action === "BUY" ? "Buy" : "Sell"} ${d.round.epic}` : d.round.epic}, traded at its own entry and
          size like your manual trades. No round, confirmer or committee.
        </div>
        <div className="facts">
          <span>
            Live <b>{d.round.live_status || "paper only"}</b>
          </span>
          {d.round.live_note && <span>{d.round.live_note}</span>}
          {p?.paper_status && (
            <span>
              Paper <b>{outcome("chatgpt")}</b>
            </span>
          )}
        </div>
      </Section>
    );
  }
  return (
    <div className="stack">
      <div className="scroll-x flow-wrap">
        <table className="table flow">
          <thead>
            <tr>
              <th>Team</th>
              {stages.map((s) => (
                <th key={s.role}>
                  {s.label}
                  <div className="faint flow-what">{s.what}</div>
                </th>
              ))}
              <th>
                Committee<div className="faint flow-what">Picks one</div>
              </th>
              <th>
                Result<div className="faint flow-what">Paper or live</div>
              </th>
            </tr>
          </thead>
          <tbody>
            {teams.map((t) => {
              const p = teamProp(t);
              const isWinner = winner === t;
              return (
                <tr key={t} className={isWinner ? "flow-winner" : ""}>
                  <td className="nowrap">
                    <Named of={t} size={16}>
                      <b>{teamName(t)}</b>
                    </Named>
                    {p?.label && <div className="flow-sub">Blind label {p.label}</div>}
                  </td>
                  {t === "baseline-rule" ? (
                    <>
                      <td>
                        <div className="flow-cell done">
                          <div className="flow-main">{p ? (p.action === "NONE" ? "No trade" : p.action === "BUY" ? "Buy" : "Sell") : "—"}</div>
                          <div className="flow-sub">Simple rule, no AI</div>
                        </div>
                      </td>
                      <td>
                        <Cell state="skip" />
                      </td>
                      <td>
                        <Cell state="skip" />
                      </td>
                    </>
                  ) : (
                    stages.map((s) => (
                      <td key={s.role}>
                        <Cell step={stepOf(steps, t, s.role)} state={stateOf(t, s.role)} />
                      </td>
                    ))
                  )}
                  <td>
                    <div className="flow-cell">
                      <div className={`flow-main ${isWinner ? "accent" : ""}`}>
                        {isWinner ? "Picked" : p?.committee_score != null ? `Score ${p.committee_score.toFixed(1)}` : running ? "—" : "Not picked"}
                      </div>
                    </div>
                  </td>
                  <td>
                    <div className="flow-cell">
                      <div className="flow-main">{outcome(t)}</div>
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      <div className={compact ? "grid main" : "grid main"}>
        <Section title="Decision" meta={running ? "In progress" : d.round.status === "interrupted" ? "Interrupted" : "Decided"}>
          {committees.length === 0 ? (
            running ? (
              <Empty hint="The pick is made once the teams have proposed and been confirmed.">Waiting for the decision.</Empty>
            ) : (
              winner === "baseline-rule" ? (
                <Empty hint="Rule-only trading: no AI teams; the screener rule's signal is the trade, at your size.">
                  The simple rule's signal was traded.
                </Empty>
              ) : (
                <Empty hint="From season 2 there is no committee: the champion's confirmed idea is the pick.">
                  {winner ? "The champion's idea was picked." : "The champion had no confirmed idea this round."}
                </Empty>
              )
            )
          ) : (
            committees.map((c, i) => (
              <div key={i} className="row" style={{ display: "block" }}>
                <div style={{ display: "flex", justifyContent: "space-between", gap: 12 }}>
                  <Named of={c.provider} size={14}>
                    <span className="mono" style={{ fontSize: 12.5 }}>
                      {c.model}
                    </span>
                  </Named>
                  <span className={c.decides ? "accent" : "faint"}>{c.decides ? "Decides" : "Shadow"}</span>
                </div>
                <div className="sub">{c.summary}</div>
              </div>
            ))
          )}
          {d.round.status === "interrupted" && (
            <div className="row" style={{ display: "block" }}>
              <b>Interrupted</b>
              <div className="sub">The round was cut off before the committee decided (the service restarted). Nothing was traded.</div>
            </div>
          )}
          {!running && d.round.status !== "interrupted" && (
            <div className="row" style={{ display: "block" }}>
              <b>{winner ? `${teamName(winner)}'s idea won` : "No trade this round"}</b>
              <div className="sub">
                {d.round.live_status
                  ? (() => {
                      const o = liveOutcome(d.round.live_status, d.round.live_note, d.round.live_r);
                      return `${o.label}${o.why ? `: ${o.why}` : ""}`;
                    })()
                  : winner
                    ? "Paper only (no live order for this round)"
                    : "Every idea is still tracked on paper"}
              </div>
            </div>
          )}
        </Section>
        <Section title="Timeline" meta={`${steps.length} steps · $${d.round.cost_usd.toFixed(3)}`} flush>
          {timeline.length === 0 ? (
            <div className="section-body">{running ? <Loading /> : <Empty>No steps recorded.</Empty>}</div>
          ) : (
            <div className="timeline">
              {timeline.map((s, i) => (
                <div key={i} className="tl-row">
                  <span className="tl-time num">{clock(s.at)}</span>
                  <Logo of={s.team || s.provider} size={14} />
                  <span className="tl-text">
                    <b>
                      {s.team ? teamName(s.team) : "Committee"} {s.team ? s.role : ""}
                    </b>{" "}
                    <span className={s.status !== "ok" ? "down" : "muted"}>{s.summary}</span>
                    <span className="faint"> · {secs(s.latency_ms)}</span>
                  </span>
                </div>
              ))}
              {running && (
                <div className="tl-row">
                  <span className="tl-time" />
                  <span className="pulse" />
                  <span className="tl-text faint">Working…</span>
                </div>
              )}
            </div>
          )}
        </Section>
      </div>
    </div>
  );
}
