# The "Hey Jevons" sound network

How `android/app/src/main/assets/voice/hey_jevons.bin` was fitted on 2026-12-25 (`PhraseEar.java` runs it).
It says when the phrase *may* have been said, so that Android's recogniser, which decides, need not hear
every voice in the room. Miss next to nothing; being wrong is cheap.

These are the scripts as run, kept so the numbers can be made again. All data goes under `$WAKE_MODEL_DIR`
(about 6 GB), never here:

- `data/`: LibriSpeech dev-clean, dev-other, test-clean, test-other (under `libri/`); AMI ES2004a and IS1009a
  `Array1-01`; DEMAND 16 kHz (`dl/`); MIT impulse response survey (`rir/`); public-domain films as 16 kHz mono wav
  (`tv.wav` is His Girl Friday, 10:00 to 50:00).
- `piper/`: Piper's `en_US-libritts_r-medium` and `en_GB-vctk-medium`.
- `tts/say_test/`: "Hey Jevons" by 24 macOS voices at three speeds. For judging only, never fitted on.

Python 3.11 with numpy, scipy, soundfile, ai-edge-litert, piper-tts, torch (and onnxruntime for `tts.py`). In order:

    tts.py DIR; tts2.py DIR      the phrase and its look-alikes, 1,000 speakers
    feat2.py; iso.py             58 hours of sound that is not the phrase, as embedding rows
    pos3.py                      the phrase in rooms and beside a television
    fit2.py 10 64 head_ship.npz  the network: 10 rows (1.5 s), 64 hidden
    export2.py head_ship.npz -4.0 hey_jevons.bin
    clips.py; eval2.py head_ship.npz; clips2.py; joint.py head_ship.npz

Two traps, both found here. Without short isolated words among the negatives (`iso.py`) the network learns
"one word after quiet" instead of the phrase. And it is silent until it has 1.5 s of sound, so `PhraseWatch`
puts silence before a voice that has less behind it: otherwise half the phrases said then are lost.

`tts2.py` also makes voices whose licence is non-commercial (l2arctic, semaine) or unstated (arctic).
`pos3.py` leaves all of them out, and the shipped network was not fitted on them.
