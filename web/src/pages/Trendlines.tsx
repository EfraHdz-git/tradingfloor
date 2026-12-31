import { useEffect, useMemo, useRef, useState } from "react";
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
  broken_at?: string;
};
type Level = { price: number; touches: number };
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
type Market = { last_close: number; last_bar: string; atr?: number; lines: Line[] | null; broken?: Line[] | null; levels?: Level[] | null; break?: Setup; error?: string };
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
type Chart = { epic: string; tf: string; bars: Bar[]; partial?: boolean; lines: Line[]; broken: Line[]; levels: Level[]; trades: Trade[]; updated?: string; fetched?: string };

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
    // The lines are checked at every scan (15 minutes): pick them up.
    const id = window.setInterval(() => {
      if (document.visibilityState === "visible") getJSON<Board>("/api/app/tori").then(setB).catch(() => {});
    }, 60_000);
    return () => window.clearInterval(id);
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
                            ? `${(m.lines ?? []).filter((l) => l.side === "resistance").length} above · ${(m.lines ?? []).filter((l) => l.side === "support").length} below · nearest ${n.gap_atr.toFixed(1)} ATR`
                            : "No A+ line now"}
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

const LIVE_MS = 20_000;

// ChartSection loads a market's chart and keeps it live: every 20 seconds
// (while the page is visible) it reads the newest candles, including the one
// still forming, and the lines as last checked.
function ChartSection({ epic, tf, tfLabel, trade, onTrade }: { epic: string; tf: string; tfLabel: string; trade: Trade | null; onTrade: (t: Trade | null) => void }) {
  const [c, setC] = useState<Chart | null>(null);
  const [err, setErr] = useState("");
  const [liveAt, setLiveAt] = useState<Date | null>(null);
  const cur = useRef<Chart | null>(null);
  cur.current = c;
  useEffect(() => {
    let stop = false;
    setC(null);
    setErr("");
    setLiveAt(null);
    const base = `/api/app/tori/${encodeURIComponent(epic)}?tf=${encodeURIComponent(tf)}`;
    getJSON<Chart>(base)
      .then((d) => !stop && (setC(d), setLiveAt(new Date())))
      .catch((e) => !stop && setErr(e instanceof HttpError ? `HTTP ${e.status}` : "Couldn't load the chart"));
    const id = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      const have = cur.current;
      if (!have || have.bars.length === 0) return;
      const since = have.bars[Math.max(0, have.bars.length - 2)].t;
      getJSON<Chart>(`${base}&live=1&since=${encodeURIComponent(since)}`)
        .then((d) => {
          if (stop) return;
          setC((now) => {
            if (!now) return now;
            const first = d.bars.length ? new Date(d.bars[0].t).getTime() : Infinity;
            const kept = now.bars.filter((b) => new Date(b.t).getTime() < first);
            return { ...d, bars: kept.concat(d.bars), partial: false };
          });
          setLiveAt(new Date());
        })
        .catch(() => {});
    }, LIVE_MS);
    return () => {
      stop = true;
      window.clearInterval(id);
    };
  }, [epic, tf]);
  const shown = trade && trade.epic === epic && trade.tf === tf ? trade : null;
  const meta = shown ? (
    <button className="link-btn" onClick={() => onTrade(null)}>
      Show the lines watched now
    </button>
  ) : (
    <span className="tl-live">
      <i className="tl-live-dot" />
      Live{liveAt ? ` · ${liveAt.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })}` : ""}
    </span>
  );
  return (
    <Section title={`${epic} · ${tfLabel} chart`} meta={meta}>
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
        <span><i className="sw res" />Line above the price (close above: buy)</span>
        <span><i className="sw sup" />Line below the price (close below: sell)</span>
        <span><i className="sw broken" />Broken lately</span>
        <span><i className="sw lvl" />Support / resistance</span>
        <span><i className="dot" />Tap</span>
        {shown ? (
          <>
            <span><i className="sw safe" />Safety line</span>
            <span><i className="sw entry" />Entry</span>
            <span><i className="sw stop" />Stop</span>
            <span><i className="sw tgt" />Target</span>
          </>
        ) : (
          <span><i className="sw last" />Last price</span>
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

// TrendChart draws the candles zoomed out to the whole span of the lines (as
// Tori shows them), merging candles when there are more than fit, with the
// lines anchored by bar index (weekends don't bend them), the taps, the
// recent breaks, the support/resistance levels and the last price, or a
// trade's entry, stop and target.
function TrendChart({ c, trade }: { c: Chart; trade: Trade | null }) {
  const narrow = useNarrow();
  const W = narrow ? 600 : 1000;
  const H = narrow ? 560 : 460;
  const PAD_R = narrow ? 104 : 80;
  const PAD_B = narrow ? 34 : 24;
  const FONT = narrow ? 20 : 12;
  const MAX_CANDLES = narrow ? 120 : 300;
  const bars = c.bars;
  const n = bars.length;
  const idx = useMemo(() => new Map(bars.map((b, i) => [new Date(b.t).getTime(), i])), [bars]);
  const at = (t: string) => idx.get(new Date(t).getTime());
  const nearestIdx = (t: string) => {
    const ms = new Date(t).getTime();
    let k = n - 1;
    while (k > 0 && new Date(bars[k].t).getTime() > ms) k--;
    return k;
  };

  const setup = trade?.setup;
  const holding: Line[] = trade ? ([setup?.line].filter(Boolean) as Line[]) : c.lines;
  const safety: Line[] = trade && setup?.safety ? [setup.safety] : [];
  const broken: Line[] = trade ? [] : c.broken;
  const breakI = setup ? at(setup.break_at) ?? nearestIdx(setup.break_at) : undefined;
  const closeI = trade?.closed_at ? nearestIdx(trade.closed_at) : n - 1;

  // The window: the whole span of the lines (or the last 300 bars).
  let from = Math.max(0, n - 300);
  let to = n - 1;
  for (const l of [...holding, ...broken, ...safety]) {
    const i1 = at(l.t1);
    if (i1 != null) from = Math.min(from, Math.max(0, i1 - 20));
  }
  if (trade && breakI != null) {
    from = Math.min(from, Math.max(0, breakI - 60));
    to = Math.min(n - 1, Math.max(closeI + 12, breakI + 30));
  }
  const span = to - from + 1;
  const group = Math.max(1, Math.ceil(span / MAX_CANDLES));
  const candles: { i: number; o: number; h: number; l: number; c: number; t: string }[] = [];
  for (let g = from; g <= to; g += group) {
    const e = Math.min(to, g + group - 1);
    let h = -Infinity;
    let lo = Infinity;
    for (let k = g; k <= e; k++) {
      h = Math.max(h, bars[k].h);
      lo = Math.min(lo, bars[k].l);
    }
    candles.push({ i: (g + e) / 2, o: bars[g].o, h, l: lo, c: bars[e].c, t: bars[g].t });
  }

  const lineV = (l: Line, i: number) => {
    const i1 = at(l.t1);
    return i1 == null ? NaN : l.p1 + (i - i1) * l.slope_per_bar;
  };
  const lineEnd = (l: Line) => (l.broken_at ? Math.min(to, nearestIdx(l.broken_at) + Math.max(6, group * 3)) : trade && breakI != null ? Math.min(to, breakI + 6) : to);
  let lo = Math.min(...candles.map((x) => x.l));
  let hi = Math.max(...candles.map((x) => x.h));
  for (const l of [...holding, ...safety]) {
    const i1 = at(l.t1);
    if (i1 == null) continue;
    for (const v of [lineV(l, Math.max(i1, from)), lineV(l, lineEnd(l))]) {
      lo = Math.min(lo, v);
      hi = Math.max(hi, v);
    }
  }
  if (trade) {
    lo = Math.min(lo, trade.stop, trade.target, trade.entry);
    hi = Math.max(hi, trade.stop, trade.target, trade.entry);
  }
  const levels = (c.levels ?? []).filter((lv) => trade || (lv.price >= lo - (hi - lo) * 0.15 && lv.price <= hi + (hi - lo) * 0.15));
  for (const lv of levels) {
    lo = Math.min(lo, lv.price);
    hi = Math.max(hi, lv.price);
  }
  const pad = (hi - lo) * 0.05 || 1;
  lo -= pad;
  hi += pad;
  const cw = (W - PAD_R) / span;
  const x = (i: number) => (i - from + 0.5) * cw;
  const y = (v: number) => ((hi - v) / (hi - lo)) * (H - PAD_B);
  const ticks = Array.from({ length: 5 }, (_, k) => lo + ((hi - lo) * (k + 0.5)) / 5);
  const nd = narrow ? 3 : 5;
  const dateTicks = Array.from({ length: nd }, (_, k) => from + Math.round(((span - 1) * (k + 0.5)) / nd));
  const days = (new Date(bars[to].t).getTime() - new Date(bars[from].t).getTime()) / 86_400_000;
  const dateText = (t: string) => {
    const d = new Date(t);
    if (c.tf === "15m" && days < 4) return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
    if (days > 200) return d.toLocaleDateString(undefined, { month: "short", year: "2-digit" });
    return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
  };
  const bodyW = Math.max(1, cw * group * 0.64);
  const last = bars[n - 1];

  const drawLine = (l: Line, cls: string, end: number) => {
    const i1 = at(l.t1);
    if (i1 == null) return null;
    const s0 = Math.max(i1, from);
    return (
      <g key={l.key + cls} clipPath="url(#tl-plot)">
        <line x1={x(s0)} y1={y(lineV(l, s0))} x2={x(end)} y2={y(lineV(l, end))} className={cls} />
        {l.taps.map((t) => {
          const i = at(t);
          return i == null || i < from ? null : <circle key={t} cx={x(i)} cy={y(lineV(l, i))} r={narrow ? 6 : 4} className={`tl-tap ${cls}`} />;
        })}
        {l.broken_at &&
          (() => {
            const b = nearestIdx(l.broken_at);
            const cx = x(b);
            const cy = y(lineV(l, b));
            const r = narrow ? 9 : 6;
            return (
              <g className="tl-break-mark">
                <line x1={cx - r} y1={cy - r} x2={cx + r} y2={cy + r} />
                <line x1={cx - r} y1={cy + r} x2={cx + r} y2={cy - r} />
              </g>
            );
          })()}
      </g>
    );
  };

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
            {dateText(bars[i].t)}
          </text>
        ))}
        {levels.map((lv) => (
          <g key={lv.price}>
            <line x1={0} x2={W - PAD_R} y1={y(lv.price)} y2={y(lv.price)} className="tl-lvl" />
            <rect x={W - PAD_R + 2} y={y(lv.price) - FONT * 0.75} width={PAD_R - 4} height={FONT * 1.5} rx={3} className="tl-lvl-box" />
            <text x={W - PAD_R + 6} y={y(lv.price) + FONT / 3} className="tl-lvl-text" fontSize={FONT}>
              {p(lv.price)}
            </text>
          </g>
        ))}
        {candles.map((k) => {
          const up = k.c >= k.o;
          return (
            <g key={k.t} className={up ? "tl-up" : "tl-down"}>
              <line x1={x(k.i)} x2={x(k.i)} y1={y(k.h)} y2={y(k.l)} />
              <rect x={x(k.i) - bodyW / 2} width={bodyW} y={y(Math.max(k.o, k.c))} height={Math.max(1, Math.abs(y(k.o) - y(k.c)))} />
            </g>
          );
        })}
        {broken.map((l) => drawLine(l, "tl-broken", lineEnd(l)))}
        {holding.map((l) => drawLine(l, l.side === "resistance" ? "tl-res" : "tl-sup", lineEnd(l)))}
        {safety.map((l) => drawLine(l, "tl-safe", lineEnd(l)))}
        {!trade && (
          <g>
            <line x1={0} x2={W - PAD_R} y1={y(last.c)} y2={y(last.c)} className="tl-last" />
            <rect x={W - PAD_R + 2} y={y(last.c) - FONT * 0.75} width={PAD_R - 4} height={FONT * 1.5} rx={3} className="tl-last-box" />
            <text x={W - PAD_R + 6} y={y(last.c) + FONT / 3} className="tl-last-text" fontSize={FONT}>
              {p(last.c)}
            </text>
          </g>
        )}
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
