#!/bin/bash
# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Only for the disposable macOS job. Installs the virtual devices
# in an empty location on this VM, then removes only that installation.
set -euo pipefail
[[ "$GITHUB_ACTIONS" = true && "$NEMO_RUNNER_TYPE" = github-hosted &&
   "$RUNNER_OS" = macOS && "$GITHUB_REPOSITORY" = bbotella/NemoTerminal &&
   "$GITHUB_EVENT_NAME" = push && "$GITHUB_REF" = refs/heads/feature/platforms ]]
driver=/Library/Audio/Plug-Ins/HAL/NemoAudio.driver
[[ ! -e "$driver" && ! -L "$driver" ]]
lab=$(mktemp -d /tmp/na.XXXXXXXX)
created=0
finish() {
	if [[ -x "$lab/nemo" ]]; then HOME="$lab" "$lab/nemo" --timeout 5s server stop >/dev/null 2>&1 || true; fi
	if [[ "$created" = 1 && -d "$driver" ]] && cmp -s "$driver/Contents/MacOS/NemoAudio" "$lab/NemoAudio.driver/Contents/MacOS/NemoAudio"; then
		sudo -n /bin/mv "$driver" "$lab/removed.driver"
		sudo -n /usr/bin/killall -TERM coreaudiod
		sudo -n /bin/rm -rf "$lab/removed.driver"
	fi
	rm -rf "$lab"
}
trap finish EXIT
tools/release/build.sh 0.11.0-dev.test darwin-arm64 "$lab"
python3 tools/release/verify-tar.py "$lab/nemo-0.11.0-dev.test-darwin-arm64.tar.gz"
tar -C "$lab" -xzf "$lab/nemo-0.11.0-dev.test-darwin-arm64.tar.gz" --strip-components 1
[[ -x "$lab/nemo-net" && -x "$TEST_REX_EXE" ]]
codesign --verify --strict "$lab/nemo"
codesign --verify --strict "$lab/nemo-net"
xcrun clang -Wall -Wextra -Werror -O2 -framework CoreAudio -framework CoreFoundation \
	platform/macos/NemoAudio/Verify.c -o "$lab/verify"
xcrun clang -Wall -Wextra -Werror -Wno-unused-parameter -fobjc-arc -O2 \
    -framework AVFoundation -framework Foundation -framework CoreAudio -framework CoreFoundation \
    -Wl,-sectcreate,__TEXT,__info_plist,platform/macos/NemoAudio/Bridge.plist \
    platform/macos/NemoAudio/Exercise.m -o "$lab/exercise"
cp platform/macos/NemoAudio/exercise.py "$lab/"
cd "$lab"
export HOME="$lab" NEMO_RUNTIME_DIR="$lab/run" NEMO_STATE_DIR="$lab/state" NEMO_CONFIG="$lab/config.lua"
./nemo microphone install --check
./verify default > before
created=1
sudo -n ./nemo microphone install --from "$lab/NemoAudio.driver"
sudo -n ./nemo microphone install | grep 'already installed'
for _ in {1..30}; do
	if ./verify > devices 2> reason; then break; fi
	sleep 1
done
cat devices reason
./verify details
./verify default > after
if [[ -s before ]]; then cmp before after; fi
adapter="$driver/Contents/Helpers/nemo-audio"
"$adapter" probe mic
if speaker=$("$adapter" probe speaker); then
    [[ "$speaker" = ready || "$speaker" = active ]]
else
    [[ "$speaker" = permission_required ]]
fi
echo "Speaker probe $speaker"
# Feed the private virtual sink for long enough to require real I/O
# callbacks, even when no application consumes its microphone output.
dd if=/dev/zero bs=640 count=70 2>/dev/null | "$adapter" stream mic
./nemo new audio -- /bin/sleep 120
# Send only synthetic samples to the hidden output of the virtual mic.
dd if=/dev/zero bs=640 count=15 2>/dev/null | ./nemo microphone send -s audio -
./nemo microphone status -s audio | tee status
grep 'Nemo Microphone' status
if [[ "$speaker" = permission_required ]]; then
    echo "SKIP virtual input tests because this runner has no pre-existing input permission"
else
    python3 -Bu exercise.py
fi
./nemo server stop
echo "PASS installed HAL, idempotent install, virtual microphone and server shutdown"
