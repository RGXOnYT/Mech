"""Generate the MechGo app icon from the live cube in ../nexus.html.

Captures the Three.js hex-cube scene (Playwright/Chromium, square
viewport), detects the cube's bounding box, centers it in a square frame
with even margins, and writes:
  cube-screenshot.png              raw 2048x2048 capture (the screenshot)
  Icon.png                         1024x1024 (repo root)
  desktop/build/appicon.png        1024x1024 (Wails window/installer art)
  desktop/build/windows/icon.ico   16..256 multi-size ICO

If the capture fails (e.g. Playwright missing) but cube-screenshot.png
already exists, the icon is re-cropped from it.

Run:  python make-icon.py     (or ./make-icon.ps1)
"""
import os
import pathlib

import numpy as np
from PIL import Image
from scipy import ndimage

ROOT = pathlib.Path(__file__).resolve().parent
NEXUS = ROOT.parent / "nexus.html"
SHOT = ROOT / "cube-screenshot.png"


def capture():
    from playwright.sync_api import sync_playwright

    with sync_playwright() as p:
        browser = p.chromium.launch(args=["--use-angle=swiftshader"])
        page = browser.new_page(viewport={"width": 2048, "height": 2048})
        page.goto(NEXUS.as_uri())
        page.wait_for_selector("canvas")
        page.wait_for_timeout(1200)
        page.screenshot(path=str(SHOT), timeout=120000)
        browser.close()


def cube_bbox(arr):
    """(x0, x1, y0, y1) of the cube: largest bright component, density-trimmed
    so thin light streaks touching the cube don't stretch the box."""
    lum = arr.max(axis=2)
    small = lum[::4, ::4] > 150
    lab, n = ndimage.label(small)
    sizes = ndimage.sum_labels(np.ones_like(lab), lab, index=np.arange(1, n + 1))
    mask = lab == (int(np.argmax(sizes)) + 1)

    def span(counts, thresh=8):
        idx = np.where(counts >= thresh)[0]
        return idx.min() * 4, (idx.max() + 1) * 4

    x0, x1 = span(mask.sum(axis=0))
    y0, y1 = span(mask.sum(axis=1))
    return x0, x1, y0, y1


def render_from_shot():
    im = Image.open(SHOT).convert("RGB")
    W, H = im.size
    a = np.asarray(im).astype(int)

    x0, x1, y0, y1 = cube_bbox(a)
    cx, cy = (x0 + x1) / 2, (y0 + y1) / 2
    side = int(max(x1 - x0, y1 - y0) * 1.18)

    # place the capture on an edge-extended canvas so the cube bbox lands
    # dead center; extension strips fade to the border colour (near-black)
    PAD = 600
    padded = np.pad(a, ((PAD, PAD), (PAD, PAD), (0, 0)), mode="edge")
    left = int(round(PAD + cx - side / 2))
    top = int(round(PAD + cy - side / 2))
    canvas = padded[top:top + side, left:left + side].astype(np.float32)

    border = np.concatenate([a[0].ravel(), a[-1].ravel(),
                             a[:, 0].ravel(), a[:, -1].ravel()])
    pad_col = np.median(border.reshape(-1, 3), axis=0)
    fx0, fy0 = PAD - left, PAD - top          # frame rect in canvas coords
    fx1, fy1 = fx0 + W, fy0 + H
    yy, xx = np.mgrid[0:side, 0:side].astype(np.float32)
    dx = np.maximum(np.maximum(fx0 - xx, xx - fx1), 0)
    dy = np.maximum(np.maximum(fy0 - yy, yy - fy1), 0)
    dist = np.hypot(dx, dy)
    alpha = np.where(dist > 0, np.exp(-dist / 25.0), 1.0)[..., None]
    canvas = canvas * alpha + pad_col * (1 - alpha)

    return Image.fromarray(np.clip(canvas, 0, 255).astype(np.uint8), "RGB") \
        .resize((1024, 1024), Image.LANCZOS)


def main():
    try:
        capture()
        print(f"captured {NEXUS.name} -> {SHOT.name}")
    except Exception as e:  # noqa: BLE001 - fall back to the saved screenshot
        if not SHOT.exists():
            raise RuntimeError(f"capture failed ({e}) and no {SHOT.name} to reuse") from e
        print(f"capture failed ({e}); re-cropping existing {SHOT.name}")

    icon = render_from_shot()
    icon.save(ROOT / "Icon.png")
    icon.save(ROOT / "desktop" / "build" / "appicon.png")
    icon.save(ROOT / "desktop" / "build" / "windows" / "icon.ico",
              sizes=[(16, 16), (24, 24), (32, 32), (48, 48), (64, 64),
                     (128, 128), (256, 256)])
    print("Icon.png 1024x1024, appicon.png, icon.ico (16-256) written")


if __name__ == "__main__":
    main()
