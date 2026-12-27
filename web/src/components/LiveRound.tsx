import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { LiveEvent, RoundSummary, getJSON, useStream } from "../api";
import { RoundFlow, useRound } from "./RoundFlow";


// LiveRound: when a round starts, the dashboard shows its flow as it runs;
// it stays until the page is left, then the round is in Rounds.
export function LiveRound() {
  const [id, setId] = useState<string | null>(null);
  useEffect(() => {
    getJSON<{ rounds: RoundSummary[] | null }>("/api/app/rounds")
      .then((x) => {
        const r = (x.rounds ?? []).find((r) => r.status === "running");
        if (r) setId(r.id);
      })
      .catch(() => {});
  }, []);
  useStream((e: LiveEvent) => {
    if (e.type === "round.started" && e.data?.round_id) setId(e.data.round_id);
  });
  const { d } = useRound(id);
  if (!id || !d) return null;
  const running = d.round.status === "running";
  return (
    <section className="section live-round">
      <div className="section-head">
        <h2>
          {running && <span className="pulse" />} {running ? "Round in progress" : "Round just decided"} · {d.round.epic}
        </h2>
        <span className="meta">
          <Link to={`/app/rounds/${d.round.id}`}>Open</Link>
        </span>
      </div>
      <div className="section-body">
        <RoundFlow d={d} compact />
      </div>
    </section>
  );
}
