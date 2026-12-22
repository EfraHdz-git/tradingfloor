// The floor: a side-scrolling building the round travels through, left to
// right. A courier carries each round's market ticket from the lookout,
// through the team offices, the judges and the committee, to the decision
// doors; every agent is a character at its desk.
import { Application, Container, Graphics, Sprite, Text } from "pixi.js";
import { CH, Frames, PX, Prop, framesFor, lookFor } from "./sprites";

export type Member = { role: string; provider: string; model: string; effort?: string };
export type FloorPos = { epic: string; action: string; live: boolean; progress: number; since: string };
export type FloorTeam = { name: string; provider: string; members: Member[]; out_of_budget: boolean; positions: FloorPos[] | null };
export type FloorState = {
  mode: string;
  in_entry_window: boolean;
  markets_open: boolean;
  teams: FloorTeam[];
  shared: Member[];
  champion?: string;
  waiting: FloorPos[] | null;
  recent: { id: string; epic: string; decision: string; winner?: string; at: string }[] | null;
};
export type Selected = { title: string; team?: string; role: string; model: string; provider: string; effort?: string };

export const WORLD_H = 440;
const GROUND = 404; // floor line of the ground level
export const ROOMS = [
  { id: "lookout", x: 0, w: 560, name: "LOOKOUT" },
  { id: "tower", x: 560, w: 760, name: "TEAMS" },
  { id: "hall", x: 1320, w: 520, name: "JUDGES" },
  { id: "chamber", x: 1840, w: 520, name: "COMMITTEE" },
  { id: "outcome", x: 2360, w: 660, name: "DECISION" },
  { id: "trading", x: 3020, w: 600, name: "TRADING ROOM" },
  { id: "audit", x: 3620, w: 640, name: "AUDIT" },
] as const;
export const WORLD_W = 4260;

const TEAM_COLORS: Record<string, number> = {
  gemini: 0x5b8def,
  openai: 0x3fb68b,
  anthropic: 0xd9a441,
  chatgpt: 0xa78bfa,
};
const PROVIDER_TEAM: Record<string, string> = { google: "gemini", openai: "openai", anthropic: "anthropic" };
const TOWER_ORDER = ["gemini", "openai", "anthropic", "chatgpt"];
const STORY_H = 92;
const storyFloor = (i: number) => GROUND - i * STORY_H;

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
const ROLE_TITLE: Record<string, string> = {
  discovery: "Analyst",
  confirmation: "Sceptic",
  judge: "Judge",
  recheck: "Watcher",
  manager: "Trader",
  scout: "Scout",
  strategist: "Strategist",
  committee: "Committee",
  evaluator: "Auditor",
  inspector: "Vertex inspector",
  reviewer: "Reviewer",
  visitor: "ChatGPT",
  courier: "Courier",
};

type Anim = "idle" | "work" | "walk";

class Char {
  sprite: Sprite;
  anim: Anim = "idle";
  t = Math.random() * 1000;
  workUntil = 0;
  bubble?: Text;
  bubbleUntil = 0;
  constructor(
    public frames: Frames,
    public info: Selected,
    x: number,
    y: number,
  ) {
    this.sprite = new Sprite(frames.idle[0]);
    this.sprite.anchor.set(0.5, 1);
    this.sprite.scale.set(PX);
    this.sprite.position.set(x, y);
  }
  work(ms: number, now: number) {
    this.workUntil = Math.max(this.workUntil, now + ms);
  }
  update(dt: number, now: number) {
    this.t += dt;
    const anim: Anim = this.anim === "walk" ? "walk" : now < this.workUntil ? "work" : "idle";
    const list = this.frames[anim];
    const speed = anim === "work" ? 140 : anim === "walk" ? 130 : 420;
    this.sprite.texture = list[Math.floor(this.t / speed) % list.length];
    if (this.bubble) {
      this.bubble.visible = now < this.bubbleUntil;
      this.bubble.position.set(this.sprite.x, this.sprite.y - CH * PX - 8);
    }
  }
}

type Step = { x: number; dwell: number; wait?: () => boolean; onArrive?: () => void };

class Courier {
  char: Char;
  ticket: Container;
  steps: Step[] = [];
  arrivedAt = -1;
  done = false;
  alpha = 1;
  constructor(char: Char, epic: string) {
    this.char = char;
    this.ticket = new Container();
    const bg = new Graphics().roundRect(-26, -11, 52, 18, 3).fill({ color: 0xe9e2d0 }).stroke({ color: 0x0b0f14, width: 1 });
    const label = new Text({ text: epic.slice(0, 8), style: { fontFamily: "monospace", fontSize: 10, fill: 0x1a1d22, fontWeight: "700" } });
    label.anchor.set(0.5);
    label.y = -2;
    this.ticket.addChild(bg, label);
  }
}

export type WorldOpts = {
  preview?: boolean;
  onSelect?: (s: Selected | null, x: number, y: number) => void;
};

export class FloorWorld {
  root = new Container(); // the building, scrolled by the camera
  private bg = new Container();
  private actors = new Container();
  private fx = new Container();
  private front = new Container(); // furniture in front of the characters
  private chars = new Map<string, Char>();
  private couriers = new Map<string, Courier>();
  private doors: { g: Graphics; x: number; open: number }[] = [];
  private monitors = new Container();
  private waitBoard = new Container();
  private overlays = new Map<string, Container>();
  private stamps: { obj: Container; from: number; until: number }[] = [];
  private tweens: { obj: Container; fx: number; fy: number; tx: number; ty: number; t: number; dur: number; done?: () => void }[] = [];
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
    this.root.addChild(this.bg, this.monitors, this.waitBoard, this.actors, this.front, this.fx);
    app.stage.addChild(this.root);
    this.drawBuilding();
    if (!opts.preview) this.enableDrag();
  }

  // ----- layout -----

  private drawBuilding() {
    const g = new Graphics();
    // sky band and walls
    g.rect(0, 0, WORLD_W, WORLD_H).fill({ color: 0x0d1219 });
    for (const r of ROOMS) {
      g.rect(r.x, 24, r.w, GROUND - 24).fill({ color: r.id === "tower" ? 0x10161e : 0x121821 });
      g.rect(r.x, GROUND, r.w, WORLD_H - GROUND).fill({ color: 0x18202b });
      g.rect(r.x, GROUND, r.w, 2).fill({ color: 0x2a3546 });
      // a subtle floor pattern
      for (let x = r.x + 10; x < r.x + r.w; x += 40) g.rect(x, GROUND + 14, 20, 2).fill({ color: 0x1d2633 });
      const label = new Text({ text: r.name, style: { fontFamily: "Inter, system-ui", fontSize: 11, fill: 0x5d6b7c, letterSpacing: 2, fontWeight: "600" } });
      label.position.set(r.x + 16, 34);
      this.bg.addChild(label);
    }
    // Lookout: a window onto the markets
    g.roundRect(60, 90, 300, 170, 4).fill({ color: 0x0a1626 }).stroke({ color: 0x2a3546, width: 3 });
    for (let i = 0; i < 14; i++) {
      const h = 30 + ((i * 37) % 80);
      g.rect(70 + i * 20, 250 - h, 14, h).fill({ color: 0x132238 });
      for (let k = 0; k < h / 14; k++) if ((i + k) % 3 === 0) g.rect(73 + i * 20, 254 - h + k * 14, 3, 3).fill({ color: 0xffd58a, alpha: 0.6 });
    }
    // a market line across the window
    g.moveTo(70, 200);
    [210, 185, 192, 160, 172, 140, 150, 128].forEach((y, i) => g.lineTo(100 + i * 34, y));
    g.stroke({ color: 0xff9a3c, width: 2, alpha: 0.8 });
    // strategists' wall map
    g.roundRect(390, 100, 150, 110, 4).fill({ color: 0x16202c }).stroke({ color: 0x2a3546, width: 2 });
    for (let i = 0; i < 6; i++) g.rect(402, 112 + i * 15, 40 + ((i * 29) % 80), 7).fill({ color: [0x2fbf8a, 0xf0616d, 0x8b98a9][i % 3], alpha: 0.5 });
    // Tower: four stories
    TOWER_ORDER.forEach((team, i) => {
      const fy = storyFloor(i);
      const top = fy - STORY_H;
      const color = TEAM_COLORS[team];
      g.rect(600, top + 4, 700, STORY_H - 4).fill({ color: 0x131b25 });
      g.rect(600, fy - 2, 700, 3).fill({ color: 0x2a3546 });
      g.rect(600, top + 4, 4, STORY_H - 4).fill({ color });
      // desks in front of the characters, screens facing them
      const d = new Graphics();
      for (const dx of [700, 880, 1060]) {
        d.rect(dx - 40, fy - 30, 80, 7).fill({ color: 0x4a3c2f });
        d.rect(dx - 40, fy - 23, 80, 21).fill({ color: 0x3a2f25 });
        d.rect(dx - 40, fy - 23, 80, 2).fill({ color: 0x2b231c });
        d.rect(dx + 14, fy - 48, 22, 18).fill({ color: 0x0a0f15 }).stroke({ color: 0x2a3546, width: 2 });
        d.rect(dx + 16, fy - 46, 18, 14).fill({ color, alpha: 0.25 });
      }
      this.front.addChild(d);
      const name = new Text({ text: team.toUpperCase(), style: { fontFamily: "Inter, system-ui", fontSize: 10, fill: color, letterSpacing: 2, fontWeight: "700" } });
      name.position.set(1200, top + 12);
      this.bg.addChild(name);
    });
    // elevator shaft at the tower's door
    g.rect(568, 24, 26, GROUND - 24).fill({ color: 0x0e141b });
    // Hall: the judges' bench
    g.rect(1380, GROUND - 74, 400, 8).fill({ color: 0x2b231c }); // the raised platform
    const bench = new Graphics();
    bench.rect(1380, GROUND - 52, 400, 10).fill({ color: 0x4a3c2f });
    bench.rect(1380, GROUND - 42, 400, 42).fill({ color: 0x3a2f25 });
    this.front.addChild(bench);
    // Chamber: the committee table and spotlight cones (drawn per round)
    const table = new Graphics();
    table.ellipse(2100, GROUND - 22, 180, 20).fill({ color: 0x3a2f25 });
    table.ellipse(2100, GROUND - 28, 170, 15).fill({ color: 0x4a3c2f });
    this.front.addChild(table);
    // Decision: three doors
    const door = (x: number, color: number, label: string) => {
      g.rect(x - 46, GROUND - 150, 92, 150).fill({ color: 0x0c1117 }).stroke({ color, width: 3 });
      const t = new Text({ text: label, style: { fontFamily: "Inter, system-ui", fontSize: 11, fill: color, letterSpacing: 1.5, fontWeight: "700" } });
      t.anchor.set(0.5, 1);
      t.position.set(x, GROUND - 158);
      this.bg.addChild(t);
    };
    door(2470, 0x2fbf8a, "EXECUTE");
    door(2690, 0xff9a3c, "WAIT");
    door(2910, 0x8b98a9, "NO TRADE");
    // Trading room wall
    g.rect(3050, 70, 540, 200).fill({ color: 0x0f151d }).stroke({ color: 0x2a3546, width: 2 });
    // Audit: glass booth and the reviewer's office
    g.roundRect(3650, 150, 330, GROUND - 150, 6).fill({ color: 0x14202b, alpha: 0.6 }).stroke({ color: 0x5b8def, width: 2, alpha: 0.35 });
    g.rect(4030, 120, 200, GROUND - 120).fill({ color: 0x151c26 }).stroke({ color: 0x2a3546, width: 2 });
    const desk = new Graphics();
    desk.rect(4070, GROUND - 34, 120, 7).fill({ color: 0x4a3c2f });
    desk.rect(4070, GROUND - 27, 120, 25).fill({ color: 0x3a2f25 });
    this.front.addChild(desk);
    this.bg.addChildAt(g, 0);
    // doors between rooms (they slide up when the courier is near)
    for (const r of ROOMS.slice(1)) {
      const d = new Graphics().rect(-6, 0, 12, 120).fill({ color: 0x2a3546 });
      d.position.set(r.x, GROUND - 120);
      this.bg.addChild(d);
      this.doors.push({ g: d, x: r.x, open: 0 });
      const frame = new Graphics().rect(r.x - 10, 24, 20, GROUND - 144).fill({ color: 0x0b0f14 });
      this.bg.addChild(frame);
    }
  }

  private addChar(key: string, x: number, y: number, info: Selected, color: number, prop: Prop, name = key) {
    const c = new Char(framesFor(this.app.renderer, lookFor(name, color, prop)), info, x, y);
    if (!this.opts.preview) {
      c.sprite.eventMode = "static";
      c.sprite.cursor = "pointer";
      c.sprite.on("pointertap", (e) => {
        e.stopPropagation();
        const p = e.global;
        this.opts.onSelect?.(c.info, p.x, p.y);
      });
    }
    const bubble = new Text({ text: "", style: { fontFamily: "Inter, system-ui", fontSize: 12, fill: 0xe6edf3, fontWeight: "700" } });
    bubble.anchor.set(0.5, 1);
    bubble.visible = false;
    c.bubble = bubble;
    this.actors.addChild(c.sprite);
    this.fx.addChild(bubble);
    this.chars.set(key, c);
    return c;
  }

  private buildCast(f: FloorState) {
    const info = (title: string, m: Member, team?: string): Selected => ({
      title,
      team,
      role: m.role,
      model: m.model,
      provider: m.provider,
      effort: m.effort,
    });
    // Tower stories: analyst, sceptic, watcher; ChatGPT's floor has its visitor.
    for (const t of f.teams) {
      const i = TOWER_ORDER.indexOf(t.name);
      if (i < 0) continue;
      const fy = storyFloor(i);
      const color = TEAM_COLORS[t.name] ?? 0x8b98a9;
      const byRole = (r: string) => t.members.find((m) => m.role === r);
      if (t.name === "chatgpt") {
        const v = byRole("visitor") ?? { role: "visitor", provider: "openai", model: "ChatGPT" };
        this.addChar("chatgpt:visitor", 700, fy - 4, info("ChatGPT", v, "chatgpt"), color, "visitor");
        continue;
      }
      ([["discovery", 700], ["confirmation", 880], ["recheck", 1060]] as const).forEach(([role, x]) => {
        const m = byRole(role);
        if (m) this.addChar(`${t.name}:${role}`, x, fy - 4, info(ROLE_TITLE[role], m, t.name), color, ROLE_PROP[role]);
      });
      // overlay for "out of budget"
      const ov = new Container();
      ov.addChild(new Graphics().rect(604, fy - STORY_H + 6, 694, STORY_H - 8).fill({ color: 0x0b0f14, alpha: 0.62 }));
      const out = new Text({ text: "OUT", style: { fontFamily: "Inter, system-ui", fontSize: 14, fill: 0xf0616d, fontWeight: "800", letterSpacing: 3 } });
      out.anchor.set(0.5);
      out.position.set(950, fy - STORY_H / 2);
      ov.addChild(out);
      ov.visible = false;
      this.fx.addChild(ov);
      this.overlays.set(t.name, ov);
      // judges sit in the hall, managers in the trading room
      const j = byRole("judge");
      const ji = ["gemini", "openai", "anthropic"].indexOf(t.name);
      if (j && ji >= 0) this.addChar(`${t.name}:judge`, 1460 + ji * 120, GROUND - 74, info("Judge", j, t.name), color, "clipboard");
      const mg = byRole("manager");
      if (mg && ji >= 0) this.addChar(`${t.name}:manager`, 3140 + ji * 170, GROUND - 4, info("Trader", mg, t.name), color, "headset");
    }
    // Shared roles
    const committee = f.shared.filter((m) => m.role === "committee");
    committee.forEach((m, i) =>
      this.addChar(`committee:${m.provider}`, 1990 + i * 110, GROUND - 40, info("Committee", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "gavel", `committee-${m.provider}`),
    );
    const scout = f.shared.find((m) => m.role === "scout");
    if (scout) this.addChar("scout", 210, GROUND - 4, info("Scout", scout), 0x8b98a9, "binoculars", "scout");
    f.shared
      .filter((m) => m.role === "strategist")
      .forEach((m, i) =>
        this.addChar(`strategist:${m.provider}`, 410 + i * 50, GROUND - 4, info("Strategist", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "pointer", `strategist-${m.provider}`),
      );
    f.shared
      .filter((m) => m.role === "evaluator")
      .forEach((m, i) =>
        this.addChar(`evaluator:${m.provider}`, 3710 + i * 70, GROUND - 4, info("Auditor", m), TEAM_COLORS[PROVIDER_TEAM[m.provider]] ?? 0x8b98a9, "glasses", `eval-${m.provider}`),
      );
    const insp = f.shared.find((m) => m.role === "inspector");
    if (insp) this.addChar("inspector", 3930, GROUND - 4, info("Vertex inspector", insp), 0x4285f4, "badge", "inspector");
    const rev = f.shared.find((m) => m.role === "reviewer");
    if (rev) this.addChar("reviewer", 4130, GROUND - 4, info("Reviewer", rev), 0xd9a441, "mug", "reviewer");
  }

  // ----- state and events -----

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
    for (const [key, c] of this.chars) {
      const team = key.split(":")[0];
      if (f.champion && team === f.champion && key.endsWith(":discovery")) this.say(c, "★", 1e12);
    }
  }

  private drawMonitors(f: FloorState) {
    this.monitors.removeChildren();
    const ps: (FloorPos & { team: string })[] = [];
    for (const t of f.teams) for (const p of t.positions ?? []) ps.push({ ...p, team: t.name });
    ps.sort((a, b) => Number(b.live) - Number(a.live));
    ps.slice(0, 12).forEach((p, i) => {
      const x = 3066 + (i % 6) * 88;
      const y = 84 + Math.floor(i / 6) * 92;
      const color = TEAM_COLORS[p.team] ?? 0x8b98a9;
      const m = new Container();
      const g = new Graphics()
        .roundRect(0, 0, 80, 70, 3)
        .fill({ color: 0x0a0f15 })
        .stroke({ color, width: p.live ? 3 : 1, alpha: p.live ? 1 : 0.6 });
      const up = p.action === "BUY";
      g.rect(8, 44, 64, 5).fill({ color: 0x1c2532 });
      g.rect(8, 44, Math.max(2, 64 * Math.min(1, p.progress)), 5).fill({ color: 0x2fbf8a });
      const t1 = new Text({ text: p.epic.slice(0, 8), style: { fontFamily: "monospace", fontSize: 10, fill: 0xe6edf3, fontWeight: "700" } });
      t1.position.set(8, 8);
      const t2 = new Text({ text: up ? "▲" : "▼", style: { fontFamily: "monospace", fontSize: 14, fill: up ? 0x2fbf8a : 0xf0616d } });
      t2.position.set(8, 22);
      m.addChild(g, t1, t2);
      if (p.live) {
        const live = new Text({ text: "LIVE", style: { fontFamily: "Inter, system-ui", fontSize: 9, fill: 0x2fbf8a, fontWeight: "800", letterSpacing: 1 } });
        live.position.set(44, 25);
        m.addChild(live);
      }
      m.position.set(x, y);
      this.monitors.addChild(m);
    });
  }

  private drawWaitBoard(f: FloorState) {
    this.waitBoard.removeChildren();
    (f.waiting ?? []).slice(0, 6).forEach((w, i) => {
      const card = new Container();
      card.addChild(new Graphics().roundRect(0, 0, 70, 18, 2).fill({ color: 0x2a1d0e }).stroke({ color: 0xff9a3c, width: 1 }));
      const t = new Text({ text: `● ${w.epic.slice(0, 7)}`, style: { fontFamily: "monospace", fontSize: 9, fill: 0xffc58a } });
      t.position.set(4, 3);
      card.addChild(t);
      card.position.set(2655 + (i % 2) * 74 - 37, GROUND - 140 + Math.floor(i / 2) * 22);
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
    const t = new Text({ text, style: { fontFamily: "Inter, system-ui", fontSize: 22, fill: color, fontWeight: "900", letterSpacing: 3 } });
    t.anchor.set(0.5);
    const b = new Graphics().roundRect(-t.width / 2 - 10, -t.height / 2 - 4, t.width + 20, t.height + 8, 4).stroke({ color, width: 3 });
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
    const t = new Graphics().roundRect(-7, -5, 14, 10, 2).fill({ color: 0xe9e2d0 }).stroke({ color, width: 2 });
    t.position.set(from.x, from.y);
    this.fx.addChild(t);
    this.tween(t, to.x, to.y, 700, () => t.destroy());
  }

  private courier(roundId: string, epic = ""): Courier {
    let c = this.couriers.get(roundId);
    if (c) return c;
    const ch = this.addChar(`courier:${roundId}`, 90, GROUND - 4, { title: "Courier", role: "courier", model: epic, provider: "" }, 0xff9a3c, "satchel", "courier");
    c = new Courier(ch, epic);
    this.front.addChild(ch.sprite); // the courier walks in front of the furniture
    this.fx.addChild(c.ticket);
    this.couriers.set(roundId, c);
    this.followUntil = 0;
    return c;
  }

  onEvent(type: string, d: any) {
    const now = this.now;
    switch (type) {
      case "round.started": {
        const c = this.courier(d.round_id, d.epic);
        const scout = this.chars.get("scout");
        if (scout) {
          scout.work(1500, now);
          this.say(scout, "!", 1500);
        }
        c.steps.push({ x: 640, dwell: 800 });
        for (const team of (d.teams as string[]) ?? []) {
          const a = this.chars.get(`${team}:discovery`);
          if (a) a.work(60_000, now);
          const v = this.chars.get(`${team}:visitor`);
          if (v) v.work(60_000, now);
        }
        break;
      }
      case "agent.done": {
        const team = d.team as string;
        const role = d.role as string;
        if (role === "discovery") {
          const a = this.chars.get(`${team}:discovery`);
          const s = this.chars.get(`${team}:confirmation`);
          if (a) a.workUntil = 0;
          if (a && s) {
            this.flyTicket({ x: a.sprite.x, y: a.sprite.y - 40 }, { x: s.sprite.x, y: s.sprite.y - 40 }, TEAM_COLORS[team] ?? 0x8b98a9);
            s.work(60_000, now);
          }
        } else if (role === "confirmation") {
          const s = this.chars.get(`${team}:confirmation`) ?? this.chars.get(`${team}:visitor`);
          if (s) s.workUntil = 0;
        } else if (role === "judge") {
          const j = this.chars.get(`${team}:judge`);
          if (j) {
            j.workUntil = 0;
            this.say(j, "✓", 3000);
          }
        } else if (role === "committee") {
          const c = this.chars.get(`committee:${d.provider}`);
          if (c) {
            c.work(800, now);
            this.say(c, "✓", 2500);
          }
        } else if (role === "manager") {
          const m = this.chars.get(`${team}:manager`);
          if (m) m.work(2500, now);
        } else if (role === "candidate") {
          const w = this.chars.get(`${team}:recheck`);
          if (w) w.work(2500, now);
        } else if (role === "evaluator") {
          const e = this.chars.get(`evaluator:${d.provider}`);
          if (e) e.work(2000, now);
        } else if (role === "regime") {
          const s = this.chars.get(`strategist:${d.provider}`);
          if (s) s.work(2500, now);
        } else if (role === "scout") {
          const s = this.chars.get("scout");
          if (s) s.work(2500, now);
        } else if (role === "reviewer") {
          const r = this.chars.get("reviewer");
          if (r) r.work(5000, now);
        }
        break;
      }
      case "round.proposals": {
        const c = this.courier(d.round_id, d.epic);
        for (const p of (d.proposals as { team: string; action: string; entry: string }[]) ?? []) {
          const s = this.chars.get(`${p.team}:confirmation`) ?? this.chars.get(`${p.team}:visitor`);
          if (!s) continue;
          s.workUntil = 0;
          this.say(s, p.action === "BUY" ? (p.entry === "wait" ? "▲ wait" : "▲") : p.action === "SELL" ? (p.entry === "wait" ? "▼ wait" : "▼") : "—", 6000);
          this.flyTicket({ x: s.sprite.x, y: s.sprite.y - 40 }, { x: 640, y: GROUND - 60 }, TEAM_COLORS[p.team] ?? 0x8b98a9);
        }
        c.steps.push({
          x: 1420,
          dwell: 1200,
          onArrive: () => {
            for (const t of ["gemini", "openai", "anthropic"]) this.chars.get(`${t}:judge`)?.work(4000, this.now);
          },
        });
        break;
      }
      case "round.decided": {
        const c = this.courier(d.round_id, d.epic);
        const decision = d.decision as string;
        const color = decision === "EXECUTE" ? 0x2fbf8a : decision === "WAIT" ? 0xff9a3c : 0x8b98a9;
        const door = decision === "EXECUTE" ? 2470 : decision === "WAIT" ? 2690 : 2910;
        c.steps.push({
          x: 1960,
          dwell: 1800,
          onArrive: () => {
            const decider = this.chars.get(`committee:${d.committee}`);
            if (decider) this.say(decider, "★", 2500);
            const label = decision === "NO_TRADE" ? "NO TRADE" : decision === "NONE" ? "NO PICK" : decision;
            this.stamp(label, color, 2100, GROUND - 150);
            if (d.winner_team) {
              const w = this.chars.get(`${d.winner_team}:discovery`) ?? this.chars.get(`${d.winner_team}:visitor`);
              if (w) this.say(w, "★ WIN", 5000);
            }
          },
        });
        c.steps.push({ x: door, dwell: 1200 });
        const last = decision === "EXECUTE" ? 3260 : door;
        if (decision === "EXECUTE") c.steps.push({ x: last, dwell: 1500 });
        c.steps.push({ x: last, dwell: 0, onArrive: () => (c.done = true) });
        break;
      }
    }
  }

  // ----- camera -----

  setViewport(w: number, h: number) {
    this.viewW = w;
    this.zoom = Math.max(0.5, Math.min(1.15, h / WORLD_H));
    this.root.scale.set(this.zoom);
    this.root.y = Math.max(0, (h - WORLD_H * this.zoom) / 2);
  }

  private visibleW() {
    return this.viewW / this.zoom;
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

  // ----- the frame loop -----

  update(dtMs: number) {
    this.now += dtMs;
    const now = this.now;
    // couriers walk their steps
    for (const [id, c] of this.couriers) {
      const ch = c.char;
      const step = c.steps[0];
      if (step) {
        const dx = step.x - ch.sprite.x;
        if (Math.abs(dx) > 2) {
          ch.anim = "walk";
          ch.sprite.scale.x = dx < 0 ? -PX : PX;
          ch.sprite.x += Math.sign(dx) * Math.min(Math.abs(dx), 0.26 * dtMs);
          c.arrivedAt = -1;
        } else {
          ch.anim = "idle";
          if (c.arrivedAt < 0) {
            c.arrivedAt = now;
            step.onArrive?.();
          }
          if (now - c.arrivedAt >= step.dwell && (!step.wait || step.wait())) {
            c.steps.shift();
            c.arrivedAt = -1;
          }
        }
      } else {
        ch.anim = "idle";
      }
      c.ticket.position.set(ch.sprite.x, ch.sprite.y - CH * PX - 16);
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
    // idle life: quiet hours make the office doze
    const quiet = this.state ? !this.state.markets_open || !this.state.in_entry_window : false;
    for (const [key, c] of this.chars) {
      if (!key.startsWith("courier:") && c.anim !== "walk" && now >= c.workUntil) {
        if (Math.random() < dtMs / (quiet ? 30000 : 9000)) {
          if (quiet && !key.includes("manager")) this.say(c, "z z", 2500);
          else c.work(1200 + Math.random() * 1800, now);
        }
      }
      c.update(dtMs, now);
    }
    // doors open near a courier
    for (const d of this.doors) {
      let near = false;
      for (const c of this.couriers.values()) if (Math.abs(c.char.sprite.x - d.x) < 90) near = true;
      d.open += ((near ? 1 : 0) - d.open) * Math.min(1, dtMs / 120);
      d.g.scale.y = 1 - d.open * 0.95;
    }
    // tweens and stamps
    for (const t of this.tweens) {
      t.t += dtMs;
      const k = Math.min(1, t.t / t.dur);
      const e = k < 0.5 ? 2 * k * k : 1 - Math.pow(-2 * k + 2, 2) / 2;
      t.obj.position.set(t.fx + (t.tx - t.fx) * e, t.fy + (t.ty - t.fy) * e - Math.sin(k * Math.PI) * 30);
      if (k >= 1) t.done?.();
    }
    this.tweens = this.tweens.filter((t) => t.t < t.dur);
    for (const s of this.stamps) {
      const left = s.until - now;
      s.obj.alpha = Math.min(1, left / 600);
      const age = now - s.from;
      s.obj.scale.set(age < 180 ? 1.5 - (0.5 * age) / 180 : 1); // a stamp lands
      if (left <= 0) s.obj.destroy();
    }
    this.stamps = this.stamps.filter((s) => s.until > now);
    // camera: follow the newest courier unless the viewer scrolled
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

  // minimap data
  view() {
    return {
      x: this.camX,
      w: this.visibleW(),
      couriers: [...this.couriers.values()].map((c) => c.char.sprite.x),
    };
  }

  destroy() {
    this.root.destroy({ children: true });
  }
}
