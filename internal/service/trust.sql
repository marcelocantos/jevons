-- Trust store (trust.db, mode 0600, service-only): the one durable sqlpipe
-- authority for step-up approvals, device key enrolments, pairing chat grants,
-- Google's hardware attestation revocation list, and outbound Signal drafts,
-- verified contact revisions, immutable attachments, signed decisions and
-- delivery outcomes (T1598).
--
-- Private to the Mac service: never replicated raw to pads, and holds no
-- private signing keys, raw redemption proofs or Signal credentials. Pads
-- receive only the projected view rows they are permitted to see.

-- The service's other stores that were once made (owner.db): one of these that
-- is missing was lost, and an empty one is not put in its place unsaid.
CREATE TABLE service_store (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE
);

-- Step-up singleton metadata and policy state.
CREATE TABLE step_up_meta (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  pairing_gate INTEGER NOT NULL DEFAULT 0,
  approving INTEGER NOT NULL DEFAULT 0,
  nobody_since INTEGER NOT NULL DEFAULT 0
);

-- Enrolled and offered device public keys, per-device enrolment challenges,
-- post-forget markers and durable refusal reasons shown on pads and CLI.
CREATE TABLE step_up_key (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  public_key TEXT NOT NULL DEFAULT '',
  enrolled_at INTEGER NOT NULL DEFAULT 0,
  proof TEXT NOT NULL DEFAULT '',
  serials TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  offered_public_key TEXT NOT NULL DEFAULT '',
  offered_at INTEGER NOT NULL DEFAULT 0,
  offered_proof TEXT NOT NULL DEFAULT '',
  offered_challenge TEXT NOT NULL DEFAULT '',
  offered_serials TEXT NOT NULL DEFAULT '',
  offered_attest TEXT NOT NULL DEFAULT '',
  offered_platform TEXT NOT NULL DEFAULT '',
  enrol_ask TEXT NOT NULL DEFAULT '',
  forgotten_at INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT ''
);

-- Step-up challenges, verified signatures, redemption state and durable
-- nonsecret claimant bindings. Raw redemption proofs are never stored here;
-- only their SHA-256 digest (claim_hash) is kept.
CREATE TABLE step_up_challenge (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  action TEXT NOT NULL,
  subject TEXT NOT NULL,
  summary TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '[]',
  detail_digest TEXT NOT NULL,
  challenge_text TEXT NOT NULL,
  expires INTEGER NOT NULL,
  status TEXT NOT NULL,
  decided_by TEXT NOT NULL DEFAULT '',
  decided_at INTEGER NOT NULL,
  signature TEXT NOT NULL DEFAULT '',
  redeemed INTEGER NOT NULL DEFAULT 0,
  redeemed_at INTEGER NOT NULL DEFAULT 0,
  claim_hash TEXT NOT NULL DEFAULT '',
  claimant TEXT NOT NULL DEFAULT '',
  enrols TEXT NOT NULL DEFAULT '',
  pairs TEXT NOT NULL DEFAULT '',
  forgets TEXT NOT NULL DEFAULT ''
);

-- Durable refusal cooldowns (kind = 'refused') and pairing ask throttles
-- (kind = 'pair_asked') keyed by the digest of action and subject.
CREATE TABLE step_up_refusal (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  kind TEXT NOT NULL,
  pair_digest TEXT NOT NULL,
  at INTEGER NOT NULL
);

-- Warnings about changes to who approves or has chat, kept until dismissed by
-- a fingerprint and retained for audit after dismissal.
CREATE TABLE step_up_warning_fact (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  key_name TEXT NOT NULL DEFAULT '',
  pairing_digest TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  after_forget INTEGER NOT NULL DEFAULT 0,
  why TEXT NOT NULL DEFAULT '',
  proof TEXT NOT NULL DEFAULT '',
  stale_list INTEGER NOT NULL DEFAULT 0,
  approved_by TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  seen_at INTEGER NOT NULL DEFAULT 0,
  seen_by TEXT NOT NULL DEFAULT ''
);

-- Authoritative chat grants per paired device.
CREATE TABLE step_up_pairing (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  pair_digest TEXT NOT NULL,
  name TEXT NOT NULL,
  node TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  how TEXT NOT NULL DEFAULT '',
  approved_by TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  challenge_id TEXT NOT NULL DEFAULT '',
  asked_at INTEGER NOT NULL DEFAULT 0,
  knocked_at INTEGER NOT NULL DEFAULT 0,
  problem TEXT NOT NULL DEFAULT '',
  signed_text TEXT NOT NULL DEFAULT '',
  signature TEXT NOT NULL DEFAULT ''
);

-- Durable per-device refusal/rejection reasons for step-up challenges and
-- warning dismissals, so a restart never loses why an answer was not taken.
CREATE TABLE step_up_device_result (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL,
  item TEXT NOT NULL,
  problem TEXT NOT NULL
);

-- Google's hardware attestation revocation list metadata and revoked serials.
CREATE TABLE step_up_attestation_meta (
  pk INTEGER PRIMARY KEY,
  have INTEGER NOT NULL DEFAULT 0,
  fetched_at INTEGER NOT NULL DEFAULT 0,
  failed TEXT NOT NULL DEFAULT '',
  initialized INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE step_up_attestation_revoked (
  pk INTEGER PRIMARY KEY,
  serial TEXT NOT NULL UNIQUE,
  status TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT ''
);

-- What the outbound book holds of no one message or person: which devices the
-- Signal sender said approve there, and whether the owner's own key changed.
CREATE TABLE outbound_meta (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  own_key_changed INTEGER NOT NULL DEFAULT 0,
  own_key_asked INTEGER NOT NULL DEFAULT 0,
  approvers_known INTEGER NOT NULL DEFAULT 0,
  approvers_installed TEXT NOT NULL DEFAULT '[]',
  approvers_notice TEXT NOT NULL DEFAULT '',
  approvers_notice_at INTEGER NOT NULL DEFAULT 0,
  approvers_problem TEXT NOT NULL DEFAULT '',
  approvers_answered TEXT NOT NULL DEFAULT '{}'
);

-- Each proposal of the last day, by its message's id, for the rate limit. It
-- outlasts the message.
CREATE TABLE outbound_rate (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  proposed_at INTEGER NOT NULL
);

-- People a message may go to. rev goes up whenever anything an approval of a
-- message to them rests on changes (outboundContactTable).
CREATE TABLE outbound_contact_fact (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL DEFAULT 1,
  channel TEXT NOT NULL,
  name TEXT NOT NULL,
  given TEXT NOT NULL DEFAULT '',
  in_contacts INTEGER NOT NULL DEFAULT 0,
  known_as TEXT NOT NULL DEFAULT '',
  number TEXT NOT NULL DEFAULT '',
  number_end TEXT NOT NULL DEFAULT '',
  number_given TEXT NOT NULL DEFAULT '',
  timer_known INTEGER NOT NULL DEFAULT 0,
  timer INTEGER NOT NULL DEFAULT 0,
  looked_at INTEGER NOT NULL DEFAULT 0,
  address TEXT NOT NULL DEFAULT '',
  identity_pub TEXT NOT NULL DEFAULT '',
  safety_number TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  lines INTEGER NOT NULL DEFAULT 0,
  moved_from TEXT NOT NULL DEFAULT '',
  key_changed INTEGER NOT NULL DEFAULT 0,
  alike INTEGER NOT NULL DEFAULT 0,
  avatar BLOB NOT NULL,
  pinned INTEGER NOT NULL DEFAULT 0,
  own INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL,
  verified_at INTEGER NOT NULL DEFAULT 0,
  verified_by TEXT NOT NULL DEFAULT '',
  answered TEXT NOT NULL DEFAULT '{}'
);

-- Files, each under the digest of its name, type and bytes, so none changes.
CREATE TABLE outbound_attachment (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  media_type TEXT NOT NULL,
  data BLOB NOT NULL
);

-- Proposed messages.
CREATE TABLE outbound_proposal (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL,
  contact_id TEXT NOT NULL,
  body TEXT NOT NULL,
  attachment_digest TEXT NOT NULL DEFAULT '',
  note TEXT NOT NULL DEFAULT '',
  proposer TEXT NOT NULL DEFAULT '',
  asked TEXT NOT NULL DEFAULT '',
  request_digest TEXT NOT NULL DEFAULT '',
  called TEXT NOT NULL DEFAULT '',
  picked INTEGER NOT NULL DEFAULT 0,
  teaches TEXT NOT NULL DEFAULT '',
  taught TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  problem TEXT NOT NULL DEFAULT '',
  changes TEXT NOT NULL DEFAULT '',
  edited INTEGER NOT NULL DEFAULT 0,
  proposed_at INTEGER NOT NULL,
  settled_at INTEGER NOT NULL DEFAULT 0,
  answered TEXT NOT NULL DEFAULT '{}'
);

-- What the owner's fingerprint approved, by the challenge's nonce: this
-- revision of this message to this person as they then were, as signed.
-- Written with the message as sending, before the send, and never changed.
CREATE TABLE outbound_decision (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  message_id TEXT NOT NULL,
  message_rev INTEGER NOT NULL,
  contact_id TEXT NOT NULL,
  contact_rev INTEGER NOT NULL,
  device_id TEXT NOT NULL,
  approved_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  challenge_text TEXT NOT NULL,
  signature TEXT NOT NULL,
  detail_text TEXT NOT NULL
);

-- How the last approved send of each message got on. nonce is what the Signal
-- sender is asked by. checking: whether it left is not known yet, and nothing
-- more of that message is sent until it is. earlier: a send before the words as
-- they stand now went (sent), or may have (maybe).
CREATE TABLE outbound_delivery_fact (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  nonce TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL DEFAULT 0,
  device_id TEXT NOT NULL,
  delivery TEXT NOT NULL DEFAULT '',
  delivered_at INTEGER NOT NULL DEFAULT 0,
  dismissed INTEGER NOT NULL DEFAULT 0,
  checking INTEGER NOT NULL DEFAULT 0,
  earlier TEXT NOT NULL DEFAULT ''
);

-- Why a device's answer about a message or a person was not taken.
CREATE TABLE outbound_device_result (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL,
  item TEXT NOT NULL,
  problem TEXT NOT NULL
);
