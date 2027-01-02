#!/bin/sh
# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build a signed driver and test its public interface. No installation.
set -eu
[ $# = 1 ] || { echo "usage: $0 OUTDIR" >&2; exit 2; }
mkdir -p "$1"
out=$(cd "$1" && pwd)
if [ -e "$out/NemoAudio.driver" ]; then
	echo "use a fresh directory for the audio build" >&2
	exit 1
fi
cd "$(dirname "$0")"
stage=$(mktemp -d "$out/.audio.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
bundle="$stage/NemoAudio.driver"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Helpers"
cp Info.plist "$bundle/Contents/"
plutil -lint Info.plist Bridge.plist
set -- -std=c17 -mmacosx-version-min=13.0 -O2 -Wall -Wextra -Werror -Wno-unused-parameter \
	-fvisibility=hidden -fno-common -framework CoreFoundation -framework CoreAudio
xcrun clang "$@" -bundle Driver.c -o "$bundle/Contents/MacOS/NemoAudio"
xcrun clang "$@" -fobjc-arc -framework AVFoundation -framework Foundation \
	-Wl,-sectcreate,__TEXT,__info_plist,Bridge.plist Bridge.m -o "$bundle/Contents/Helpers/nemo-audio"
xcrun clang "$@" Host.c -o "$stage/host"
codesign --force --sign - --timestamp=none "$bundle/Contents/Helpers/nemo-audio"
codesign --force --sign - --timestamp=none "$bundle"
codesign --verify --deep --strict --verbose=2 "$bundle"
"$stage/host" "$bundle"
mv "$bundle" "$out/"
echo "$out/NemoAudio.driver"
