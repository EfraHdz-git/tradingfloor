// Pixel-art characters drawn from small grids (no image files): a body with
// the team colour as the shirt and a prop per role. Each look gets three
// animations: idle (breathing), work (typing) and walk.
import { Container, Graphics, Renderer, Texture } from "pixi.js";

export const PX = 3; // screen pixels per art pixel
export const CW = 12; // character width in art pixels
export const CH = 20; // character height in art pixels

export type Look = {
  skin: number;
  hair: number;
  shirt: number;
  pants: number;
  hairStyle: 0 | 1 | 2; // short, long, bald
  prop: Prop;
};

export type Prop =
  | "none"
  | "magnifier" // discovery analyst
  | "pen" // confirmation sceptic
  | "clipboard" // judge
  | "headset" // manager
  | "pin" // candidate re-check
  | "binoculars" // scout
  | "pointer" // strategist
  | "gavel" // committee
  | "glasses" // evaluator
  | "badge" // inspector
  | "mug" // reviewer
  | "satchel" // courier
  | "visitor"; // ChatGPT

export type Frames = { idle: Texture[]; work: Texture[]; walk: Texture[] };

const SKINS = [0xf1c7a3, 0xd9a47b, 0xb47a52, 0x8a5a3c, 0xf5d6bf];
const HAIRS = [0x2b1d14, 0x5a3a22, 0x111111, 0x8c6a3f, 0xc9c2b8, 0x6b2f1f];

// A deterministic look from a name, so a character keeps its face.
export function lookFor(name: string, shirt: number, prop: Prop): Look {
  let h = 2166136261;
  for (const c of name) h = Math.imul(h ^ c.charCodeAt(0), 16777619);
  const u = h >>> 0;
  return {
    skin: SKINS[u % SKINS.length],
    hair: HAIRS[(u >>> 3) % HAIRS.length],
    shirt,
    pants: [0x232b38, 0x2e2a26, 0x1b2230][(u >>> 6) % 3],
    hairStyle: ((u >>> 8) % 5 === 0 ? 2 : (u >>> 8) % 3 === 0 ? 1 : 0) as 0 | 1 | 2,
    prop,
  };
}

function px(g: Graphics, x: number, y: number, w: number, h: number, color: number) {
  g.rect(x, y, w, h).fill({ color });
}

function shade(c: number, f: number): number {
  const r = Math.min(255, Math.round(((c >> 16) & 255) * f));
  const gg = Math.min(255, Math.round(((c >> 8) & 255) * f));
  const b = Math.min(255, Math.round((c & 255) * f));
  return (r << 16) | (gg << 8) | b;
}

// draw one frame. pose: 0/1 idle breath, "work" a/b arms, "walk" a/b legs.
function drawFrame(look: Look, pose: "idle0" | "idle1" | "workA" | "workB" | "walkA" | "walkB"): Graphics {
  const g = new Graphics();
  const out = 0x0b0f14;
  const bob = pose === "idle1" ? 1 : 0;
  const y0 = bob;
  // Legs and shoes
  const legSplit = pose === "walkA" ? 1 : pose === "walkB" ? -1 : 0;
  px(g, 3 + legSplit, 15, 2, 4, look.pants);
  px(g, 7 - legSplit, 15, 2, 4, look.pants);
  px(g, 2 + legSplit, 19, 3, 1, out);
  px(g, 7 - legSplit, 19, 3, 1, out);
  // Torso
  px(g, 2, 8 + y0, 8, 7 - y0, look.shirt);
  px(g, 2, 8 + y0, 8, 1, shade(look.shirt, 1.2));
  px(g, 5, 8 + y0, 2, 2, shade(look.shirt, 0.75)); // collar
  // Arms
  const armUp = pose === "workA" ? 1 : pose === "workB" ? -1 : 0;
  px(g, 0, 9 + y0 + Math.max(0, armUp), 2, 5, shade(look.shirt, 0.85));
  px(g, 10, 9 + y0 + Math.max(0, -armUp), 2, 5, shade(look.shirt, 0.85));
  px(g, 0, 14 + y0 + Math.max(0, armUp), 2, 1, look.skin);
  px(g, 10, 14 + y0 + Math.max(0, -armUp), 2, 1, look.skin);
  // Head
  px(g, 3, 2 + y0, 6, 6, look.skin);
  px(g, 4, 5 + y0, 1, 1, out); // eyes
  px(g, 7, 5 + y0, 1, 1, out);
  px(g, 5, 7 + y0, 2, 1, shade(look.skin, 0.8)); // mouth
  // Hair
  if (look.hairStyle !== 2) {
    px(g, 3, 1 + y0, 6, 2, look.hair);
    px(g, 2, 2 + y0, 1, 3, look.hair);
    px(g, 9, 2 + y0, 1, 3, look.hair);
    if (look.hairStyle === 1) {
      px(g, 2, 5 + y0, 1, 5, look.hair);
      px(g, 9, 5 + y0, 1, 5, look.hair);
    }
  } else {
    px(g, 3, 2 + y0, 6, 1, shade(look.skin, 0.9));
  }
  drawProp(g, look, y0, pose);
  return g;
}

function drawProp(g: Graphics, look: Look, y0: number, pose: string) {
  const metal = 0xc8d1dc;
  switch (look.prop) {
    case "magnifier":
      g.circle(11.5, 11 + y0, 1.6).stroke({ color: metal, width: 0.8 });
      px(g, 10, 12 + y0, 1, 2, 0x6b4a2b);
      break;
    case "pen":
      px(g, 11, 10 + y0, 1, 4, 0xf0616d);
      break;
    case "clipboard":
      px(g, 10, 10 + y0, 3, 4, 0xe9e2d0);
      px(g, 11, 9 + y0, 1, 1, metal);
      break;
    case "headset":
      px(g, 2, 2 + y0, 1, 4, 0x2a2f38);
      px(g, 9, 2 + y0, 1, 4, 0x2a2f38);
      px(g, 3, 1 + y0, 6, 1, 0x2a2f38);
      px(g, 2, 6 + y0, 3, 1, 0x2a2f38);
      break;
    case "pin":
      px(g, 11, 9 + y0, 1, 1, 0xff9a3c);
      px(g, 11, 10 + y0, 1, 3, metal);
      break;
    case "binoculars":
      px(g, 3, 4 + y0, 2, 2, 0x22262e);
      px(g, 7, 4 + y0, 2, 2, 0x22262e);
      px(g, 5, 4 + y0, 2, 1, 0x22262e);
      break;
    case "pointer":
      px(g, 11, pose === "workA" ? 6 + y0 : 8 + y0, 1, 6, 0x9aa7b8);
      break;
    case "gavel":
      px(g, 10, 10 + y0, 3, 2, 0x6b4a2b);
      px(g, 11, 12 + y0, 1, 2, 0x8a6a45);
      break;
    case "glasses":
      px(g, 3, 5 + y0, 2, 1, 0x9aa7b8);
      px(g, 7, 5 + y0, 2, 1, 0x9aa7b8);
      px(g, 5, 5 + y0, 2, 1, 0x9aa7b8);
      break;
    case "badge":
      px(g, 3, 10 + y0, 2, 2, 0xffd166);
      break;
    case "mug":
      px(g, 10, 12 + y0, 2, 2, 0xe6edf3);
      px(g, 12, 12 + y0, 1, 1, 0xe6edf3);
      break;
    case "satchel":
      px(g, 8, 11 + y0, 4, 3, 0x8a5a2b);
      px(g, 3, 8 + y0, 1, 4, 0x6b4a2b);
      break;
    case "visitor":
      px(g, 2, 0 + y0, 8, 1, 0x2a2f38); // hat brim
      px(g, 3, -1 + y0, 6, 1, 0x2a2f38);
      break;
  }
}

const cache = new Map<string, Frames>();

// framesFor renders (once) and returns a look's animations.
export function framesFor(renderer: Renderer, look: Look): Frames {
  const key = JSON.stringify(look);
  const hit = cache.get(key);
  if (hit) return hit;
  const tex = (pose: Parameters<typeof drawFrame>[1]) => {
    const c = new Container();
    const g = drawFrame(look, pose);
    // a fixed canvas so frames line up (room for the hat above the head)
    const frame = new Graphics().rect(0, -2, CW + 2, CH + 2).fill({ color: 0x000000, alpha: 0 });
    c.addChild(frame, g);
    return renderer.generateTexture({ target: c, resolution: 1 });
  };
  const f: Frames = {
    idle: [tex("idle0"), tex("idle0"), tex("idle1"), tex("idle1")],
    work: [tex("workA"), tex("workB")],
    walk: [tex("walkA"), tex("idle0"), tex("walkB"), tex("idle0")],
  };
  cache.set(key, f);
  return f;
}
