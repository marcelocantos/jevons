// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What a notice about speech reads like: that a reply was or was not
// spoken, was skipped or given up, is owed or caught up, or which voice or
// route said it (a fallback to the device's voice, the Mac standing in for
// the direct link). The pad never shows one (the owner, 2026-12-18: "I just
// don't need to be told about that sort of stuff. I can read the screen.");
// whether a reply was spoken is metadata for the log. Held by
// speech_status_test.mjs (every toast and status-line string in the
// bundle) and by voice_test.mjs's model checker (every screen it renders).
export const SPEECH_NOTICE = new RegExp([
  String.raw`\b(not|un)\s*(be\s+)?(spoken|said)\b`,
  String.raw`\breplies? (was |were |will )?(not |be |not be )?(spoken|said|skipped|read)`,
  String.raw`\b(skipped|given up|owed|caught up)\b.*\brepl`,
  String.raw`\brepl\w*\b.*\b(skipped|given up|owed|caught up)\b`,
  String.raw`\bfell back\b|\bfalling back\b`,
  String.raw`cloud voice|hosted (speech|reply)|device'?s voice`,
  String.raw`using (the mac|this device)`,
  String.raw`direct voice link`,
  String.raw`couldn'?t (get|play|speak|say)`,
  String.raw`\bread aloud\b`,
].join('|'), 'i')

// The words a rendered tree shows: every text, title and label in it.
export function shownWords(tree) {
  const out = []
  const walk = (n) => {
    if (Array.isArray(n)) return n.forEach(walk)
    if (!n || typeof n !== 'object') return
    for (const k of ['text', 'title', 'label']) if (typeof n[k] === 'string') out.push(n[k])
    for (const v of Object.values(n)) if (v && typeof v === 'object') walk(v)
  }
  walk(tree)
  return out
}
