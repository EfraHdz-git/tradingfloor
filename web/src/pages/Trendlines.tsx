import { useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  LineSeries,
  LineStyle,
  TickMarkType,
  createChart,
  createSeriesMarkers,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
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
      {err ? <Empty>{err}</Empty> : !c ? <Loading /> : c.bars.length === 0 ? <Empty>No candles.</Empty> : <TrendChart key={`${epic}|${tf}`} c={c} trade={shown} />}
      {c && c.bars.length > 0 && <div className="tl-hint">Scroll or pinch to zoom, drag to move, double-click the price axis to reset it.</div>}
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
        <span><i className="sw broken" />Broken lately (arrow: the break)</span>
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

// Phones get a shorter chart.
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

const COLORS = {
  up: "#63ba90",
  down: "#e07b6f",
  res: "#e0607a",
  sup: "#2bb39a",
  broken: "#9aa3b2",
  safe: "#b48ee6",
  level: "#e8c547",
  text: "#a3acba",
  grid: "#323946",
  entry: "#e7eaef",
};
const sec = (t: string) => Math.floor(new Date(t).getTime() / 1000) as UTCTimestamp;

// The chart's times in the browser's own time zone (the library shows UTC).
const localDate = (t: Time) => new Date((t as number) * 1000);
const tickLabel = (t: Time, type: TickMarkType) => {
  const d = localDate(t);
  switch (type) {
    case TickMarkType.Year:
      return d.toLocaleDateString(undefined, { year: "numeric" });
    case TickMarkType.Month:
      return d.toLocaleDateString(undefined, { month: "short" });
    case TickMarkType.DayOfMonth:
      return d.toLocaleDateString(undefined, { day: "numeric" });
    default:
      return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  }
};
const crossLabel = (t: Time) => localDate(t).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

// TrendChart is a TradingView Lightweight Charts chart: zoom with the wheel or
// a pinch, drag to move, crosshair for prices. It opens zoomed to the span of
// the lines, with the lines (straight in bar steps, as drawn), the taps, the
// recent breaks, the support/resistance levels, or a trade's entry, stop and
// target. Live updates keep the view where the user left it.
function TrendChart({ c, trade }: { c: Chart; trade: Trade | null }) {
  const narrow = useNarrow();
  const box = useRef<HTMLDivElement>(null);
  const chart = useRef<IChartApi | null>(null);
  const candles = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const overlays = useRef<{ series: ISeriesApi<"Line">[]; prices: IPriceLine[]; markers: ISeriesMarkersPluginApi<Time> | null }>({ series: [], prices: [], markers: null });
  const framed = useRef(false);

  // The chart itself, once.
  useEffect(() => {
    if (!box.current) return;
    const ch = createChart(box.current, {
      autoSize: true,
      layout: { background: { type: ColorType.Solid, color: "transparent" }, textColor: COLORS.text, fontFamily: "inherit" },
      grid: { vertLines: { color: COLORS.grid }, horzLines: { color: COLORS.grid } },
      rightPriceScale: { borderColor: COLORS.grid },
      timeScale: { borderColor: COLORS.grid, timeVisible: true, secondsVisible: false, rightOffset: 8, tickMarkFormatter: tickLabel },
      localization: { timeFormatter: crossLabel },
      crosshair: { mode: CrosshairMode.Normal },
    });
    chart.current = ch;
    candles.current = ch.addSeries(CandlestickSeries, {
      upColor: COLORS.up,
      downColor: COLORS.down,
      borderVisible: false,
      wickUpColor: COLORS.up,
      wickDownColor: COLORS.down,
    });
    return () => {
      ch.remove();
      chart.current = null;
      candles.current = null;
      overlays.current = { series: [], prices: [], markers: null };
      framed.current = false;
    };
  }, []);

  // The candles (kept in view when live updates arrive).
  useEffect(() => {
    const ch = chart.current;
    const cs = candles.current;
    if (!ch || !cs) return;
    const keep = framed.current ? ch.timeScale().getVisibleLogicalRange() : null;
    cs.setData(c.bars.map((b) => ({ time: sec(b.t), open: b.o, high: b.h, low: b.l, close: b.c })));
    if (keep) ch.timeScale().setVisibleLogicalRange(keep);
  }, [c.bars]);

  // The lines, taps, breaks and levels (or the trade).
  useEffect(() => {
    const ch = chart.current;
    const cs = candles.current;
    if (!ch || !cs || c.bars.length === 0) return;
    const o = overlays.current;
    o.series.forEach((s) => ch.removeSeries(s));
    o.prices.forEach((pl) => cs.removePriceLine(pl));
    o.markers?.setMarkers([]);
    o.series = [];
    o.prices = [];

    const bars = c.bars;
    const n = bars.length;
    const idx = new Map(bars.map((b, i) => [new Date(b.t).getTime(), i]));
    const at = (t: string) => idx.get(new Date(t).getTime());
    const nearestIdx = (t: string) => {
      const ms = new Date(t).getTime();
      let k = n - 1;
      while (k > 0 && new Date(bars[k].t).getTime() > ms) k--;
      return k;
    };
    const setup = trade?.setup;
    const breakI = setup ? at(setup.break_at) ?? nearestIdx(setup.break_at) : undefined;
    const closeI = trade?.closed_at ? nearestIdx(trade.closed_at) : n - 1;
    const draw: { l: Line; color: string; style: LineStyle; width: 1 | 2 | 3 }[] = trade
      ? [
          ...(setup?.line ? [{ l: setup.line, color: setup.line.side === "resistance" ? COLORS.res : COLORS.sup, style: LineStyle.Solid, width: 3 as const }] : []),
          ...(setup?.safety ? [{ l: setup.safety, color: COLORS.safe, style: LineStyle.Dashed, width: 2 as const }] : []),
        ]
      : [
          ...c.broken.map((l) => ({ l, color: COLORS.broken, style: LineStyle.Dashed, width: 2 as const })),
          ...c.lines.map((l) => ({ l, color: l.side === "resistance" ? COLORS.res : COLORS.sup, style: LineStyle.Solid, width: 3 as const })),
        ];
    let from = Math.max(0, n - 300);
    const candleMarks: SeriesMarker<Time>[] = [];
    for (const d of draw) {
      const i1 = at(d.l.t1);
      if (i1 == null) continue;
      from = Math.min(from, Math.max(0, i1 - 20));
      const v = (i: number) => d.l.p1 + (i - i1) * d.l.slope_per_bar;
      const end = d.l.broken_at ? Math.min(n - 1, nearestIdx(d.l.broken_at) + 6) : trade && breakI != null ? Math.min(n - 1, breakI + 6) : n - 1;
      const s = ch.addSeries(LineSeries, {
        color: d.color,
        lineWidth: d.width,
        lineStyle: d.style,
        lastValueVisible: false,
        priceLineVisible: false,
        crosshairMarkerVisible: false,
        pointMarkersVisible: false,
      });
      // Points at both ends and at every tap (all on the line, so it stays
      // straight), so the tap markers sit on it.
      const tapIdx = d.l.taps.map((t) => at(t)).filter((i): i is number => i != null && i >= i1 && i <= end);
      const pts = Array.from(new Set([i1, ...tapIdx, end])).sort((a, b) => a - b);
      s.setData(pts.map((i) => ({ time: sec(bars[i].t), value: v(i) })));
      const taps: SeriesMarker<Time>[] = tapIdx.map((i) => ({ time: sec(bars[i].t), position: "atPriceMiddle" as const, price: v(i), shape: "circle" as const, color: d.color, size: 0.6 }));
      createSeriesMarkers(s, taps);
      o.series.push(s);
      if (d.l.broken_at) {
        const b = nearestIdx(d.l.broken_at);
        const upBreak = d.l.side === "resistance";
        candleMarks.push({ time: sec(bars[b].t), position: upBreak ? "belowBar" : "aboveBar", shape: upBreak ? "arrowUp" : "arrowDown", color: COLORS.entry, text: "break" });
      }
    }
    for (const lv of trade ? [] : c.levels) {
      o.prices.push(cs.createPriceLine({ price: lv.price, color: COLORS.level, lineWidth: 1, lineStyle: LineStyle.Solid, axisLabelVisible: true, title: "" }));
    }
    if (trade && breakI != null) {
      from = Math.min(from, Math.max(0, breakI - 60));
      o.prices.push(cs.createPriceLine({ price: trade.entry, color: COLORS.entry, lineWidth: 1, lineStyle: LineStyle.Solid, axisLabelVisible: true, title: "Entry" }));
      o.prices.push(cs.createPriceLine({ price: trade.stop, color: COLORS.down, lineWidth: 1, lineStyle: LineStyle.Dashed, axisLabelVisible: true, title: "Stop" }));
      o.prices.push(cs.createPriceLine({ price: trade.target, color: COLORS.up, lineWidth: 1, lineStyle: LineStyle.Dashed, axisLabelVisible: true, title: "Target" }));
      const buy = trade.action === "BUY";
      candleMarks.push({ time: sec(bars[breakI].t), position: buy ? "belowBar" : "aboveBar", shape: buy ? "arrowUp" : "arrowDown", color: COLORS.entry, text: buy ? "Buy" : "Sell" });
      if (trade.status === "closed")
        candleMarks.push({ time: sec(bars[closeI].t), position: "aboveBar", shape: "circle", color: (trade.r ?? 0) >= 0 ? COLORS.up : COLORS.down, text: rText(trade.r) });
    }
    candleMarks.sort((a, b) => (a.time as number) - (b.time as number));
    if (o.markers) o.markers.setMarkers(candleMarks);
    else o.markers = createSeriesMarkers(cs, candleMarks);
    if (!framed.current) {
      const to = trade && breakI != null ? Math.min(n - 1, Math.max(closeI + 12, breakI + 30)) : n - 1;
      ch.timeScale().setVisibleLogicalRange({ from, to: to + 8 });
      framed.current = true;
    }
  }, [c.lines, c.broken, c.levels, c.bars.length, trade]);

  // A new trade or market: frame it again.
  useEffect(() => {
    framed.current = false;
  }, [trade?.id, c.epic, c.tf]);

  return <div ref={box} className="tl-lw" style={{ height: narrow ? 420 : 480 }} />;
}
