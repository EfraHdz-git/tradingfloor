import "pixi.js/unsafe-eval"; // keeps PixiJS working under the strict CSP (no eval)
import { Application, TextureStyle } from "pixi.js";
import { useEffect, useRef, useState } from "react";
import { getJSON, money, useStream } from "../api";
import { loadArt } from "./art";
import Dialog, { TeamCard } from "./Dialog";
import Hud from "./Hud";
import { FloorState, FloorWorld, ROOMS, Selected, Ticker, WORLD_W } from "./world";

TextureStyle.defaultOptions.scaleMode = "nearest";

type Me = { owner: boolean };

// The floor in a React component: PixiJS draws the building; the floor state
// comes from /api/app/floor and every live event moves the characters.
export default function FloorView({ preview = false, height }: { preview?: boolean; height?: number }) {
  const host = useRef<HTMLDivElement>(null);
  const world = useRef<FloorWorld | null>(null);
  const [sel, setSel] = useState<Selected | null>(null);
  const [teams, setTeams] = useState<Record<string, TeamCard>>({});
  const [mini, setMini] = useState<{ x: number; w: number; couriers: number[] }>({ x: 0, w: 0, couriers: [] });
  const [failed, setFailed] = useState(false);
  const [owner, setOwner] = useState(false);
  const [testing, setTesting] = useState("");
  const [floor, setFloor] = useState<FloorState | null>(null);
  const [tickers, setTickers] = useState<Ticker[]>([]);

  useEffect(() => {
    let cancelled = false;
    let app: Application | null = null;
    const timers: ReturnType<typeof setInterval>[] = [];
    let ro: ResizeObserver | undefined;
    (async () => {
      try {
        await document.fonts.load("10px 'Press Start 2P'");
      } catch {
        /* draw with the fallback font */
      }
      const a = new Application();
      try {
        await a.init({ background: "#0b0f14", antialias: false, resolution: window.devicePixelRatio || 1, autoDensity: true, preference: "webgl" });
      } catch {
        if (!cancelled) setFailed(true);
        return;
      }
      if (cancelled || !host.current) {
        a.destroy(true);
        return;
      }
      app = a;
      host.current.appendChild(a.canvas);
      const art = await loadArt();
      if (cancelled) return; // the cleanup destroys the app
      const w = new FloorWorld(a, { preview, art, onSelect: (s) => setSel(s) });
      world.current = w;
      if (new URLSearchParams(window.location.search).has("debug")) (window as any).__floor = w; // for UI tests
      const fit = () => {
        if (!host.current) return;
        const r = host.current.getBoundingClientRect();
        a.renderer.resize(r.width, r.height);
        w.setViewport(r.width, r.height);
      };
      ro = new ResizeObserver(fit);
      ro.observe(host.current);
      fit();
      a.ticker.add((t) => w.update(t.deltaMS));
      const load = () =>
        getJSON<FloorState>("/api/app/floor")
          .then((f) => {
            w.applyState(f);
            setFloor(f);
          })
          .catch(() => {});
      const prices = () =>
        getJSON<Ticker[]>("/api/app/tickers")
          .then((t) => {
            w.setTickers(t);
            setTickers(t);
          })
          .catch(() => {});
      await load();
      prices();
      const room = ROOMS.find((r) => `#${r.id}` === window.location.hash);
      if (room && !preview) w.showRoom(room.x, room.w, true);
      timers.push(setInterval(load, 30_000), setInterval(prices, 60_000));
    })();
    timers.push(
      setInterval(() => {
        if (world.current) setMini(world.current.view());
      }, 200),
    );
    if (!preview) {
      getJSON<Me>("/api/app/me").then((m) => setOwner(m.owner)).catch(() => {});
      getJSON<{ teams: TeamCard[] | null; currency: string }>("/api/app/scorecard")
        .then((s) => setTeams(Object.fromEntries((s.teams ?? []).map((t) => [t.team, { ...t, currency: s.currency }]))))
        .catch(() => {});
    }
    return () => {
      cancelled = true;
      timers.forEach(clearInterval);
      ro?.disconnect();
      world.current?.destroy();
      world.current = null;
      app?.destroy(true);
    };
  }, [preview]);

  useStream((e) => {
    const w = world.current;
    if (!w) return;
    w.onEvent(e.type, e.data);
    if (["position.opened", "position.closed", "position.update", "candidate", "round.decided"].includes(e.type)) {
      getJSON<FloorState>("/api/app/floor")
        .then((f) => {
          w.applyState(f);
          setFloor(f);
        })
        .catch(() => {});
    }
  });

  const testRound = async () => {
    setTesting("...");
    try {
      const r = await fetch("/api/app/demo", { method: "POST", credentials: "same-origin" });
      setTesting(r.ok ? "" : r.status === 409 ? "PLAYING" : "FAILED");
    } catch {
      setTesting("FAILED");
    }
    setTimeout(() => setTesting(""), 3000);
  };

  if (failed) return <div className="center faint">The floor needs WebGL.</div>;
  return (
    <div className="floor" style={{ height: height ?? "calc(100vh - 52px)" }}>
      <div ref={host} className="floor-canvas" />
      {!preview && (
        <div className="minimap">
          {ROOMS.map((r) => (
            <button
              key={r.id}
              className="mm-room"
              style={{ left: `${(r.x / WORLD_W) * 100}%`, width: `${(r.w / WORLD_W) * 100}%` }}
              onClick={() => world.current?.showRoom(r.x, r.w)}
              title={r.name.toLowerCase()}
            />
          ))}
          <div className="mm-view" style={{ left: `${(mini.x / WORLD_W) * 100}%`, width: `${(mini.w / WORLD_W) * 100}%` }} />
          {mini.couriers.map((x, i) => (
            <div key={i} className="mm-dot" style={{ left: `${(x / WORLD_W) * 100}%` }} />
          ))}
        </div>
      )}
      {!preview && floor && <Hud floor={floor} />}
      {!preview && owner && (
        <button className="nes-btn test-btn" onClick={testRound} disabled={!!testing}>
          {testing || "TEST ROUND"}
        </button>
      )}
      {sel && !preview && (
        <Dialog sel={sel} team={sel.team ? teams[sel.team] : undefined} floor={floor} tickers={tickers} money={money} onClose={() => setSel(null)} />
      )}
    </div>
  );
}
