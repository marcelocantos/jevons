// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The relay on this machine, for the lab and the tests: relay.js behind a
// loopback port, holding shares in memory as on Cloudflare. It refuses
// any address that is not loopback.
//
//   node relay/serve.mjs [--port N] < key-file
//
// It prints "listening http://127.0.0.1:PORT" once it is up.

import { readFileSync } from "node:fs";
import { createServer } from "node:http";
import { asset, gone, Shares, validCreateKey } from "./relay.js";

export function loadAssets() {
	const read = (name) => readFileSync(new URL(`./client/${name}`, import.meta.url), "utf8");
	return {
		logo: read("GoogleMaps_Logo_DarkGray.svg"), whiteLogo: read("GoogleMaps_Logo_White.svg"),
		html: read("page.html"), css: read("page.css"), js: read("page.js"), seal: read("seal.js"),
	};
}

// One request, as worker.js answers it.
export async function answer(request, storage, createKey, assets, clock) {
	const page = asset(request, assets);
	if (page) return page;
	if (!new URL(request.url).pathname.startsWith("/b/")) return gone();
	return storage.answer(request, createKey, clock);
}

function main() {
	const args = process.argv.slice(2);
	const flag = (name, fallback) => (args.includes(name) ? args[args.indexOf(name) + 1] : fallback);
	const port = Number(flag("--port", "0"));
	const createKey = readFileSync(0, "utf8").trim();
	if (!validCreateKey(createKey)) {
		console.error("usage: node relay/serve.mjs [--port N] < key-file");
		process.exit(2);
	}
	const storage = new Shares();
	const assets = loadAssets();
	const server = createServer(async (req, res) => {
		const chunks = [];
		for await (const chunk of req) chunks.push(chunk);
		const body = req.method === "GET" || req.method === "HEAD" ? undefined : Buffer.concat(chunks);
		const request = new Request(`http://${req.headers.host}${req.url}`, { method: req.method, headers: req.headers, body });
		const response = await answer(request, storage, createKey, assets);
		res.writeHead(response.status, Object.fromEntries(response.headers));
		res.end(Buffer.from(await response.arrayBuffer()));
	});
	server.listen(port, "127.0.0.1", () => console.log(`listening http://127.0.0.1:${server.address().port}`));
}

if (process.argv[1] && import.meta.url === new URL(`file://${process.argv[1]}`).href) main();
