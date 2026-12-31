import { useEffect, useRef, useState } from "react";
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
import { Empty, Loading } from "./Section";

// The Tori trend line chart (TradingView Lightweight Charts), shared by the
// Trend lines page and the dashboard's open trades: live candles, the lines,
// taps, breaks and levels, a countdown to the candle's close, and the view
// (zoom and position) kept per market and timeframe across reloads.

export type Line = {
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
export type Level = { price: number; touches: number };
export type Setup = {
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
export type Trade = {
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
export type Bar = { t: string; o: number; h: number; l: number; c: number };
export type Chart = { epic: string; tf: string; bars: Bar[]; partial?: boolean; lines: Line[]; broken: Line[]; levels: Level[]; trades: Trade[]; updated?: string; fetched?: string };

// Overlay: an open position's levels drawn on the chart.
export type Overlay = { direction: "BUY" | "SELL"; entry: number; stop?: number; target?: number };

export const rText = (v?: number) => (v == null ? "" : `${v > 0 ? "+" : v < 0 ? "−" : ""}${Math.abs(v).toFixed(2)}R`);
const STEP: Record<string, number> = { "4h": 4 * 3600_000, "15m": 15 * 60_000 };
const LIVE_MS = 20_000;

// useLiveChart loads a market's chart and keeps it live: every 20 seconds
// (while the page is visible) it reads the newest candles, including the one
// still forming, and the lines as last checked.
export function useLiveChart(epic: string, tf: string) {
  const [c, setC] = useState<Chart | null>(null);
  const [err, setErr] = useState("");
  const [liveAt, setLiveAt] = useState<Date | null>(null);
  const [streaming, setStreaming] = useState(false);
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
    // Live quotes, pushed by the server from Capital.com's stream: they move
    // the forming candle at once (at most 4 times a second). Without them the
    // 20-second refresh above still runs.
    let es: EventSource | null = null;
    let pending: { mid: number; t: number } | null = null;
    let lastTick = 0;
    const flush = window.setInterval(() => {
      // "Live" while quotes keep coming (a quiet market or a reconnect: the
      // 20-second refresh label).
      setStreaming(Date.now() - lastTick < 30_000);
      if (!pending || stop) return;
      const q = pending;
      pending = null;
      setC((now) => (now ? applyTick(now, q.mid, q.t, STEP[tf]) : now));
      setLiveAt(new Date());
    }, 250);
    try {
      es = new EventSource(`/api/app/tori/${encodeURIComponent(epic)}/ticks`);
      es.onmessage = (m) => {
        try {
          const d = JSON.parse(m.data) as { bid: number; ofr: number; t: string };
          if (d.bid > 0 && d.ofr > 0) {
            pending = { mid: (d.bid + d.ofr) / 2, t: new Date(d.t).getTime() };
            lastTick = Date.now();
          }
        } catch {
          /* ignore a bad message */
        }
      };
    } catch {
      es = null;
    }
    return () => {
      stop = true;
      window.clearInterval(id);
      window.clearInterval(flush);
      es?.close();
    };
  }, [epic, tf]);
  return { c, err, liveAt, streaming };
}

// applyTick moves the forming candle to a live price, or starts the next one.
function applyTick(c: Chart, mid: number, t: number, step: number | undefined): Chart {
  const bars = c.bars;
  if (!bars.length || !step) return c;
  const last = bars[bars.length - 1];
  const start = new Date(last.t).getTime();
  if (t < start) return c;
  if (t < start + step) {
    const nb = { ...last, h: Math.max(last.h, mid), l: Math.min(last.l, mid), c: mid };
    return { ...c, bars: bars.slice(0, -1).concat(nb) };
  }
  const next = start + Math.floor((t - start) / step) * step;
  return { ...c, bars: bars.concat({ t: new Date(next).toISOString(), o: mid, h: mid, l: mid, c: mid }) };
}

// LiveDot: the "Live · time" marker for a chart's header.
export function LiveDot({ at, streaming }: { at: Date | null; streaming?: boolean }) {
  return (
    <span className="tl-live" title={streaming ? "Live prices from Capital.com's stream" : "Refreshed every 20 seconds"}>
      <i className={`tl-live-dot${streaming ? "" : " slow"}`} />
      {streaming ? "Live" : "Every 20 s"}
      {at ? ` · ${at.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })}` : ""}
    </span>
  );
}

// CandleClock: the time left on the candle still forming.
function CandleClock({ last, tf }: { last?: Bar; tf: string }) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, []);
  const step = STEP[tf];
  if (!last || !step) return null;
  let end = new Date(last.t).getTime() + step;
  while (end <= now) end += step; // the forming bar hasn't arrived yet
  const left = Math.max(0, Math.floor((end - now) / 1000));
  const h = Math.floor(left / 3600);
  const m = Math.floor((left % 3600) / 60);
  const sec = left % 60;
  const text = h > 0 ? `${h}:${String(m).padStart(2, "0")}:${String(sec).padStart(2, "0")}` : `${m}:${String(sec).padStart(2, "0")}`;
  return (
    <div className="tl-clock" title="Time left before this candle closes">
      {tf} candle closes in <strong>{text}</strong>
    </div>
  );
}

// ChartBox: the chart with its countdown and hint, or loading and errors.
export function ChartBox({ epic, tf, state, trade, overlay }: { epic: string; tf: string; state: ReturnType<typeof useLiveChart>; trade?: Trade | null; overlay?: Overlay | null }) {
  const { c, err } = state;
  if (err) return <Empty>{err}</Empty>;
  if (!c) return <Loading />;
  if (c.bars.length === 0) return <Empty>No candles.</Empty>;
  const view = `tl-view:${epic}:${tf}${trade ? `:trade:${trade.id}` : ""}`;
  return (
    <>
      <div className="tl-chart-wrap">
        <TrendChart key={`${epic}|${tf}|${trade?.id ?? ""}`} c={c} trade={trade ?? null} overlay={overlay ?? null} viewKey={view} />
        <CandleClock last={c.bars[c.bars.length - 1]} tf={tf} />
      </div>
      <div className="tl-hint">Scroll or pinch to zoom, drag to move: the view is kept for this market. Double-click the price axis to reset it.</div>
    </>
  );
}

// Legend: what the chart's lines mean.
export function Legend({ trade, overlay }: { trade?: boolean; overlay?: boolean }) {
  return (
    <div className="tl-legend">
      <span><i className="sw res" />Line above the price (close above: buy)</span>
      <span><i className="sw sup" />Line below the price (close below: sell)</span>
      <span><i className="sw broken" />Broken lately (arrow: the break)</span>
      <span><i className="sw lvl" />Support / resistance</span>
      <span><i className="dot" />Tap</span>
      {trade && <span><i className="sw safe" />Safety line</span>}
      {(trade || overlay) && (
        <>
          <span><i className="sw entry" />Entry</span>
          <span><i className="sw stop" />Stop</span>
          <span><i className="sw tgt" />Target</span>
        </>
      )}
      {!trade && <span><i className="sw last" />Last price</span>}
    </div>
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
function TrendChart({ c, trade, overlay, viewKey }: { c: Chart; trade: Trade | null; overlay: Overlay | null; viewKey: string }) {
  const narrow = useNarrow();
  const box = useRef<HTMLDivElement>(null);
  const chart = useRef<IChartApi | null>(null);
  const candles = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const overlays = useRef<{ series: ISeriesApi<"Line">[]; prices: IPriceLine[]; markers: ISeriesMarkersPluginApi<Time> | null }>({ series: [], prices: [], markers: null });
  const framed = useRef(false);
  const shown = useRef<{ n: number; first: string; lastT: string } | null>(null);
  const viewKeyRef = useRef(viewKey);
  viewKeyRef.current = viewKey;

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
    // Keep the view (zoom and position) for this market across reloads.
    let save: number | undefined;
    ch.timeScale().subscribeVisibleTimeRangeChange((r) => {
      if (!framed.current || !r) return;
      window.clearTimeout(save);
      save = window.setTimeout(() => {
        try {
          localStorage.setItem(viewKeyRef.current, JSON.stringify({ from: r.from, to: r.to, at: Date.now() }));
        } catch {
          /* storage full or off: the view just isn't kept */
        }
      }, 300);
    });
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
      shown.current = null;
    };
  }, []);

  // The candles (kept in view when live updates arrive).
  useEffect(() => {
    const ch = chart.current;
    const cs = candles.current;
    if (!ch || !cs) return;
    const bars = c.bars;
    const prev = shown.current;
    // A live tick changes only the last bar (or adds one): update just that.
    if (prev && bars.length >= prev.n && bars.length <= prev.n + 1 && bars.length > 1 && bars[0].t === prev.first && bars[prev.n - 1]?.t === prev.lastT) {
      for (const b of bars.slice(prev.n - 1)) cs.update({ time: sec(b.t), open: b.o, high: b.h, low: b.l, close: b.c });
    } else {
      const keep = framed.current ? ch.timeScale().getVisibleLogicalRange() : null;
      cs.setData(bars.map((b) => ({ time: sec(b.t), open: b.o, high: b.h, low: b.l, close: b.c })));
      if (keep) ch.timeScale().setVisibleLogicalRange(keep);
    }
    shown.current = bars.length ? { n: bars.length, first: bars[0].t, lastT: bars[bars.length - 1].t } : null;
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
    if (!trade && overlay) {
      o.prices.push(cs.createPriceLine({ price: overlay.entry, color: COLORS.entry, lineWidth: 1, lineStyle: LineStyle.Solid, axisLabelVisible: true, title: "Entry" }));
      if (overlay.stop) o.prices.push(cs.createPriceLine({ price: overlay.stop, color: COLORS.down, lineWidth: 1, lineStyle: LineStyle.Dashed, axisLabelVisible: true, title: "Stop" }));
      if (overlay.target) o.prices.push(cs.createPriceLine({ price: overlay.target, color: COLORS.up, lineWidth: 1, lineStyle: LineStyle.Dashed, axisLabelVisible: true, title: "Target" }));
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
      // The view kept from last time (within a week), else the lines' span.
      let kept: { from: number; to: number; at: number } | null = null;
      try {
        kept = JSON.parse(localStorage.getItem(viewKey) ?? "null");
      } catch {
        kept = null;
      }
      const first = sec(bars[0].t) as number;
      if (kept && Date.now() - kept.at < 7 * 86_400_000 && kept.to > first) {
        ch.timeScale().setVisibleRange({ from: Math.max(kept.from, first) as UTCTimestamp, to: kept.to as UTCTimestamp });
      } else {
        const to = trade && breakI != null ? Math.min(n - 1, Math.max(closeI + 12, breakI + 30)) : n - 1;
        ch.timeScale().setVisibleLogicalRange({ from, to: to + 8 });
      }
      framed.current = true;
    }
  }, [c.lines, c.broken, c.levels, c.bars.length, trade, overlay, viewKey]);

  // (The chart is remounted for each market, timeframe and trade, so it is
  // framed once per mount.)

  return <div ref={box} className="tl-lw" style={{ height: narrow ? 420 : 480 }} />;
}
