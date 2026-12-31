import { useEffect, useMemo, useState } from "react";
import { HttpError, getJSON } from "../api";
import { Empty, Loading, PageHead, Section } from "../components/Section";
import { ChartBox, Legend, LiveDot, rText, useLiveChart, type Level, type Line, type Setup, type Trade } from "../components/TrendChart";

// Tori Trades' trend line strategy (4-hour chart, paper only): the A+ lines
// it watches on each market, the breaks and the trades they opened.

type Market = { last_close: number; last_bar: string; atr?: number; lines: Line[] | null; broken?: Line[] | null; levels?: Level[] | null; break?: Setup; error?: string };
type Watch = { updated: string; markets: Record<string, Market> };
type TF = { id: string; label: string; strategy: string; title: string };
type Board = { watches: Record<string, Watch>; timeframes: TF[]; trades: Trade[]; rules: string[] };

const p = (v: number) => (Math.abs(v) >= 1000 ? v.toFixed(1) : Math.abs(v) >= 10 ? v.toFixed(2) : v.toFixed(4));
const when = (s: string) => new Date(s).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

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

// ChartSection: the selected market's live chart, or a trade's.
function ChartSection({ epic, tf, tfLabel, trade, onTrade }: { epic: string; tf: string; tfLabel: string; trade: Trade | null; onTrade: (t: Trade | null) => void }) {
  const state = useLiveChart(epic, tf);
  const shown = trade && trade.epic === epic && trade.tf === tf ? trade : null;
  const meta = shown ? (
    <button className="link-btn" onClick={() => onTrade(null)}>
      Show the lines watched now
    </button>
  ) : (
    <LiveDot at={state.liveAt} streaming={state.streaming} />
  );
  return (
    <Section title={`${epic} · ${tfLabel} chart`} meta={meta}>
      <ChartBox epic={epic} tf={tf} state={state} trade={shown} />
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
      <Legend trade={!!shown} />
    </Section>
  );
}
