"""Makes docs/images/social-preview.png (1280x640, GitHub's size) from the
Live screenshot that run.sh takes. Needs Pillow; the fonts are Windows'
Segoe UI. Upload the result in the repo's Settings > Social preview.

    python scripts/screenshots/social_preview.py
"""

from PIL import Image, ImageDraw, ImageFont

W, H = 1280, 640
BG = (11, 15, 25)
FADE = 220  # px over which the screenshot fades into the background
FONTS = "C:/Windows/Fonts/"

img = Image.new("RGB", (W, H), BG)

# The globe from the Live page, on the right
shot = Image.open("docs/images/live.png").convert("RGB")
sw, sh = shot.size
globe = shot.crop((int(sw * 0.02), int(sh * 0.09), int(sw * 0.70), int(sh * 0.98)))
globe.thumbnail((760, H))
x0 = W - globe.width
img.paste(globe, (x0, (H - globe.height) // 2))

# Fade its left edge into the background
mask = Image.new("L", (FADE, H))
draw_mask = ImageDraw.Draw(mask)
for x in range(FADE):
    draw_mask.line([(x, 0), (x, H)], fill=int(255 * (1 - x / FADE)))
img.paste(Image.new("RGB", (FADE, H), BG), (x0, 0), mask)

d = ImageDraw.Draw(img)
title = ImageFont.truetype(FONTS + "segoeuib.ttf", 92)
sub = ImageFont.truetype(FONTS + "segoeui.ttf", 34)
small = ImageFont.truetype(FONTS + "segoeui.ttf", 26)
d.text((72, 170), "Contrail", font=title, fill=(240, 244, 250))
d.text((76, 292), "Flight routes and live aircraft", font=sub, fill=(125, 211, 252))
d.text((76, 338), "on an interactive 3D globe", font=sub, fill=(125, 211, 252))
d.text((76, 440), "Go · PostgreSQL/PostGIS · React + TypeScript", font=small, fill=(160, 170, 190))
d.text((76, 478), "SSE live stream · Docker Compose", font=small, fill=(160, 170, 190))

img.save("docs/images/social-preview.png", optimize=True)
