// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The page a live location link opens (docs/design/live-location.md). It
// reads the secret from the fragment, asks this host for the share's
// sealed blob and opens it here. It shows the position, its accuracy,
// when it was taken and when the share ends, and nothing else. When the
// share ends it takes the position off the screen and says so.

import { advances, derive, open } from "/seal.js";

const TILES = "https://tile.openstreetmap.org";
const TILE = 256;
const POLL_MS = 5000;
const MIN_ZOOM = 3;
const MAX_ZOOM = 19;
const DEFAULT_ZOOM = 16;

const $ = (id) => document.getElementById(id);
const map = $("map"), tiles = $("tiles"), dot = $("dot"), circle = $("circle");
const headline = $("headline"), detail = $("detail"), ends = $("ends"), alertLine = $("alert");

let share = null; // { id, key }
let fix = null; // the last position opened: { lat, lon, acc, at, every }
let until = 0; // when the share ends, by the sender's clock
let latest = null; // last accepted message, including the initial wait
let reached = true; // whether the last request got an answer
let over = false;
let zoom = DEFAULT_ZOOM;
let pan = { x: 0, y: 0 }; // where the viewer dragged the map, in pixels
let timer = 0;
const shown = new Map(); // tile name -> its image

function plural(n, unit) {
	return `${n} ${unit}${n === 1 ? "" : "s"}`;
}

function ago(ms) {
	const s = Math.max(0, Math.round(ms / 1000));
	if (s < 5) return "just now";
	if (s < 90) return `${plural(s, "second")} ago`;
	if (s < 5400) return `${plural(Math.round(s / 60), "minute")} ago`;
	return `${plural(Math.round(s / 3600), "hour")} ago`;
}

function left(ms) {
	const m = Math.floor(ms / 60000);
	if (m < 1) return "less than a minute left";
	if (m < 90) return `${plural(m, "minute")} left`;
	return `about ${plural(Math.round(m / 60), "hour")} left`;
}

function clock(ms) {
	return new Date(ms).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
}

function metres(m) {
	return m >= 1000 ? `${(m / 1000).toFixed(1)} km` : `${Math.max(1, Math.round(m))} m`;
}

// Web Mercator: a position in pixels of the whole world at a zoom.
function project(lat, lon, z) {
	const n = TILE * 2 ** z;
	const phi = (lat * Math.PI) / 180;
	return {
		x: ((lon + 180) / 360) * n,
		y: ((1 - Math.log(Math.tan(phi) + 1 / Math.cos(phi)) / Math.PI) / 2) * n,
	};
}

const GOOGLE = "https://tile.googleapis.com";
const TIMEOUT_MS = 6000; // Google, before the fallback takes over
const PATIENCE_MS = 30000; // the fallback, which has nothing behind it
const RETRY_MS = 15000; // doubles while the fallback stays away
const night = matchMedia("(prefers-color-scheme: dark)");
const notice = $("mapNotice");
let google = !!map.dataset.mapsKey;
let session = "";
let opening = null;
let viewport = null;
let areaRequested = "";
let again = 0; // the timer for the next try at lost fallback tiles
let wait = RETRY_MS;

function message(text) {
	notice.textContent = text;
	notice.hidden = !text;
}

function clearMap() {
	opening?.abort();
	viewport?.abort();
	opening = viewport = null;
	session = areaRequested = "";
	clearTimeout(again);
	again = 0;
	$("retry").hidden = true;
	for (const img of shown.values()) img.removeAttribute("src");
	tiles.replaceChildren();
	shown.clear();
	$("credit").hidden = $("google").hidden = true;
	$("copyright").textContent = "";
	message("");
}

// Google is out for the rest of this viewing.
function failed() {
	clearMap();
	google = false;
	draw();
}

// A lost fallback tile leaves a hole and the rest of the map stays. Its
// place in shown is kept, so that drawing does not ask for it at once.
function lose(img) {
	img.removeAttribute("src");
	img.remove();
	img.lost = true;
	$("retry").hidden = false;
	again ||= setTimeout(retry, wait);
}

function retry() {
	clearTimeout(again);
	again = 0;
	if (document.hidden) return; // until the viewer comes back
	wait = Math.min(2 * wait, 16 * RETRY_MS);
	$("retry").hidden = true;
	for (const [key, img] of shown) if (img.lost) shown.delete(key);
	draw();
}

async function metadata(path, controller, options = {}) {
	const timer = setTimeout(() => controller.abort(), TIMEOUT_MS);
	try {
		const response = await fetch(GOOGLE + path, {
			...options, cache: "no-store", signal: controller.signal, credentials: "omit", redirect: "error", referrerPolicy: "strict-origin",
		});
		if (!response.ok) throw new Error("Map unavailable");
		return await response.json();
	} finally {
		clearTimeout(timer);
	}
}

// Keep detail and text legible at night. Ask the renderer to style the
// roadmap, leaving the marker, controls and attribution outside the tiles.
const darkStyles = [
	{ elementType: "geometry", stylers: [{ color: "#242f3e" }] },
	{ elementType: "labels.text.fill", stylers: [{ color: "#d0d8e5" }] },
	{ elementType: "labels.text.stroke", stylers: [{ color: "#242f3e" }] },
	{ featureType: "poi.park", elementType: "geometry", stylers: [{ color: "#21453f" }] },
	{ featureType: "poi.park", elementType: "labels.text.fill", stylers: [{ color: "#9ed9ae" }] },
	{ featureType: "road", elementType: "geometry", stylers: [{ color: "#526173" }] },
	{ featureType: "road.highway", elementType: "geometry", stylers: [{ color: "#927451" }] },
	{ featureType: "water", elementType: "geometry", stylers: [{ color: "#11233e" }] },
];

async function startMap() {
	const request = new AbortController();
	opening = request;
	message("Loading map…");
	try {
		const options = { mapType: "roadmap", language: "en-US", region: "AU" };
		if (devicePixelRatio > 1) Object.assign(options, { scale: "scaleFactor2x", highDpi: true });
		if (night.matches) options.styles = darkStyles;
		const result = await metadata(`/v1/createSession?key=${map.dataset.mapsKey}`, request, {
			method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(options),
		});
		if (request !== opening) return;
		if (typeof result.session !== "string" || !result.session) throw new Error("No map session");
		session = new URLSearchParams({ session: result.session, key: map.dataset.mapsKey }).toString();
		opening = null;
		draw();
	} catch {
		if (request === opening) failed();
	}
}

// Only tile indices enter this conversion. Sending the actual screen
// edges would tell the provider the fix at their centre.
async function attribute(bounds) {
	viewport?.abort();
	const request = new AbortController();
	viewport = request;
	const { west, east, north, south, count } = bounds;
	const latitude = (row) => Math.atan(Math.sinh(Math.PI * (1 - 2 * row / count))) * 180 / Math.PI;
	const longitude = (col) => (((col % count) + count) % count) * 360 / count - 180;
	const world = east - west >= count;
	const query = new URLSearchParams({
		zoom, north: latitude(north), south: latitude(south),
		west: world ? -180 : longitude(west), east: world ? 180 : longitude(east),
	});
	try {
		const info = await metadata(`/tile/v1/viewport?${session}&${query}`, request);
		if (request !== viewport) return;
		if (Date.now() >= until) return finish("This share has ended.");
		if (typeof info.copyright !== "string" || !info.copyright.trim()) throw new Error("No attribution");
		$("copyright").textContent = info.copyright;
		$("google").hidden = false;
		viewport = null;
		for (const img of shown.values()) {
			img.hidden = false;
			if (img.naturalWidth) message("");
		}
	} catch {
		if (request === viewport) failed();
	}
}

function paint(leftEdge, topEdge, w, h) {
	if (google && !session) {
		if (!opening) startMap();
		return;
	}
	const count = 2 ** zoom;
	const west = Math.floor(leftEdge / TILE), east = Math.ceil((leftEdge + w) / TILE);
	const north = Math.max(0, Math.floor(topEdge / TILE)), south = Math.min(count, Math.ceil((topEdge + h) / TILE));
	const area = [zoom, west, east, north, south].join("/");
	if (google && area !== areaRequested && north < south) {
		areaRequested = area;
		attribute({ west, east, north, south, count });
	}
	$("credit").hidden = google;
	const wanted = new Set();
	for (let ty = north; ty < south; ty++) {
		for (let tx = west; tx < east; tx++) {
			const name = `${zoom}/${((tx % count) + count) % count}/${ty}`;
			const key = `${name}@${tx}`;
			wanted.add(key);
			let img = shown.get(key);
			if (!img) {
				img = new Image();
				img.alt = "";
				img.draggable = false;
				img.crossOrigin = "anonymous";
				img.referrerPolicy = "strict-origin";
				img.hidden = !!viewport;
				const error = () => {
					clearTimeout(timeout);
					if (shown.get(key) !== img || img.lost) return;
					if (google) failed();
					else lose(img);
				};
				const timeout = setTimeout(error, google ? TIMEOUT_MS : PATIENCE_MS);
				img.onerror = error;
				img.onload = () => {
					clearTimeout(timeout);
					if (shown.get(key) !== img) return;
					if (!google) wait = RETRY_MS;
					if (!img.hidden) message("");
				};
				img.src = google ? `${GOOGLE}/v1/2dtiles/${name}?${session}` : `${TILES}/${name}.png`;
				tiles.append(img);
				shown.set(key, img);
			}
			img.style.left = `${Math.round(tx * TILE - leftEdge)}px`;
			img.style.top = `${Math.round(ty * TILE - topEdge)}px`;
		}
	}
	for (const [key, img] of shown) {
		if (!wanted.has(key)) {
			img.removeAttribute("src");
			img.remove();
			shown.delete(key);
		}
	}
}

function draw() {
	if (!fix || over) return;
	if (Date.now() >= until) return finish("This share has ended.");
	const w = map.clientWidth, h = map.clientHeight;
	const at = project(fix.lat, fix.lon, zoom);
	// Keep the map in reach even after a drag past the top or bottom of the world.
	const world = TILE * 2 ** zoom;
	const leftEdge = at.x + pan.x - w / 2;
	const topEdge = Math.max(-h / 2, Math.min(world - h / 2, at.y + pan.y - h / 2));
	paint(leftEdge, topEdge, w, h);
	const x = at.x - leftEdge, y = at.y - topEdge;
	dot.style.left = `${x}px`;
	dot.style.top = `${y}px`;
	const perPixel = (156543.03392 * Math.cos((fix.lat * Math.PI) / 180)) / 2 ** zoom;
	const d = Math.min(4000, (2 * fix.acc) / perPixel);
	circle.style.width = circle.style.height = `${d}px`;
	circle.style.left = `${x - d / 2}px`;
	circle.style.top = `${y - d / 2}px`;
	$("centre").hidden = pan.x === 0 && pan.y === 0;
}

function say(head, body = "", end = "", warn = "") {
	headline.textContent = head;
	detail.textContent = body;
	ends.textContent = end;
	alertLine.textContent = warn;
	alertLine.hidden = warn === "";
}

// What the viewer is told, from what is known now. It runs every second,
// so an age on the screen is never older than that.
function tell() {
	if (over) return;
	const t = Date.now();
	if (until && t >= until) return finish("This share has ended.");
	const end = until ? `Sharing until ${clock(until)} (${left(until - t)}).` : "";
	const trouble = reached ? "" : "Can't reach the server. Trying again…";
	if (!fix) {
		document.body.classList.remove("stale");
		return say(until ? "Waiting for the first position…" : "Opening…", "", end, trouble);
	}
	const age = t - fix.at;
	const stale = age > Math.max(45000, 3 * fix.every * 1000);
	document.body.classList.toggle("stale", stale);
	say(
		stale ? "Last known position" : "Live location",
		`Updated ${ago(age)} · accurate to about ${metres(fix.acc)}`,
		end,
		stale ? `No update for ${ago(age).replace(" ago", "")}. The map shows where they were then.` : trouble,
	);
}

// The share is over, or was never there: the position leaves the screen
// and nothing more is asked of the host.
function finish(head, body = "The location is no longer available.") {
	history.replaceState(null, "", "/s");
	over = true;
	fix = latest = null;
	share = null;
	clearTimeout(timer);
	clearMap();
	map.hidden = true;
	document.body.classList.remove("stale");
	say(head, body);
}

const number = (v, lo, hi) => typeof v === "number" && Number.isFinite(v) && v >= lo && v <= hi;

function take(said) {
	if (!said || !number(said.until, 0, 8.64e15)) throw new Error("no end time");
	if (over || !advances(latest, said)) return;
	if (said.until <= Date.now()) return finish("This share has ended.");
	if (said.s === "wait") {
		latest = said;
		until = said.until;
		fix = null;
		map.hidden = true;
		return;
	}
	if (said.s !== "live" || !number(said.lat, -85, 85) || !number(said.lon, -180, 180) || !number(said.acc, 0, 1e7) || !number(said.at, 0, 8.64e15)) {
		throw new Error("not a position");
	}
	latest = said;
	until = said.until;
	fix = { lat: said.lat, lon: said.lon, acc: said.acc, at: said.at, every: number(said.every, 1, 3600) ? said.every : 15 };
	map.hidden = false;
	tell();
	draw();
}

async function poll() {
	clearTimeout(timer);
	if (over || document.hidden) return;
	const asked = share;
	try {
		const res = await fetch(`/b/${asked.id}`, { cache: "no-store", credentials: "omit", referrerPolicy: "no-referrer" });
		if (over) return;
		if (res.status === 404) {
			return finish(fix || until ? "This share has ended." : "This share has ended, or the link is not right.");
		}
		if (!res.ok) throw new Error(`status ${res.status}`);
		take(await open(asked.key, asked.id, await res.arrayBuffer()));
		reached = true;
	} catch (err) {
		if (over) return;
		if (err instanceof TypeError || /^status /.test(err.message)) {
			reached = false;
		} else {
			// The host answered with something this link's key does not
			// open. Nothing from it is shown.
			return finish("This link can't be opened.", "What the server sent does not belong to this link.");
		}
	}
	tell();
	if (!over) timer = setTimeout(poll, POLL_MS);
}

function zoomBy(step) {
	const next = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, zoom + step));
	if (next === zoom) return;
	const scale = 2 ** (next - zoom);
	pan = { x: pan.x * scale, y: pan.y * scale };
	zoom = next;
	draw();
}

let drag = null;
map.addEventListener("pointerdown", (e) => {
	if (e.target.closest("button, a")) return;
	drag = { x: e.clientX, y: e.clientY, pan: { ...pan } };
	map.setPointerCapture(e.pointerId);
});
map.addEventListener("pointermove", (e) => {
	if (!drag) return;
	pan = { x: drag.pan.x - (e.clientX - drag.x), y: drag.pan.y - (e.clientY - drag.y) };
	draw();
});
for (const name of ["pointerup", "pointercancel"]) map.addEventListener(name, () => (drag = null));
$("in").addEventListener("click", () => zoomBy(1));
$("out").addEventListener("click", () => zoomBy(-1));
$("centre").addEventListener("click", () => {
	pan = { x: 0, y: 0 };
	draw();
});
new ResizeObserver(draw).observe(map);
night.addEventListener("change", () => {
	if (!google || over) return;
	clearMap();
	draw();
});
function retryNow() {
	if (over || $("retry").hidden) return;
	wait = RETRY_MS;
	retry();
}
$("retry").addEventListener("click", retryNow);
document.addEventListener("visibilitychange", () => {
	if (!document.hidden) {
		tell();
		retryNow();
		poll();
	}
});
// A second link opened in the same tab changes only the fragment, which a
// browser does not load anew. Start over, so the page never shows one
// link's state under another link.
addEventListener("hashchange", () => location.reload());
setInterval(tell, 1000);

async function start() {
	if (!globalThis.crypto?.subtle) {
		return finish("This browser can't open the link.", "It needs a current browser and a secure (https) address.");
	}
	try {
		share = await derive(location.hash.slice(1));
		history.replaceState(null, "", "/s");
	} catch {
		return finish("This link is incomplete.", "Ask for it to be sent again.");
	}
	poll();
}
start();
