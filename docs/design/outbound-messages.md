# Outbound messages: the owner approves what an agent sends to a person

The owner, 2026-12-24: "We need a way for me to review and approve messages
to Signal and verify new addressees from Jevons. This should be expressible
via cards."

An agent that wants to say something to a person proposes a message. The
owner reads exactly what would be sent, and to whom, on a pad, and it is
sent only on the owner's fingerprint over exactly that. A person who is not
one of the owner's Signal contacts is verified first, the same way
("Who needs verifying first"). This is the one route by
which an agent's free words reach a person through Jevons. Signal is the
only channel now; mail and others would be new channels of the same draft,
card and approval.

Reviewed once (CHANGES REQUESTED); this is the second round. Nothing here
is merged, installed or sent until the confirming review ("Going live").

## The rule

**What the owner's fingerprint approves is what the owner read, and what is
sent is what the fingerprint approves.** Three things hold it:

1. The signed detail holds every byte that is sent: the words as a block, a
   text file as a block, a picture as its bytes. The challenge holds that
   detail's SHA-256.
2. The device's host app (not the bundle) draws the summary and every line
   of the detail on its own screen before it asks for the fingerprint, and
   signs nothing it could not draw whole (step-up.md, "What the owner
   sees"). A bundle cannot show one message and have another signed.
3. signal-helper composes the detail again from the bytes it is about to
   send, and sends only if that is the signed one.

So nothing is tidied for the screen. Words with a character that does not
show are refused where they come in, not hidden where they are drawn.

## Who checks the approval

Not the Jevons service. The service runs as the owner, and so does every
agent: a check there is a rule an agent with a shell can go around
(step-up.md, audit row 7).

The check lives in **signal-helper**, the separate program that holds the
Signal credentials under its own macOS user (`signalhelper`). Jevons can
run these verbs of it without a password, each with its request on stdin:

| Verb | What it takes | What it does |
|---|---|---|
| `lookup` | An account id, an exact number, or a name | Answers one person from its own record: account, whether they are in the owner's Signal contacts, their name there, **the last three digits** of their number (never the number), the chat's disappearing-messages timer, identity key, safety number, whether (and under what name) the owner verified them, whether a message to them needs no verifying (`open`), whether their key changed (`key_changed`), whether another name reads like theirs (`alike`), the name of another account the owner approved before under this name or number ending (`moved_from`), and their Signal picture when it could be had (`avatar`). A name that matches several contacts answers `ambiguous`, never a list. **Metered**: forty a day, each a ledger row |
| `trust` | A `verify-contact` challenge, its signature, the detail lines, the account, the name | Remembers the person, if the signature is an installed key's, the name is the one its own record gives, no other verified account has that name or one that reads like it, a name only the request gave is not that of anyone the owner has approved there (messaged or verified), its record of the account is from a lookup **in the last day** (else `stale`), and the key Signal holds now is the one signed for |
| `message` | A `send-message` challenge, its signature, the detail lines, the account, the body, the file, and what approving teaches of a name the owner uses (`called`) | Sends, if the signature is an installed key's over exactly this person, key, body, file and disappearing timer. The message states that timer |
| `outcome` | A nonce, and optionally `wait_ms` | How the approval with that nonce ended, by its ledger: `sent`, a refusal, `attempt` (begun, no ending), or `not_found`. With `wait_ms` it also answers `delivered` once the person's delivery receipt is on its ledger, and listens to Signal for it for up to that long, 20 s at most ("Whether it arrived") |
| `approvers` | Nothing | The devices it takes a fingerprint from: each name and its key's hash. No key material |
| `set-approvers` | A `signal-approvers` challenge, its signature, the detail lines, the shorter list | **Takes devices off** the list, if the signature is from a key already installed over exactly the list that is left. It never adds a key, renames one or empties the list (`adds_key`, `keys`) |

One more verb is **not** passwordless: `install-approvers`, run by the owner at a terminal under sudo, is the only way a key gets in (below).

For every signed verb the sender:

- takes a signature only from a key in its own `approvers.json`;
- parses the challenge by the same strict form the devices sign
  (step-up.md), and takes one that has not lapsed and claims at most **two
  minutes** of life. That is the one value: a pad makes a challenge that
  lives ninety seconds, and the service (`stepUpRunLife`) and the sender
  (`LIFE`) both take at most two minutes;
- **composes the subject, the summary and the detail lines again itself**
  from what it would act on, and takes the approval only if they are the
  signed ones (the lines are compared as values, not as JSON spelling);
- refuses words or a file it would not show: the same rule as the service
  and both hosts, by code point (`testdata/outbound-vectors.json`, `hidden`);
- uses a signature once (its ledger keeps every nonce it acted on, attempt
  first, outcome after), and sends at most twenty messages and takes ten
  verifications a day;
- for `message`, checks the person's live identity key against the one that
  was signed for. A different key sends nothing and answers
  `identity_changed`; a person the owner verified is forgotten. A file that cannot be handed to Signal before
  anything is sent answers `failed`: nothing was sent.

### Who approves at the sender

The sender's list of keys is its own, and the review's third finding was
that typing "approve 2" at a terminal must not be enough to change it.

- **The first install** is at a terminal (`install-approvers`, by sudo, not
  in the passwordless list). It shows each device's name and key hash. The
  owner compares each with the hash **that device's own app shows** (the
  approvers card's *Show this device's key*, a host primitive that reads the
  key in the device's hardware), not with anything a program on the Mac
  prints: `jevons outbound approvers` and the terminal's own list come from
  the same service, so comparing those two proves nothing.
- **Adding a device later takes both halves.** The deep scan of the sender
  found that one fingerprint tap on "Let 2 devices approve Signal messages"
  could enrol any P-256 key, one held in software included, which would
  then approve everything with no fingerprint at all. So a list that lets a
  key in is taken only by `install-approvers`, and only with **both**: the
  signature of a device that approves now over exactly the new list (which
  that device drew first), and the owner at the terminal with admin
  authentication, shown the new key to compare with the one its device
  shows. **The comparison that counts comes before the fingerprint**: the
  lines the approving device draws mark each key the sender does not hold
  yet, `NEW: compare with <device>'s own screen: key …`, and the card asks
  the owner to compare them there with the new device's *Show this
  device's key*. The sender composes those lines again from its own
  installed list (`approvers_words`; `outboundApproversWords` composes the
  same from the list the sender last gave), so a program of the owner's uid
  that swaps the new key in Jevons, takes the signed list from the local
  socket and answers the terminal itself on a pty of its own still needed
  the owner to approve lines naming the swapped key, which the new device's
  own screen does not show. The terminal step stays as a second look, and
  for the admin authentication. A signed list of no device is refused on
  both verbs. `jevons outbound install-approvers` does it in order: it waits (up
  to five minutes) for the fingerprint from the approvers card, then runs
  the sender's verb under sudo with the signed list on stdin. The signature
  is checked, and spent, before the owner is asked to compare, so the two
  minutes it lives cover only getting to the terminal. The signed list
  waits in the service's memory, never in a file; a program of the owner's
  uid that reads it can do nothing with it without the admin step, and the
  passwordless verb refuses it.
- **Taking a device off is one fingerprint** (`set-approvers`), signed by a
  device that still approves, with no password: losing a device should not
  need the Mac. To start again an admin removes `approvers.json` as root,
  which the next check shows as a change.
- **Every change is told.** The service asks `approvers` when it starts,
  every ten minutes, and after any refusal that names the key. A list that
  differs from the last one it saw raises the card "Signal approvers" with
  the before and after, and it stays until an approving device answers *I
  have seen this*.
- **Drift is shown.** The card puts the sender's list beside the devices
  enrolled in Jevons. A device removed in Jevons whose key still approves at
  the sender is named in red until the list is changed.

So a process of the owner's uid can ask for anything and can make the
service show anything; it cannot get a message out through the sender
without a fingerprint over that message, cannot have one message's
fingerprint send another, cannot send to another account under a verified
person's name, and cannot add a key that approves.

## What is signed

Three step-up actions (step-up.md), made by the pad like a tap on Run on
Mac, from words the service wrote into the row:

| | `verify-contact` | `send-message` | `signal-approvers` |
|---|---|---|---|
| Heading | Trust this person | Send this message | Change who approves Signal messages |
| `subject` | `signal;to=<account>;key=<SHA-256 of the identity key>;name=<SHA-256 of the name>` | `signal;to=<account>;key=<SHA-256 of the identity key>;body=<SHA-256 of the body>;file=<SHA-256 of name, type and bytes, or none>` | `signal-approvers;keys=<SHA-256 over each name, NUL, key, LF>` |
| `summary` | `Trust <name> on Signal with safety number <12 groups>` | `[CHECK <ACCOUNT, SAFETY NUMBER, NAME>. ]Send <name> a Signal message of <n> bytes[ with the file <file> (<m> bytes)]` | `Let <n> devices approve Signal messages` |
| `detail` lines | Name; Where the name is from; **DIFFERENT ACCOUNT** (as for a message, with ACCOUNT in the summary); Signal account; Safety number | To; **Number** (how it ends, and that it is from the owner's Signal contacts); **Check who this is** (only when another name reads like theirs); **DIFFERENT ACCOUNT** (only when the owner approved another account before under this name or number ending); **Safety number CHANGED** (only when it did, with the number now); **What you call them** (only when approving changes, or first sets, who a name the owner uses means); Signal account; **Message** (the words, a block); File (name, type, size); **What the file says** (a block) or **The picture** (its bytes); **Disappears** (what the message states about the chat's timer) | One per device: its name, and `key` with its key's hash in groups of four |

A detail line is a label with exactly one of `text` (one line, at most 512
bytes), `block` (words over lines, at most 64 KiB) and `image` (base64, at
most 256 KiB); at most sixteen lines.

`internal/service/testdata/outbound-vectors.json` is signal-helper's
`src/approved-vectors.json`, made by a third implementation (Python): each
side's tests compose these bytes from the same inputs, and both hosts' unit
tests draw every detail in it.

**Any edit invalidates the approval** by construction: the body is in the
detail and its digest in the subject, so other words are another challenge,
and the service counts them as another revision (`rev`). An answer names
the revision the owner was looking at.

### What can be shown, so what can be sent

- **Words** (a body, a text file): UTF-8 with no character that does not
  show or that reorders what is read. Refused by code point: control
  characters other than tab and line feed (carriage return among them), soft
  hyphen, zero-width and joining characters, bidirectional marks, embeddings,
  overrides and isolates, U+2060 to U+206F, fillers, variation selectors
  other than the text and emoji ones, tag characters, private-use and
  replacement characters. Refused when proposed, revised and edited, and
  again by the sender. An emoji joined with U+200D is refused with the rest:
  write the plain emoji.
- **A body** is at most 2,000 bytes (what Signal shows inline) and not only
  spaces. Neither a body nor a text file has a gap the owner could take for
  its end: no blank run of more than three line feeds or 80 characters
  (`outboundGaps`, `gaps_ok`). The braille blank, U+2800, is a blank; an emoji
  or text variation selector is neither a word nor the end of a gap.
- **A file** is `.txt`, `.md`, `.png`, `.jpg` or `.jpeg`, at most 256 KiB,
  and its bytes are what its name says: text is checked as text, a picture
  is decoded (the service) and read chunk by chunk (both sides).
- **A picture is its picture and nothing else**, because a drawing shows
  only pixels, and is at most 8,192 across and 24 megapixels on both sides.
  A PNG holds only the header, a palette (for a palette picture only), the
  pixel data and the end, and nothing transparent: no alpha channel (colour
  types 4 and 6) and no `tRNS`, since a transparent pixel is drawn on
  whatever is behind it and the owner's screen and the person's chat could
  show two pictures. Also: no text, time, Exif or colour-profile chunk,
  nothing after the end, not interlaced, every chunk's check good, and
  pixel data that unpacks to exactly the picture's rows with nothing left
  over. A JPEG holds only a JFIF header with no thumbnail, tables, one
  frame, its scans and the end: no Exif (where a camera puts the place and
  time), no other application segment, no comment, nothing after the end.
  One rule, in Go (`outboundPNG`, `outboundJPEG`) and in Rust (`png_ok`,
  `jpeg_ok`), held by 27 shared cases. A photo straight from a phone is
  refused at propose with words that say to export it without metadata.
  **Text is at most 64 KiB**, so all of it is in the detail and the owner
  can read all of it. **PDF is not taken**: no host here can show one whole
  before a fingerprint. Send the text as Markdown, or pictures of the pages.
- **A name** is ASCII letters and digits with single spaces, dash, dot or
  apostrophe between them, at most 48 bytes: one rule, in Go and in Rust,
  held by the vectors. Letters from another script that look like these are
  refused, so a name at a prompt reads as what it is.

The first use, a 16 KB Markdown briefing: it is a `.md` file, its text is a
64 KiB block in the detail, and the device's confirmation screen scrolls
through all of it in a fixed-width face before the fingerprint. The message
card shows the same text in a scrolling box.

### When it disappears

A Signal message that states no timer turns the chat's disappearing-messages
setting off for both people. So the sender reads the chat's timer and its
version from the owner's phone when it looks the person up, the message
states both, and the last signed line says which: "Disappears: After 1
week, this chat's timer", or "Never: this chat has no disappearing-messages
timer". For an account whose timer the phone did not give (one with no
chat, say) the message states none, and the line says "Never. This chat's timer
is not known here, so if it has one this message may turn it off". The owner
reads that on the device's own screen before the fingerprint.

### Note to Self

A message to `self`, `me` or `Note to Self` goes to the owner's own account.
Any number or account id in the request is dropped.

- The sender is asked with `{"self": true}` and answers only for the account
  pinned by `signal-helper install-self` at the Mac, already verified and
  named `Note to Self`. No pin (`no_policy`) or a changed key
  (`own_identity_changed`) makes the topic *Note to Self not ready*, with
  what to run. No person can be proposed or verified under a name that reads
  like it.
- `own_identity_changed`, from any lookup or send, also raises the notice
  *Your Signal key changed* (`ownKeyNotice`), with the install-self command to
  type on the Mac. The sender is asked again every three hours, and the
  notice goes when it answers for the account.
- Text there looks typed by the owner on every device of theirs, so it is
  signed and sent under a first line, `[From an agent, not typed by you:
  <from>]` (`outboundMarked`). The line counts towards the 2,000 bytes.
  `from` is at most 64 plain ASCII characters without square brackets, and
  any other name is made into that (`OutboundFrom`), never refused. It is
  still the request's word: the line vouches that an agent wrote it, not
  which. The card shows the line, and an edit is of the words under it.
- The sender composes the same line from `from` and the plain words, which
  the request carries for this account only (`own_message` in the vectors).
- The chat's timer is always "not known here".
- `sent` is its end. No delivery receipt is expected; **that is assumed and
  not verified**, and the service logs it with each send.

### Who needs verifying first

The owner, 2026-12-25: "Why do we need to approve every individual person? A
regular Signal client doesn't need to do that. It just shows them all, and I
pick the one I want to send through. If we're approving every message sent, I
don't think we really need to approve every individual before we're allowed
to send to them."

**One of the owner's own Signal contacts needs nothing first**: the
fingerprint for the message is the whole approval. The sender decides it, on
its own record from the owner's phone (`open_contact` in its `approved.rs`);
the service holds the same rule against its answer (`outboundOpen`). The
person's `status` is then `known`, and there is no card for them.

A contact is **someone saved in the owner's phone**. The list the phone
sends also holds everyone they only have a chat with, with no field to tell
them apart, but Signal gives a name only for the saved ones, and it is the
saved name: `MultiDeviceContactUpdateJob` on Android and
`ContactOutputStream` on iPhone, read on 2026-12-25. So a person the list
does not name is no contact here, is verified first, and has no name or
number ending on any signed line. A phone that stopped sending names would
leave nobody a contact, and everyone would be verified.

Everyone else is verified first, by the safety number: an account that is not
in the contacts, a contact with no phone number, and a contact whose saved
name holds more than plain ASCII letters, digits, space, dash, dot and
apostrophe. The prompt could not tell the owner who those are.

Verifying used to be where three things were noticed. The message's own card
and signed lines say them now:

- **Who, out of two of the same name**: the last three digits of the number,
  always, and a warning when another contact's name reads like theirs.
- **Another account under a name or number they approved.** A new account has
  no earlier key, so no safety number of theirs has changed. The sender keeps
  the name and number ending of each account the owner approved, and says
  DIFFERENT ACCOUNT, in red on the card and on a signed line, until a message
  to the new one is approved, or it is verified, with that line on the prompt.
- **A safety number that changed**: in red on the card with the number as it
  is now, and on a signed line. The sender measures it from the key the owner
  last sent to or verified, else the first one it knew, so proposing again
  does not clear it; a send approved with the line on it does. A key that
  changes under a waiting card sends nothing, and the card then says it.
- **A face**: the person's Signal picture beside the name, or their initials.
  The sender answers it from the contact the phone sent, or from the person's
  profile; the profile key that opens the second is a credential and stays in
  the sender's encrypted store. The service draws it again as a small JPEG
  (`outboundAvatar`), so no device is given bytes the person chose, and writes
  it in `outbound_contact.avatar`. **It is not signed**: anyone can wear a
  picture, and the name, number and safety number say who it is.

These two, and a name that has meant someone else (below), also open the
summary: "CHECK ACCOUNT, SAFETY NUMBER, NAME." for all three. The summary is
the one line the system's own fingerprint prompt shows, and a long message can
have scrolled the signed lines out of sight. It is that short because every
device refuses a summary over 200 bytes.

A sender from before this answers a lookup without `open` or `moved_from`. The
service then
keeps the old way, verifying and lines both, and asks again about a contact
who waits on that, when it starts and every three hours. So once a newer
sender is installed, a "New person to message" card that is no longer needed
goes by itself and leaves the message's.

### Whose word a name is

The owner approves a name, so where it came from matters.

- The name on a person's card and in the signed lines is the **sender's own
  record** of the account when it has one that can stand at a prompt: their
  name in the owner's Signal contacts, or the name they were already
  verified under. Otherwise it is the name the request gave, and the card
  and the signed line "Where the name is from" both say **"Given by the
  request, not checked"**, with what the contacts do call the account, or
  that it is not in them.
- A number the request gave is shown as "given by the request, not checked"
  unless the sender itself found the account by that number. The sender
  never says a whole number: for an account found another way the card
  shows only "ends in 123".
- A person still to be verified is looked up again when the sender's word on
  them is most of a day old (twenty hours), because the sender trusts nobody
  on a record more than a day old. If a fingerprint is spent on a stale one
  anyway, the card says so and the sender is asked again. The same holds for
  a message: the sender states the chat's timer from its record, so it
  refuses a send on one more than a day old (`stale`), the card says so,
  and the person is looked up again. A lookup reads the owner's phone again
  once the sender's record is half a day old, and every proposal looks the
  person up, so this is rare.
- `trust` is refused (`name_taken`) when another verified account already
  has that name or one that reads like it (case, spaces and punctuation
  aside; 0 for o, 1 and i for l, 5 for s, and rn, vv and cl for m, w and d).
  Two "Imogen"s cannot both be verified. A name that only the request gave is
  also refused when it reads like that of anyone the owner has messaged. One
  that is theirs in the owner's contacts is not: a contact who set Signal up
  again can be verified, and the prompt says DIFFERENT ACCOUNT.
- **Only an account id is matched to a person already known.** A name and a
  number are the request's words, and an earlier proposal could have put
  either beside any account, so a proposal by name or by number is asked of
  the sender every time and goes to the account it answers. That account
  is the same person as any already known on it. By a name alone it binds
  only when the sender's own record names them so (their name in the
  owner's contacts, or the name they were verified under), as whole words.
  Otherwise the person is `unresolved` and nothing can be signed.
  Resolving a person never moves a message already waiting on them to
  another account: when the sender later answers with another account for
  the same person, the person keeps theirs and the card says so.
- **The service withdraws a message whose person is not who it asked for**:
  a number or account that the sender's record says is somebody else's. The
  proposer is told whose; the owner never sees a card for it. A person who
  is not in the owner's contacts keeps the request's name, labelled as not
  checked, as above. A request whose person Signal could not name stays on
  the owner's screen until its proposer withdraws it; the agent tools
  (AGENTS.md, "Jevons tools") do that at once, so `refused` is final there.
  A failed send is `failed`, not final.

### What the owner calls people

The owner, 2026-12-25: "Can we also add nicknames?" and "Some nicknames will
just be first names. Whenever I say [one], I almost always mean [one person].
And if I don't, I'll be specific. Could we have a kind of self-learning
system, so I don't have to pre-program it all?"

A name a proposal gives is looked up in what the owner calls people before
Signal is asked for it (`nicknames.go`; case aside). In order:

1. the person **entered** for it (`jevons outbound nickname`, or the
   `nickname_set` tool, on the owner's word);
2. the person they last **picked** for it: approved on a prompt that said the
   name now means them;
3. the only person it has meant;
4. the person plainly messaged most by it: at least three times, and three
   times as often as the next.

Otherwise nothing is proposed, and the answer lists the people it could be,
most messaged first. The agent asks the owner, then proposes to the full name
with `spoken` as the name they used. A name nothing is known of goes to
Signal as it is, and when several contacts have it the request is refused as
before, with those the owner has messaged named first.

**Only a sent message teaches.** The name it was asked for by, the person and
a count are kept when the sender has taken a message on the owner's
fingerprint; one that is declined, withdrawn or fails teaches nothing.

**A name never moves in silence.** An agent supplies `spoken`, and any program
on the Mac can enter a nickname, so neither is proof of the owner's word. What
the owner approved before is, and one rule (`teaches`, nicknames.go) sets
each message against it. When approving would change who the name means, the
card says so and so does a signed line, "What you call them", in the same
words:

- `"Andy" has meant Ann Lee. Approving makes it Imogen Example`, in red, with
  NAME in the summary;
- the same for another Signal account of the same person, unless the sender's
  DIFFERENT ACCOUNT line says it already;
- `"Andy" is a new name to Jevons: no message you approved has used it.
  Approving makes it Imogen Example`, plainly, the first time.

Only what that line said is learned. A message whose prompt did not say it (the
name moved while it was on its way, an older sender) moves nothing. Approving
the line also takes the name from someone who was only entered. When a name
changes nothing the card says "Asked for as" and the name.

**Nothing a program does makes an approved name new again.** Removing a name
ends who it proposes and drops anyone who was only entered. Whom the owner
approved by it stays on the Mac, so the next prompt still says whom it has
meant, whether the name is then entered for someone else or a message is
asked for by it. A message that went to someone because they were entered goes
on saying what it changes when the name is removed or put back behind it.

**Entering, moving or removing a nickname raises a notice** on every device:
what it means now, what it meant, and who asked, by their own word. A change
the owner cannot be told of is not made. One stands for each name, about the
latest change, and it says everyone the name has meant since the owner last
dismissed one, so a second change never takes down the warning of the first.
It stays until they tap Dismiss on its card. Each change is a new occurrence:
a dismissed or snoozed notice hides no later one.

A name decides only who is looked up. The card and the signed lines still
have the sender's own record of the person, so a wrong or planted nickname
shows the owner another person's name, picture and number, and sends nothing.
Once a person was messaged by a name it holds their Signal account, so a
changed contact name does not lose them. If that account is no contact any
more, they are looked for by name, and the prompt says the account is another.

They are kept in `remembered` (owner.db, source `nickname`, no device), and
every paired device gets them there: the name and who it means or may mean,
never an account, and not a person only ever asked for by their full name. A
live location share asked for by voice uses them too, after a name chosen on
that device: it takes the name when the owner has approved a message to that
person by it (`approved`), and the card says both names; one that was only
entered is offered for the owner to tap. Their words also go to the recogniser's vocabulary. The owner's
names are in no source file: they are entered on the Mac.

### Who asks, and how often

- The proposer's words ("from") are drawn in a box of their own, labelled
  as the request's word, not checked; `jevons mcp` fills them from its own
  launch (agent, repo, thread), never from a tool's arguments. A revision
  carries its reviser's, in place of the first proposer's, and drops the
  first proposer's note unless it gives its own.
- The same proposal again (person, words, file, note and proposer), while
  its first revision still waits untouched, answers the one that waits.
- At most six proposals an hour and twenty-four a day are taken, below the
  sender's forty lookups a day.

## Facts (sqlpipe)

Shared state, each table with one writer. A draft is a row keyed by its
id; an approval is a signed fact; the service reacts. No queue.

**The service writes these rows only to a device with an enrolled step-up
key.** Who a message is for, what it says, numbers and safety numbers are
on no device that could not act on them. Any other paired device has the
topics, which name nobody, with "It is shown only on a device that approves
with your fingerprint." A device in read-only mode draws no card either.
Answers from a device that is not enrolled are ignored, declines and edits
included.

| Table | Database, writer | Meaning |
|---|---|---|
| `outbound_message` | chat, service | A message that waits: `to_name`, `body`, the file (`file_name`, `file_type`, `file_size`, and `file_text` when it is text), `called` (the name they were asked for by, when it is another), `teaches` and `moves` (what approving it changes about who that name means, as signed, and whether it meant someone else), `note` and `proposer` (for the owner, not sent), `rev`, the words this device signs to send it (`subject`, `prompt`, `detail`, `detail_digest`; empty until the person is known or verified), `status` (`draft`, `sending`, `sent`, `failed`, `unsure`, `changes`), `problem`, `changes`, `can_approve` |
| `outbound_contact` | chat, service | The person a waiting message is for: `name` (what the owner approves), `given` (the request's name when it is another), `in_contacts`, `known_as` and `number` (the sender's word: the number the request gave when the sender found them by it, else `ends in` and three digits), `number_given` (the request's, unchecked), `safety_number`, `status` (`resolving`, `unresolved`, `known`, `unverified`, `verified`, `changed`), `key_changed`, `alike` and `moved_from` (what the message's card warns of), `avatar` (their picture, a small JPEG in base64), and the words this device signs to verify them. No account id: it is in the signed lines, where the host draws it |
| `outbound_approvers` | chat, service | One row when the sender's list and Jevons's differ or the sender's changed: `installed`, `wanted`, `extra`, `missing`, `notice`, `pending` (a list that adds a device was signed and waits for the Mac), and the words this device signs to make the sender's list the wanted one |
| `outbound_result` | chat, service | Why this device's answer on `id` was not taken, so a refused signature is never silent |
| `outbound_delivery` | chat, service | How a send the owner approved is getting on, keyed by the draft's id: `state` (`sending`, `sent`, `late`, `delivered`, `failed`, `unsure`), `problem` for the last two, `watched` (the Mac is still asking whether it arrived) and `at`. It names nobody and holds no words, and it outlasts the card: it stays for the day the service keeps the draft |
| `outbound_answer` | device, pad | The owner's decision on `id` at revision `rev`: `send`, `verify` or `approvers` with the pad's `challenge` and the host's `signature`; `dont`, `reject`, `seen`, `dismiss` (put a sent message's card away); `edit` or `changes` with `text` |

Each is also a topic: `context:outbound/<id>` ("Message to send"),
`context:outbound/contact-<id>` ("New person to message", or "Safety number
changed") and `context:outbound/approvers` ("Signal approvers"). A topic
says only that something waits. The service keeps drafts, people, each
owner decision and how each send ended as rows of `trust.db` in its private
home. A decision's nonce is spent by the same transaction that records the
send, before the sender is run, so a restart asks how that send ended and
never makes it again. That commit is flushed to the disk itself (`fullfsync`),
so it outlasts a power cut. When `trust.db` cannot be read or written, no
answer says that there is nothing: the pads keep the cards they have, a
command on the Mac fails with that reason, and the owner has a notice
("Check approvals storage", `notice:jevons/trust`) until it works. The sender keeps who is verified in its
own `contacts.json`, and that copy is the one that decides.

Credentials are never in Luau, and never in the service: the Signal
session is the sender's. Luau draws the cards, starts the host's
confirmation and fingerprint, and writes what came back. The confirmation
screen is the host's primitive: Luau defines the rest.

## Flow

```
agent ──propose──▶ service ──lookup──▶ signal-helper ──▶ Signal
                   rows + topics ──▶ devices that approve
                   (only for a person who is not the owner's contact:)
                                     owner compares the safety number, taps Verify
                                     host: its own screen of the lines, then fingerprint
service ◀── outbound_answer (challenge, signature)
        ──trust──▶ signal-helper: checks signature, name and live key, remembers
                                     owner reads the message, taps Send
                                     host: its own screen of every word, then fingerprint
service ◀── outbound_answer
        ──message──▶ signal-helper: checks signature, words, live key; sends
rows: sent, or failed with why
        ──outcome──▶ signal-helper, when an answer was lost: how it ended
```

1. `jevons outbound propose --to NAME [--number N | --address ID] [--file
   PATH] [--note WORDS] < message` over the service's local socket. The
   service reads the file then and holds those bytes. It asks the sender who
   the person is (every time, so a changed key is seen before the owner is
   asked to send).
2. **A person who is not the owner's contact** has a card first: the name and where it is from, the
   number and where it is from, and the Signal safety number, with *It
   matches: verify with fingerprint* and *Not them: don't message*. The
   owner compares the number with the one Signal shows for them on the
   phone, or reads it out with them. A person Signal cannot name (no match,
   or several) says so, and nothing can be sent: that card is the topic
   "Person not found" (badge *Not found*), its one button is *Don't message
   them*, and the message waiting on it is badged *Who?*. The owner's own
   account is never found by a name or a number, only as Note to Self
   (below), and has no such card.
3. **The message card** shows the addressee with their picture and how their
   number ends, anything about them to stop at (above), the note (marked not sent),
   the words whole and as they are, and the file by name and size with all
   of its text, or a line saying a picture is drawn on the next screen.
   *Send with fingerprint* and *Don't send* are side by side; under them
   *Edit the words* and *Ask for changes*.
4. **Send** opens the host's own screen: heading, summary, To, account, the
   message, the file's text or the picture. The fingerprint prompt comes up
   over it by itself: the tap on the card and the fingerprint are the whole of
   it. A message taller than the space above the prompt is scrolled to its end
   first, and the prompt follows. Verifying a person is the same, with the
   safety number on that screen above the prompt (step-up.md, "One step").
   Cancel,
   back, leaving the app, a rotation or ninety seconds end it with nothing
   signed.
5. An **edit** saves the owner's words as revision n+1. **Ask for changes**
   sends the proposer the owner's words (`jevons outbound status ID` shows
   `changes`) and nothing can be sent until `jevons outbound revise ID`
   brings a new draft.
6. The service checks the signature with the device's enrolled key
   (`stepUpBook.verifyPad`), saves the draft as `sending` **before** the
   call, and hands the approval, words and file to the sender. `"sent"`:
   the card says so and is watched until the message arrives ("Whether it
   arrived"). A
   refusal: `failed`, with why in the owner's words (never the sender's
   output). **No answer**: `unsure`, and once the approval has lapsed the
   service asks the sender's `outcome` by its nonce, up to three times. From
   then the sender can no longer begin that send, so `sent` corrects the
   card to sent, `not_found` and a refusal say nothing was sent, and only a
   send the sender itself began and cannot account for stays "Check Signal
   before sending it again". A restart mid-send is settled the same way,
   and so is a send whose answer could not be written down.
   **While the sender cannot be asked, nothing is known**: the message stays
   as being checked, says that it may have gone, and is not sent again; it is
   asked again every five minutes, and when the owner taps Send. **An edit,
   a request for changes or a revision does not end that.** The new words
   carry "the words before this change may or may not have gone" on the card
   and to the proposer, then "were sent after all" or "the Signal sender
   cannot say", until one is sent (`checking` and `earlier` in
   `outbound_delivery_fact`; the words are made when shown, never kept).
   **Nothing is ever sent again without a new fingerprint.**
7. **A changed key** of a contact is on the message's card and prompt
   ("Who needs verifying first"). Of a person the owner verified who is not a
   contact: the sender refuses, the person becomes `changed`,
   their card comes back as "Safety number changed" with the new number,
   and no draft to them can be signed for until the owner verifies again.

## Whether it arrived

The owner, 2026-12-24: "can we monitor the progress of the message in
Signal? And as soon as it's sent and delivered, close the card immediately."

A send is `sending`, then `sent` (Signal's server took it), then `delivered`
(the person's device said it has it), or `failed` with why. That is state,
on the draft in the service's book and as the `outbound_delivery` row on
each device that approves, keyed by the draft's id. Nothing is queued or
acknowledged between pad and Mac: the pad reads the row.

- **Where delivery is learned.** The person's device answers a message with
  a delivery receipt, which reaches signal-helper like any other incoming
  message for that linked device. The sender records it in its own ledger
  as one more row under the send's nonce, matched by the account (held as
  its stand-in, as everywhere in that ledger) and the message's timestamp,
  which is the time on the send's `attempt` row. It records receipts
  wherever it reads its queue: the hourly `drain`, the contact list a
  `lookup` reads, and `outcome` asked with `wait_ms`. Nothing is stored but
  that row, and nothing is sent, answered or marked read: the owner's phone
  has its own queue and sees none of this. A read receipt is recorded too,
  and also means it arrived.
- **How the service asks.** One question serves every message in flight:
  `outcome` with all of their nonces (up to 64, the newest first) and a
  wait. One listen at the sender records the receipt of every message, and
  it answers each nonce by name. There is never more than one such question
  out, however many messages were sent. It is paced by the newest message:
  for its first two minutes the service asks again as soon as the sender
  answers, listening 15 s each time, so a receipt is seen within about a
  second of arriving. To ten minutes it listens 5 s with 15 s between. After
  that it asks every five minutes without listening. **After a day it stops
  asking** about that message.
- **How long the sender's lock is held, and who waits.** The sender holds
  its lock for the whole of a run, and every other run waits behind it. A
  delivery question holds it for at most 30 s to connect, 30 s of reading
  Signal's queue (the wait asked for is 20 s at most, and Signal is given 30
  s to hand over what it already held) and the one envelope in hand: about
  a minute at the very worst, with a dead network and a full queue. That is
  the bound for a question nobody is waiting behind. **Sends have priority
  over it.** A run that wants the lock says so before it waits, and the
  listening sender looks for that between envelopes and five times a second
  while idle or connecting, then ends at once. So a location send, a
  near-home note, a lookup or an approved message waits behind a delivery
  listen for well under a second plus one envelope's handling, never for
  the listen. What the listener had not read stays with Signal and is read
  next time. The listen was not shortened: priority was chosen so that a
  receipt is still seen within a second in the first minutes. The time
  limit is looked at before every envelope, so a backlog or a flood of
  envelopes cannot stretch a read, and a receipt costs the sender one
  in-memory match whoever sent it (signal-helper README, "How long the lock
  is held").
- **The card.** While it is on its way the card says "Sent. Waiting for it
  to reach their phone…". **The moment it is delivered the card and its
  topic go.** After ten minutes without a receipt the card's heading is
  "Sent, not delivered yet", it says their phone may be off or out of
  reach, and it has one button, *Dismiss* (a plain answer, no fingerprint:
  it sends nothing). It still goes by itself if the message arrives within
  the day. After a day without a receipt the heading is "Sent, not
  delivered", the card says Jevons has stopped checking, and it stays, with
  *Dismiss*, until the owner puts it away: it is never dropped while it is
  up. A failed or unsure send keeps its card and its reason, as before.
- **A device that cannot approve** holds no card, so it has nothing to
  watch or to dismiss. Its topic says "Sent" for ten minutes after the
  send, as it always did, and never "Not delivered".
- **An unreadable envelope met while listening** (a changed safety number,
  a failed decryption) is not lost to the hourly `drain`'s report: the
  sender leaves a mark and the next `drain` fails once, as if it had met the
  envelope itself.
- **A damaged sender ledger** stops receipts from being recorded. Every
  read of the queue opens the ledger before it decrypts anything, so one
  that cannot be read fails there and takes nothing off the queue: the
  hourly `drain` fails until the ledger is repaired, and every receipt is
  still with Signal. `outcome`, `lookup` and `message` already fail on such
  a ledger. Location sends are not affected. What this does not cover is a
  write that fails after an envelope was decrypted (the disk full, say): it
  cannot be decrypted again, so a receipt caught that way is lost, and the
  mark above is left for the next `drain` to report.
- **A sender that cannot say.** One from before this answers `malformed` to
  the question. The message is then not watched: its card says it was sent and
  goes after ten minutes, as every card did before. So the service can land
  before the sender is installed. A sender that does take batches but finds
  one not valid answers `bad_nonces`, not `malformed`: that is logged and the
  messages are still watched until they arrive or go late.
- **A sender that answers early.** Asked to listen for up to 15 s, a sender
  that cannot connect answers at once. It is asked again no sooner than two
  seconds later (`outboundDeliveryFloor`), not every second.
- **A sender rolled back** to one from before receipts, reading a ledger
  that holds them, answers a plain `outcome` with `delivered`. The service
  takes that as sent and arrived.
- `jevons outbound status ID` gives `Delivery` for a sent draft: `waiting`,
  `late`, `undelivered` or `delivered`.

## What an agent cannot do

- Send: there is no command, socket request or row that sends. Only the
  sender does, on a signature it checks itself.
- Reuse or redirect an approval: the nonce is used once; the subject names
  the account, the key, the body and the file, and the detail holds them.
- Have the owner approve words other than the ones sent: the host draws
  the signed detail, and the sender composes it from what it sends.
- Hide words in what is sent: they are refused at propose, revise, edit and
  the sender.
- Choose the name the owner reads at the prompt unmarked: the sender uses
  its own record, and a name only the request gave is signed as that.
- Add or keep an approver quietly: after the first install the list changes
  only on an installed key's fingerprint, and every change is a card.
- Read drafts or people from a device that does not approve: it has no rows.
- Use `lookup` as an oracle without trace: forty a day, each on the ledger.
- Flood the owner: identical proposals are one, and six an hour is the most.

## Residue: what this does not stop

For the confirming review.

- **The host app is trusted to draw what it signs.** That is step-up's own
  root (step-up.md). The bundle is no longer in it.
- **Who is a contact rests on Signal's own app.** That only saved people have
  a name in the phone's list is read from its source, not promised, and has
  not been watched on a real phone. One gap is known: on Android a saved
  contact whose saved name is blank comes under another name they have.
- **A blocked contact is still a contact here.** The list does not say who is
  blocked. Reading it takes another question to the phone (`Request` of type
  `BLOCKED`) on each lookup.
- **Two people of one surname are not warned about**, only names where one
  could stand for the other ("Andrew C" beside "Andrew Cole").
- **Who entered a nickname is the program's own word**, on its notice.
- **A program that writes Jevons's own files can plant a history for a name**,
  since the service runs as the owner. The prompt then says nothing of the
  name, and still has the sender's own word on who it goes to: their name,
  number ending, and whether the account or safety number is another.
- **A safety number is compared only for someone who is not a contact.** For
  a contact a change is told, not blocked, as Signal does it; one from before
  the sender first knew them cannot be told.
- **Markdown is shown as its source**, in a fixed-width face, not rendered.
  That is what is sent, and what the person's Signal shows.
- **Look-alikes inside ordinary letters** (a Cyrillic "а" in a body) are
  not refused in a message's words: they show, and a message may be in any
  script. They are refused in a name.
- **A name the sender has no record for is the request's.** It is labelled
  so on the card and in the signed lines, and the safety number is what
  identifies the person. A request can still pick a reassuring name for an
  account that is not in the owner's contacts; the red line says nothing on
  the Mac vouches for it.
- **`lookup` still answers any same-uid process** one person's account id,
  name, key and the last three digits of their number, by name or number,
  forty times a day, never a list, and so whether a given number is one of
  the owner's contacts. Any such process can also use up the day's lookups. A lookup for
  a new person holds the sender's lock while the phone is asked (up to about
  85 seconds: 45 for the contacts, 30 for the key, 10 for the picture); a person already seen in
  the last day is answered from its own record without the phone.
- **Root on the Mac** can replace `approvers.json`. The next `approvers`
  check shows it as a change, on a card that stays until seen; it is not
  prevented.
- **The first install trusts the owner's eyes**: sixteen groups of four,
  compared with the device's own screen.
- **A process of the owner's uid can raise cards** with words of its
  choosing, as with any step-up. The owner's reading is the check, and what
  they read on the host's screen is what is signed.
- **A picture's pixels can carry data nobody sees**, and a JPEG's
  compressed scan is not decoded by the sender, so bytes a decoder would
  skip inside it are not found. Metadata, extra chunks and segments,
  appended bytes and slack after a PNG's pixel data are refused.
- **The timer stated is the one the last lookup read.** One changed on the
  phone since is stated as it was; the prompt shows the one stated. For an
  account outside the owner's contacts no timer is known, and the prompt
  says the message may turn one off.
- **Adding a device still trusts the owner's eyes at the Mac**, as the
  first install does, and `sudo` there is one Touch ID tap that does not
  name the command.
- Everything else in step-up.md's own residue: attestation's limits, a lost
  unlocked device still needs the biometric.

## Tests

- `internal/service/outbound_test.go`: over real pad sessions and real
  P-256 keys, with a stand-in for the sender that keeps what it is handed. A
  message is sent only on the enrolled fingerprint over the row's words,
  and the detail it signs holds the body and the file whole (unsigned,
  another key, another body, **other words under the same subject and
  summary**, no detail, lapsed, long-lived, another action and no challenge
  are refused, and the sender is never asked); hidden characters, PDFs,
  mislabelled and oversized files are refused at propose, revise and edit;
  a 16 KiB Markdown briefing and a picture are whole in the detail; a name
  and a number only the request gave are labelled; `name_taken`; a proposal
  that fits two people; rows go only to a device that approves, whose
  removal takes them away; an unsure send is settled by `outcome`; the
  approvers card through a first install, a notice, a device added only
  through the Mac (the signed list waits, lapses, and is never handed to
  the passwordless verb), a device taken off on a fingerprint, drift and a
  key installed at the Mac; the number's ending; a stale record asked about
  again; the words, the timer line, the hidden rule, the name rule and the
  27 picture cases are the sender's vectors.
- `TestASentMessageIsWatchedUntilItArrivesOrTheOwnerPutsItAway`: the card
  and the `outbound_delivery` row through sent, late, delivered, dismissed,
  a restart, a sender that does not answer and one too old to say; the
  sender is asked by the approval's nonce at the stated pace, and a card
  that is up is never dropped.
- `internal/cmd/jevons/outbound_test.go`: `install-approvers` waits for the
  fingerprint, hands exactly the signed list to the sender's verb, and has
  the service read the list back whatever happened.
- `internal/service/stepup_test.go`, `terminal_stepup_test.go`: Run on Mac
  is approved only over the command the device drew.
- `internal/webpad/luau/outbound_test.mjs`, `terminal_test.mjs`: the cards
  in the Luau VM with a scripted host that signs only detail matching the
  digest. What is sent is drawn as it is; provenance labels; the approvers
  card; nothing drawn in read-only mode or without rows; Run on Mac hands
  the host the command whole.
- Android `StepUpTest`, iOS `tests/StepUp`: each host reads a detail's
  texts, blocks and pictures, refuses every detail it cannot show whole,
  holds the same hidden-character list, and draws every detail in the
  sender's vectors to the byte.
- signal-helper `src/approved_tests.rs`: real keys, a stand-in for Signal.
  The signed detail holds every byte sent; name provenance; look-alike
  names; lookup metering; outcome by nonce; first install against the
  terminal; `set-approvers` only removes; a key comes in only with an
  installed key's signature and the typed word; pictures; the timer; no
  whole number and no account id at rest. A receipt marks the send it
  answers and no other, once, with no account id or words; `outcome` says
  `delivered` only to a caller that asks with a wait; and an incoming
  delivery receipt, decrypted from a real session, is recorded before it
  is acknowledged (`signal.rs`).

**Not seen on a device.** The Android confirmation screen and the iOS sheet
compile and their parsing is unit-tested, but neither has been looked at on
the Fold or the iPad, with a real 16 KB briefing or a real picture, and the
sender's verbs have not been run against the linked account, and
`jevons outbound install-approvers` has not been run against a real sudo. Nothing may be
installed before the confirming review, so that is the first step after it.

## Going live

After the confirming review of both branches:

For the change that lets contacts go unverified, the order is: the service
first (it works with the old sender as before), then the sender, then restart
the service, which asks again about whoever waits.

1. signal-helper: build, sign and install the new binary, wrapper and
   sudoers file (`packaging/install.sh`).
2. Land the Jevons branch on `jevons/live`, install the service, publish the
   bundle, and install the host apps. A host from before this cannot draw a
   message's detail and refuses to sign it; the card says so.
3. On the Fold, open the "Signal approvers" card and tap *Show this device's
   key*. At a terminal on the Mac: `~/.local/bin/jevons-standalone outbound
   approvers | sudo -u signalhelper /usr/local/libexec/signal-helper
   install-approvers`, and confirm only if the sixteen groups match the
   Fold's screen. Answer *I have seen this* on the card that follows.
4. Look at the confirmation screen on each device with a long Markdown file
   and a picture before trusting it with a real message.
5. Propose a message to a lab account first and take it through verify,
   edit, send, and a deliberate key change.
