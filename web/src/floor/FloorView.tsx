import "pixi.js/unsafe-eval"; // keeps PixiJS working under the strict CSP (no eval)
import { Application, TextureStyle } from "pixi.js";
import { useEffect, useRef, useState } from "react";
import { getJSON, teamColor, teamName, useStream } from "../api";
import { FloorState, FloorWorld, ROOMS, Selected, WORLD_W } from "./world";

TextureStyle.defaultOptions.scaleMode = "nearest";

// The floor in a React component: PixiJS draws the building; the floor state
// comes from /api/app/floor and every live event moves the characters.
export default function FloorView({ preview = false, height }: { preview?: boolean; height?: number }) {
  const host = useRef<HTMLDivElement>(null);
  const world = useRef<FloorWorld | null>(null);
  const [sel, setSel] = useState<{ s: Selected; x: number; y: number } | null>(null);
  const [mini, setMini] = useState<{ x: number; w: number; couriers: number[] }>({ x: 0, w: 0, couriers: [] });
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let cancelled = false;
    let app: Application | null = null;
    let timer: ReturnType<typeof setInterval> | undefined;
    let ro: ResizeObserver | undefined;
    (async () => {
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
      const w = new FloorWorld(a, { preview, onSelect: (s, x, y) => setSel(s ? { s, x, y } : null) });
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
      const load = () => getJSON<FloorState>("/api/app/floor").then((f) => w.applyState(f)).catch(() => {});
      await load();
      // #judges, #committee… opens the floor at that room
      const room = ROOMS.find((r) => `#${r.id}` === window.location.hash);
      if (room && !preview) w.scrollTo(room.x + room.w / 2, true);
      timer = setInterval(() => {
        load();
      }, 30_000);
    })();
    const miniTimer = setInterval(() => {
      if (world.current) setMini(world.current.view());
    }, 200);
    return () => {
      cancelled = true;
      clearInterval(miniTimer);
      if (timer) clearInterval(timer);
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
      getJSON<FloorState>("/api/app/floor").then((f) => w.applyState(f)).catch(() => {});
    }
  });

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
              onClick={() => world.current?.scrollTo(r.x + r.w / 2)}
              title={r.name.toLowerCase()}
            />
          ))}
          <div className="mm-view" style={{ left: `${(mini.x / WORLD_W) * 100}%`, width: `${(mini.w / WORLD_W) * 100}%` }} />
          {mini.couriers.map((x, i) => (
            <div key={i} className="mm-dot" style={{ left: `${(x / WORLD_W) * 100}%` }} />
          ))}
        </div>
      )}
      {sel && !preview && (
        <div className="card-pop" style={{ left: Math.min(sel.x + 12, window.innerWidth - 240), top: Math.max(60, sel.y - 40) }}>
          <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
            {sel.s.team && <i className="swatch" style={{ background: teamColor(sel.s.team) }} />}
            <strong>{sel.s.title}</strong>
            {sel.s.team && <span className="faint">{teamName(sel.s.team)}</span>}
          </div>
          <div className="mono">{sel.s.model}</div>
          {sel.s.effort && <div className="faint">{sel.s.effort}</div>}
        </div>
      )}
    </div>
  );
}
