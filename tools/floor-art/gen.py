import base64, json, sys, subprocess, urllib.request, concurrent.futures as cf
G = r"C:/Users/EfraimHernandez/AppData/Local/Google/Cloud SDK/google-cloud-sdk/bin/gcloud.cmd"
TOK = subprocess.check_output([G, "auth", "print-access-token"], text=True).strip()
P = "codetrend-personal-tradelab"
OUT = sys.argv[1]
BG = ("Pixel art, 16-bit SNES era style, side-view cross-section of a classic stock exchange trading floor, "
      "dark navy blue and warm brown wood palette, moody evening lighting, crisp pixels, limited palette, very detailed. "
      "Wide 16:9 composition. Upper third: one large EMPTY black LED ticker board spanning most of the back wall, completely blank (no text, no numbers). "
      "Below it, three hanging monitors showing green and red candlestick charts. Wood-panelled walls, wall clocks for world cities without readable text. "
      "Left side: an elevated wooden balcony with a railing. Center and right, lower half: an empty sunken octagonal trading pit with stepped wooden tiers, "
      "trading post booths with small screens, paper order slips scattered on the floor. No people. No text, no letters, no logos.")
BG_VARIANTS = [
  "",
  " Warm amber ceiling lamps.",
  " Slight top-down perspective so all three pit tiers are visible.",
  " Brass railings and green marble details.",
  " Night, the floor lit by the glow of the screens.",
  " Busy look: more trading posts and phone booths around the pit edge.",
]
CHAR = ("Pixel art sprite sheet, 16-bit style with black outlines, on a solid flat pure magenta (#FF00FF) background. "
        "{who} Front-facing full-body characters, all the same height, evenly spaced in a neat grid with magenta space between them, "
        "no overlapping, no shadows, no text.")
CHARS = [
  "Eight stock exchange floor traders wearing colored trading jackets (red, blue, yellow, green, white, purple, teal, pink) with ID badges, "
  "each shown twice side by side: arms raised shouting with a paper order slip in hand, and standing arms down.",
  "Eight stock exchange floor traders in colored trading jackets, each in a different pose: shouting, cheering with both arms up, "
  "head in hands stressed, pointing up, holding a phone, waving order slips, thumbs down, clapping.",
  "Six office characters for a trading company: an analyst with a magnifying glass, a sceptic with a red pen, a judge with a clipboard, "
  "a trader with a headset, a scout with binoculars, a courier with a satchel and a paper ticket. Each shown twice: standing and walking.",
]
def call(model, prompt, name, aspect):
  body = {"contents": [{"role": "user", "parts": [{"text": prompt}]}],
          "generationConfig": {"responseModalities": ["IMAGE"], "imageConfig": {"aspectRatio": aspect}}}
  url = f"https://aiplatform.googleapis.com/v1/projects/{P}/locations/global/publishers/google/models/{model}:generateContent"
  req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Authorization": "Bearer " + TOK, "Content-Type": "application/json"})
  try:
    r = json.load(urllib.request.urlopen(req, timeout=180))
  except urllib.error.HTTPError as e:
    return f"{name}: HTTP {e.code} {e.read()[:300]}"
  n = 0
  for c in r.get("candidates", []):
    for p in c.get("content", {}).get("parts", []):
      if "inlineData" in p:
        open(f"{OUT}/{name}.png", "wb").write(base64.b64decode(p["inlineData"]["data"])); n += 1
  return f"{name}: {n} image(s), tokens {r.get('usageMetadata',{}).get('totalTokenCount')}"
jobs = [("gemini-3.1-flash-image", BG + v, f"bg-flash-{i}", "16:9") for i, v in enumerate(BG_VARIANTS)]
jobs += [("gemini-3-pro-image", BG + v, f"bg-pro-{i}", "16:9") for i, v in enumerate(BG_VARIANTS[:2])]
jobs += [("gemini-3.1-flash-image", CHAR.format(who=w), f"chars-{i}", "16:9") for i, w in enumerate(CHARS)]
with cf.ThreadPoolExecutor(6) as ex:
  for res in ex.map(lambda j: call(*j), jobs):
    print(res, flush=True)
