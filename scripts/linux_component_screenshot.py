"""PR-only capture of one verified package window in a private Xvfb, never the desktop."""
import io
import os
from pathlib import Path
import re
import subprocess
import time


def content_stamp(image):
    from PIL import Image, ImageStat

    width, height = image.size
    if not (360 <= width <= 2400 and 280 <= height <= 1800):
        return None
    # Ignore window borders and a single spinner/icon: the interior must have
    # contrast in more than one row and column, not just a noisy title bar.
    inner = image.crop((width // 45, height // 22, width - width // 45, height - height // 22))
    stamp = inner.convert("L").resize((144, 96), Image.Resampling.BOX)
    cells = [(x, y) for y in range(4) for x in range(6)
             if ImageStat.Stat(stamp.crop((x*24, y*24, (x+1)*24, (y+1)*24))).stddev[0] >= 7]
    if (len(cells) < 4 or len({y for _, y in cells}) < 2 or len({x for x, _ in cells}) < 2
            or ImageStat.Stat(stamp).stddev[0] < 9):
        return None
    return stamp


def capture(window, output):
    from PIL import Image, ImageChops, ImageStat

    if (os.environ.get("GITHUB_ACTIONS") != "true" or os.environ.get("GITHUB_EVENT_NAME") != "pull_request"
            or not re.fullmatch(r"[1-9][0-9]{0,10}", window) or not re.fullmatch(r":[0-9]+(?:\.0)?", os.environ.get("DISPLAY", ""))):
        raise RuntimeError("Only a numbered Manager window on the local Xvfb PR preview may be captured")
    output = Path(output)
    if output.name != "manager-linux-gtk.png" or output.exists() or output.is_symlink():
        raise RuntimeError("Expected a fresh PR-only Manager PNG")
    deadline, previous = time.monotonic() + 16, None
    time.sleep(1.5)
    while time.monotonic() < deadline:
        # Never pass the root window, a screen coordinate, a title matcher or a desktop fallback.
        # The caller already checked this XID's package binary, parent and loaded libraries.
        result = subprocess.run(["/usr/bin/import", "-silent", "-window", window, "-strip", "-depth", "8", "png:-"],
                                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=4)
        if result.returncode or not 1 <= len(result.stdout) <= 16_000_000:
            raise RuntimeError("Could not capture the verified Manager window")
        with Image.open(io.BytesIO(result.stdout)) as frame:
            if frame.format != "PNG" or frame.width * frame.height > 4_320_000:
                raise RuntimeError("Unexpected Manager screenshot format or dimensions")
            rgb = frame.convert("RGB")
        stamp = content_stamp(rgb)
        if stamp is not None and previous is not None and ImageStat.Stat(ImageChops.difference(stamp, previous)).mean[0] < 3:
            output.parent.mkdir(parents=True, exist_ok=True)
            # Copy pixels into a new PNG to drop display metadata, profiles, comments or ancillary input chunks.
            with output.open("xb") as out:
                Image.frombytes("RGB", rgb.size, rgb.tobytes()).save(out, format="PNG")
            print(f"desktop: saved stable nonblank window-only PNG ({rgb.width}x{rgb.height})", flush=True)
            return
        previous = stamp
        time.sleep(0.65)
    raise RuntimeError("Timed out waiting for nonblank, stable Manager content on the verified window")
