// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The public host of a live location share (docs/design/live-location.md).
// It holds, per share, one sealed blob it cannot read, the time the share
// ends and the hash of the share's write token. It serves the page, which
// is the same for everyone. Everything it does not recognise gets the same
// answer, so nothing distinguishes a stopped or expired share from an
// unknown one.
//
// This file has no Cloudflare in it: worker.js binds it to a Durable
// Object, and relay_test.mjs runs it in Node.

export const MAX_SHARE_MS = 24 * 60 * 60 * 1000;
export const MAX_LIVE = 8;
export const MAX_BLOB = 256;

export const ID = /^\/b\/([A-Za-z0-9_-]{22})$/;
const HASH = /^[0-9a-f]{64}$/;

// The page may run its own script and style, fetch from this host, and
// load tiles directly from the map providers. Nothing else: no third-party
// script, no frames, no forms. The Referer a tile request carries is this
// host's origin and never a path. The link's secret is in the fragment,
// which no request carries at all.
export const TILE_ORIGIN = "https://tile.openstreetmap.org";
export const GOOGLE = "https://tile.googleapis.com";
function policy(google) {
	const extra = google ? " " + GOOGLE : "";
	return [
		"default-src 'none'",
		"script-src 'self'",
		"style-src 'self'",
		`img-src ${TILE_ORIGIN}${extra}`,
		`connect-src 'self'${extra}`,
		"base-uri 'none'",
		"form-action 'none'",
		"frame-ancestors 'none'",
	].join("; ");
}
const CSP = policy(false);
const MAPS_CSP = policy(true);

function headers(type, policy = CSP) {
	return {
		"Content-Type": type,
		"Cache-Control": "no-store",
		"Referrer-Policy": "strict-origin",
		"X-Content-Type-Options": "nosniff",
		"Permissions-Policy": "geolocation=(), camera=(), microphone=()",
		"X-Frame-Options": "DENY",
		"X-Robots-Tag": "noindex, nofollow",
		"Strict-Transport-Security": "max-age=31536000",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Content-Security-Policy": policy,
	};
}

// The one answer for an unknown, ended or stopped share, a wrong token, a
// bad request and any other path.
export function gone() {
	return new Response("gone\n", { status: 404, headers: headers("text/plain; charset=utf-8") });
}

function empty(status) {
	return new Response(null, { status, headers: headers("text/plain; charset=utf-8") });
}

async function sha256hex(text) {
	const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
	return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

// Both arguments are hashes of the same length, so the time taken says
// nothing about the secret behind either.
function same(a, b) {
	if (a.length !== b.length) return false;
	let diff = 0;
	for (let i = 0; i < a.length; i++) diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
	return diff === 0;
}

export function bearer(request) {
	const auth = request.headers.get("Authorization") || "";
	return auth.startsWith("Bearer ") ? auth.slice(7) : "";
}

// A write token is the canonical encoding of 32 random bytes. A missing
// or shorter bearer is not one, and is refused before the object is asked.
export function validWriteToken(token) {
	return typeof token === "string" && /^[A-Za-z0-9_-]{43}$/.test(token);
}

// Whether this request holds the create key. Both sides are hashed before
// they are compared. A key that is not the canonical encoding is refused.
export async function createAuthorized(request, createKey) {
	if (!validCreateKey(createKey)) return false;
	const presented = bearer(request);
	const authorized = same(await sha256hex(presented), await sha256hex(createKey));
	return validCreateKey(presented) && authorized;
}

const ASSETS = {
	"/s": ["html", "text/html; charset=utf-8"],
	"/s.css": ["css", "text/css; charset=utf-8"],
	"/s.js": ["js", "text/javascript; charset=utf-8"],
	"/seal.js": ["seal", "text/javascript; charset=utf-8"],
};

// The page and its files, or nothing when the path is not one of them.
export function asset(request, assets) {
	const hit = ASSETS[new URL(request.url).pathname];
	if (!hit || (request.method !== "GET" && request.method !== "HEAD")) return null;
	let body = assets[hit[0]];
	// Only the HTML needs this public, site-restricted key. Fail closed
	// if the binding is absent or malformed. Never interpolate arbitrary text.
	const maps = hit[0] === "html" && typeof assets.mapsKey === "string" && /^AIza[A-Za-z0-9_-]{35}$/.test(assets.mapsKey);
	if (maps) {
		// Inline the two official wordmarks without their XML prolog or duplicate layer id.
		const svg = (file) => file.slice(file.indexOf("<svg")).replace(' id="Layer_1"', "");
		body = body.replace('data-maps-key=""', `data-maps-key="${assets.mapsKey}"`)
			.replace("<!-- Google Maps logo -->", () => svg(assets.logo) + svg(assets.whiteLogo));
	}
	return new Response(request.method === "HEAD" ? null : body, { headers: headers(hit[1], maps ? MAPS_CSP : CSP) });
}

// Require the canonical encoding of 32 random bytes. Randomness comes
// from provisioning. No string check can prove where the bytes came from.
export function validCreateKey(key) {
	return typeof key === "string" && HASH.test(key) && !/^(.)\1+$/.test(key);
}

// Never buffer an unbounded request in the shared object.
async function readBlob(request) {
	if (!request.body) return null;
	const reader = request.body.getReader();
	const blob = new Uint8Array(MAX_BLOB);
	let size = 0;
	for (;;) {
		const { done, value } = await reader.read();
		if (done) return size ? blob.slice(0, size) : null;
		if (value.length > MAX_BLOB - size) {
			await reader.cancel();
			return null;
		}
		blob.set(value, size);
		size += value.length;
	}
}

// One instance per Durable Object. Nothing, including the authority to
// accept another update, survives an object restart or a database restore.
export class Shares {
	active = new Map();

	// A timer also keeps an idle object out of ten-second hibernation
	// between fixes. Eviction still ends the share, safely.
	remove(id) {
		clearTimeout(this.active.get(id)?.timer);
		this.active.delete(id);
	}

	sweep(now) {
		for (const [id, share] of this.active) {
			if (share.until <= now) this.remove(id);
		}
	}

	async answer(request, createKey, clock = Date.now) {
		const match = ID.exec(new URL(request.url).pathname);
		if (!match) return gone();
		const id = match[1];
		const method = request.method;
		if (method === "POST") {
			try {
				const until = Number(request.headers.get("X-Until"));
				const whash = request.headers.get("X-Write-Hash") || "";
				// Read and validate the same input for every key guess.
				const blob = await readBlob(request);
				if (!blob || !Number.isSafeInteger(until) || !HASH.test(whash) || !validCreateKey(createKey)) return gone();
				const authorized = same(await sha256hex(bearer(request)), await sha256hex(createKey));
				const now = clock();
				this.sweep(now);
				if (until <= now || until > now + MAX_SHARE_MS) return gone();
				if (this.active.has(id) || this.active.size >= MAX_LIVE || !authorized) return gone();
				const timer = setTimeout(() => this.remove(id), until - now);
				timer.unref?.(); // Node's lab host can exit with active shares.
				this.active.set(id, { blob, until, whash, timer });
				return empty(201);
			} catch {
				return gone();
			}
		}
		if (method === "GET") {
			this.sweep(clock());
			const share = this.active.get(id);
			if (!share) return gone();
			return new Response(share.blob, { status: 200, headers: headers("application/octet-stream") });
		}
		if (method !== "PUT" && method !== "DELETE") return gone();
		const token = bearer(request);
		if (!token) return gone();
		const hash = await sha256hex(token);
		const blob = method === "PUT" ? await readBlob(request) : null;
		// Nothing may yield between checking liveness and committing the
		// mutation. A slow PUT must never bring back a stopped share.
		this.sweep(clock());
		const share = this.active.get(id);
		if (!share || !same(hash, share.whash)) return gone();
		if (method === "DELETE") this.remove(id);
		else if (blob) share.blob = blob;
		else return empty(400);
		return empty(204);
	}
}
