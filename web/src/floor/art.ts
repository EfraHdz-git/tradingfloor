// The trading pit's generated art: the background and character sprites
// cut from the sheets (public/floor, made with Vertex AI's image model).
import { Assets, Texture } from "pixi.js";

type Entry = { file: string; w: number; h: number };
type Atlas = Record<string, Entry[]>;

export type Art = {
  pit: Texture; // the room, 1576x880, drawn at half size
  rail: Texture; // the balcony's front railing, drawn over the people on the balcony
  traders: { shout: Texture; stand: Texture }[]; // 16 floor traders, two poses each
  poses: Texture[]; // 8 reactions: shout, cheer, head in hands, point, phone, slips, thumbs down, clap
  agents: Record<"analyst" | "sceptic" | "judge" | "trader" | "scout" | "courier", { stand: Texture; walk: Texture }>;
};

const BASE = "/app/floor/";

async function tex(url: string): Promise<Texture> {
  const t = await Assets.load<Texture>(url);
  t.source.scaleMode = "linear"; // painted at high resolution and drawn smaller
  return t;
}

// loadArt fetches everything, or returns null (the floor then draws without it).
export async function loadArt(): Promise<Art | null> {
  try {
    const atlas: Atlas = await (await fetch(BASE + "sprites/atlas.json")).json();
    const load = (list: Entry[]) => Promise.all(list.map((e) => tex(BASE + "sprites/" + e.file)));
    const [pit, rail, c0, c1, c2] = await Promise.all([tex(BASE + "pit.webp"), tex(BASE + "rail.webp"), load(atlas["chars-0"]),
      load(atlas["chars-1"]), load(atlas["chars-2"])]);
    const traders = [];
    for (let i = 0; i + 1 < c0.length; i += 2) traders.push({ shout: c0[i], stand: c0[i + 1] });
    const names = ["analyst", "sceptic", "judge", "trader", "scout", "courier"] as const;
    const agents = Object.fromEntries(names.map((n, i) => [n, { stand: c2[i], walk: c2[i + 6] }])) as Art["agents"];
    return { pit, rail, traders, poses: c1, agents };
  } catch {
    return null;
  }
}
