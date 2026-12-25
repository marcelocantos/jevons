// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Where the draft's caret is while words are dictated into it. One rule, decided in one place
// (turn.selection, said to the host as the draft node's `selection`): the caret is at the end of
// the words being spoken, with what follows them, if anything, after it. It is a function of the
// dictation's own state, so each of these (a partial, a rewrite that shortens, a final, a
// pause and a resume, a mic-off, a bundle reload, the window rebuilt) leaves it there. The host
// writes nothing else: it puts the caret where the node says whenever it writes the draft or
// builds the field (PadViews.writeField). With no dictation the caret is the owner's, and the
// node says only where the owner put it.

import assert from 'node:assert/strict'
import { page, pad } from './voice_pad.mjs'

const find = (node, id) => {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const v of Object.values(node)) {
    const hit = find(v, id)
    if (hit) return hit
  }
  return null
}
const bytes = (s) => Buffer.byteLength(s, 'utf8')

async function start() {
  const h = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  const vm = h.vm
  const node = () => find(h.vm.call('sheet'), 'chat.draft')
  // The draft and its caret as the host is given them: the node's text and the selection it says.
  const shown = () => {
    const n = node()
    return { text: n.value, at: n.selection ?? null }
  }
  // The caret is in the draft exactly after `spoken`, which opens the draft's text.
  const caretAfter = (spoken, why) => {
    const { text, at } = shown()
    assert.ok(text.startsWith(spoken), `${why}: the draft is ${JSON.stringify(text)}, which does not open with ${JSON.stringify(spoken)}`)
    // Nothing after the words, and no dictation in hand: the end is where a field's caret is, and the node says nothing.
    if (!at && text === spoken && !vm.call('listening')) return
    assert.ok(at, `${why}: the node says no caret (draft ${JSON.stringify(text)})`)
    assert.equal(at.unit, 'utf8')
    assert.deepEqual([at.start, at.end], [bytes(spoken), bytes(spoken)], `${why}: the caret is not at the end of the words spoken (draft ${JSON.stringify(text)})`)
  }
  return { ...h, node, shown, caretAfter }
}

// The plain case, on an empty draft: after every partial, rewrite and final the caret is at the end of
// the words.
{
  const { vm, caretAfter, shown } = await start()
  assert.equal(shown().at, null, 'an empty draft with no dictation says nothing of the caret: it is the field')
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: "I'm", final: false })
  caretAfter("I'm", 'the first partial')
  vm.call('speech', { text: "I'm tilting the phone", final: false })
  caretAfter("I'm tilting the phone", 'a longer partial')
  vm.call('speech', { text: "I'm tilting", final: false })
  caretAfter("I'm tilting", 'a rewrite that shortens it')
  vm.call('speech', { text: "I'm tilting it now", final: false })
  caretAfter("I'm tilting it now", 'a rewrite that lengthens it')
  // A final that leaves the turn on: the words so far are kept and the caret stays after them
  vm.call('speech', { text: "I'm tilting it now", final: true })
  caretAfter("I'm tilting it now", 'a final')
}

// Multi-byte words: the caret is counted in the node's own unit (bytes of UTF-8).
{
  const { vm, caretAfter } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'café — naïve 日本', final: false })
  caretAfter('café — naïve 日本', 'words with accents and kanji')
}

// Dictation into the middle of the owner's own words: the caret is at the end of what was said, and what
// followed stays after it, for every partial of the turn.
{
  const { vm, caretAfter, shown } = await start()
  vm.call('act', 'chat.draft', 'alpha omega')
  vm.call('act', 'chat.draft.selection', { start: 5, end: 5, unit: 'utf8' })
  assert.deepEqual(shown().at, { start: 5, end: 5, unit: 'utf8' }, 'the owner put the caret there: that is where it is said to be')
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'one', final: false })
  assert.equal(shown().text, 'alpha one omega')
  caretAfter('alpha one', 'the first word in the middle')
  vm.call('speech', { text: 'one two three', final: false })
  assert.equal(shown().text, 'alpha one two three omega')
  caretAfter('alpha one two three', 'more of it')
  vm.call('speech', { text: 'one to three', final: false })
  assert.equal(shown().text, 'alpha one to three omega')
  caretAfter('alpha one to three', 'a rewrite of the words')
  vm.call('speech', { text: 'one to three', final: true })
  caretAfter('alpha one to three', 'a final')
}

// The host reporting the caret where the dictation put it, or where a rebuilt window gave it, is not the
// owner moving it: the caret goes on being at the end of what is said.
{
  const { vm, caretAfter } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: "I'm", final: false })
  // The old window's caret, said by a field built again in the same words (what a host that
  // reported it would say), at the end of "I'm".
  vm.call('act', 'chat.draft.selection', { start: 3, end: 3, unit: 'utf8' })
  vm.call('speech', { text: "I'm tilting the phone and talking", final: false })
  caretAfter("I'm tilting the phone and talking", 'words after the window was rebuilt')
}

// A pause and a resume (listening suspended, the turn taken up again), and a bundle that reloads in the
// middle of a turn.
{
  const { vm, caretAfter, shown } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'first part', final: false })
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  vm.call('on_audio_session', 'interrupted')
  const after = shown()
  assert.ok(after.text.startsWith('first part'))
  caretAfter('first part', 'the turn set aside with its words')
  vm.call('on_audio_session', 'resumed')
  vm.call('lifecycle', 'active')
  if (vm.call('listening')) {
    vm.call('speech', { started: true })
    vm.call('speech', { text: 'second part', final: false })
    caretAfter('first part second part', 'after the turn was taken up again')
  }
}
{
  const { vm, caretAfter } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'before the reload', final: false })
  const saved = vm.call('save')
  vm.call('restore', saved)
  caretAfter('before the reload', 'the bundle reloaded in the middle of a turn')
}

// The owner moving the caret while the turn listens is where it is, and the turn's words go on being
// written where they began.
{
  const { vm, shown } = await start()
  vm.call('act', 'chat.draft', 'alpha omega')
  vm.call('act', 'chat.draft.selection', { start: 11, end: 11, unit: 'utf8' })
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'one', final: false })
  assert.equal(shown().text, 'alpha omega one')
  vm.call('act', 'chat.draft.selection', { start: 0, end: 0, unit: 'utf8' })
  vm.call('speech', { text: 'one two', final: false })
  assert.equal(shown().text, 'alpha omega one two')
  assert.deepEqual(shown().at, { start: 0, end: 0, unit: 'utf8' }, 'the owner put it before the words: it stays there')
}

// The owner typing takes the draft: the dictation no longer says where the caret is.
{
  const { vm, shown } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'dictated', final: false })
  vm.call('act', 'chat.draft', 'dictated and typed')
  vm.call('act', 'chat.draft.selection', { start: 18, end: 18, unit: 'utf8' })
  assert.equal(vm.call('listening'), false)
  assert.equal(shown().text, 'dictated and typed')
  assert.equal(shown().at, null, 'a caret at the end of the text is the field’s own')
}

// The owner's tap on the box hands the words over, interim ones too: they stay, and the caret is the
// owner's again (at the end, with nothing after).
{
  const { vm, shown } = await start()
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'one two three', final: false })
  vm.call('act', 'chat.draft.tap')
  assert.equal(shown().text, 'one two three')
  assert.equal(shown().at, null)
}

// The owner's text is never altered by dictation (2026-12-24: Enter once or twice, then dictation,
// and the returns were gone, the words stitched to the line above). Newlines and spaces typed
// before or after the caret stay; after a newline or a space no joining space is added.
for (const [typed, at, words, want, label] of [
  ['abc\n\n', null, 'def', 'abc\n\ndef', 'two returns'],
  ['abc\n', null, 'def', 'abc\ndef', 'one return'],
  ['abc ', null, 'def', 'abc def', 'a trailing space'],
  ['  - item\n  ', null, 'def', '  - item\n  def', 'indentation before and after'],
  ['\n\n', null, 'def', '\n\ndef', 'only returns in the box'],
  ['abc\n\nxyz', 4, 'def', 'abc\ndef\nxyz', 'on an empty line mid-draft'],
  ['abc\n\nxyz', 5, 'def', 'abc\n\ndef xyz', 'at the start of a later line'],
  ['abc\n\nxyz', 3, 'def', 'abc def\n\nxyz', 'at the end of an earlier line'],
  ['alpha  omega', 6, 'one', 'alpha one omega', 'between two spaces'],
]) {
  const { vm, shown, caretAfter } = await start()
  vm.call('act', 'chat.draft', typed)
  if (at !== null) vm.call('act', 'chat.draft.selection', { start: at, end: at, unit: 'utf8' })
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  assert.equal(shown().text, typed, `${label}: starting a dictation changes nothing`)
  vm.call('speech', { text: words, final: false })
  assert.equal(shown().text, want, `${label}: a partial`)
  caretAfter(want.slice(0, want.indexOf(words) + words.length), label)
  vm.call('speech', { text: words, final: true })
  assert.equal(shown().text, want, `${label}: the final`)
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: '', final: true })
  // (A box of nothing but returns is empty: that dictation sends itself, as ever.)
  assert.equal(shown().text, typed.trim() === '' ? '' : want, `${label}: after the dictation ended`)
}

// The same when listening is stopped by the owner's tap on the box, by "mic off", and when nothing
// is heard at all.
{
  const { vm, shown } = await start()
  vm.call('act', 'chat.draft', 'abc\n\n')
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'def', final: false })
  vm.call('act', 'chat.draft.tap')
  assert.equal(shown().text, 'abc\n\ndef', 'a tap on the box')
}
{
  const { vm, shown } = await start()
  vm.call('act', 'chat.draft', 'abc\n\n')
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: '', final: true })
  assert.equal(shown().text, 'abc\n\n', 'nothing heard: the box is as it was')
}


// Words said with the wake phrase when no turn can take them (the app is behind) join the kept text
// the same way, at the caret.
for (const [typed, at, want] of [['abc\n\n', null, 'abc\n\ndef'], ['abc\n\nxyz', 4, 'abc\ndef\nxyz']]) {
  const { vm, shown } = await start()
  vm.call('act', 'chat.draft', typed)
  if (at !== null) vm.call('act', 'chat.draft.selection', { start: at, end: at, unit: 'utf8' })
  vm.call('lifecycle', 'inactive')
  vm.call('on_phrase', { id: 'wake', said: 'hey jevons def', rest: 'def', text: 'hey jevons def', background: true })
  assert.equal(shown().text, want, 'the wake phrase’s words')
}

console.log('dictation caret: ok')
