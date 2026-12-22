// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Watches a lab share as its page does: opens each blob with the page's own
// seal.js and says, by the page's rule, whether the position is late. One
// JSON line per change. The link comes on standard input. Loopback only.

import { readFileSync } from "node:fs";
import { derive, open } from "../relay/client/seal.js";

const link = new URL(readFileSync(0, "utf8").trim());
if (link.hostname !== "127.0.0.1") throw new Error("a lab share only");
const { id, key } = await derive(link.hash.slice(1));
let seq = -1, late = false, fix = null;
const say = (what) => console.log(JSON.stringify({ t: Date.now(), ...what }));
for (;;) {
	const res = await fetch(`${link.origin}/b/${id}`);
	if (res.status === 404) {
		say({ gone: true });
		process.exit(0);
	}
	const said = await open(key, id, await res.arrayBuffer());
	if (said.seq !== seq) {
		seq = said.seq;
		if (said.s === "live") say({ fix: (fix = said) });
	}
	// page.js, tell().
	const stale = fix !== null && Date.now() - fix.at > Math.max(45000, 3 * fix.every * 1000);
	if (stale !== late) say({ late: (late = stale) });
	await new Promise((done) => setTimeout(done, 1000));
}
