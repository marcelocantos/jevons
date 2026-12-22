// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The pad never tells the owner whether a reply was spoken (the owner,
// 2026-12-18). Every string the bundle can put on the screen as a notice
// (a toast, voice's status line, the chat's status slot, a caption in the
// voice settings) is read here, and none may read as a notice about speech
// (speech_notice.mjs). voice_test.mjs's model checker holds the same rule
// over every screen it renders.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { SPEECH_NOTICE } from './speech_notice.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
// A line puts a string on the screen as a notice when it hands it to a
// toast, to voice's status line or note, or to a settings caption.
const NOTICE_SINK = /show_toast\(|\btext\s*=|\.note\s*=|caption\(|failure_text|\bslow\s*=/
const found = []
let sinks = 0
for (const name of readdirSync(dir).filter((f) => f.endsWith('.luau'))) {
  const lines = readFileSync(new URL(name, dir), 'utf8').split('\n')
  lines.forEach((line, i) => {
    const code = line.replace(/--.*$/, '')
    if (!NOTICE_SINK.test(code)) return
    sinks++
    for (const m of code.matchAll(/"((?:[^"\\]|\\.)*)"/g)) {
      if (SPEECH_NOTICE.test(m[1])) found.push(`${name}:${i + 1}: "${m[1]}"`)
    }
  })
}
assert.ok(sinks > 50, `the scan found the notice sinks (${sinks})`)
assert.deepEqual(found, [], 'a notice about speech would be shown')

// The pattern knows every notice removed on 18 Dec, and lets through what
// the pad must still say.
for (const s of [
  '🔇 1 reply not spoken: the daemon declined it (422)',
  '🔇 2 replies not spoken: it waited more than 180 s',
  "Cloud voice unavailable. Using this device's voice.",
  "Couldn't get the reply to speak.",
  'Hosted speech is unavailable.',
  "Couldn't play the hosted reply.",
  'Direct voice link failed (Soniox could not be reached). Using the Mac.',
  'Replies will not be spoken',
  'Replies will be spoken',
]) assert.match(s, SPEECH_NOTICE, s)
for (const s of [
  '🔊 Speaking · 2 more · tap to stop',
  '🎙 Listening',
  '🎙 Sending…',
  'Voice off: can\'t reach recognition',
  'Hosted voice',
  'Voice stopped. Check your draft.',
  'Could not save the speaker choice. Try again.',
  'Working…',
  'Waiting for a reply…',
]) assert.doesNotMatch(s, SPEECH_NOTICE, s)
console.log(`speech status: ok, ${sinks} notice lines read`)
