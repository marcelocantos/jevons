# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Draws a picture for each topic title it is given (topicart.go).

The service runs this with the topic-art environment's Python, at background
priority, and only on this Mac: the titles never leave it. stdin is one JSON
object a line, {"hash", "title"}; for each, in order, it writes
<out>/<hash>.png (512 px), <out>/<hash>.jpg (256 px, what the pads get) and
<out>/<hash>.txt (the picture's description)
and prints one JSON line: {"hash", "ok": true, "seconds", "peak_gb",
"footprint_gb", "scene"} or {"hash", "error"}. Each model loads once for the
whole batch.

Two local models, both on MLX. First Phi-4-mini-instruct (Microsoft, MIT,
8-bit) turns each title into a short description of one picture with no
words in it: given the title itself, the image model letters it into the
picture. Then FLUX.1 [schnell] (Black Forest Labs, Apache 2.0; its text
encoders are Google's T5 and OpenAI's CLIP, 8-bit, through mflux) draws it.

Memory is the cost of this, so each part is held only while it is needed: the
text model writes every description and is freed, FLUX's text encoders read
every one and are freed, and only then does it draw. The two big stacks of
layers, T5's and the transformer's, are never whole in memory: each layer is
read from the SSD as its turn comes and dropped after it (mflux's ssd_stream).
The pictures are the same ones, and the most held is the text model's 4.5 GB.
MLX keeps every buffer it frees unless told not to (its cache limit defaults to
its memory limit): that, and the encoders kept through the drawing, held
28.6 GiB on 2026-12-23. CACHE_BYTES bounds it.

A watchdog thread ends the process, whatever it is doing, when it holds more
than --max-gb, takes longer than --first or --each over a picture, or the Mac
runs short of memory, and says why in a last line, {"stopped": reason}. It is
here and not in the service because a generator
outlives a service restart, and nothing else would end it then: that day one
held 28.6 GiB for ten minutes after the service that started it had gone. The
exit codes are topicart.go's too.
"""

import argparse
import ctypes
import gc
import json
import os
import re
import sys
import threading
import time

# What the text model is asked: one picture for the title, seen, not said.
SCENE = (
    "You design app icons. Given the title of a piece of work, invent one "
    "picture that captures its idea as a clever visual metaphor: one or two "
    "bold, concrete objects or characters, nothing else, on an empty "
    "background. Playful and surprising rather than literal. Describe only "
    "the objects, their colours and how they sit. No scenery, no crowds, no "
    "screens, dashboards, signs, labels, books, graffiti or anything with "
    "writing; never mention words, letters, digits or the title. One "
    "sentence, under 25 words. Reply with the description only."
)

# The words around the description: a bold, simple, iconic picture that
# reads at thumbnail size on a car's screen, with no lettering in it.
STYLE = (
    "{scene} Bold, simple flat vector illustration with chunky shapes and "
    "thick outlines, two or three vivid saturated colours, strong contrast "
    "against a plain dark background, centred and filling the frame, "
    "readable at a small size, like an app icon. Purely pictorial, without "
    "any text."
)

SIZE = 512
SMALL = 256
STEPS = 4

# The most memory MLX may keep for reuse once freed.
CACHE_BYTES = 256 << 20

# Why the watchdog ended it (topicart.go reads these).
EXIT_TOO_LARGE = 70
EXIT_TOO_SLOW = 71
EXIT_MAC_SHORT = 75

WATCH_SECONDS = 0.5

# kern.memorystatus_vm_pressure_level: 1 normal, 2 warning, 4 critical.
PRESSURE_NORMAL = 1

_libc = ctypes.CDLL(None, use_errno=True)


class _RUsageV4(ctypes.Structure):
    """rusage_info_v4 (sys/resource.h): a uuid, then 64-bit counters."""

    _fields_ = [("uuid", ctypes.c_uint8 * 16), ("counters", ctypes.c_uint64 * 35)]


_RUSAGE_INFO_V4 = 4
_PHYS_FOOTPRINT = 7  # ri_phys_footprint, among the counters
_LIFETIME_MAX_PHYS_FOOTPRINT = 28  # ri_lifetime_max_phys_footprint


def footprint() -> tuple:
    """What this process holds now and the most it has held, in bytes, GPU
    buffers included: what Activity Monitor calls its memory."""
    info = _RUsageV4()
    if _libc.proc_pid_rusage(os.getpid(), _RUSAGE_INFO_V4, ctypes.byref(info)) != 0:
        raise OSError(ctypes.get_errno(), "proc_pid_rusage")
    return info.counters[_PHYS_FOOTPRINT], info.counters[_LIFETIME_MAX_PHYS_FOOTPRINT]


def pressure() -> int:
    """How short of memory the Mac is."""
    level = ctypes.c_int(0)
    size = ctypes.c_size_t(ctypes.sizeof(level))
    if _libc.sysctlbyname(b"kern.memorystatus_vm_pressure_level", ctypes.byref(level), ctypes.byref(size), None, 0) != 0:
        raise OSError(ctypes.get_errno(), "memorystatus_vm_pressure_level")
    return level.value


class Watchdog:
    """Ends the process when it is too large, too slow, or the Mac is short."""

    def __init__(self, max_bytes: float, first: float, each: float):
        self.max_bytes, self.each = max_bytes, each
        self.limit = first
        self.deadline = time.monotonic() + first
        threading.Thread(target=self._watch, daemon=True).start()

    def drew(self) -> None:
        """A picture is done: the next has its own time."""
        self.limit = self.each
        self.deadline = time.monotonic() + self.each

    def _watch(self) -> None:
        while True:
            held, _ = footprint()
            if held > self.max_bytes:
                self._end(EXIT_TOO_LARGE, f"held {held / 1e9:.1f} GB, more than its {self.max_bytes / 1e9:.1f} GB")
            if time.monotonic() > self.deadline:
                self._end(EXIT_TOO_SLOW, f"timed out after {self.limit:g}s")
            if pressure() > PRESSURE_NORMAL:
                self._end(EXIT_MAC_SHORT, f"stopped for the Mac, short of memory (it held {held / 1e9:.1f} GB)")
            time.sleep(WATCH_SECONDS)

    def _end(self, code: int, why: str) -> None:
        # The service that reads this may be gone: ending comes first.
        try:
            os.write(1, (json.dumps({"stopped": why}) + "\n").encode())
        finally:
            os._exit(code)


def scenes_for(text_model: str, jobs: list) -> dict:
    """The description of each title's picture, by hash."""
    import mlx.core as mx
    from mlx_lm import generate, load
    from mlx_lm.sample_utils import make_sampler

    model, tokenizer = load(text_model)
    out = {}
    for job in jobs:
        mx.random.seed(int(job["hash"][8:16], 16))
        messages = [
            {"role": "system", "content": SCENE},
            {"role": "user", "content": "Title: " + " ".join(job["title"].split())},
        ]
        prompt = tokenizer.apply_chat_template(messages, add_generation_prompt=True, tokenize=False)
        text = generate(model, tokenizer, prompt=prompt, max_tokens=60, sampler=make_sampler(temp=0.8, top_p=0.95))
        # Digits and quoted words are what the image model would letter in.
        text = re.sub(r"[\"\u201c\u201d][^\"\u201c\u201d]*[\"\u201c\u201d]", "", text)
        text = re.sub(r"\d+", "", " ".join(text.split())).strip()
        out[job["hash"]] = text
    del model, tokenizer
    gc.collect()
    mx.clear_cache()
    return out


def stream(model, path: str) -> None:
    """Has FLUX read its layers from disk as they run. A layer that is not
    found is an error here: mflux only warns, and would hold it all."""
    from pathlib import Path

    from mflux.models.common.ssd_stream.streamer import Streamer

    root = Path(path)
    # The transformer runs once a step, its last layer followed by its first.
    drawing = Streamer(cycle=True)
    drawing.wrap(model.transformer.transformer_blocks, root / "transformer", "transformer_blocks.")
    drawing.wrap(model.transformer.single_transformer_blocks, root / "transformer", "single_transformer_blocks.")
    reading = Streamer(cycle=False)
    reading.wrap(model.t5_text_encoder.t5_blocks, root / "text_encoder_2", "t5_blocks.")
    for block in drawing.blocks + reading.blocks:
        if not block.shard_keys:
            raise RuntimeError(f"layer {block.prefix} is not in the model's files")


def encode_prompts(model, prompts: list) -> None:
    """Reads every prompt with FLUX's text encoders and then frees them. The
    model finds each by its words in prompt_cache when it draws."""
    import mlx.core as mx
    from mflux.models.flux.model.flux_text_encoder.prompt_encoder import PromptEncoder

    for prompt in prompts:
        # Evaluated here: an unevaluated result would keep the encoders.
        mx.eval(
            PromptEncoder.encode_prompt(
                prompt=prompt,
                prompt_cache=model.prompt_cache,
                t5_tokenizer=model.tokenizers["t5"],
                clip_tokenizer=model.tokenizers["clip"],
                t5_text_encoder=model.t5_text_encoder,
                clip_text_encoder=model.clip_text_encoder,
            )
        )
    model.t5_text_encoder = None
    model.clip_text_encoder = None
    gc.collect()
    mx.clear_cache()


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", required=True)
    ap.add_argument("--text-model", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--max-gb", type=float, required=True, help="the most memory it may hold")
    ap.add_argument("--first", type=float, required=True, help="seconds for the first picture, loading included")
    ap.add_argument("--each", type=float, required=True, help="seconds for each picture after it")
    args = ap.parse_args()
    watchdog = Watchdog(args.max_gb * 1e9, args.first, args.each)

    jobs = []
    for line in sys.stdin:
        line = line.strip()
        if line:
            jobs.append(json.loads(line))
    if not jobs:
        return 0

    import mlx.core as mx

    mx.set_cache_limit(CACHE_BYTES)
    started = time.monotonic()
    scenes = scenes_for(args.text_model, jobs)
    print(json.dumps({"scenes": len(scenes), "seconds": round(time.monotonic() - started, 2)}), file=sys.stderr, flush=True)

    from mflux.models.common.config.model_config import ModelConfig
    from mflux.models.flux.variants.txt2img.flux import Flux1
    from PIL import Image

    # Weights are read from disk when first used, so making the model holds
    # nothing yet.
    model = Flux1(model_config=ModelConfig.schnell(), model_path=args.model)
    stream(model, args.model)
    encode_prompts(model, [STYLE.format(scene=scenes[job["hash"]]) for job in jobs])
    os.makedirs(args.out, exist_ok=True)
    for job in jobs:
        h = job["hash"]
        started = time.monotonic()
        try:
            mx.reset_peak_memory()
            img = model.generate_image(
                seed=int(h[:8], 16),
                prompt=STYLE.format(scene=scenes[h]),
                num_inference_steps=STEPS,
                width=SIZE,
                height=SIZE,
            ).image
            big = os.path.join(args.out, h + ".png")
            small = os.path.join(args.out, h + ".jpg")
            img.save(big + ".part", format="PNG")
            img.convert("RGB").resize((SMALL, SMALL), Image.LANCZOS).save(
                small + ".part", format="JPEG", quality=85, optimize=True
            )
            with open(os.path.join(args.out, h + ".txt"), "w") as f:
                f.write(scenes[h] + "\n")
            os.replace(big + ".part", big)
            os.replace(small + ".part", small)
            out = {
                "hash": h,
                "ok": True,
                "seconds": round(time.monotonic() - started, 2),
                "peak_gb": round(mx.get_peak_memory() / 1e9, 2),
                "footprint_gb": round(footprint()[1] / 1e9, 2),
                "scene": scenes[h],
            }
        except Exception as e:  # one title's failure is that title's alone
            out = {"hash": h, "error": f"{type(e).__name__}: {e}"[:300]}
        print(json.dumps(out), flush=True)
        watchdog.drew()
        gc.collect()
        mx.clear_cache()
    return 0


if __name__ == "__main__":
    sys.exit(main())
