# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0

"""Send synthetic mono PCM and check stereo order on the disposable Mac."""
import os
import struct
import subprocess
import time
import wave

if os.environ.get("NEMO_RUNNER_TYPE") != "github-hosted":
    raise SystemExit("requires a disposable runner")

with wave.open("synthetic.wav", "wb") as w:
    w.setparams((1, 2, 16000, 0, "NONE", "NONE"))
    for value, blocks in [(4096, 250), (8192, 64)]:
        w.writeframes((struct.pack("<h", value) * 32 + struct.pack("<h", -value) * 32) * blocks)

for attempt in range(2):
    target = f"stereo-{attempt}.wav"
    with subprocess.Popen(["./exercise"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          text=True) as peer:
        if peer.stdout.readline().strip() != "ready":
            raise SystemExit("could not open the virtual endpoints")
        try:
            subprocess.run(["./nemo", "microphone", "send", "-s", "audio", "synthetic.wav"],
                           check=True, timeout=8)
            subprocess.run(["./nemo", "speaker", "record", "-s", "audio", "--duration=2s", target],
                           check=True, timeout=8)
        finally:
            result = peer.communicate("done\n", timeout=5)
            print(result[0].strip(), flush=True)
        if peer.returncode:
            raise SystemExit("missing microphone samples or I/O error")
    with wave.open(target, "rb") as w:
        if w.getparams()[:3] != (2, 2, 48000):
            raise SystemExit("wrong stereo recording format")
        frames = w.getnframes()
        data = w.readframes(frames)
    matched = sum(abs(abs(l) - 2048) <= 3 and abs(r + 3*l) <= 12
                  for l, r in struct.iter_unpack("<hh", data))
    print(f"Virtual speaker returned {matched} expected stereo frames of {frames}", flush=True)
    if matched < 72000 or matched < frames * .85:
        raise SystemExit("missing or swapped stereo samples")
    print(f"PASS virtual devices through the server and CLI, round {attempt + 1}")
    time.sleep(.5)
