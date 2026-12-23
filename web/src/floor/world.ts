// The floor: a side-scrolling building the round travels through, left to
// right. A courier carries each round's market ticket from the trading pit,
// through the team offices, the judges and the committee, to the decision
// doors; every agent is a character in TradeLab's pixel style.
import { Application, Container, Graphics, Sprite, Text } from "pixi.js";
import type { Texture } from "pixi.js";
import type { Art } from "./art";
import { Frames, Mood, PX, Prop, framesFor, lookFor } from "./sprites";

export type Member = { role: string; provider: string; model: string; effort?: string };
export type FloorPos = { epic: string; action: string; live: boolean; progress: number; since: string };
export type FloorTeam = { name: string; provider: string; members: Member[]; out_of_budget: boolean; positions: FloorPos[] | null };
export type ScanHit = { epic: string; reason: string; trigger: string; picked: boolean };
export type Regime = { epic: string; regime: string; bias: string; key_levels: string; note: string };
export type FloorState = {
  rounds_today?: number;
  scan?: { at: string; hits: ScanHit[] | null; note?: string };
  regimes?: Regime[] | null;
  regime_at?: string;
  regime_by?: string;
  timezone?: string;
  mode: string;
  in_entry_window: boolean;
  markets_open: boolean;
  teams: FloorTeam[];
  shared: Member[];
  champion?: string;
  waiting: FloorPos[] | null;
  recent: { id: string; epic: string; decision: string; winner?: string; at: string; running?: boolean }[] | null;
};
export type Ticker = { epic: string; name: string; bid: number; change_pct: number; status: string };
export type Selected = { key: string; title: string; team?: string; role: string; model: string; provider: string; effort?: string };

export const WORLD_H = 440;
const GROUND = 404;
const PIT_W = 788; // the trading pit is the first room (its art is 1376x768, fitted to WORLD_H)
const K = PIT_W / 1376; // art pixels -> world
// the black board in the art, where the live prices go
const BOARD = { x: 438 * K, y: 76 * K, w: 851 * K, h: 124 * K };
const SHIFT = PIT_W - 560; // every later room was laid out from x=560
const sx = (x: number) => (x >= 560 ? x + SHIFT : x);
export const ROOMS = [
  { id: "pit", x: 0, w: PIT_W, name: "TRADING PIT" },
  { id: "tower", x: sx(560), w: 760, name: "TEAMS" },
  { id: "hall", x: sx(1320), w: 520, name: "JUDGES" },
  { id: "chamber", x: sx(1840), w: 520, name: "COMMITTEE" },
  { id: "outcome", x: sx(2360), w: 660, name: "DECISION" },
  { id: "trading", x: sx(3020), w: 600, name: "TRADING ROOM" },
  { id: "audit", x: sx(3620), w: 640, name: "AUDIT" },
] as const;
export const WORLD_W = sx(4260);

const TEAM_COLORS: Record<string, number> = { gemini: 0x5b8def, openai: 0x3fb68b, anthropic: 0xd9a441, chatgpt: 0xa78bfa };
const PROVIDER_TEAM: Record<string, string> = { google: "gemini", openai: "openai", anthropic: "anthropic" };
const TOWER_ORDER = ["gemini", "openai", "anthropic", "chatgpt"];
const STORY_H = 92;
const storyFloor = (i: number) => GROUND - i * STORY_H;
const FONT = "'Press Start 2P', monospace";

const ROLE_PROP: Record<string, Prop> = {
  discovery: "magnifier",
  confirmation: "pen",
  judge: "clipboard",
  recheck: "pin",
  manager: "headset",
  scout: "binoculars",
  strategist: "pointer",
  committee: "gavel",
  evaluator: "glasses",
  inspector: "badge",
  reviewer: "mug",
  visitor: "visitor",
};

class Char {
  sprite: Sprite;
  mood: Mood = "idle";
  base: Mood = "idle";
  t = Math.random() * 1000;
  until = 0;
  bubble?: Text;
  bubbleUntil = 0;
  walking = false;
  baseY: number;
  constructor(
    public frames: Frames,
    public info: Selected,
    x: number,
    y: number,
    public scale = PX,
  ) {
    this.sprite = new Sprite(frames.idle[0]);
    this.sprite.anchor.set(0.5, 1);
    this.sprite.scale.set(scale);
    this.sprite.position.set(x, y);
    this.baseY = y;
  }
  set(m: Mood, ms: number, now: number) {
    this.mood = m;
    this.until = now + ms;
  }
  update(dt: number, now: number) {
    this.t += dt;
    if (!this.walking && now >= this.until) this.mood = this.base;
    const m: Mood = this.walking ? "walk" : this.mood;
    const list = this.frames[m];
    const speed = m === "walk" ? 140 : m === "work" ? 160 : m === "cheer" || m === "dance" || m === "panic" ? 180 : 420;
    const frame = Math.floor(this.t / speed);
    this.sprite.texture = list[frame % list.length];
    // a small hop when cheering (generated characters have two poses, so
    // excitement shows as movement, not as a different person)
    const hop = m === "cheer" || m === "celebrate" || m === "dance";
    if (!this.walking) this.sprite.y = this.baseY - (hop && frame % 2 ? 4 : 0);
    if (this.bubble) {
      this.bubble.visible = now < this.bubbleUntil;
      this.bubble.position.set(this.sprite.x, this.sprite.y - this.sprite.height - 6);
    }
  }
}

type Step = { x: number; dwell: number; onArrive?: () => void };

class Courier {
  ticket: Container;
  steps: Step[] = [];
  arrivedAt = -1;
  done = false;
  alpha = 1;
  constructor(
    public char: Char,
    epic: string,
    demo: boolean,
  ) {
    this.ticket = new Container();
    const bg = new Graphics().rect(-30, -10, 60, 18).fill({ color: demo ? 0xff9a3c : 0xf4efe1 }).stroke({ color: 0x0b0f14, width: 2 });
    const label = new Text({ text: (demo ? "TEST " : "") + epic.slice(0, 7), style: { fontFamily: FONT, fontSize: 7, fill: 0x1a1d22 } });
    label.anchor.set(0.5);
    label.y = -1;
    this.ticket.addChild(bg, label);
  }
}

export type WorldOpts = { preview?: boolean; art?: Art | null; onSelect?: (s: Selected | null, x: number, y: number) => void };

// artFrames turns generated sprites into a character's moods.
function artFrames(stand: Texture, act: Texture, react?: Texture, walk?: Texture, stressed?: Texture): Frames {
  return {
    idle: [stand],
    alert: [stand],
    sleep: [stand],
    slumped: [stressed ?? stand],
    work: [act, stand],
    walk: walk ? [walk, stand] : [stand],
    cheer: [react ?? act],
    celebrate: [react ?? act, stand],
    dance: [act, react ?? stand],
    stressed: [stressed ?? stand],
    panic: [stressed ?? act, act],
  };
}

export class FloorWorld {
  root = new Container();
  private bg = new Container();
  private rest = new Container();
  private screens = new Container();
  private actors = new Container();
  private front = new Container();
  private frontRest = new Container();
  private fx = new Container();
  private chars = new Map<string, Char>();
  private pit: Char[] = [];
  private slips: { g: Graphics; vx: number; vy: number; life: number }[] = [];
  private couriers = new Map<string, Courier>();
  private doors: { g: Graphics; x: number; open: number }[] = [];
  private monitors = new Container();
  private waitBoard = new Container();
  private overlays = new Map<string, Container>();
  private stamps: { obj: Container; from: number; until: number }[] = [];
  private tweens: { obj: Container; fx: number; fy: number; tx: number; ty: number; t: number; dur: number; done?: () => void }[] = [];
  private board = new Container();
  private tape = new Container();
  private tapeText?: Text;
  private state?: FloorState;
  private built = false;
  private now = 0;
  camX = 0;
  private camTarget = 0;
  private zoom = 1;
  private viewW = 800;
  private followUntil = 0;
  private dragging = false;
  private dragFrom = 0;
  private dragCam = 0;
  private autoDir = 1;

  constructor(
    private app: Application,
    private opts: WorldOpts = {},
  ) {
    this.rest.x = SHIFT;
    this.frontRest.x = SHIFT;
    // furniture in front of the characters must not swallow clicks meant for them
    this.frontRest.eventMode = "none";
    this.bg.eventMode = "none";
    this.rest.eventMode = "none";
    this.monitors.x = SHIFT;
    this.waitBoard.x = SHIFT;
    this.front.addChild(this.frontRest);
    this.root.addChild(this.bg, this.rest, this.screens, this.monitors, this.waitBoard, this.actors, this.front, this.fx);
    app.stage.addChild(this.root);
    this.drawPit();
    this.drawRest();
    if (!opts.preview) this.enableDrag();
  }

  // ===== The trading pit =====

  private drawPit() {
    const art = this.opts.art;
    if (art) {
      const bg = new Sprite(art.pit);
      bg.scale.set(PIT_W / art.pit.width);
      this.bg.addChild(bg);
      const rail = new Sprite(art.rail); // in front of the balcony's people
      rail.eventMode = "none"; // painted furniture never takes a click from the people behind it
      rail.scale.set(PIT_W / art.pit.width);
      rail.position.set(0, 326 * K);
      this.front.addChild(rail);
    } else {
      const g = new Graphics().rect(0, 0, PIT_W, WORLD_H).fill({ color: 0x141a24 });
      g.rect(BOARD.x, BOARD.y, BOARD.w, BOARD.h).fill({ color: 0x050709 });
      g.rect(0, GROUND, PIT_W, WORLD_H - GROUND).fill({ color: 0x18202b });
      this.bg.addChild(g);
    }
    this.bg.addChild(this.board, this.tape);
    const mask = new Graphics().rect(BOARD.x + 4, BOARD.y + BOARD.h - 15, BOARD.w - 8, 12).fill({ color: 0xffffff });
    this.tape.mask = mask;
    this.bg.addChild(mask);
    this.setTickers([]);
  }

  // setTickers fills the board with the markets' prices and runs the tape.
  setTickers(ts: Ticker[]) {
    this.board.removeChildren();
    const list: Ticker[] = ts.length ? ts : Array.from({ length: 11 }, () => ({ epic: "------", name: "", bid: 0, change_pct: 0, status: "" }));
    const cw = (BOARD.w - 12) / 6;
    list.slice(0, 12).forEach((t, i) => {
      const x = BOARD.x + 8 + (i % 6) * cw;
      const y = BOARD.y + 6 + Math.floor(i / 6) * 27;
      const up = t.change_pct >= 0;
      const name = new Text({ text: short(t.epic), style: { fontFamily: FONT, fontSize: 5, fill: 0xffb84d } });
      name.position.set(x, y);
      const px = new Text({ text: t.bid ? fmt(t.bid) : "--", style: { fontFamily: FONT, fontSize: 7, fill: 0xe6edf3 } });
      px.position.set(x, y + 8);
      const ch = new Text({ text: t.bid ? `${up ? "+" : "-"}${Math.abs(t.change_pct).toFixed(2)}%` : "", style: { fontFamily: FONT, fontSize: 5, fill: up ? 0x2fbf8a : 0xf0616d } });
      ch.position.set(x, y + 18);
      this.board.addChild(name, px, ch);
    });
    const text = list.map((t) => `${short(t.epic)} ${t.bid ? fmt(t.bid) : "--"} ${t.change_pct >= 0 ? "+" : "-"}${Math.abs(t.change_pct).toFixed(2)}%`).join("    ");
    this.tape.removeChildren();
    this.tapeText = new Text({ text: text + "    " + text, style: { fontFamily: FONT, fontSize: 6, fill: 0xffb84d } });
    this.tapeText.position.set(BOARD.x + 6, BOARD.y + BOARD.h - 13);
    this.tape.addChild(this.tapeText);
  }

  // The crowd stands on the rim and the three tiers, smaller further back.
  private populatePit() {
    const art = this.opts.art;
    if (!art) return;
    const rows: [number[], number, number][] = [
      [[690, 785, 880, 975, 1070, 1160], 560, 0.36],
      [[735, 835, 935, 1035, 1125], 612, 0.4],
      [[785, 885, 985, 1075], 656, 0.44],
      [[845, 950, 1040], 700, 0.48],
      [[330, 425], 676, 0.46],
    ];
    let n = 0;
    for (const [xs, y, sc] of rows)
      for (const x of xs) {
        const t = art.traders[(n * 5) % art.traders.length];
        const frames = artFrames(t.stand, t.shout); // their own poses only
        const c = this.addArtChar(`pit:${n}`, (x + ((n * 7) % 14) - 7) * K, y * K, { title: "Floor trader", role: "trader", model: "", provider: "" }, frames, sc);
        c.base = "idle";
        this.pit.push(c);
        n++;
      }
  }

  private pitLife(dt: number) {
    const busy = this.state ? this.state.markets_open : true;
    const quiet = this.state ? !this.state.in_entry_window : false;
    for (const c of this.pit) {
      if (this.now < c.until) continue;
      if (!busy) {
        if (Math.random() < dt / 20000) this.say(c, "z z", 2500);
        continue;
      }
      if (Math.random() < dt / (quiet ? 2600 : 1200)) {
        const r = Math.random();
        const m: Mood = r < 0.5 ? "work" : r < 0.68 ? "cheer" : r < 0.8 ? "stressed" : r < 0.9 ? "celebrate" : "alert";
        c.set(m, 900 + Math.random() * 2200, this.now);
        if (m === "cheer" || m === "celebrate") this.throwSlip(c.sprite.x, c.sprite.y - c.sprite.height);
      }
    }
    for (const s of this.slips) {
      s.vy += 0.0009 * dt;
      s.g.x += s.vx * dt;
      s.g.y += s.vy * dt;
      s.g.rotation += 0.01 * dt * Math.sign(s.vx || 1);
      s.life -= dt;
      s.g.alpha = Math.min(1, s.life / 400);
    }
    this.slips = this.slips.filter((s) => {
      if (s.life > 0 && s.g.y < GROUND) return true;
      s.g.destroy();
      return false;
    });
  }

  private throwSlip(x: number, y: number) {
    if (this.slips.length > 40) return;
    const g = new Graphics().rect(-3, -4, 6, 8).fill({ color: 0xf4efe1 }).rect(-3, -2, 6, 1).fill({ color: 0xff9a3c });
    g.position.set(x, y);
    this.fx.addChild(g);
    this.slips.push({ g, vx: (Math.random() - 0.5) * 0.12, vy: -0.25 - Math.random() * 0.15, life: 2200 });
  }

  // ===== The other rooms (laid out from x=560, shifted after the pit) =====

  private drawRest() {
    const g = new Graphics();
    for (const r of ROOMS.slice(1)) {
      const x = r.x - SHIFT;
      g.rect(x, 0, r.w, WORLD_H).fill({ color: 0x0d1219 });
      g.rect(x, 24, r.w, GROUND - 24).fill({ color: r.id === "tower" ? 0x10161e : 0x121821 });
      g.rect(x, GROUND, r.w, WORLD_H - GROUND).fill({ color: 0x18202b });
      g.rect(x, GROUND, r.w, 2).fill({ color: 0x2a3546 });
      for (let k = x + 10; k < x + r.w; k += 40) g.rect(k, GROUND + 14, 20, 2).fill({ color: 0x1d2633 });
      const label = new Text({ text: r.name, style: { fontFamily: FONT, fontSize: 8, fill: 0x5d6b7c } });
      label.position.set(x + 16, 30);
      this.rest.addChild(label);
    }
    TOWER_ORDER.forEach((team, i) => {
      const fy = storyFloor(i);
      const top = fy - STORY_H;
      const color = TEAM_COLORS[team];
      g.rect(600, top + 4, 700, STORY_H - 4).fill({ color: 0x131b25 });
      g.rect(600, fy - 2, 700, 3).fill({ color: 0x2a3546 });
      g.rect(600, top + 4, 4, STORY_H - 4).fill({ color });
      const d = new Graphics();
      for (const dx of [700, 880, 1060]) {
        d.rect(dx - 40, fy - 30, 80, 7).fill({ color: 0x4a3c2f }).stroke({ color: 0x0b0f14, width: 1 });
        d.rect(dx - 40, fy - 23, 80, 21).fill({ color: 0x3a2f25 });
        d.rect(dx + 12, fy - 50, 24, 20).fill({ color: 0x0a0f15 }).stroke({ color: 0x0b0f14, width: 2 });
        d.rect(dx + 14, fy - 48, 20, 15).fill({ color, alpha: 0.3 });
      }
      this.frontRest.addChild(d);
      const name = new Text({ text: team.toUpperCase(), style: { fontFamily: FONT, fontSize: 7, fill: color } });
      name.position.set(1190, top + 12);
      this.rest.addChild(name);
    });
    g.rect(568, 24, 26, GROUND - 24).fill({ color: 0x0e141b });
    g.rect(1380, GROUND - 74, 400, 8).fill({ color: 0x2b231c });
    const bench = new Graphics();
    bench.rect(1380, GROUND - 52, 400, 10).fill({ color: 0x4a3c2f }).stroke({ color: 0x0b0f14, width: 1 });
    bench.rect(1380, GROUND - 42, 400, 42).fill({ color: 0x3a2f25 });
    this.frontRest.addChild(bench);
    const table = new Graphics();
    table.ellipse(2100, GROUND - 22, 180, 20).fill({ color: 0x3a2f25 }).stroke({ color: 0x0b0f14, width: 2 });
    table.ellipse(2100, GROUND - 28, 170, 15).fill({ color: 0x4a3c2f });
    this.frontRest.addChild(table);
    const door = (x: number, color: number, label: string) => {
      g.rect(x - 46, GROUND - 150, 92, 150).fill({ color: 0x0c1117 }).stroke({ color, width: 4 });
      const t = new Text({ text: label, style: { fontFamily: FONT, fontSize: 8, fill: color } });
      t.anchor.set(0.5, 1);
      t.position.set(x, GROUND - 160);
      this.rest.addChild(t);
    };
    door(2470, 0x2fbf8a, "EXECUTE");
    door(2690, 0xff9a3c, "WAIT");
    door(2910, 0x8b98a9, "NO TRADE");
    g.rect(3050, 70, 540, 200).fill({ color: 0x0f151d }).stroke({ color: 0x2a3546, width: 3 });
    g.roundRect(3650, 150, 330, GROUND - 150, 6).fill({ color: 0x14202b, alpha: 0.6 }).stroke({ color: 0x5b8def, width: 2, alpha: 0.35 });
    g.rect(4030, 120, 200, GROUND - 120).fill({ color: 0x151c26 }).stroke({ color: 0x2a3546, width: 2 });
    const desk = new Graphics();
    desk.rect(4070, GROUND - 34, 120, 7).fill({ color: 0x4a3c2f });
    desk.rect(4070, GROUND - 27, 120, 25).fill({ color: 0x3a2f25 });
    this.frontRest.addChild(desk);
    this.rest.addChildAt(g, 0);
    for (const r of ROOMS.slice(1)) {
      const x = r.x - SHIFT;
      const frame = new Graphics().rect(x - 10, 24, 20, GROUND - 144).fill({ color: 0x0b0f14 });
      const d = new Graphics().rect(-6, 0, 12, 120).fill({ color: 0x2a3546 });
      d.position.set(x, GROUND - 120);
      this.rest.addChild(frame, d);
      this.doors.push({ g: d, x: r.x, open: 0 });
    }
  }

  // ===== Characters =====

  private addChar(key: string, x: number, y: number, info: Omit<Selected, "key">, color: number, prop: Prop, name = key) {
    const c = new Char(framesFor(this.app.renderer, lookFor(name, color, prop)), { ...info, key }, x, y);
    if (!this.opts.preview) {
      c.sprite.eventMode = "static";
      c.sprite.cursor = "pointer";
      c.sprite.on("pointertap", (e) => {
        e.stopPropagation();
        c.set("alert", 1500, this.now);
        this.opts.onSelect?.(c.info, e.global.x, e.global.y);
      });
    }
    const bubble = new Text({ text: "", style: { fontFamily: FONT, fontSize: 9, fill: 0xe6edf3 } });
    bubble.anchor.set(0.5, 1);
    bubble.visible = false;
    c.bubble = bubble;
    this.actors.addChild(c.sprite);
    this.fx.addChild(bubble);
    this.chars.set(key, c);
    return c;
  }

  private addArtChar(key: string, x: number, y: number, info: Omit<Selected, "key">, frames: Frames, scale: number) {
    const c = new Char(frames, { ...info, key }, x, y, scale);
    if (!this.opts.preview) {
      c.sprite.eventMode = "static";
      c.sprite.cursor = "pointer";
      c.sprite.on("pointertap", (e) => {
        e.stopPropagation();
        c.set("cheer", 1200, this.now);
        this.opts.onSelect?.(c.info, e.global.x, e.global.y);
      });
    }
    const bubble = new Text({ text: "", style: { fontFamily: FONT, fontSize: 8, fill: 0xe6edf3 } });
    bubble.anchor.set(0.5, 1);
    bubble.visible = false;
    c.bubble = bubble;
    this.actors.addChild(c.sprite);
    this.fx.addChild(bubble);
    this.chars.set(key, c);
    return c;
  }

  private buildCast(f: FloorState) {
    const info = (title: string, m: Member, team?: string) => ({ title, team, role: m.role, model: m.model, provider: m.provider, effort: m.effort });
    this.populatePit();
    for (const t of f.teams) {
      const i = TOWER_ORDER.indexOf(t.name);
      if (i < 0) continue;
      const fy = storyFloor(i);
      const color = TEAM_COLORS[t.name] ?? 0x8b98a9;
      const byRole = (r: string) => t.members.find((m) => m.role === r);
      if (t.name === "chatgpt") {
        const v = byRole("visitor") ?? { role: "visitor", provider: "openai", model: "ChatGPT" };
        this.addChar("chatgpt:visitor", sx(700), fy - 2, info("ChatGPT", v, "chatgpt"), color, "visitor").base = "work";
        continue;
      }
      ([["discovery", 700, "Analyst"], ["confirmation", 880, "Sceptic"], ["recheck", 1060, "Watcher"]] as const).forEach(([role, x, title]) => {
        const m = byRole(role);
        if (m) this.addChar(`${t.name}:${role}`, sx(x), fy - 2, info(title, m, t.name), color, ROLE_PROP[role]).base = "work";
      });
      const ov = new Container();
      ov.addChild(new Graphics().rect(604, fy - STORY_H + 6, 694, STORY_H - 8).fill({ color: 0x0b0f14, alpha: 0.62 }));
      const out = new Text({ text: "OUT", style: { fontFamily: FONT, fontSize: 12, fill: 0xf0616d } });
      out.anchor.set(0.5);
      out.position.set(950, fy - STORY_H / 2);
      ov.addChild(out);
      ov.visible = false;
      ov.x = SHIFT;
      this.fx.addChild(ov);
      this.overlays.set(t.name, ov);
      const ji = ["gemini", "openai", "anthropic"].indexOf(t.name);
      const j = byRole("judge");
      if (j && ji >= 0) this.addChar(`${t.name}:judge`, sx(1460 + ji * 120), GROUND - 74, info("Judge", j, t.name), color, "clipboard");
      const mg = byRole("manager");
      if (mg && ji >= 0) this.addChar(`${t.name}:manager`, sx(3140 + ji * 170), GROUND - 4, info("Trader", mg, t.name), color, "headset");
    }
    f.shared
      .filter((m) => m.role === "committee")
      .forEach((m, i) => this.addChar(`committee:${m.provider}`, sx(1990 + i * 110), GROUND - 40, info("Committee", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "gavel", `committee-${m.provider}`));
    const scout = f.shared.find((m) => m.role === "scout");
    const art = this.opts.art;
    const balcony = 392 * K; // on the deck, behind the front railing
    if (scout && art) {
      const a = art.agents.scout;
      this.addArtChar("scout", 255 * K, balcony, info("Scout", scout), artFrames(a.stand, a.stand), 0.38);
    } else if (scout) this.addChar("scout", 172, balcony, info("Scout", scout), 0x9aa7b8, "binoculars", "scout");
    f.shared
      .filter((m) => m.role === "strategist")
      .forEach((m, i) => {
        const key = `strategist:${m.provider}`;
        if (art) {
          const pose = art.poses[[3, 4, 7][i % 3]];
          this.addArtChar(key, [70, 132, 192][i % 3] * K, balcony, info("Strategist", m), artFrames(pose, pose), 0.37);
        } else this.addChar(key, 20 + i * 45, balcony, info("Strategist", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "pointer", key);
      });
    f.shared
      .filter((m) => m.role === "evaluator")
      .forEach((m, i) => this.addChar(`evaluator:${m.provider}`, sx(3710 + i * 70), GROUND - 4, info("Auditor", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "glasses", `eval-${m.provider}`));
    const insp = f.shared.find((m) => m.role === "inspector");
    if (insp) this.addChar("inspector", sx(3930), GROUND - 4, info("Vertex inspector", insp), 0x4285f4, "badge", "inspector");
    const rev = f.shared.find((m) => m.role === "reviewer");
    if (rev) this.addChar("reviewer", sx(4130), GROUND - 4, info("Reviewer", rev), 0xd9a441, "mug", "reviewer");
  }

  // ===== State and events =====

  applyState(f: FloorState) {
    this.state = f;
    if (!this.built) {
      this.buildCast(f);
      this.built = true;
    }
    for (const t of f.teams) {
      const ov = this.overlays.get(t.name);
      if (ov) ov.visible = t.out_of_budget;
    }
    this.drawMonitors(f);
    this.drawWaitBoard(f);
    if (f.champion) {
      const c = this.chars.get(`${f.champion}:discovery`);
      if (c) this.say(c, "★", 1e12);
    }
  }

  private drawMonitors(f: FloorState) {
    this.monitors.removeChildren();
    const ps: (FloorPos & { team: string })[] = [];
    for (const t of f.teams) for (const p of t.positions ?? []) ps.push({ ...p, team: t.name });
    ps.sort((a, b) => Number(b.live) - Number(a.live));
    ps.slice(0, 12).forEach((p, i) => {
      const color = TEAM_COLORS[p.team] ?? 0x8b98a9;
      const m = new Container();
      const g = new Graphics().rect(0, 0, 80, 70).fill({ color: 0x050709 }).stroke({ color, width: p.live ? 4 : 2, alpha: p.live ? 1 : 0.6 });
      g.rect(8, 50, 64, 5).fill({ color: 0x1c2532 });
      g.rect(8, 50, Math.max(2, 64 * Math.min(1, p.progress)), 5).fill({ color: 0x2fbf8a });
      const up = p.action === "BUY";
      const t1 = new Text({ text: p.epic.slice(0, 7), style: { fontFamily: FONT, fontSize: 7, fill: 0xe6edf3 } });
      t1.position.set(8, 10);
      const t2 = new Text({ text: up ? "▲" : "▼", style: { fontFamily: FONT, fontSize: 12, fill: up ? 0x2fbf8a : 0xf0616d } });
      t2.position.set(8, 26);
      m.addChild(g, t1, t2);
      if (p.live) {
        const live = new Text({ text: "LIVE", style: { fontFamily: FONT, fontSize: 6, fill: 0x2fbf8a } });
        live.position.set(44, 30);
        m.addChild(live);
      }
      m.position.set(3066 + (i % 6) * 88, 84 + Math.floor(i / 6) * 92);
      this.monitors.addChild(m);
    });
  }

  private drawWaitBoard(f: FloorState) {
    this.waitBoard.removeChildren();
    (f.waiting ?? []).slice(0, 6).forEach((w, i) => {
      const card = new Container();
      card.addChild(new Graphics().rect(0, 0, 72, 18).fill({ color: 0x2a1d0e }).stroke({ color: 0xff9a3c, width: 2 }));
      const t = new Text({ text: w.epic.slice(0, 7), style: { fontFamily: FONT, fontSize: 6, fill: 0xffc58a } });
      t.position.set(6, 6);
      card.addChild(t);
      card.position.set(2655 + (i % 2) * 76 - 38, GROUND - 140 + Math.floor(i / 2) * 22);
      this.waitBoard.addChild(card);
    });
  }

  private say(c: Char, text: string, ms: number) {
    if (!c.bubble) return;
    c.bubble.text = text;
    c.bubbleUntil = this.now + ms;
  }

  private stamp(text: string, color: number, x: number, y: number, ms = 2600) {
    const c = new Container();
    const t = new Text({ text, style: { fontFamily: FONT, fontSize: 16, fill: color } });
    t.anchor.set(0.5);
    const b = new Graphics().rect(-t.width / 2 - 12, -t.height / 2 - 8, t.width + 24, t.height + 16).stroke({ color, width: 4 });
    c.addChild(b, t);
    c.position.set(x, y);
    c.rotation = -0.08;
    this.fx.addChild(c);
    this.stamps.push({ obj: c, from: this.now, until: this.now + ms });
  }

  private tween(obj: Container, tx: number, ty: number, dur: number, done?: () => void) {
    this.tweens.push({ obj, fx: obj.x, fy: obj.y, tx, ty, t: 0, dur, done });
  }

  private flyTicket(from: { x: number; y: number }, to: { x: number; y: number }, color: number) {
    const t = new Graphics().rect(-7, -5, 14, 10).fill({ color: 0xf4efe1 }).stroke({ color, width: 2 });
    t.position.set(from.x, from.y);
    this.fx.addChild(t);
    this.tween(t, to.x, to.y, 700, () => t.destroy());
  }

  private courier(roundId: string, epic = "", demo = false): Courier {
    let c = this.couriers.get(roundId);
    if (c) return c;
    const info = { title: "Courier", role: "courier", model: epic, provider: "" };
    const a = this.opts.art?.agents.courier;
    const ch = a
      ? this.addArtChar(`courier:${roundId}`, 300, GROUND - 4, info, artFrames(a.stand, a.walk, a.stand, a.walk), 0.46)
      : this.addChar(`courier:${roundId}`, 300, GROUND - 4, info, 0xff9a3c, "satchel", "courier");
    this.front.addChild(ch.sprite);
    c = new Courier(ch, epic, demo);
    this.fx.addChild(c.ticket);
    this.couriers.set(roundId, c);
    this.followUntil = 0;
    return c;
  }

  onEvent(type: string, d: any) {
    const now = this.now;
    const demo = !!d?.demo;
    switch (type) {
      case "round.started": {
        const scout = this.chars.get("scout");
        if (scout) {
          scout.set("alert", 2500, now);
          this.say(scout, "!", 2500);
        }
        for (const p of this.pit) if (Math.random() < 0.6) p.set("cheer", 1500 + Math.random() * 1000, now);
        const c = this.courier(d.round_id, d.epic, demo);
        this.flyTicket({ x: 930 * K, y: 600 * K }, { x: 300, y: GROUND - 70 }, 0xff9a3c);
        c.steps.push({ x: sx(640), dwell: 800 });
        for (const team of (d.teams as string[]) ?? []) {
          this.chars.get(`${team}:discovery`)?.set("work", 60_000, now);
          this.chars.get(`${team}:visitor`)?.set("work", 60_000, now);
        }
        break;
      }
      case "agent.done": {
        const team = d.team as string;
        const role = d.role as string;
        if (role === "discovery") {
          const a = this.chars.get(`${team}:discovery`);
          const s = this.chars.get(`${team}:confirmation`);
          if (a) a.until = 0;
          if (a && s) {
            this.flyTicket({ x: a.sprite.x, y: a.sprite.y - 40 }, { x: s.sprite.x, y: s.sprite.y - 40 }, TEAM_COLORS[team] ?? 0x8b98a9);
            s.set("stressed", 60_000, now);
          }
        } else if (role === "confirmation") {
          const s = this.chars.get(`${team}:confirmation`) ?? this.chars.get(`${team}:visitor`);
          if (s) s.until = 0;
        } else if (role === "judge") {
          const j = this.chars.get(`${team}:judge`);
          if (j) {
            j.set("alert", 2500, now);
            this.say(j, "✓", 3000);
          }
        } else if (role === "committee") {
          const c = this.chars.get(`committee:${d.provider}`);
          if (c) {
            c.set("work", 800, now);
            this.say(c, "✓", 2500);
          }
        } else if (role === "manager") this.chars.get(`${team}:manager`)?.set("work", 2500, now);
        else if (role === "candidate") this.chars.get(`${team}:recheck`)?.set("work", 2500, now);
        else if (role === "evaluator") this.chars.get(`evaluator:${d.provider}`)?.set("work", 2000, now);
        else if (role === "regime") this.chars.get(`strategist:${d.provider}`)?.set("work", 2500, now);
        else if (role === "scout") this.chars.get("scout")?.set("alert", 2500, now);
        else if (role === "reviewer") this.chars.get("reviewer")?.set("work", 5000, now);
        break;
      }
      case "round.proposals": {
        const c = this.courier(d.round_id, d.epic, demo);
        for (const p of (d.proposals as { team: string; action: string; entry: string }[]) ?? []) {
          const s = this.chars.get(`${p.team}:confirmation`) ?? this.chars.get(`${p.team}:visitor`);
          if (!s) continue;
          s.until = 0;
          this.say(s, p.action === "BUY" ? (p.entry === "wait" ? "▲ WAIT" : "▲") : p.action === "SELL" ? (p.entry === "wait" ? "▼ WAIT" : "▼") : "-", 6000);
          this.flyTicket({ x: s.sprite.x, y: s.sprite.y - 40 }, { x: sx(640), y: GROUND - 60 }, TEAM_COLORS[p.team] ?? 0x8b98a9);
        }
        c.steps.push({
          x: sx(1420),
          dwell: 1200,
          onArrive: () => {
            for (const t of ["gemini", "openai", "anthropic"]) this.chars.get(`${t}:judge`)?.set("work", 4000, this.now);
          },
        });
        break;
      }
      case "round.decided": {
        const c = this.courier(d.round_id, d.epic, demo);
        const decision = d.decision as string;
        const color = decision === "EXECUTE" ? 0x2fbf8a : decision === "WAIT" ? 0xff9a3c : 0x8b98a9;
        const door = sx(decision === "EXECUTE" ? 2470 : decision === "WAIT" ? 2690 : 2910);
        c.steps.push({
          x: sx(1960),
          dwell: 1800,
          onArrive: () => {
            const decider = this.chars.get(`committee:${d.committee}`);
            if (decider) {
              decider.set("celebrate", 2000, this.now);
              this.say(decider, "★", 2500);
            }
            this.stamp(decision === "NO_TRADE" ? "NO TRADE" : decision === "NONE" ? "NO PICK" : decision, color, sx(2100), GROUND - 150);
            if (d.winner_team) {
              const w = this.chars.get(`${d.winner_team}:discovery`) ?? this.chars.get(`${d.winner_team}:visitor`);
              if (w) {
                w.set("cheer", 5000, this.now);
                this.say(w, "★ WIN", 5000);
              }
            }
          },
        });
        c.steps.push({ x: door, dwell: 1200 });
        const last = decision === "EXECUTE" ? sx(3260) : door;
        if (decision === "EXECUTE") c.steps.push({ x: last, dwell: 1500 });
        c.steps.push({ x: last, dwell: 0, onArrive: () => (c.done = true) });
        break;
      }
      case "position.closed": {
        this.chars.get(`${d.team}:manager`)?.set(d.outcome === "win" ? "cheer" : d.outcome === "loss" ? "slumped" : "alert", 6000, now);
        break;
      }
    }
  }

  // ===== Camera =====

  setViewport(w: number, h: number) {
    this.viewW = w;
    this.zoom = Math.max(0.5, Math.min(2, h / WORLD_H)); // up to the art's full resolution
    this.root.scale.set(this.zoom);
    this.root.y = Math.max(0, (h - WORLD_H * this.zoom) / 2);
  }

  private visibleW() {
    return this.viewW / this.zoom;
  }

  // showRoom brings a room into view: centred, or from its left edge when it
  // is wider than the screen.
  showRoom(x: number, w: number, jump = false) {
    const vw = this.visibleW();
    this.scrollTo(w > vw ? x + vw / 2 : x + w / 2, jump);
  }

  scrollTo(worldX: number, jump = false) {
    this.camTarget = worldX - this.visibleW() / 2;
    if (jump) this.camX = Math.max(0, Math.min(WORLD_W - this.visibleW(), this.camTarget));
    this.followUntil = this.now + (jump ? 30000 : 8000);
  }

  private enableDrag() {
    const s = this.app.stage;
    s.eventMode = "static";
    s.hitArea = this.app.screen;
    s.on("pointerdown", (e) => {
      this.dragging = true;
      this.dragFrom = e.global.x;
      this.dragCam = this.camTarget;
      this.opts.onSelect?.(null, 0, 0);
    });
    s.on("pointerup", () => (this.dragging = false));
    s.on("pointerupoutside", () => (this.dragging = false));
    s.on("pointermove", (e) => {
      if (!this.dragging) return;
      this.camTarget = this.dragCam - (e.global.x - this.dragFrom) / this.zoom;
      this.followUntil = this.now + 8000;
    });
    s.on("wheel", (e: any) => {
      this.camTarget += (e.deltaX || e.deltaY) / this.zoom;
      this.followUntil = this.now + 8000;
    });
  }

  // ===== Frame loop =====

  update(dtMs: number) {
    this.now += dtMs;
    const now = this.now;
    for (const [id, c] of this.couriers) {
      const ch = c.char;
      const step = c.steps[0];
      if (step) {
        const dx = step.x - ch.sprite.x;
        if (Math.abs(dx) > 2) {
          ch.walking = true;
          ch.sprite.scale.x = dx < 0 ? -ch.scale : ch.scale;
          ch.sprite.x += Math.sign(dx) * Math.min(Math.abs(dx), 0.26 * dtMs);
          c.arrivedAt = -1;
        } else {
          ch.walking = false;
          if (c.arrivedAt < 0) {
            c.arrivedAt = now;
            step.onArrive?.();
          }
          if (now - c.arrivedAt >= step.dwell) {
            c.steps.shift();
            c.arrivedAt = -1;
          }
        }
      } else ch.walking = false;
      c.ticket.position.set(ch.sprite.x, ch.sprite.y - ch.sprite.height - 14);
      if (c.done) {
        c.alpha -= dtMs / 900;
        ch.sprite.alpha = c.ticket.alpha = Math.max(0, c.alpha);
        if (c.alpha <= 0) {
          ch.sprite.destroy();
          ch.bubble?.destroy();
          c.ticket.destroy();
          this.chars.delete(`courier:${id}`);
          this.couriers.delete(id);
        }
      }
    }
    this.pitLife(dtMs);
    const quiet = this.state ? !this.state.markets_open || !this.state.in_entry_window : false;
    for (const [key, c] of this.chars) {
      if (!key.startsWith("courier:") && !key.startsWith("pit:") && !c.walking && now >= c.until && Math.random() < dtMs / (quiet ? 30000 : 12000)) {
        // dozing agents stay standing (the lying-down pose reads as broken behind desks and railings)
        if (quiet && !key.includes("manager")) {
          c.set("idle", 6000, now);
          this.say(c, "z z", 3000);
        }
        else c.set("work", 1500 + Math.random() * 2000, now);
      }
      c.update(dtMs, now);
    }
    for (const d of this.doors) {
      let near = false;
      for (const c of this.couriers.values()) if (Math.abs(c.char.sprite.x - d.x) < 90) near = true;
      d.open += ((near ? 1 : 0) - d.open) * Math.min(1, dtMs / 120);
      d.g.scale.y = 1 - d.open * 0.95;
    }
    for (const t of this.tweens) {
      t.t += dtMs;
      const k = Math.min(1, t.t / t.dur);
      const e = k < 0.5 ? 2 * k * k : 1 - Math.pow(-2 * k + 2, 2) / 2;
      t.obj.position.set(t.fx + (t.tx - t.fx) * e, t.fy + (t.ty - t.fy) * e - Math.sin(k * Math.PI) * 30);
      if (k >= 1) t.done?.();
    }
    this.tweens = this.tweens.filter((t) => t.t < t.dur);
    for (const s of this.stamps) {
      const age = now - s.from;
      s.obj.alpha = Math.min(1, (s.until - now) / 600);
      s.obj.scale.set(age < 180 ? 1.5 - (0.5 * age) / 180 : 1);
      if (now >= s.until) s.obj.destroy();
    }
    this.stamps = this.stamps.filter((s) => s.until > now);
    if (this.tapeText) {
      this.tapeText.x -= dtMs * 0.04;
      if (this.tapeText.x < BOARD.x + 6 - this.tapeText.width / 2) this.tapeText.x = BOARD.x + 6;
    }
    const vw = this.visibleW();
    if (now > this.followUntil && !this.dragging) {
      const last = [...this.couriers.values()].pop();
      if (last) this.camTarget = last.char.sprite.x - vw / 2;
      else if (this.opts.preview) {
        this.camTarget += this.autoDir * dtMs * 0.04;
        if (this.camTarget > WORLD_W - vw) this.autoDir = -1;
        if (this.camTarget < 0) this.autoDir = 1;
      }
    }
    this.camTarget = Math.max(0, Math.min(WORLD_W - vw, this.camTarget));
    this.camX += (this.camTarget - this.camX) * Math.min(1, dtMs / 250);
    this.root.x = -this.camX * this.zoom;
  }

  view() {
    return { x: this.camX, w: this.visibleW(), couriers: [...this.couriers.values()].map((c) => c.char.sprite.x) };
  }

  destroy() {
    this.root.destroy({ children: true });
  }
}

// short is a market's name as a desk calls it.
function short(epic: string): string {
  return ({ NATURALGAS: "NAT GAS", OIL_CRUDE: "CRUDE" } as Record<string, string>)[epic] ?? epic.slice(0, 8);
}

function fmt(v: number): string {
  if (v >= 1000) return v.toFixed(1);
  if (v >= 10) return v.toFixed(2);
  return v.toFixed(4);
}
