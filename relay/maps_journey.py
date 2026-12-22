# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 Marcelo Cantos

"""Open a synthetic park walk in a phone browser against a local Worker.
Only the map providers are live. Never visit the deployed relay, even on error.
"""

import math
import os
import re
import secrets
import signal
import socket
import subprocess as sp
import tempfile
import time
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, urlsplit
from urllib.request import urlopen

from playwright.sync_api import sync_playwright

SITE = "https://share-relay.open-share-host.workers.dev"
GOOGLE = "https://tile.googleapis.com"
OSM = "https://tile.openstreetmap.org"


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def run(tmp, shots):
    create = secrets.token_hex(32)
    bindings = tmp / ".env"
    values = f"CREATE_KEY={create}\n"
    key = sp.check_output(
        [
            "security",
            "find-generic-password",
            "-s",
            "jevons-google-maps-web",
            "-a",
            os.environ.get("JEVONS_MAPS_ACCOUNT", "jevons"),
            "-w",
        ],
        text=True,
    ).strip()
    assert key and key.replace("-", "").replace("_", "").isalnum()
    values += f"MAP_TILES_KEY={key}\n"
    bindings.write_text(values)
    at = port()
    origin = f"http://127.0.0.1:{at}"
    worker = sp.Popen(
        [
            "npx",
            "wrangler@4",
            "dev",
            "--local",
            "--ip",
            "127.0.0.1",
            "--port",
            str(at),
            "--inspector-port",
            str(port()),
            "--persist-to",
            str(tmp),
            "--env-file",
            str(bindings),
        ],
        cwd="relay",
        start_new_session=True,
        env={**os.environ, "WRANGLER_SEND_METRICS": "false", "WRANGLER_LOG": "none"},
        stdin=sp.DEVNULL,
        stdout=sp.DEVNULL,
        stderr=sp.DEVNULL,
    )
    try:
        for _ in range(150):
            try:
                with urlopen(origin + "/s", timeout=2) as r:
                    assert key.encode() in r.read(), "Missing Worker binding"
                break
            except URLError:
                assert worker.poll() is None, "Local Wrangler exited"
                time.sleep(0.2)
        else:
            raise RuntimeError("Local Wrangler failed to start")
        replay = sp.Popen(
            [
                "bin/jevons",
                "location",
                "replay",
                "--relay",
                origin,
                "--track",
                "internal/liveloc/testdata/park-walk.json",
                "--loop",
            ],
            stdin=sp.PIPE,
            stdout=sp.PIPE,
            text=True,
        )
        try:
            replay.stdin.write(create + "\n")
            replay.stdin.close()
            link = replay.stdout.readline().strip()
            assert link.startswith(origin + "/s#")
            with sync_playwright() as pw:
                browser = pw.chromium.launch()
                try:
                    check(browser, origin, link.replace(origin, SITE), shots, replay)
                finally:
                    browser.close()
        finally:
            if replay.poll() is None:
                replay.terminate()
            assert replay.wait(timeout=10) == 0
    finally:
        if worker.poll() is None:
            os.killpg(worker.pid, signal.SIGTERM)
        worker.wait(timeout=10)


def check(browser, origin, link, shots, replay):
    # Fail on *any* unexpected destination or field. Never put a request
    # URL or headers into a failure message, including assertion details.
    errors = []
    mode = "live"
    held = []
    refused = []
    calls = []
    tiles = set()
    bounds = []
    public = None

    def route(r):
        nonlocal public
        request = r.request
        u = urlsplit(request.url)
        host = f"{u.scheme}://{u.netloc}"
        if host == SITE:
            blob = re.fullmatch(r"/b/[\w-]{22}", u.path)
            if blob and public is None:
                public = u.path
            if (
                u.query
                or request.method != "GET"
                or u.path not in ("/s", "/s.css", "/s.js", "/seal.js", public)
            ):
                errors.append("unexpected relay request")
                return r.abort()
            try:
                response = urlopen(origin + u.path)
            except HTTPError as e:
                response = e
            with response:
                headers = {
                    k: v
                    for k, v in response.headers.items()
                    if k.lower() not in ("transfer-encoding", "connection", "content-length")
                }
                return r.fulfill(status=response.status, headers=headers, body=response.read())
        if (
            host not in (GOOGLE, OSM)
            or request.headers.get("referer") != SITE + "/"
            or "cookie" in request.headers
        ):
            errors.append("wrong host, credentials or referrer")
            return r.abort()
        fields = parse_qs(u.query)
        if host == OSM:
            kind = "osm"
            valid = not u.query and re.fullmatch(r"/\d+/\d+/\d+\.png", u.path)
        elif u.path == "/v1/createSession":
            kind = "session"
            valid = set(fields) == {"key"} and set(request.post_data_json) <= {
                "mapType",
                "language",
                "region",
                "scale",
                "highDpi",
                "styles",
            }
        elif u.path == "/tile/v1/viewport":
            kind = "viewport"
            valid = set(fields) == {
                "key",
                "session",
                "zoom",
                "north",
                "south",
                "east",
                "west",
            }
            bounds.append(fields)
        else:
            kind = "tile"
            match = re.fullmatch(r"/v1/2dtiles/(\d+)/(\d+)/(\d+)", u.path)
            valid = match and set(fields) == {"key", "session"}
            if valid:
                tiles.add(tuple(map(int, match.groups())))
        if not valid or link.split("#")[1] in request.url or (public and public[3:] in request.url):
            errors.append("unexpected provider data")
            return r.abort()
        calls.append(kind)
        if (mode == "pending" and kind == "viewport") or (mode == "slow" and kind == "session"):
            held.append(r)
            return
        if mode == "crawl" and kind == "osm":
            held.append(r)
            return
        if mode == kind or mode == "offline" or (mode == "hole" and kind == "osm" and not refused):
            refused.append(r)
            return r.fulfill(status=429, headers={"Access-Control-Allow-Origin": SITE}, body="")
        r.continue_()

    loaded = """() => document.querySelectorAll('#tiles img').length > 3 &&
        [...document.querySelectorAll('#tiles img')].every(i => !i.hidden && i.naturalWidth>0)"""
    for theme in ("light", "dark"):
        page = browser.new_page(
            viewport={"width": 390, "height": 844},
            device_scale_factor=2,
            is_mobile=True,
            color_scheme=theme,
            service_workers="block",
        )
        page.clock.install()
        page.route("**/*", route)
        page.on("pageerror", lambda e: errors.append("page error"))
        calls.clear()
        tiles.clear()
        bounds.clear()
        start = time.monotonic()
        page.goto(link, wait_until="domcontentloaded")
        page.wait_for_function(loaded, timeout=15000)
        assert set(calls) == {"session", "viewport", "tile"} and not errors
        assert page.locator("#headline").inner_text() == "Live location"
        assert page.locator("#copyright").inner_text() and not page.locator("#credit").is_visible()
        assert page.evaluate("""() => {
            const box = name => document.querySelector(name).getBoundingClientRect();
            const map = box('#map'), dot = box('#dot'), text = box('#copyright');
            const logos = [...document.querySelectorAll('#google svg')].filter(i => i.clientHeight);
            return logos.length === 1 && logos[0].clientHeight === 18 &&
                logos[0].getBoundingClientRect().right + 10 <= text.left && text.right <= map.right &&
                Math.abs(dot.top + dot.height/2 - map.height/2) < 1 &&
                [...document.querySelectorAll('#tiles img')].every(i => i.naturalWidth===512 && i.width===256)
        }""")
        # Invert the viewport independently and require the exact envelope
        # of the requested tiles, including partial tiles at every edge.
        assert len(bounds) == 1 and {z for z, x, y in tiles} == {16}
        b = bounds[0]
        assert b["zoom"] == ["16"]
        xs = [x for z, x, y in tiles]
        ys = [y for z, x, y in tiles]
        for side, num in (
            ("west", min(xs)),
            ("east", max(xs) + 1),
            ("north", min(ys)),
            ("south", max(ys) + 1),
        ):
            degrees = float(b[side][0])
            index = (
                (degrees + 180) * 65536 / 360
                if side in ("west", "east")
                else (1 - math.asinh(math.tan(math.radians(degrees))) / math.pi) * 32768
            )
            assert abs(index - num) < 1e-6
        print(
            theme,
            round(time.monotonic() - start, 2),
            "seconds,",
            len(tiles),
            "high-DPI tiles, credits and bounds verified",
        )
        if shots:
            page.screenshot(path=shots / ("after-" + theme + ".png"))
        if theme == "light":
            # Refuse one zoom's worth of tile requests, then lose both
            # providers. Neither a hole nor a stale Google credit may stay.
            mode = "tile"
            page.locator("#out").click()
            page.wait_for_function(loaded)
            assert "osm" in calls and page.locator("#credit").is_visible()
            assert page.locator("#google").is_hidden() and page.evaluate(
                "() => [...document.querySelectorAll('#tiles img')].every(i => new URL(i.src).hostname==='tile.openstreetmap.org')"
            )
            # One lost fallback tile leaves a hole, not a blank map, and
            # heals without a tap.
            refused.clear()
            mode = "hole"
            page.locator("#in").click()
            page.locator("#retry").wait_for(timeout=5000)
            page.wait_for_function(loaded)
            assert len(refused) == 1
            page.clock.fast_forward(20000)
            page.locator("#retry").wait_for(state="hidden", timeout=5000)
            page.wait_for_function(loaded)
            # A slow connection still gets its map.
            mode = "crawl"
            page.locator("#out").click()
            page.wait_for_function("() => document.querySelectorAll('#tiles img').length > 3")
            page.clock.fast_forward(10000)
            assert held and page.locator("#retry").is_hidden()
            mode = "live"
            for request in held:
                request.continue_()
            held.clear()
            page.wait_for_function(loaded)
            # A zoom not seen yet, so that no tile comes from memory.
            mode = "offline"
            page.locator("#in").click()
            page.locator("#in").click()
            page.locator("#retry").wait_for()
            page.wait_for_function("() => !document.querySelector('#tiles img')")
            assert page.locator("#detail").inner_text()
            mode = "live"
            page.locator("#retry").click()
            page.wait_for_function(loaded)
            assert page.locator("#credit").is_visible()
            # The share is still live. Start again, with a stalled map
            # session. The six-second guard must bring the base map back.
            mode = "slow"
            page.goto("about:blank")
            page.goto(link, wait_until="domcontentloaded")
            page.wait_for_function(loaded, timeout=12000)
            assert held and page.locator("#credit").is_visible()
            for request in held:
                request.abort()
            held.clear()
            # Check local expiry independently of the server and stop path.
            page.clock.fast_forward("00:11:00")
            page.get_by_text("This share has ended.", exact=True).wait_for(timeout=3000)
            assert page.locator("#map").is_hidden() and page.locator("#tiles img").count() == 0
            page.close()
            mode = "live"
    mode = "pending"
    page.locator("#out").click()
    page.wait_for_function("() => document.querySelectorAll('#tiles img[hidden]').length>0")
    replay.terminate()
    assert replay.wait(timeout=12) == 0
    page.get_by_text("This share has ended.", exact=True).wait_for(timeout=12000)
    assert held
    for r in held:
        r.abort()
    assert not errors and page.locator("#map").is_hidden() and page.locator("#tiles img").count() == 0
    print("Quota fallback, lost and slow fallback tiles, retry after outage, timeout, expiry, stop and network checks passed")


if __name__ == "__main__":
    if os.environ.get("JEVONS_KEYCHAIN_TESTS") != "1":
        raise SystemExit("Set JEVONS_KEYCHAIN_TESTS=1 for the live Maps gate")
    if not __debug__:
        raise SystemExit("The Maps gate requires Python assertions")
    root = sp.check_output(["scratch-root"], text=True).strip()
    with tempfile.TemporaryDirectory(dir=root) as tmp:
        run(Path(tmp), Path(os.environ["SHOTS"]) if os.environ.get("SHOTS") else None)
