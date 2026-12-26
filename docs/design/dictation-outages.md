# Dictation on a changing connection

A listen owns the microphone and its recording. A network connection can be replaced without closing either. During an outage, hands-free counts silence at the microphone. Only a provider-confirmed end can send a message.

## Where recovery happens

| Trigger | Recovery | What the owner sees |
|---|---|---|
| The screen thread is busy, or the provider takes time to open | DirectRecognition schedules against the original audio clock, with bounded catch-up. A full link queue goes back to MendedLink. | The microphone stays open. |
| A delayed relay write leaves a backlog | The Mac follows the audio clock, keeping at least 75 ms between ordinary 100 ms frames. It recovers up to 15 ms per frame without an immediate burst. | The backlog drains in order. |
| The Mac disappears while a direct stream is healthy | A host advertising speech_resume may keep using the last available hosted capability. Only the grant and its report need the Mac. | The current dictation keeps going. |
| A socket closes, a heartbeat goes unanswered or progress stops | SonioxStream asks for the same stream from the last response sequence. It sends only requests beyond the provider's count, in order, including a pending stop. A new token replaces the previous one after every resume. | A short break is silent. A sustained one says whether it is still listening. |
| Resume fails, the opening key expires or the session ends early | MendedLink opens a new link and keeps the settled words. When final tokens are timed, replay starts in the last confirmed pause. A word boundary alone clipped “the” or introduced “think” in live testing. With no pause the new link hears the whole phrase. Without timing information it retains all of that link's audio. DirectVoice reports each grant separately. | The unconfirmed tail may change. A provisional transcript never authorizes a send. |
| There is no route, even before the first word | The host keeps unconfirmed PCM in RAM, backs off its retries after 20 seconds and seals the recording before three minutes of unsettled audio fill the buffer. The recording remains cancellable. | The status says when recording stops. A forced seal leaves the transcript unsent. Continuous hands-free capture during an outage stops after two minutes even if cabin noise masks silence. Car mode shows when recording has stopped. Hands-free parks untouched dictation before the next listen. |
| Bluetooth input ends between reads or while a pause is being reconsidered | Drain complete samples, including a partly filled frame and the tap held across a pause. Reopen the input on the same listen. | There is no new tap for a short input change. Audio the OS never supplied cannot be recovered. |
| The provider takes time to finish after stop | A stop travels with its stream. A recovering link sends the pending stop after replay. The host gives an unconfirmed transcript one re-ask, then ends without sending and says so. A stopped listen with no reachable route also has a finite retry window. | The microphone and finalization states are distinct. Cancelling a long reconnect releases the recording immediately. |

## Ending after a stop

The bound on recovery after a stop is lack of progress, not time since the stop: a replay of a long recording takes as long as it takes. Both hosts (MendedLink, RecoveringStream) give up after 20 seconds in which the provider neither covered more audio nor gave new words.

- A replacement link that reached the end without confirming it is asked again exactly once, whatever the end looked like: an empty final, a typed unconfirmed end, a silent stop, an error with no type, or the provider's "ended the stream". Catching up does not restart the bound or the count.
- A link that keeps dropping in mid-replay after the stop is given up after three drops.
- A temporary key the provider refuses (401) is replaced with one new grant, keeping the recording. A second refusal is permanent. A revoked key is refused by the Mac at the next grant.
- The Mac reports a refusal as permanent ("unavailable") only for 401, 402 and 403. Other refusals leave the host free to relay.

The pad does not restart its own stop deadline each time the link reports mending and recovered. An end that was not confirmed is told to the owner and, where the words were fresh dictation with room for a draft, what was heard is parked as a draft. The notice stays up when hands-free opens the next listen. In a hands-free outage before the first word, silence at the microphone stops the listen like any pause: the recording is kept for recovery and hands-free stays on.

## What the hosts retain

Android keeps up to three minutes of unsettled PCM. The socket heartbeat and pacing run on a voice clock independent of the UI. The relay hand-over runs on the network executor. A replacement keeps the original draft visible while its recognition clock catches up. A locked car session stays open during a network outage. When a call takes focus the mic closes immediately, without capturing a tail of the call. The pad holds the words it already has and keeps the turn open. When the microphone returns, the owner can finish the same sentence.

The Android wake recogniser can send a single evolving reading without an end marker. A wake with following words now starts the same two-second follow interval as a complete segment. A correction cancels that decision. The timer uses the latest words and the ordinary wake checks, including the speaker check. This bounds the wait after a matching partial, not the device recogniser’s response time.

On iPad, RecoveringStream sits between the hands-free noise gate and either transport. It can replay from the last confirmed pause, keeping earlier words and releasing the audio they cover. Until it sees a timed boundary followed by a confirmed pause, it must replay from the start. It seals at 179 seconds of unsettled audio, reserving the last second of its three-minute buffer for the microphone tail. iPad socket resume requires follow-up work. Both hosts request provider progress through silence from the Mac. An unchanged partial is not progress.

The [Soniox reconnect protocol](https://docs.soniox.com/stt/rt/stream-reconnect) numbers responses and audio requests independently. A pong retires transport copies only. It says nothing about final words. The outer recording still holds the unsettled speech. Reconnect uses the original authorization on the same TLS origin and path. A new stream requires a new single-use grant. Its opening window is 30 seconds and its session limit is at most 300 seconds.

No audio is written to storage. Explicit cancellation, a process exit, loss of permission, an exhausted allowance or a permanent service refusal can still end a listen. After process loss, a surviving draft stays visible until the owner edits or sends it, or the next listen parks it. A warm key cannot restore a silent microphone, recover speech before wake detection or supply a grant when both routes are unavailable. The tests check transport fidelity against known words. They cannot promise recognition of every accent, proper noun, speaker or road condition.

## Parked check

With hosted recognition selected, open Settings → Voice → Test reconnection. Speak for eight seconds, starting when prompted. The Android host breaks this listen's socket once, 2.5 seconds after opening it. Keep speaking through the break. Compare the returned text with what you said. A successful result requires both an interruption and a recovery. Closing the screen cancels the check. Its events bypass commands, chat, drafts and speaker learning. It still sends speech to the configured recogniser.

To see a dictation that gives up, tap `[[dictation-test]]` on a card (deep-links.md) and then dictate into an empty box: `turn.luau` (`M.rehearse`) takes the final as the host's `unconfirmed` end. The notice, the parked draft and the microphone are the real ones. The 20 seconds the hosts wait before giving up are not simulated.

## Verification

The normal gate runs SonioxStreamTest, MendedLinkTest, the microphone tests, Swift voice-recovery-test, the relay progress check and the pad VM tests without credentials. They check replay boundaries, stale and duplicate callbacks, queue and recording limits, cancellation, privacy, pause timers and exact draft contents.

For the paid path on a Mac with the service's Soniox key in the login keychain, Karen and ffmpeg installed, run the following from the checkout.

```sh
make build
JEVONS_KEYCHAIN_TESTS=1 make -C android voice-outages
```

To select individual cases, append `CASES='.stale .refused'`. Each test uses a new private loopback lab, random pairing, a separate grant and a temporary sound file. No speaker, live Jevons service or device is used. The test exercises the Android capture loop, DirectRecognition, OkHttp, Soniox and HostedSpeech's final-event conversion. It checks the fault fired, the connection and grant counts, confirmation and every word in order, ignoring punctuation and case. Stalled or failed requests must be diagnosed even if another path later transcribes the same words.

The paid checks use up to three simultaneous private labs. A grant failure starts a real SQLPipe relay in two cases. Holding back microphone updates for two seconds tests the resulting batch all the way through the Mac. Breaking its words pipe tests the transition back to a direct grant. Real-time capture sets a floor of 47.9 seconds for the Fold case alone. The unheard case holds the Mac routes down for 21 seconds to cross the former 20-second deadline, then waits for the backed-off dial and the real-time replay. The lost-final case drops a provider finish and requires another socket. The expiry cases each require a real 30-second opening window to pass. The stale case opens with a key that has expired, checks that Soniox still refuses it as unauthorised (401) and that one new grant finishes the recording. Short cases use a 5.9-second clip and run alongside these waits. The session-limit and refused-resume cases substitute the corresponding provider refusal on a real stream. They do not consume five minutes to reach a session limit. The harness prints submitted PCM seconds, including any replay on a new grant. Provider billing can differ from this estimate. The relay case also prints the duration captured before the pipe broke.

The iPad's own lab (`make -C ios lab`, `voice-lab`) keeps each run's pairing, preferences, bundle cache and databases in a folder of its own, named by `LAB_RUN`, under the lab container's temporary directory. It clears nothing that was there before.
