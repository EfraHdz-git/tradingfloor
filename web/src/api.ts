// Data from the TradingFloor server: JSON endpoints and the live event stream.
import { useEffect, useRef, useState } from "react";

export type Position = {
  deal_id: string;
  epic: string;
  name: string;
  direction: "BUY" | "SELL";
  size: number;
  entry: number;
  price: number;
  pnl: number;
  stop?: number;
  target?: number;
  progress: number; // -1 at the stop, 0 at entry, 1 at the target
  team: string;
  reason?: string;
  closes_at?: string;
  time_limit_removed?: boolean;
  opened: string;
};

export type Account = {
  currency: string;
  balance: number;
  equity: number;
  open_pnl: number;
  available: number;
  margin_used: number;
  updated_at: string;
  error?: string;
  positions: { deal_id: string; unrealized_pnl: number; bid: number; offer: number }[];
};

export type Spend = { provider: string; configured: boolean; spent_this_month_usd: number; monthly_budget_usd: number };

export type SeasonSummary = {
  season: number;
  started_at: string;
  rounds: number;
  rounds_running: number;
  live_rounds: number;
  live_usd: number;
  paper_usd: number;
  other_usd: number;
  total_usd: number;
  structure?: number;
  max_rounds: number;
  phase?: string;
  ended_at?: string;
  month: { provider: string; live_usd: number; paper_usd: number; other_usd: number }[];
};

export type ShadowScore = {
  pairs: number;
  value_r: number;
  hits: number;
  reviews: number;
  promotable: boolean;
  actions: { action: string; pairs: number; value_r: number; hits: number }[];
};

export type Interventions = {
  rounds: number;
  value_r: number;
  helped: number;
  hurt: number;
  recent: { round_id: string; epic: string; at: string; live_r: number; paper_r: number; value_r: number }[] | null;
};

export type RiskPolicy = {
  max_daily_loss_pct: number;
  max_margin_pct: number;
  max_aggregate_risk_pct: number;
  max_correlated_risk_pct?: number;
  max_pilot_drawdown_pct?: number;
  timezone?: string;
  instrument_sizes?: Record<string, number>;
  markets?: string[];
  entry_window_start?: string;
  entry_window_end?: string;
  max_risk_per_trade_pct?: number;
};

export type Dashboard = {
  policy?: RiskPolicy;
  shadow_manager?: ShadowScore | null;
  interventions?: Interventions | null;
  season?: SeasonSummary | null;
  account: Account;
  positions: Position[] | null;
  today: { realized?: number; trades?: number; error?: string };
  mode: string;
  in_entry_window: boolean;
  mode_reason?: string;
  ai_spend: Spend[];
  rounds_today: number;
};

export type LiveEvent = { type: string; at: string; data: any };

export class HttpError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

export async function getJSON<T>(path: string): Promise<T> {
  const r = await fetch(path, { credentials: "same-origin" });
  if (!r.ok) throw new HttpError(r.status, await r.text());
  return r.json();
}

// useStream listens to the live stream and calls onEvent for every event.
// The browser reconnects by itself after a drop.
export function useStream(onEvent: (e: LiveEvent) => void) {
  const cb = useRef(onEvent);
  cb.current = onEvent;
  const [connected, setConnected] = useState(false);
  useEffect(() => {
    const es = new EventSource("/api/app/stream");
    const handler = (m: MessageEvent) => {
      try {
        cb.current(JSON.parse(m.data));
      } catch {
        /* ignore a malformed event */
      }
    };
    const types = ["account", "agent.done", "round.started", "round.proposals", "round.decided", "position.opened",
      "position.closed", "position.update", "candidate", "scan", "evaluation"];
    types.forEach((t) => es.addEventListener(t, handler));
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);
    return () => es.close();
  }, []);
  return connected;
}

// money formats an amount in the account's currency, e.g. "MX$1,240.50".
export function money(v: number | undefined, currency = "MXN", sign = false): string {
  if (v === undefined || v === null || Number.isNaN(v)) return "—";
  const s = new Intl.NumberFormat("en-US", { style: "currency", currency, maximumFractionDigits: 2 }).format(Math.abs(v));
  if (!sign) return (v < 0 ? "−" : "") + s;
  return (v > 0 ? "+" : v < 0 ? "−" : "") + s;
}

export function ago(iso?: string): string {
  if (!iso) return "";
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  return `${Math.round(s / 3600)}h ago`;
}

export const teamColor = (t: string) =>
  ({ gemini: "var(--gemini)", openai: "var(--openai)", anthropic: "var(--anthropic)", chatgpt: "var(--chatgpt)" } as Record<string, string>)[t] ??
  "var(--benchmark)";

export const teamName = (t: string) =>
  ({ gemini: "Gemini", google: "Google", openai: "OpenAI", anthropic: "Anthropic", chatgpt: "ChatGPT", manual: "You",
    "baseline-rule": "Simple rule", "baseline-random": "Coin flip", "baseline-rule+check": "Rule + AI check",
    "baseline-rule+manager": "Rule + AI manager" } as Record<string, string>)[t] ?? t;

export type RoundStep = {
  team?: string;
  role: string;
  provider: string;
  model: string;
  effort?: string;
  status: string;
  at: string;
  latency_ms: number;
  cost_usd: number;
  summary: string;
  result?: string;
  decides?: boolean;
  error?: string;
};

export type RoundProposal = {
  id: string;
  team: string;
  kind: string;
  action: string;
  label?: string;
  winner?: boolean;
  committee_score?: number | null;
  judge_score?: number | null;
  paper_status?: string;
  exit_reason?: string;
  r?: number | null;
  valid?: boolean;
};

export type RoundInfo = {
  id: string;
  epic: string;
  trigger: string;
  status: string;
  winner_team?: string;
  live_status?: string;
  live_note?: string;
  live_r?: number | null;
  cost_usd: number;
  created_at: string;
};

export type RoundDetail = { round: RoundInfo; decider?: string; teams: string[] | null; steps: RoundStep[] | null; proposals: RoundProposal[] | null };
export type RoundSummary = RoundInfo;

// liveOutcome says in words what a round did with real money.
export function liveOutcome(status?: string, note?: string, r?: number | null): { label: string; why?: string } {
  const n = (note ?? "").toLowerCase();
  switch (status) {
    case "skipped":
      if (n.includes("paper-only setup")) return { label: "Paper only", why: "paper-only setup" };
      if (n.includes("already traded")) return { label: "Paper only", why: "already traded this market and direction today" };
      if (n.includes("entry range")) return { label: "Paper only", why: "the price moved away before the order" };
      if (n.includes("no proposal chosen")) return { label: "No trade", why: "no idea was picked" };
      return { label: "Paper only", why: note };
    case "refused":
      return { label: "Blocked by a limit", why: note };
    case "failed":
    case "unknown":
      return { label: "Order failed", why: note };
    case "awaiting_approval":
      return { label: "Waited for your passkey", why: note };
    case "candidate":
      return { label: "Waiting for its price" };
    case "open":
      return { label: "Live, open" };
    case "closed":
      return { label: r != null ? `Live, ${r > 0 ? "+" : r < 0 ? "−" : ""}${Math.abs(r).toFixed(2)}R` : "Live, closed" };
    case "interrupted":
      return { label: "Interrupted" };
  }
  return { label: status ? status : "—" };
}
