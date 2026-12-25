// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// How the bundle reads a spoken phrase before it compares it with a command
// (phrase.luau). The owner said "This is my home—" and the dash made it a
// message to the agent (2026-12-22): every punctuation mark a recogniser
// adds, in any script, must be no part of the command, and nothing said
// must be lost.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = readFileSync(new URL('../../padmod/bundle/phrase.luau', import.meta.url), 'utf8')
const vm = await createVM({ hostNames: [], host: () => null })
vm.load({
  phrase: source,
  probe: `local phrase = require("phrase")
return { normal = function(s) return phrase.normal(s) end, command = function(s) return phrase.command(s) end, fold = function(s) return phrase.fold(s) end, clip = function(s) return phrase.clip(s) end, counted = function(s) return phrase.counted(s) end }`,
}, 'probe')
const normal = (s) => vm.call('normal', s)
const command = (s) => vm.call('command', s)
const clip = (s) => vm.call('clip', s)
const counted = (s) => vm.call('counted', s)

// The punctuation a recogniser adds at either end: ASCII and not.
for (const [said, want] of [
  ['this is my home', 'this is my home'],
  ['This is my home—', 'this is my home'],
  ['This is my home–', 'this is my home'],
  ['This is my home―', 'this is my home'],
  ['This is my home -', 'this is my home'],
  ['This is my home…', 'this is my home'],
  ['This is my home...', 'this is my home'],
  ['This is my home. . .', 'this is my home'],
  ['This is my home.', 'this is my home'],
  ['This is my home!', 'this is my home'],
  ['This is my home?', 'this is my home'],
  ['This is my home?!', 'this is my home'],
  ['This is my home！', 'this is my home'],
  ['This is my home。', 'this is my home'],
  ['“This is my home”', 'this is my home'],
  ['‘this is my home’', 'this is my home'],
  ['«This is my home»', 'this is my home'],
  ['(this is my home)', 'this is my home'],
  ['— this is my home', 'this is my home'],
  ['…this is my home', 'this is my home'],
  ['  \tthis is my home \n ', 'this is my home'],
  ['\u00a0this is my home\u00a0', 'this is my home'],
  ['this is my home\u200b', 'this is my home'],
  ['\ufeffthis is my home', 'this is my home'],
  ['this   is\u00a0my\thome', 'this is my home'],
  ['THIS IS MY HOME', 'this is my home'],
]) assert.equal(normal(said), want, JSON.stringify(said))

// Apostrophes: curly folds to straight, and stays inside the phrase.
assert.equal(normal('Don’t tell my wife'), "don't tell my wife")
assert.equal(normal('Don‘t tell my wife—'), "don't tell my wife")
assert.equal(normal("don't tell my wife…"), "don't tell my wife")
assert.equal(normal('don´t tell my wife'), "don't tell my wife")

// Nothing said is lost: words, digits, accented letters, an inner mark.
assert.equal(normal('Save this place as café—'), 'save this place as café')
assert.equal(normal('this is my home—or not'), 'this is my home-or not')
assert.equal(normal('5 minutes from home…'), '5 minutes from home')
assert.equal(normal('日本語。'), '日本語')
// Text that is not valid UTF-8 is left, not lost or fatal.
assert.equal(normal('bad \xff bytes.'), 'bad \xff bytes')
assert.equal(normal(''), '')
assert.equal(normal('—…'), '')
assert.equal(normal('   '), '')

// Fillers a recogniser writes for a pause are no part of the command; a word that only starts like one is.
assert.equal(command('Um, this is my home.'), 'this is my home')
assert.equal(command('uh... this is my home—'), 'this is my home')
assert.equal(command('Erm uh this is my home'), 'this is my home')
assert.equal(command('umbrella is my home'), 'umbrella is my home')
assert.equal(command('hmm'), 'hmm')

// Folding keeps the words and the order: it reads marks, it does not drop them.
assert.equal(vm.call('fold', 'Wait—what… “now”'), 'wait-what... "now"')

// A cough is no word (2026-12-23): the tags a recogniser may write for a sound, "ahem", and text that is
// only punctuation or noise words are nothing; the owner's words beside them are untouched.
for (const sound of ['[cough]', '[Cough]', '<cough>', '<coughing>', '(coughs)', '(clears throat)', '*sniff*', '[inaudible]',
  'Ahem', 'ahem.', 'AHEM,', 'Um.', 'uh', 'Hm, ha', '...', '—', '. , .', '[cough] ahem', '   ', '']) {
  assert.equal(clip(sound), '', JSON.stringify(sound) + ' is no speech')
}
assert.equal(clip('Hello [cough] there'), 'Hello there')
assert.equal(clip('Hello there [cough]'), 'Hello there')
assert.equal(clip('Hello there. Ahem.'), 'Hello there.')
assert.equal(clip('Ahem, I think so'), 'I think so')
assert.equal(clip('So (coughs) what now?'), 'So what now?')
assert.equal(clip('Um, I think so'), 'Um, I think so', 'a filler beside words is the owner\'s disfluency, kept as written')
// Brackets that hold anything but sounds are the owner's.
assert.equal(clip('See the note (see below) and [the cough syrup]'), 'See the note (see below) and [the cough syrup]')
assert.equal(clip('I have a cough'), 'I have a cough')
assert.equal(clip('2 * 3 * 4'), '2 * 3 * 4')
assert.equal(clip('a lot of hemming'), 'a lot of hemming')
// What counts as new words: only the words, in order, with no punctuation, capitals or noise words.
assert.equal(counted('Hello, there.'), counted('hello there'))
assert.equal(counted('Hello there um'), counted('hello there'))
assert.notEqual(counted('hello there now'), counted('hello there'))
assert.notEqual(counted('their'), counted('there'))

console.log('Phrase: punctuation and spaces at either end are no part of a command; the words are kept exactly')
