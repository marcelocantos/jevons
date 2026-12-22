// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

import html from "./client/page.html";
import logo from "./client/GoogleMaps_Logo_DarkGray.svg";
import whiteLogo from "./client/GoogleMaps_Logo_White.svg";
import css from "./client/page.css";
import js from "./client/page.js";
import seal from "./client/seal.js";
import { asset, bearer, createAuthorized, gone, ID, MAX_LIVE, Shares as LiveShares, validWriteToken } from "./relay.js";

const assets = { html, css, js, seal, logo, whiteLogo };

// Shed bursts before invoking the Durable Object. Per isolate, best
// effort only. Keep no IP addresses or ids. A POST is counted only after
// the create key checks out. A PUT or DELETE with a missing or malformed
// bearer is refused here and never reaches the object.
const VIEWERS_PER_SHARE = 4;
const bursts = {
	GET: { limit: MAX_LIVE * VIEWERS_PER_SHARE, count: 0, second: 0 },
	POST: { limit: MAX_LIVE, count: 0, second: 0 },
};

export default {
	async fetch(request, env) {
		const page = asset(request, { ...assets, mapsKey: env.MAP_TILES_KEY });
		if (page) return page;
		if (!ID.test(new URL(request.url).pathname)) return gone();
		if (request.method === "POST" && !(await createAuthorized(request, env.CREATE_KEY))) return gone();
		if ((request.method === "PUT" || request.method === "DELETE") && !validWriteToken(bearer(request))) return gone();
		const burst = bursts[request.method];
		if (burst) {
			const second = Math.floor(Date.now() / 1000);
			if (burst.second !== second) {
				burst.second = second;
				burst.count = 0;
			}
			if (++burst.count > burst.limit) {
				return request.method === "POST" ? gone() : new Response(null, { status: 429, headers: { "Cache-Control": "no-store" } });
			}
		}
		try {
			return await env.SHARES.get(env.SHARES.idFromName("shares")).fetch(request);
		} catch {
			return request.method === "POST" ? gone() : new Response(null, { status: 503, headers: { "Cache-Control": "no-store" } });
		}
	},
};

export class Shares {
	live = new LiveShares();

	constructor(_ctx, env) {
		this.env = env;
	}
	fetch(request) {
		return this.live.answer(request, this.env.CREATE_KEY);
	}
}
