import sys, json
import numpy as np
from PIL import Image
from scipy import ndimage
G, OUT = sys.argv[1], sys.argv[2]
H = 128  # stored height; drawn at half size (sharp on 2x screens)

def cut(name):
    im = np.asarray(Image.open(f"{G}/{name}.png").convert("RGB")).astype(int)
    r, g, b = im[..., 0], im[..., 1], im[..., 2]
    magenta = (r > 150) & (b > 150) & (g < 110) & (np.abs(r - b) < 90)
    pink = ((r + b) / 2 - g > 95) & (r > 120) & (b > 120)  # anti-aliased fringe
    fg = ~(magenta | pink)
    fg = ndimage.binary_opening(fg, iterations=1)
    grown = ndimage.binary_dilation(fg, iterations=7)
    lab, n = ndimage.label(grown)
    boxes = []
    for i, sl in enumerate(ndimage.find_objects(lab), 1):
        area = (fg[sl] & (lab[sl] == i)).sum()
        if area < 1500:
            continue
        boxes.append((sl, i))
    # reading order: rows (by top), then left to right
    boxes.sort(key=lambda t: (t[0][0].start // 120, t[0][1].start))
    out = []
    for k, (sl, i) in enumerate(boxes):
        crop = im[sl]
        alpha = (fg[sl] & (lab[sl] == i)).astype(np.uint8) * 255
        rgba = np.dstack([crop, alpha]).astype(np.uint8)
        img = Image.fromarray(rgba, "RGBA")
        w = max(1, round(img.width * H / img.height))
        img = img.resize((w, H), Image.LANCZOS)
        fn = f"{name}-{k:02d}.webp"
        img.save(f"{OUT}/sprites/{fn}", "WEBP", lossless=True)
        out.append({"file": fn, "w": w, "h": H, "src": [sl[1].start, sl[0].start, sl[1].stop, sl[0].stop]})
    return out

atlas = {n: cut(n) for n in ["chars-0", "chars-1", "chars-2"]}
for n, v in atlas.items():
    print(n, len(v), [s["src"] for s in v][:4])
json.dump(atlas, open(f"{OUT}/sprites/atlas.json", "w"), indent=1)
# background: fit to 440 world px high, stored at 2x
bg = Image.open(f"{G}/bg-flash-3.png").convert("RGB")
bg.resize((round(bg.width * 880 / bg.height), 880), Image.LANCZOS).save(f"{OUT}/pit.webp", "WEBP", quality=90)
print("bg", bg.size)
