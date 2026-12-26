import type { ReactNode } from "react";
import { Logo } from "./Logo";
import { Loading, Section } from "./Section";

export type Standing = {
  key: string;
  name: string;
  logo?: string; // team or provider whose mark goes before the name
  value: number; // what the ranking is by
  label: string; // the value, formatted
  detail: ReactNode; // the record under the name
  note?: string; // e.g. "Champion"
};

// Standings: a ranked leaderboard. Position, team and record, a bar from zero
// (right for gains, left for losses) and the result. The leader is marked
// only when it is ahead of everyone else.
export function Standings({ title, meta, rows, empty }: { title: string; meta?: ReactNode; rows: Standing[] | null; empty: ReactNode }) {
  if (rows === null)
    return (
      <Section title={title}>
        <Loading />
      </Section>
    );
  const sorted = [...rows].sort((a, b) => b.value - a.value);
  const max = Math.max(...sorted.map((r) => Math.abs(r.value)), 0);
  const leads = sorted.length > 0 && sorted[0].value > 0 && (sorted.length === 1 || sorted[0].value > sorted[1].value);
  return (
    <Section title={title} meta={meta} flush>
      {sorted.length === 0 ? (
        <div className="section-body">{empty}</div>
      ) : (
        sorted.map((r, i) => {
          const w = max > 0 ? (50 * Math.abs(r.value)) / max : 0;
          return (
            <div key={r.key} className={`stand-row${i === 0 && leads ? " lead" : ""}`}>
              <div className="stand-rank">{i + 1}</div>
              <div className="stand-who">
                <div className="stand-name">
                  {r.logo !== undefined && <Logo of={r.logo} size={18} />}
                  {r.name}
                  {i === 0 && leads && <span className="stand-note">Leading</span>}
                  {r.note && <span className="stand-note">{r.note}</span>}
                </div>
                <div className="stand-detail">{r.detail}</div>
              </div>
              <div className="dbar" aria-hidden="true">
                {r.value !== 0 && <span className={r.value > 0 ? "pos" : "neg"} style={{ width: `${w}%` }} />}
              </div>
              <div className={`stand-value ${r.value > 0 ? "up" : r.value < 0 ? "down" : ""}`}>{r.label}</div>
            </div>
          );
        })
      )}
    </Section>
  );
}
