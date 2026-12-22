// Characters in TradeLab's floor style: 16x24 pixel grids with a dark
// outline and a highlight, palette-swapped per character (tl/ holds
// TradeLab's sprite data). Each look gets its moods as animations.
import { Container, Graphics, Renderer, Texture } from "pixi.js";
import { ANIMATION_FRAMES, FEMALE_ANIMATION_FRAMES } from "./tl/avatarPixelData";

export const PX = 3; // screen pixels per art pixel
export const CW = 16;
export const CH = 24;

export type Palette = {
  skin: string;
  hair: string;
  shirt: string;
  pants: string;
  shoes: string;
  outline: string;
  highlight: string;
};

export type Prop =
  | "none"
  | "magnifier"
  | "pen"
  | "clipboard"
  | "headset"
  | "pin"
  | "binoculars"
  | "pointer"
  | "gavel"
  | "glasses"
  | "badge"
  | "mug"
  | "satchel"
  | "visitor"
  | "ticket"; // a pit trader waving an order slip

export type Look = { palette: Palette; female: boolean; prop: Prop };

// Moods map to TradeLab's animations.
export type Mood = "idle" | "work" | "walk" | "alert" | "celebrate" | "cheer" | "stressed" | "panic" | "slumped" | "sleep" | "dance";
const MOOD_FRAMES: Record<Mood, string> = {
  idle: "alert_standing",
  work: "happy_working",
  walk: "walking_down",
  alert: "alert_standing",
  celebrate: "celebrating",
  cheer: "celebrating_big",
  stressed: "stressed",
  panic: "stressed_heavy",
  slumped: "slumped",
  sleep: "sleeping",
  dance: "dancing",
};

export type Frames = Record<Mood, Texture[]>;

const SKINS = ["#FFDBB5", "#F5D0A9", "#E0AC69", "#C68642", "#8D5524", "#F1C27D"];
const HAIRS = ["#2C1810", "#4A3728", "#8B4513", "#1A1A2E", "#D4A017", "#6B2C91", "#9CA3AF", "#B45309"];
const PANTS = ["#1E3A5F", "#374151", "#1E293B", "#44403C", "#27272A"];

const hex = (n: number) => "#" + n.toString(16).padStart(6, "0");

function lighten(c: string, f: number): string {
  const n = parseInt(c.slice(1), 16);
  const ch = (s: number) => Math.min(255, Math.round(((n >> s) & 255) + (255 - ((n >> s) & 255)) * f));
  return hex((ch(16) << 16) | (ch(8) << 8) | ch(0));
}

// lookFor gives a stable face, hair and build to a name, in a shirt colour.
export function lookFor(name: string, shirt: number, prop: Prop): Look {
  let h = 2166136261;
  for (const c of name) h = Math.imul(h ^ c.charCodeAt(0), 16777619);
  const u = h >>> 0;
  const shirtHex = hex(shirt);
  return {
    palette: {
      skin: SKINS[u % SKINS.length],
      hair: HAIRS[(u >>> 4) % HAIRS.length],
      shirt: shirtHex,
      pants: PANTS[(u >>> 8) % PANTS.length],
      shoes: "#1A1A2E",
      outline: "#0B0F14",
      highlight: lighten(shirtHex, 0.45),
    },
    female: (u >>> 12) % 3 === 0,
    prop,
  };
}

const KEYS: Record<number, keyof Palette> = { 1: "skin", 2: "hair", 3: "shirt", 4: "pants", 5: "shoes", 6: "outline", 7: "highlight" };

function grid(g: Graphics, rows: number[][], p: Palette) {
  for (let y = 0; y < rows.length; y++)
    for (let x = 0; x < rows[y].length; x++) {
      const v = rows[y][x];
      if (v) g.rect(x, y, 1, 1).fill({ color: p[KEYS[v]] });
    }
}

// Role props, drawn over the 16x24 body in art pixels.
function prop(g: Graphics, prop: Prop, frame: number) {
  const o = "#0B0F14";
  const r = (x: number, y: number, w: number, h: number, c: string) => g.rect(x, y, w, h).fill({ color: c });
  switch (prop) {
    case "magnifier":
      g.circle(14, 12, 1.8).stroke({ color: "#C8D1DC", width: 0.9 });
      r(13, 13, 1, 3, "#6B4A2B");
      break;
    case "pen":
      r(14, 11, 1, 5, "#F0616D");
      break;
    case "clipboard":
      r(12, 11, 4, 5, o);
      r(13, 12, 2, 3, "#E9E2D0");
      break;
    case "headset":
      r(4, 2, 1, 5, "#2A2F38");
      r(11, 2, 1, 5, "#2A2F38");
      r(5, 1, 6, 1, "#2A2F38");
      r(4, 7, 3, 1, "#2A2F38");
      break;
    case "pin":
      r(14, 10, 1, 1, "#FF9A3C");
      r(14, 11, 1, 3, "#C8D1DC");
      break;
    case "binoculars":
      r(4, 4, 3, 2, o);
      r(9, 4, 3, 2, o);
      r(7, 4, 2, 1, o);
      r(5, 4, 1, 1, "#5B8DEF");
      r(10, 4, 1, 1, "#5B8DEF");
      break;
    case "pointer":
      r(15, frame % 2 ? 6 : 8, 1, 7, "#9AA7B8");
      break;
    case "gavel":
      r(13, 11, 3, 2, "#6B4A2B");
      r(14, 13, 1, 3, "#8A6A45");
      break;
    case "glasses":
      r(5, 5, 2, 1, "#C8D1DC");
      r(9, 5, 2, 1, "#C8D1DC");
      r(7, 5, 2, 1, "#C8D1DC");
      break;
    case "badge":
      r(5, 11, 2, 2, "#FFD166");
      break;
    case "mug":
      r(13, 13, 2, 2, "#E6EDF3");
      r(15, 13, 1, 1, "#E6EDF3");
      break;
    case "satchel":
      r(11, 13, 4, 4, "#8A5A2B");
      r(11, 13, 4, 1, "#6B4A2B");
      break;
    case "visitor":
      r(4, 0, 8, 1, "#2A2F38");
      r(5, -1, 6, 1, "#2A2F38");
      break;
    case "ticket":
      // an order slip held up, flicking between frames
      r(frame % 2 ? 13 : 0, frame % 2 ? 4 : 6, 3, 4, "#F4EFE1");
      r(frame % 2 ? 13 : 0, frame % 2 ? 5 : 7, 3, 1, "#FF9A3C");
      break;
  }
}

const cache = new Map<string, Frames>();

// framesFor renders a look's moods once and returns them.
export function framesFor(renderer: Renderer, look: Look): Frames {
  const key = JSON.stringify(look);
  const hit = cache.get(key);
  if (hit) return hit;
  const sets = look.female ? FEMALE_ANIMATION_FRAMES : ANIMATION_FRAMES;
  const out = {} as Frames;
  for (const mood of Object.keys(MOOD_FRAMES) as Mood[]) {
    const src = sets[MOOD_FRAMES[mood]] ?? ANIMATION_FRAMES[MOOD_FRAMES[mood]];
    out[mood] = src.map((rows, i) => {
      const c = new Container();
      c.addChild(new Graphics().rect(0, -2, CW, CH + 2).fill({ color: 0, alpha: 0 })); // a fixed frame
      const g = new Graphics();
      grid(g, rows, look.palette);
      // nobody holds a slip or a tool while asleep or slumped
      if (mood !== "sleep" && mood !== "slumped") prop(g, look.prop, i);
      c.addChild(g);
      return renderer.generateTexture({ target: c, resolution: 1 });
    });
  }
  cache.set(key, out);
  return out;
}
