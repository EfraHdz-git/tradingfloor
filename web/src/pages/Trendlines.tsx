import { useEffect, useMemo, useState } from "react";
import { HttpError, getJSON } from "../api";
import { Empty, Loading, PageHead, Section } from "../components/Section";

// Tori Trades' trend line strategy (4-hour chart, paper only): the A+ lines
// it watches on each market, the breaks and the trades they opened.

type Line = {
  side: "resistance" | "support";
  kind: "trend" | "safety";
  t1: string;
  p1: number;
  t2: string;
  p2: number;
  slope_per_bar: number;
  taps: string[];
  days: number;
  grade: string;
  now: number;
  gap_atr: number;
  key: string;
};
type Setup = {
  direction: string;
  line: Line;
  safety?: Line;
  break_at: string;
  break_close: number;
  stop: number;
  stop_how: string;
  target: number;
  target_how: string;
  why: string;
};
type Market = { last_close: number; last_bar: string; lines: Line[] | null; break?: Setup; error?: string };
type Trade = {
  id: string;
  tf: string;
  epic: string;
  action: string;
  entry: number;
  stop: number;
  target: number;
  status: string;
  exit?: number;
  exit_reason?: string;
  r?: number;
  opened_at: string;
  closed_at?: string;
  why: string;
  setup?: Setup;
};
type Watch = { updated: string; markets: Record<string, Market> };
type TF = { id: string; label: string; strategy: string; title: string };
type Board = { watches: Record<string, Watch>; timeframes: TF[]; trades: Trade[]; rules: string[] };
type Bar = { t: string; o: number; h: number; l: number; c: number };
type Chart = { epic: string; tf: string; bars: Bar[]; lines: Line[]; trades: Trade[] };

const p = (v: number) => (Math.abs(v) >= 1000 ? v.toFixed(1) : Math.abs(v) >= 10 ? v.toFixed(2) : v.toFixed(4));
const when = (s: string) => new Date(s).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
const rText = (v?: number) => (v == null ? "" : `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`);

function nearest(m: Market): Line | undefined {
  return (m.lines ?? []).slice().sort((a, b) => a.gap_atr - b.gap_atr)[0];
}

export default function TrendlinesPage() {
  const [b, setB] = useState<Board | null>(null);
  const [err, setErr] = useState<number | null>(null);
  const [epic, setEpic] = useState<string>("");
  const [trade, setTrade] = useState<Trade | null>(null);
  const [tf, setTf] = useState("4h");
  useEffect(() => {
    getJSON<Board>("/api/app/tori")
      .then((d) => {
        setB(d);
        const w = d.watches?.["4h"]?.markets ?? {};
        const ms = Object.keys(w).sort();
        setEpic(ms.find((k) => (w[k].lines ?? []).length > 0) ?? ms[0] ?? "");
      })
      .catch((e) => setErr(e instanceof HttpError ? e.status : 0));
  }, []);

  const watch: Watch | undefined = b?.watches?.[tf];
  const markets = useMemo(() => Object.entries(watch?.markets ?? {}).sort(([a], [c]) => a.localeCompare(c)), [watch]);
  const tfLabel = (id: string) => b?.timeframes.find((x) => x.id === id)?.label ?? id;

  if (!b)
    return (
      <main className="page">
        <PageHead title="Trend lines" sub="Tori Trades' 4-hour trend line strategy, on paper." />
        <Section title="Trend lines">
          {err === 401 || err === 403 ? <Empty>Available to the account owner after sign-in.</Empty> : err !== null ? <Empty>Couldn't load the trend lines.</Empty> : <Loading />}
        </Section>
      </main>
    );

  return (
    <main className="page">
      <PageHead
        title="Trend lines"
        sub="Tori Trades' trend line strategy, on paper: the A+ lines watched on each market, and the trade each break opens. Her 4-hour rules, and the same rules scaled to 15 minutes for more data."
        meta={watch?.updated ? `Checked ${when(watch.updated)}` : "Not checked yet"}
      />
      <div className="seg" role="tablist" aria-label="Chart timeframe">
        <span className="seg-label">Chart</span>
        {b.timeframes.map((x) => (
          <button key={x.id} role="tab" aria-selected={tf === x.id} className={tf === x.id ? "on" : ""} onClick={() => (setTf(x.id), setTrade(null))}>
            {x.label}
          </button>
        ))}
      </div>
      <div className="stack">
        <Section title={`Markets · ${tfLabel(tf)} lines`} meta="Pick one to see its chart">
          {markets.length === 0 ? (
            <Empty hint="The strategy checks every market at each scan while trading is on.">No markets checked yet.</Empty>
          ) : (
            <div className="tl-markets">
              {markets.map(([k, m]) => {
                const n = nearest(m);
                return (
                  <button key={k} aria-pressed={k === epic} className={`tl-market${k === epic ? " on" : ""}`} onClick={() => (setEpic(k), setTrade(null))}>
                    <span className="tl-name">
                      {k}
                      {k === epic && <span className="tl-showing">On chart</span>}
                    </span>
                    <span className="tl-sub">
                      {m.error
                        ? "Couldn't read this market"
                        : m.break
                          ? `Broke a line: ${m.break.direction === "BUY" ? "buy" : "sell"}`
                          : n
                            ? `${(m.lines ?? []).length} line${(m.lines ?? []).length > 1 ? "s" : ""} · ${n.gap_atr.toFixed(1)} ATR away`
                            : "No A+ line near the price"}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
          {epic && watch?.markets[epic]?.error && <div className="err">{watch.markets[epic].error}</div>}
        </Section>

        {epic && <ChartSection epic={epic} tf={tf} tfLabel={tfLabel(tf)} trade={trade} onTrade={setTrade} />}

        <Section title="Trades" meta="Paper · one per trend line" flush>
          {b.trades.length === 0 ? (
            <div className="section-body">
              <Empty hint="A trade opens at the first candle close past an A+ line.">No breaks traded yet.</Empty>
            </div>
          ) : (
            <div className="scroll-x">
              <table className="table">
                <thead>
                  <tr>
                    <th>Opened</th>
                    <th>Market</th>
                    <th>Chart</th>
                    <th>Side</th>
                    <th className="r">Entry</th>
                    <th className="r">Stop</th>
                    <th className="r">Target</th>
                    <th className="r">Result</th>
                  </tr>
                </thead>
                <tbody>
                  {b.trades.map((t) => (
                    <tr key={t.id} className="clickable" onClick={() => (setTf(t.tf), setEpic(t.epic), setTrade(t))}>
                      <td className="nowrap muted">{when(t.opened_at)}</td>
                      <td>{t.epic}</td>
                      <td className="muted">{t.tf}</td>
                      <td>{t.action === "BUY" ? "Buy" : "Sell"}</td>
                      <td className="r num">{p(t.entry)}</td>
                      <td className="r num muted">{p(t.stop)}</td>
                      <td className="r num muted">{p(t.target)}</td>
                      <td className={`r num ${(t.r ?? 0) > 0 ? "up" : (t.r ?? 0) < 0 ? "down" : ""}`}>
                        {t.status === "closed" ? rText(t.r) : t.status === "open" ? "Open" : t.status}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Section>

        <Section title="The rules, as applied">
          <ul className="tl-rules">
            {b.rules.map((r) => (
              <li key={r}>{r}</li>
            ))}
          </ul>
        </Section>
      </div>
    </main>
  );
}

function ChartSection({ epic, tf, tfLabel, trade, onTrade }: { epic: string; tf: string; tfLabel: string; trade: Trade | null; onTrade: (t: Trade | null) => void }) {
  const [c, setC] = useState<Chart | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    setC(null);
    setErr("");
    getJSON<Chart>(`/api/app/tori/${encodeURIComponent(epic)}?tf=${encodeURIComponent(tf)}`)
      .then(setC)
      .catch((e) => setErr(e instanceof HttpError ? `HTTP ${e.status}` : "Couldn't load the chart"));
  }, [epic, tf]);
  const shown = trade && trade.epic === epic && trade.tf === tf ? trade : null;
  return (
    <Section title={`${epic} · ${tfLabel} chart`} meta={shown ? <button className="link-btn" onClick={() => onTrade(null)}>Show the lines watched now</button> : "Lines watched now"}>
      {err ? <Empty>{err}</Empty> : !c ? <Loading /> : c.bars.length === 0 ? <Empty>No candles.</Empty> : <TrendChart c={c} trade={shown} />}
      {shown && (
        <div className="tl-why">
          <strong>
            {shown.action === "BUY" ? "Buy" : "Sell"} {shown.epic}, {when(shown.opened_at)}
          </strong>
          <div>{shown.why}</div>
          {shown.setup && (
            <div className="muted">
              Stop: {shown.setup.stop_how}. Target: {shown.setup.target_how}.
            </div>
          )}
          {shown.status === "closed" && (
            <div>
              Closed {shown.closed_at ? when(shown.closed_at) : ""}: {shown.exit_reason} <span className={(shown.r ?? 0) >= 0 ? "up" : "down"}>{rText(shown.r)}</span>
            </div>
          )}
        </div>
      )}
      <div className="tl-legend">
        <span><i className="sw res" />Resistance line (break up: buy)</span>
        <span><i className="sw sup" />Support line (break down: sell)</span>
        <span><i className="sw safe" />Safety line</span>
        <span><i className="dot" />Tap</span>
        {shown && (
          <>
            <span><i className="sw entry" />Entry</span>
            <span><i className="sw stop" />Stop</span>
            <span><i className="sw tgt" />Target</span>
          </>
        )}
      </div>
    </Section>
  );
}

// Phones get their own chart shape: narrower and taller, fewer (wider)
// candles and bigger labels, so it fits without sideways scrolling.
function useNarrow() {
  const q = "(max-width: 640px)";
  const [narrow, setNarrow] = useState(() => typeof window !== "undefined" && window.matchMedia(q).matches);
  useEffect(() => {
    const m = window.matchMedia(q);
    const on = () => setNarrow(m.matches);
    m.addEventListener("change", on);
    return () => m.removeEventListener("change", on);
  }, []);
  return narrow;
}

// TrendChart draws 4-hour candles with the lines (anchored by bar index, so
// weekends don't bend them), the taps, and a trade's entry, stop and target.
function TrendChart({ c, trade }: { c: Chart; trade: Trade | null }) {
  const narrow = useNarrow();
  const W = narrow ? 600 : 1000;
  const H = narrow ? 560 : 440;
  const PAD_R = narrow ? 92 : 70;
  const PAD_B = narrow ? 34 : 24;
  const FONT = narrow ? 20 : 12;
  const SPAN = narrow ? 90 : 180; // candles shown by default
  const MAX = narrow ? 130 : 400; // at most, when lines start earlier
  const bars = c.bars;
  const idx = useMemo(() => new Map(bars.map((b, i) => [new Date(b.t).getTime(), i])), [bars]);
  const at = (t: string) => idx.get(new Date(t).getTime());
  const nearestIdx = (t: string) => {
    const ms = new Date(t).getTime();
    let k = bars.length - 1;
    while (k > 0 && new Date(bars[k].t).getTime() > ms) k--;
    return k;
  };

  const setup = trade?.setup;
  const lines: Line[] = trade ? ([setup?.line, setup?.safety].filter(Boolean) as Line[]) : c.lines;
  const breakI = setup ? at(setup.break_at) ?? nearestIdx(setup.break_at) : undefined;
  const closeI = trade?.closed_at ? nearestIdx(trade.closed_at) : bars.length - 1;

  // The window: from the earliest line start (or 180 bars back) to the end.
  let from = Math.max(0, bars.length - SPAN);
  let to = bars.length - 1;
  for (const l of lines) {
    const i1 = at(l.t1);
    if (i1 != null) from = Math.min(from, Math.max(0, i1 - 10));
  }
  if (trade && breakI != null) {
    to = Math.min(bars.length - 1, Math.max(closeI + 12, breakI + 30));
  }
  from = Math.max(from, to - MAX + 1);
  if (trade && breakI != null) from = Math.min(from, Math.max(0, breakI - (narrow ? 40 : 60)));
  const view = bars.slice(from, to + 1);
  let lo = Math.min(...view.map((b) => b.l));
  let hi = Math.max(...view.map((b) => b.h));
  if (trade) {
    lo = Math.min(lo, trade.stop, trade.target, trade.entry);
    hi = Math.max(hi, trade.stop, trade.target, trade.entry);
  }
  const pad = (hi - lo) * 0.05 || 1;
  lo -= pad;
  hi += pad;
  const n = to - from + 1;
  const cw = (W - PAD_R) / n;
  const x = (i: number) => (i - from + 0.5) * cw;
  const y = (v: number) => ((hi - v) / (hi - lo)) * (H - PAD_B);
  const ticks = Array.from({ length: 5 }, (_, k) => lo + ((hi - lo) * (k + 0.5)) / 5);
  const dateTicks = Array.from({ length: narrow ? 3 : 5 }, (_, k) => from + Math.round(((n - 1) * (k + 0.5)) / (narrow ? 3 : 5)));

  return (
    <div className="tl-chart">
      <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label={`${c.epic} ${c.tf} chart with trend lines`}>
        <defs>
          <clipPath id="tl-plot">
            <rect x={0} y={0} width={W - PAD_R} height={H - PAD_B} />
          </clipPath>
        </defs>
        {ticks.map((v) => (
          <g key={v}>
            <line x1={0} x2={W - PAD_R} y1={y(v)} y2={y(v)} className="tl-grid" />
            <text x={W - PAD_R + 6} y={y(v) + FONT / 3} className="tl-axis" fontSize={FONT}>
              {p(v)}
            </text>
          </g>
        ))}
        {dateTicks.map((i) => (
          <text key={i} x={x(i)} y={H - 8} className="tl-axis" textAnchor="middle" fontSize={FONT}>
            {c.tf === "15m"
              ? new Date(bars[i].t).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })
              : new Date(bars[i].t).toLocaleDateString(undefined, { month: "short", day: "numeric" })}
          </text>
        ))}
        {view.map((b, k) => {
          const i = from + k;
          const up = b.c >= b.o;
          return (
            <g key={b.t} className={up ? "tl-up" : "tl-down"}>
              <line x1={x(i)} x2={x(i)} y1={y(b.h)} y2={y(b.l)} />
              <rect x={x(i) - cw * 0.32} width={Math.max(1, cw * 0.64)} y={y(Math.max(b.o, b.c))} height={Math.max(1, Math.abs(y(b.o) - y(b.c)))} />
            </g>
          );
        })}
        {lines.map((l) => {
          const i1 = at(l.t1);
          if (i1 == null) return null;
          const end = trade && breakI != null ? Math.min(to, breakI + 6) : to;
          const v = (i: number) => l.p1 + (i - i1) * l.slope_per_bar;
          const cls = l.kind === "safety" ? "tl-safe" : l.side === "resistance" ? "tl-res" : "tl-sup";
          return (
            <g key={l.key + l.kind} clipPath="url(#tl-plot)">
              <line x1={x(Math.max(i1, from))} y1={y(v(Math.max(i1, from)))} x2={x(end)} y2={y(v(end))} className={cls} />
              {l.taps.map((t) => {
                const i = at(t);
                return i == null || i < from ? null : <circle key={t} cx={x(i)} cy={y(v(i))} r={narrow ? 6 : 4} className={`tl-tap ${cls}`} />;
              })}
            </g>
          );
        })}
        {trade && breakI != null && (
          <g>
            <line x1={x(breakI)} x2={x(breakI)} y1={0} y2={H - PAD_B} className="tl-break" />
            {[
              { v: trade.target, cls: "tl-tgt" },
              { v: trade.stop, cls: "tl-stop" },
              { v: trade.entry, cls: "tl-entry" },
            ].map((s) => (
              <line key={s.cls} x1={x(breakI)} x2={x(closeI)} y1={y(s.v)} y2={y(s.v)} className={s.cls} />
            ))}
            {trade.exit != null && <circle cx={x(closeI)} cy={y(trade.exit)} r={narrow ? 7 : 5} className={(trade.r ?? 0) >= 0 ? "tl-exit up" : "tl-exit down"} />}
          </g>
        )}
      </svg>
    </div>
  );
}
