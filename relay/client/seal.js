// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What a link's secret opens (docs/design/live-location.md, "The link").
// The same derivation is in internal/liveloc/seal.go, and both are held to
// relay/vectors.json.
//
// The secret is 32 random bytes in the link's fragment. From it come the
// share's public id (what the host is asked for) and the key that opens
// the position. The write token is not a function of the secret, and this
// page never holds one. Neither value gives the secret or the other.

const INFO = "jevons-live-location/v1/";
const VERSION = 1;

export function fromBase64url(text) {
	if (!/^[A-Za-z0-9_-]*$/.test(text)) throw new Error("not base64url");
	const b64 = text.replace(/-/g, "+").replace(/_/g, "/");
	return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
}

export function toBase64url(bytes) {
	return btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

async function expand(base, label, length) {
	const info = new TextEncoder().encode(INFO + label);
	const bits = await crypto.subtle.deriveBits({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info }, base, length * 8);
	return new Uint8Array(bits);
}

// derive reads a link's fragment. It throws when the fragment is not a
// 32-byte secret.
export async function derive(fragment) {
	const secret = fromBase64url(fragment);
	if (secret.length !== 32) throw new Error("not a share secret");
	const base = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveBits"]);
	const id = toBase64url(await expand(base, "id", 16));
	const key = await crypto.subtle.importKey("raw", await expand(base, "key", 32), "AES-GCM", false, ["decrypt"]);
	return { id, key };
}

// open returns what a blob says: version, 12-byte nonce, AES-256-GCM
// ciphertext. The share's id is bound in, so a host cannot answer one
// share with another's blob. It throws on anything it cannot authenticate.
export async function open(key, id, blob) {
	const bytes = new Uint8Array(blob);
	if (bytes.length < 1 + 12 + 16 || bytes[0] !== VERSION) throw new Error("not a sealed position");
	const plain = await crypto.subtle.decrypt(
		{ name: "AES-GCM", iv: bytes.subarray(1, 13), additionalData: new TextEncoder().encode(id) },
		key,
		bytes.subarray(13),
	);
	return JSON.parse(new TextDecoder().decode(plain));
}

// Compare authenticated fields only. The initial wait has sequence zero.
// Reading the same blob on several polls must not refresh its age.
export function advances(previous, next) {
	if (!Number.isSafeInteger(next.seq) || next.seq < 0 || (next.s === "wait") !== (next.seq === 0)) {
		throw new Error("invalid sequence");
	}
	return !previous || (next.seq > previous.seq && next.until === previous.until &&
		(previous.s === "wait" || next.at >= previous.at));
}
