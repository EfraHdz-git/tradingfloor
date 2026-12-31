import { useState } from "react";
import { Dashboard } from "../api";
import { Section } from "./Section";

// SizesCard: the owner's default size per market (the exact size the rule
// trades, and ChatGPT's default), changed with the passkey.
export function SizesCard({ p }: { p: NonNullable<Dashboard["policy"]> }) {
  const sizes = p.instrument_sizes ?? {};
  const markets = Array.from(new Set([...(p.markets ?? []), ...Object.keys(sizes)])).sort();
  const [vals, setVals] = useState<Record<string, string>>(() => Object.fromEntries(markets.map((m) => [m, sizes[m] != null ? String(sizes[m]) : ""])));
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const changed = markets.filter((m) => vals[m] !== "" && Number(vals[m]) !== (sizes[m] ?? NaN));

  async function save() {
    setErr("");
    const body: Record<string, number> = {};
    for (const m of changed) {
      const v = Number(vals[m]);
      if (!Number.isFinite(v) || v <= 0) return setErr(`${m}: the size must be more than 0`);
      body[m] = v;
    }
    if (Object.keys(body).length === 0) return setErr("Nothing changed.");
    setBusy(true);
    try {
      const r = await fetch("/api/app/sizes", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ sizes: body }) });
      const data = await r.json().catch(() => ({}));
      if (r.ok && data.approval_url) window.location.href = data.approval_url;
      else setErr(data.error || `HTTP ${r.status}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Default sizes" meta="Units per trade · used exactly by the rule">
      <div className="size-grid">
        {markets.map((m) => (
          <label key={m} className={`size-cell${changed.includes(m) ? " changed" : ""}`}>
            <span className="size-name">{m}</span>
            <input className="limit-input size-input" inputMode="decimal" value={vals[m]} placeholder="—" onChange={(e) => setVals({ ...vals, [m]: e.target.value })} />
          </label>
        ))}
      </div>
      <div className="sub" style={{ marginTop: 10 }}>
        The rule trades these sizes exactly, and ChatGPT's orders use them unless it gives its own size. Capital.com's smallest size and size steps are checked
        before the passkey.
      </div>
      <div className="actions">
        <button className="btn" disabled={busy || changed.length === 0} onClick={save}>
          {changed.length ? `Save ${changed.length} change${changed.length > 1 ? "s" : ""} with passkey` : "Save with passkey"}
        </button>
      </div>
      {err && <div className="err">{err}</div>}
    </Section>
  );
}
