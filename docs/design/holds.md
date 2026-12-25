# Holds: waiting is state

A card that should stay asleep until something is true does not wait in
code. It **asks** with a row, one engine **answers** with rows, and every
reader (the pads, the alerts, `jevons why`) reads the answer. 🎯T1563.

## The rows

All of it is in the service's store, `presence.db` (`factStore`,
internal/service/presence.go, holds.go):

| Table | Who writes it | What a row is |
|---|---|---|
| `card` | the topic feed | A card on the board as conditions need it: name, resolved, open, when the owner last put it away or woke it. |
| `wake_when` | the topic feed | A card's **request**: `kind` + `arg` ("keep me asleep while this holds"), who asked, a deadline, and why it ended if the owner woke the card. |
| `wake_kind` | the engine | Each kind of condition this build knows: who owns its facts, its question, and its problem if it cannot be asked. |
| `hold` | the engine | One condition keeping one card asleep now: `reason` ("until you're at the Mac"), `back` (what to say once it has happened), `since`, `until` (a deadline, or 0), `waits_for` (the other card, if it waits for one). |
| `hold_lifted` | the engine | A hold that ended because what it waited for happened: why the card is back. |

`hold` and `hold_lifted` (internal/service/hold.sql) are copied as they
stand into every pad's chat database, with the topics, in one transaction.

## A kind is one question

A kind (`wakeKind`, holds.go) is a name, the owner of its facts, and one
standing SQL question registered with sqlpipe's `QueryWatch`. The engine
puts the kind's live requests in front of it as a CTE, `request(topic, arg,
until)`, and the question answers one row for each request whose condition
holds:

    topic, arg, reason, back, until, waits_for, void

`void = 1` means the request stands but holds nothing, in the kind's own
words (two cards waiting for each other; the open card while the owner is
only idle). The engine (`factStore.answered`) turns each answer into rows:

- a row → a `hold`;
- a hold whose request still stands and has no row → the condition was met:
  the hold goes and a `hold_lifted` row says why the card is back;
- a hold whose request is gone, ended or void → the hold goes, and says
  nothing: the card was woken or let go, not answered.

Nothing calls the engine. A fact changes (the owner sits down, a card is
done), sqlpipe says the question's answer changed, and the rows follow.
The two kinds today:

| Kind | Argument | Facts | Holds while |
|---|---|---|---|
| `needs_presence` | a context (`mac`, `car`) | `presence`, `card.open` | the context is `away` (docs/design/presence.md) |
| `snooze_until_resolved` | another card's id | `card`, the other requests | the other card is on the board and not done or dismissed; a circle holds none of its cards |

A new kind is one more entry in `wakeKinds`: a name, a question over rows
some part of the service already keeps, and its facts for `why`. The
agents' scripts name kinds and arguments and never write SQL. Timed
snoozes are not a kind yet: they are still `topic.snoozed_until`
(🎯T1565 makes the time a fact).

## Who asks

The topic feed writes the board at every change of its own
(`topicFeed.publish`): the cards, then each card's requests
(`wakeRequests`): the Overseer's from the topic file (`depends_on`,
`needs_presence`, with `snooze_until` as their deadline) and the owner's
from a pad ("Until another topic is resolved…"). Between the two it is
told what was lifted, and forgets a request of the owner's that has been
met, for good. The Overseer's `record.cjs` takes a met dependency off a
card in the same write that finishes the other one; that request was met,
not withdrawn, so its `hold_lifted` row is kept and the card still says
why it is back.

Before the topic file has been read once after a start, the feed knows no
cards and writes nothing: the store's rows stand, so a held card stays
held across a restart.

## What a pad does

To tell whether a card is asleep a pad reads no kind (held.luau, topics.luau
`feed_rows`); how a card back from `needs_presence` comes to the owner is
presence.md. A card is asleep
until a time of its own, or **while it has a hold whose `until` is 0 or
still ahead**. The snoozed list says each hold's `reason`; a card with a
`hold_lifted` row says "Here because <back>". That line stays for a day,
or until the owner next puts the card away or wakes it.

## When a kind fails

A question that does not prepare (a table that is not there, a mistake in
the SQL), or stops running, holds nothing: its problem is in
`wake_kind.problem` and the log, its cards stay visible and say so
(`topic.wake_problem`: "This card was to wait for something, and Jevons
cannot tell when: … It stays here."), and the other kinds go on. It is
tried again at every change, and holds again once it can be asked. A
request of a kind this build does not know is treated the same way.

In Go, a subscribed question whose table is dropped makes `Notify` fail
for the whole watch, not for that question alone; the engine then finds
the questions that no longer prepare, takes them off the watch and goes on
(`dropBrokenKinds`).

## Asking why

    jevons why <topic id, badge or title>      # also the `why` MCP tool

prints whether the card is asleep; its requests; its holds and what
lifted them; and for each kind the question as registered, its answer for
this card, and the fact rows it read. A condition about where the owner is
(any context but `mac`) is withheld there and in the log.
