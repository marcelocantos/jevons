# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Put the topic pictures' local models on this Mac (internal/service/topicart.go).

    uv run --no-project scripts/topic_art_setup.py

Makes ~/.local/share/jevons-topic-art/venv (Python 3.12, mflux and mlx-lm at
the versions below) and downloads, at pinned revisions, the two models the
service runs there: FLUX.1 [schnell] (Black Forest Labs, Apache 2.0) 8-bit for
mflux, about 18 GB, and Phi-4-mini-instruct (Microsoft, MIT) 8-bit, about 4 GB.
Neither is gated, and neither needs an account. Run again, it checks and
fetches only what is missing. The service never downloads anything: it runs the
models with the Hugging Face hub offline, and a topic keeps its colour and
symbol until this has been run.
"""

import os
from pathlib import Path
import subprocess
import sys

HOME = Path.home() / ".local/share/jevons-topic-art"
PACKAGES = ["mflux==0.25.0", "mlx-lm==0.32.2"]
MODELS = {
    "flux-1-schnell-mflux-q8": ("mflux-community/flux-1-schnell-mflux-q8", "c76f342c714a2cc3ace5b42dd55f3e13bf838391"),
    "phi-4-mini-instruct-8bit": ("mlx-community/Phi-4-mini-instruct-8bit", "93b273a5497a4fcdcfb7ac00143565506b4f72e4"),
}


def run(*args, **env):
    print("+", " ".join(map(str, args)), flush=True)
    subprocess.run(list(map(str, args)), check=True, env={**os.environ, **env})


def main() -> int:
    venv = HOME / "venv"
    python = venv / "bin/python"
    if not python.exists():
        run("uv", "venv", "--python", "3.12", venv)
    run("uv", "pip", "install", *PACKAGES, VIRTUAL_ENV=str(venv))
    for folder, (repo, revision) in MODELS.items():
        run("uvx", "--from", "huggingface_hub[hf_xet]", "hf", "download", repo,
            "--revision", revision, "--local-dir", HOME / "models" / folder)
    run(python, "-I", "-c", "import mflux, mlx_lm, mlx.core as mx; print('mlx', mx.__version__)")
    print(f"Topic pictures ready in {HOME}. The service draws them as topics come.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
