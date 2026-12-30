import { useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { HttpError, LiveEvent, RoundSummary, ago, getJSON, liveOutcome, teamName, useStream } from "../api";
import { Named } from "../components/Logo";
import { RoundFlow, useRound } from "../components/RoundFlow";
import { Empty, Loading, PageHead, Section } from "../components/Section";

const when = (iso: string) =>
  new Date(iso).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

// Rounds: the latest rounds; open one to replay its flow, or watch it live.
export default function RoundsPage() {
  const { id } = useParams();
  return id ? <RoundPage id={id} /> : <RoundList />;
}

function RoundList() {
  const [rs, setRs] = useState<RoundSummary[] | null>(null);
  const [err, setErr] = useState<number | null>(null);
  const [onlyLive, setOnlyLive] = useState(true);
  const load = () =>
    getJSON<{ rounds: RoundSummary[] | null }>("/api/app/rounds")
      .then((x) => setRs(x.rounds ?? []))
      .catch((e) => setErr(e instanceof HttpError ? e.status : 0));
  useEffect(() => {
    load();
  }, []);
  useStream((e: LiveEvent) => {
    if (e.type === "round.started" || e.type === "round.decided") load();
  });
  const sub = "Every round, step by step: what each team proposed, how it was checked and graded, and what the committee picked.";
  if (err === 401 || err === 403)
    return (
      <main className="page">
        <PageHead title="Rounds" sub={sub} meta={err === 401 ? "Signed out" : "No access"} />
        <Section title="Rounds">
          <Empty hint="Only the account owner can see the rounds step by step.">Available after sign-in.</Empty>
          <div className="actions">
            <a className="btn" href="/signin?next=/app/rounds">
              Sign in with passkey
            </a>
          </div>
        </Section>
      </main>
    );
  const running = (rs ?? []).filter((r) => r.status === "running").length;
  const shown = (rs ?? []).filter((r) => !onlyLive || r.status === "running" || ["open", "closed", "candidate"].includes(r.live_status ?? ""));
  return (
    <main className="page">
      <PageHead title="Rounds" sub={sub} meta={rs ? (running ? `${running} running now` : `${rs.length} latest`) : "Loading"} />
      <div className="tabs">
        <button className={onlyLive ? "on" : ""} onClick={() => setOnlyLive(true)}>
          Live trades
        </button>
        <button className={!onlyLive ? "on" : ""} onClick={() => setOnlyLive(false)}>
          All rounds
        </button>
      </div>
      <Section title={onlyLive ? "Rounds that traded live" : "Latest rounds"} meta="Open one to see its flow" flush>
        {!rs ? (
          <div className="section-body">
            <Loading />
          </div>
        ) : shown.length === 0 ? (
          <div className="section-body">
            <Empty hint={onlyLive ? "Switch to All rounds to see the ones that stayed on paper." : undefined}>
              {onlyLive ? "No live trades among the latest rounds." : "No rounds yet."}
            </Empty>
          </div>
        ) : (
          <table className="table rounds-list">
            <thead>
              <tr>
                <th>Started</th>
                <th>Market</th>
                <th>Found by</th>
                <th>Winner</th>
                <th>Real money</th>
                <th className="r">AI cost</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r) => (
                <tr key={r.id} className={r.status === "running" ? "flow-winner" : ""}>
                  <td className="nowrap">
                    <Link to={`/app/rounds/${r.id}`}>{when(r.created_at)}</Link>
                    {r.status === "running" && (
                      <span className="faint">
                        {" "}
                        · <span className="pulse" /> running
                      </span>
                    )}
                  </td>
                  <td className="nowrap">
                    <Link to={`/app/rounds/${r.id}`}>{r.epic}</Link>
                  </td>
                  <td className="muted">{r.trigger === "chatgpt_direct" ? "ChatGPT, direct" : r.trigger}</td>
                  <td className="nowrap">
                    {r.winner_team ? (
                      <Named of={r.winner_team} size={14}>
                        {teamName(r.winner_team)}
                      </Named>
                    ) : (
                      <span className="faint">{r.status === "running" ? "—" : r.status === "interrupted" ? "Interrupted" : "No trade"}</span>
                    )}
                  </td>
                  <td className="muted">
                    {(() => {
                      const o = liveOutcome(r.live_status, r.live_note, r.live_r);
                      return (
                        <>
                          {o.label}
                          {o.why && <div className="sub">{o.why}</div>}
                        </>
                      );
                    })()}
                  </td>
                  <td className="r num muted">${r.cost_usd.toFixed(3)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Section>
    </main>
  );
}

function RoundPage({ id }: { id: string }) {
  const { d, err } = useRound(id);
  const running = d?.round.status === "running";
  return (
    <main className="page">
      <PageHead
        title={d ? `Round · ${d.round.epic}` : "Round"}
        sub={
          <>
            <Link to="/app/rounds">All rounds</Link>
            {d && (
              <span className="faint">
                {" "}
                · started {when(d.round.created_at)} ({ago(d.round.created_at)}) · found by {d.round.trigger}
              </span>
            )}
          </>
        }
        meta={
          d ? (
            running ? (
              <>
                <span className="pulse" /> Running live
              </>
            ) : d.round.status === "interrupted" ? (
              "Interrupted"
            ) : (
              "Decided"
            )
          ) : err ? (
            "Unavailable"
          ) : (
            "Loading"
          )
        }
      />
      {d ? (
        <RoundFlow d={d} />
      ) : (
        <Section title="Round">
          {err === 404 ? <Empty>No such round.</Empty> : err ? <Empty>Couldn't load this round.</Empty> : <Loading />}
        </Section>
      )}
    </main>
  );
}
