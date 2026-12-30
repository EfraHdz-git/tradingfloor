import { useState } from "react";
import { Dashboard } from "../api";
import { Section } from "./Section";

const limitFields: { key: string; label: string; what: string }[] = [
  { key: "max_daily_loss_pct", label: "Daily loss limit", what: "no new trades after today's losses reach it" },
  { key: "max_margin_pct", label: "Margin limit", what: "asks for your passkey past this share of the account in margin" },
  { key: "max_aggregate_risk_pct", label: "Open risk limit", what: "all open trades' loss at their stops" },
  { key: "max_correlated_risk_pct", label: "Same-direction risk limit", what: "trades that move together" },
  { key: "max_pilot_drawdown_pct", label: "Pilot drawdown pause", what: "pauses everything after this fall from the start" },
];

// RiskLimitsCard: the owner's portfolio limits, changed with the passkey
// (0 turns a limit off). Sizes are always the owner's.
export function RiskLimitsCard({ p }: { p: NonNullable<Dashboard["policy"]> }) {
  const [vals, setVals] = useState<Record<string, string>>(() =>
    Object.fromEntries(limitFields.map((f) => [f.key, String((p as any)[f.key] ?? 0)])),
  );
  const [err, setErr] = useState("");
  async function save() {
    setErr("");
    const body: Record<string, number> = {};
    for (const f of limitFields) {
      const v = Number(vals[f.key]);
      if (!Number.isFinite(v) || v < 0 || v > 100) return setErr(`${f.label}: 0 to 100`);
      if (v !== ((p as any)[f.key] ?? 0)) body[f.key] = v;
    }
    if (Object.keys(body).length === 0) return setErr("Nothing changed.");
    const r = await fetch("/api/app/risk-limits", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
    const data = await r.json().catch(() => ({}));
    if (r.ok && data.approval_url) window.location.href = data.approval_url;
    else setErr(data.error || `HTTP ${r.status}`);
  }
  return (
    <Section title="Risk limits" meta="0 turns a limit off · your sizes are always used">
      {limitFields.map((f) => (
        <div key={f.key} className="row limit-row">
          <span className="grow">
            {f.label}
            <span className="sub" style={{ display: "block" }}>
              {f.what}
            </span>
          </span>
          <span className="num">
            <input
              className="limit-input"
              inputMode="decimal"
              value={vals[f.key]}
              onChange={(e) => setVals({ ...vals, [f.key]: e.target.value })}
            />{" "}
            %
          </span>
        </div>
      ))}
      <div className="actions">
        <button className="btn" onClick={save}>
          Save with passkey
        </button>
      </div>
      {err && <div className="err">{err}</div>}
    </Section>
  );
}
