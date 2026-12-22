// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What the public host of a live location share must do
// (docs/design/live-location.md, "Threat model"). Run: node --test relay/

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { test } from "node:test";
import { advances, derive, fromBase64url, open } from "./client/seal.js";
import { asset, GOOGLE, MAX_BLOB, MAX_LIVE, MAX_SHARE_MS, TILE_ORIGIN, Shares } from "./relay.js";
import { answer, loadAssets } from "./serve.mjs";

const KEY = Buffer.from(crypto.getRandomValues(new Uint8Array(32))).toString("hex");
const ORIGIN = "https://relay.test";
const assets = loadAssets();
const hex = (bytes) => [...new Uint8Array(bytes)].map((b) => b.toString(16).padStart(2, "0")).join("");
const sha = async (text) => hex(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)));
const id = (n) => `share${String(n).padStart(17, "0")}`;

function host() {
	const storage = new Shares();
	const state = { now: 1_000_000 };
	const ask = (method, path, { token, headers = {}, body } = {}) =>
		answer(
			new Request(ORIGIN + path, { method, body, headers: { ...headers, ...(token ? { Authorization: `Bearer ${token}` } : {}) } }),
			storage,
			KEY,
			assets,
			() => state.now,
		);
	const start = async (n, { until = state.now + 60_000, write = `write-${n}`, body = new Uint8Array([1, 2, 3]), token = KEY } = {}) =>
		ask("POST", `/b/${id(n)}`, { token, body, headers: { "X-Until": String(until), "X-Write-Hash": await sha(write) } });
	return { storage, state, ask, start };
}

// Everything about a response that a caller can see.
async function seen(response) {
	return JSON.stringify([response.status, [...response.headers].sort(), hex(await response.arrayBuffer())]);
}

// Give Node the same text modules as Wrangler. Run the actual binding
// with storage forbidden, including through creation and replacement.
test("the Worker never touches recoverable storage and a fresh instance has no write grants", async (t) => {
	const hooks = registerHooks({
		resolve(name, context, next) {
			if (!name.startsWith("./client/")) return next(name, context);
			const text = readFileSync(new URL(name, import.meta.url), "utf8");
			const source = "export default " + JSON.stringify(text);
			return { url: "data:text/javascript," + encodeURIComponent(source), shortCircuit: true };
		},
	});
	t.after(() => hooks.deregister());
	const { Shares: ObjectClass } = await import("./worker.js");
	let accesses = 0;
	const ctx = {
		get storage() {
			accesses++;
			throw new Error("recoverable storage");
		},
	};
	const create = () => new ObjectClass(ctx, { CREATE_KEY: KEY });
	const original = create();
	const url = ORIGIN + "/b/" + id(1);
	const headers = { Authorization: "Bearer " + KEY, "X-Until": String(Date.now() + 60000), "X-Write-Hash": await sha("write") };
	assert.equal((await original.fetch(new Request(url, { method: "POST", headers, body: "initial" }))).status, 201);
	const update = () => new Request(url, { method: "PUT", headers: { Authorization: "Bearer write" }, body: "fix" });
	assert.equal((await original.fetch(update())).status, 204);
	assert.equal(await (await original.fetch(new Request(url))).text(), "fix");
	const fresh = create();
	assert.equal((await fresh.fetch(new Request(url))).status, 404);
	assert.equal((await fresh.fetch(update())).status, 404);
	const stop = new Request(url, { method: "DELETE", headers: { Authorization: "Bearer write" } });
	assert.equal((await original.fetch(stop)).status, 204);
	assert.equal(accesses, 0);
});

test("the link opens the position, and the host is asked only for the public id", async () => {
	const h = host();
	assert.equal((await h.start(1)).status, 201);
	const got = await h.ask("GET", `/b/${id(1)}`);
	assert.equal(got.status, 200);
	assert.deepEqual([...new Uint8Array(await got.arrayBuffer())], [1, 2, 3]);
	assert.equal(got.headers.get("Cache-Control"), "no-store");
});

test("unknown, ended and stopped shares, wrong tokens and other paths all get one answer", async () => {
	const h = host();
	const unknown = await seen(await h.ask("GET", `/b/${id(9)}`));
	assert.equal(JSON.parse(unknown)[0], 404);

	await h.start(1, { until: h.state.now + 1000 });
	await h.start(2);
	assert.equal((await h.ask("DELETE", `/b/${id(2)}`, { token: "write-2" })).status, 204);
	h.state.now += 1000; // share 1's time is up, with no timer run
	const same = [
		await h.ask("GET", `/b/${id(1)}`), // ended
		await h.ask("GET", `/b/${id(2)}`), // stopped
		await h.ask("PUT", `/b/${id(1)}`, { token: "write-1", body: new Uint8Array([9]) }), // ended, right token
		await h.ask("PUT", `/b/${id(9)}`, { token: "anything", body: new Uint8Array([9]) }), // unknown
		await h.ask("DELETE", `/b/${id(9)}`, { token: "anything" }),
		await h.start(3, { token: "not-the-key" }), // a stranger starting a share
		await h.start(3, { token: "" }),
		await h.ask("GET", "/b/short"),
		await h.ask("GET", `/b/${id(1)}/x`),
		await h.ask("GET", "/"),
		await h.ask("GET", "/s/extra"),
		await h.ask("OPTIONS", `/b/${id(1)}`),
		await h.ask("PATCH", `/b/${id(1)}`),
	];
	for (const [i, response] of same.entries()) assert.equal(await seen(response), unknown, `answer ${i} differs`);

	// A live share does not answer a wrong token differently either.
	await h.start(4);
	assert.equal(await seen(await h.ask("PUT", `/b/${id(4)}`, { token: "wrong", body: new Uint8Array([9]) })), unknown);
	assert.equal(await seen(await h.ask("DELETE", `/b/${id(4)}`, { token: "wrong" })), unknown);
	assert.equal(await seen(await h.ask("DELETE", `/b/${id(4)}`)), unknown);
	assert.equal((await h.ask("GET", `/b/${id(4)}`)).status, 200);
});

test("a timer removes an expired share without a request, and a late timer never permits a read", async () => {
	const h = host();
	await h.start(1, { until: h.state.now + 10 });
	await h.start(2);
	h.state.now += 10;
	await new Promise(resolve => setTimeout(resolve, 20));
	assert.deepEqual([...h.storage.active.keys()], [id(2)]);
	h.state.now += 60_000;
	assert.equal((await h.ask("GET", `/b/${id(2)}`)).status, 404);
	assert.equal(h.storage.active.size, 0);
});

test("a pending update cannot resurrect a stopped share", { timeout: 2000 }, async () => {
	const h = host();
	await h.start(1);
	let finish;
	const body = new ReadableStream({
		start(controller) {
			finish = () => {
				controller.enqueue(new Uint8Array([7]));
				controller.close();
			};
		},
	});
	const put = new Request(ORIGIN + "/b/" + id(1), {
		method: "PUT", body, duplex: "half", headers: { Authorization: "Bearer write-1" },
	});
	const pending = h.storage.answer(put, KEY, () => h.state.now);
	while (!body.locked) await new Promise(resolve => setImmediate(resolve));
	assert.equal((await h.ask("DELETE", "/b/" + id(1), { token: "write-1" })).status, 204);
	finish();
	assert.equal((await pending).status, 404);
	assert.equal((await h.ask("GET", "/b/" + id(1))).status, 404);
});

test("only the share's write token updates or stops it, and a stop is seen by the next read", async () => {
	const h = host();
	await h.start(1);
	assert.equal((await h.ask("PUT", `/b/${id(1)}`, { token: "write-1", body: new Uint8Array([7]) })).status, 204);
	assert.deepEqual([...new Uint8Array(await (await h.ask("GET", `/b/${id(1)}`)).arrayBuffer())], [7]);
	// The owner's create key starts shares. It does not write to one.
	assert.equal((await h.ask("PUT", `/b/${id(1)}`, { token: KEY, body: new Uint8Array([8]) })).status, 404);
	assert.equal((await h.ask("PUT", `/b/${id(1)}`, { token: "write-1", body: new Uint8Array(MAX_BLOB + 1) })).status, 400);
	assert.equal((await h.ask("DELETE", `/b/${id(1)}`, { token: "write-1" })).status, 204);
	assert.equal((await h.ask("GET", `/b/${id(1)}`)).status, 404);
	assert.equal(h.storage.active.size, 0);
});

test("a share cannot outlive a day, replace another, or crowd the host", async () => {
	const h = host();
	const failure = await seen(await h.start(1, { token: "wrong" }));
	assert.equal(await seen(await h.start(1, { until: h.state.now + MAX_SHARE_MS + 1 })), failure);
	assert.equal(await seen(await h.start(1, { until: h.state.now })), failure);
	assert.equal(await seen(await h.start(1, { until: "soon" })), failure);
	assert.equal(await seen(await h.start(1, { body: new Uint8Array(MAX_BLOB + 1) })), failure);
	assert.equal(await seen(await h.start(1, { body: new Uint8Array(0) })), failure);
	assert.equal(await seen(await h.ask("POST", `/b/${id(1)}`, { token: KEY, body: new Uint8Array([1]), headers: { "X-Until": String(h.state.now + 1000), "X-Write-Hash": "nope" } })), failure);
	assert.equal(h.storage.active.size, 0);
	assert.equal((await h.start(1)).status, 201);
	assert.equal(await seen(await h.start(1, { write: "another" })), failure);
	for (let n = 2; n <= MAX_LIVE; n++) assert.equal((await h.start(n)).status, 201);
	assert.equal(await seen(await h.start(MAX_LIVE + 1)), failure);
	// Ended shares make room.
	h.state.now += 60_000;
	assert.equal((await h.start(MAX_LIVE + 1)).status, 201);
	assert.equal(h.storage.active.size, 1);
});

test("with a missing, short or malformed create key, the host starts nothing", async () => {
	const storage = new Shares();
	for (const createKey of [undefined, "", "short", KEY.slice(0, 31), "z".repeat(64), "0".repeat(64)]) {
		const response = await answer(
			new Request(`${ORIGIN}/b/${id(1)}`, { method: "POST", body: new Uint8Array([1]), headers: { Authorization: "Bearer " + (createKey || ""), "X-Until": "2000000", "X-Write-Hash": await sha("w") } }),
			storage,
			createKey,
			assets,
			() => 1_000_000,
		);
		assert.equal(response.status, 404);
	}
	assert.equal(storage.active.size, 0);
});

test("a create is checked before it is counted, and a bad bearer never reaches the object", async (t) => {
	const hooks = registerHooks({
		resolve(name, context, next) {
			if (!name.startsWith("./client/")) return next(name, context);
			const text = readFileSync(new URL(name, import.meta.url), "utf8");
			return { url: "data:text/javascript," + encodeURIComponent("export default " + JSON.stringify(text)), shortCircuit: true };
		},
	});
	t.after(() => hooks.deregister());
	const { default: worker } = await import("./worker.js");
	let fetches = 0;
	const env = {
		CREATE_KEY: KEY,
		SHARES: {
			idFromName() {
				return "shares";
			},
			get() {
				return {
					fetch() {
						fetches++;
						return new Response(null, { status: 201 });
					},
				};
			},
		},
	};
	const post = (token) =>
		worker.fetch(new Request(ORIGIN + "/b/" + id(9), { method: "POST", headers: { Authorization: "Bearer " + token } }), env);
	for (let n = 0; n < 20; n++) {
		const response = await post("no");
		assert.equal(response.status, 404);
	}
	assert.equal(fetches, 0);
	assert.equal((await post(KEY)).status, 201);
	assert.equal(fetches, 1);
	const token = "a".repeat(43);
	for (const method of ["PUT", "DELETE"]) {
		const missing = await worker.fetch(new Request(ORIGIN + "/b/" + id(9), { method }), env);
		const malformed = await worker.fetch(new Request(ORIGIN + "/b/" + id(9), { method, headers: { Authorization: "Bearer nope" } }), env);
		assert.equal(missing.status, 404);
		assert.equal(malformed.status, 404);
		const shaped = await worker.fetch(new Request(ORIGIN + "/b/" + id(9), { method, headers: { Authorization: "Bearer " + token } }), env);
		assert.equal(shaped.status, 201);
	}
	assert.equal(fetches, 3);
});

test("the page is the same for everyone and loads nothing from a third party but map tiles", async () => {
	const h = host();
	const files = {};
	for (const path of ["/s", "/s.css", "/s.js", "/seal.js"]) {
		const response = await h.ask("GET", path);
		assert.equal(response.status, 200, path);
		const csp = response.headers.get("Content-Security-Policy");
		assert.match(csp, /default-src 'none'/);
		assert.match(csp, /script-src 'self'(;|$)/);
		assert.match(csp, /connect-src 'self'(;|$)/);
		assert.ok(csp.includes(`img-src ${TILE_ORIGIN};`));
		assert.doesNotMatch(csp, /unsafe/);
		assert.equal(response.headers.get("Referrer-Policy"), "strict-origin");
		assert.equal(response.headers.get("Cache-Control"), "no-store");
		assert.equal(response.headers.get("X-Frame-Options"), "DENY");
		const head = await h.ask("HEAD", path);
		assert.equal(head.status, 200);
		assert.deepEqual([...head.headers], [...response.headers]);
		assert.equal(await head.text(), "");
		files[path] = await response.text();
	}
	// A different method does not get the page.
	assert.equal((await h.ask("POST", "/s")).status, 404);
	// Every address in the page's files is this host, a tile server, or
	// the map's copyright notice, which is a link the viewer may follow and
	// which is told nothing (rel=noreferrer).
	const allowed = new Set([GOOGLE, TILE_ORIGIN, "https://www.openstreetmap.org/copyright"]);
	for (const [path, text] of Object.entries(files)) {
		for (const [address] of text.matchAll(/(?:https?:)?\/\/[a-z0-9.-]+\.[a-z]{2,}[^\s"'`)<]*/gi)) {
			assert.ok(allowed.has(address), `${path} names ${address}`);
		}
	}
	assert.match(files["/s"], /href="https:\/\/www\.openstreetmap\.org\/copyright" rel="noreferrer noopener"/);
	assert.doesNotMatch(files["/s"], /<form|<input|download|manifest/i);
	assert.doesNotMatch(files["/s.js"], /prompt\(|requestPermission|getUserMedia|geolocation/);
	// No inline script or style, which the policy would refuse anyway.
	assert.doesNotMatch(files["/s"], /<script(?![^>]*\bsrc=)|<style|\sstyle=|\son[a-z]+=/i);
	// The page never writes markup from what it is sent.
	assert.doesNotMatch(files["/s.js"], /innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|new Function/);
	// Images go straight to the providers. Omit cross-origin credentials.
	assert.match(files["/s.js"], /img\.crossOrigin = "anonymous"/);
	assert.match(files["/s.js"], /img\.referrerPolicy = "strict-origin"/);
	// Google lets a browser keep an area's attribution for two weeks. Its
	// address names the area, so no share may leave one in the cache.
	const [, metadata] = files["/s.js"].match(/fetch\(GOOGLE \+ path, \{([^}]*)\}/);
	assert.match(metadata, /cache: "no-store"/);
	// A second link opened in the same tab starts the page over.
	assert.match(files["/s.js"], /addEventListener\("hashchange", \(\) => location\.reload\(\)\)/);
	// Once the fragment is read, the address bar no longer holds the secret.
	const scrubbed = files["/s.js"].match(/history\.replaceState\(null, "", "\/s"\)/g) || [];
	assert.equal(scrubbed.length, 2);
});

test("only a configured page exposes the public Maps binding and widens its tile policy", async () => {
	const key = "AIza" + "x".repeat(35);
	const get = (mapsKey, path = "/s") => asset(new Request(ORIGIN + path), { ...assets, mapsKey });
	const base = get(undefined).headers.get("Content-Security-Policy");
	for (const invalid of ["", '" onload="bad', "short", KEY]) {
		const page = get(invalid);
		assert.equal(page.headers.get("Content-Security-Policy"), base);
		assert.match(await page.text(), /data-maps-key=""/);
	}
	const page = get(key);
	const csp = page.headers.get("Content-Security-Policy");
	assert.equal(csp.replaceAll(" " + GOOGLE, ""), base);
	assert.ok(csp.includes(`img-src ${TILE_ORIGIN} ${GOOGLE};`));
	assert.ok(csp.includes(`connect-src 'self' ${GOOGLE};`));
	assert.equal(page.headers.get("Referrer-Policy"), "strict-origin");
	assert.equal(page.headers.get("Cache-Control"), "no-store");
	const html = await page.text();
	assert.ok(html.includes(`data-maps-key="${key}"`));
	assert.equal(html.match(/<svg /g).length, 2);
	assert.doesNotMatch(html, /<script(?![^>]*\bsrc=)|<style|\sstyle=|\son[a-z]+=|<foreignObject|<image\b/i);
	for (const path of ["/s.js", "/s.css", "/seal.js"]) {
		const other = get(key, path);
		assert.equal(other.headers.get("Content-Security-Policy"), base);
		assert.ok(!(await other.text()).includes(key));
	}
});

test("the page's reading of a link matches the phone's sealing of a position", async () => {
	const vectors = JSON.parse(readFileSync(new URL("./vectors.json", import.meta.url), "utf8"));
	assert.ok(vectors.length >= 3);
	for (const v of vectors) {
		const secret = Uint8Array.from(v.secret.match(/../g), (h) => parseInt(h, 16));
		const fragment = Buffer.from(secret).toString("base64url");
		const share = await derive(fragment);
		assert.equal(share.id, v.id);
		const blob = fromBase64url(v.blob);
		assert.deepEqual(await open(share.key, share.id, blob), v.message);
		// Not with another share's key, not under another id, not altered.
		const other = await derive(Buffer.alloc(32, 7).toString("base64url"));
		await assert.rejects(open(other.key, share.id, blob));
		await assert.rejects(open(share.key, other.id, blob));
		const altered = blob.slice();
		altered[20] ^= 1;
		await assert.rejects(open(share.key, share.id, altered));
		// What the host holds has no coordinate in it.
		const held = Buffer.from(blob).toString("latin1");
		for (const clear of ["lat", "lon", String(v.message.lat ?? "wait").slice(0, 5)]) assert.ok(!held.includes(clear));
	}
	for (const bad of ["", "abc", "!!!!", Buffer.alloc(31).toString("base64url"), Buffer.alloc(33).toString("base64url")]) {
		await assert.rejects(derive(bad), `"${bad}" read as a secret`);
	}
});

test("a page never rewinds a fix, re-enters wait or extends the deadline", () => {
	const wait = { s: "wait", seq: 0, until: 5000 };
	const fix = { s: "live", seq: 3, at: 2000, until: 5000 };
	assert.ok(advances(null, wait));
	assert.ok(advances(wait, fix));
	assert.ok(advances(null, fix));
	assert.ok(advances(fix, { ...fix, seq: 4 }));
	assert.ok(!advances(fix, wait));
	for (const change of [{ seq: 2 }, { seq: 3, at: 3000 }, { seq: 4, at: 1000 }, { seq: 4, until: 6000 }]) {
		assert.ok(!advances(fix, { ...fix, ...change }));
	}
	for (const seq of [undefined, 0, -1, 1.5, 2 ** 53]) {
		assert.throws(() => advances(null, { ...fix, seq }));
	}
});
