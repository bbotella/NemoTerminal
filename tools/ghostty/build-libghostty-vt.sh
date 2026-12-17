#!/bin/sh
# Copyright 2026 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Fetches a pinned Zig and a pinned libghostty-vt release, checks their
# SHA-256 sums, and builds the static library into a cache directory outside
# the repository. Nothing is installed system-wide. Used only by the optional
# `ghostty` build tag (spec/architecture/libghostty-vt.md); default builds
# never need it.
#
#   tools/ghostty/build-libghostty-vt.sh            build (or reuse) and print
#                                                   the PKG_CONFIG_PATH line
#
# NEMO_GHOSTTY_CACHE overrides the cache (default: $XDG_CACHE_HOME/nemo/ghostty
# or ~/.cache/nemo/ghostty). NEMO_GHOSTTY_TARGET passes a Zig target triple
# (for example x86_64-linux-gnu) to cross-compile.
set -eu

VT_VERSION=1.1.0
VT_SRC_SHA=e6bc7f1299b57c74c61fbf8d8a05cc102974d0a848731dae568bb7a362eee570
VT_DEPS_SHA=a4165a3ad16193a0740eb77d1b1379d43cfd90f42d42a89bf74ce21794eb5ac8
ZIG_VERSION=0.17.1

case "$(uname -s)-$(uname -m)" in
Darwin-arm64) ZIG_HOST=aarch64-macos ZIG_SHA=75f1bc7a1e9852f17ec9a0c1895f767c4ec56d46bc8a834920eece1d0359dd8d ;;
Darwin-x86_64) ZIG_HOST=x86_64-macos ZIG_SHA=9af07b20319fbd0c92ee46ad23e81d6a782b1aaea2cfb8dcbff35f1d2c7ddbb7 ;;
Linux-x86_64) ZIG_HOST=x86_64-linux ZIG_SHA=3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a ;;
Linux-aarch64 | Linux-arm64) ZIG_HOST=aarch64-linux ZIG_SHA=a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795 ;;
*) echo "build-libghostty-vt: unsupported host $(uname -s)-$(uname -m)" >&2; exit 1 ;;
esac

CACHE=${NEMO_GHOSTTY_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/nemo/ghostty}
TARGET=${NEMO_GHOSTTY_TARGET:-native}
PREFIX="$CACHE/libghostty-vt-$VT_VERSION-$TARGET"
mkdir -p "$CACHE"

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# fetch URL FILE SHA: download once, then always check the sum.
fetch() {
	if [ ! -f "$CACHE/$2" ]; then
		curl -fsSL -o "$CACHE/$2.part" "$1"
		mv "$CACHE/$2.part" "$CACHE/$2"
	fi
	got=$(sha256 "$CACHE/$2")
	if [ "$got" != "$3" ]; then
		echo "build-libghostty-vt: $2 has SHA-256 $got, want $3" >&2
		exit 1
	fi
}

if [ ! -f "$PREFIX/lib/pkgconfig/libghostty-vt-static.pc" ]; then
	ZIG_DIR="zig-$ZIG_HOST-$ZIG_VERSION"
	fetch "https://ziglang.org/download/$ZIG_VERSION/$ZIG_DIR.tar.xz" "$ZIG_DIR.tar.xz" "$ZIG_SHA"
	[ -x "$CACHE/$ZIG_DIR/zig" ] || tar -C "$CACHE" -xJf "$CACHE/$ZIG_DIR.tar.xz"

	base="https://release.files.ghostty.org/libghostty-vt/$VT_VERSION"
	fetch "$base/libghostty-vt-$VT_VERSION.tar.gz" "libghostty-vt-$VT_VERSION.tar.gz" "$VT_SRC_SHA"
	fetch "$base/libghostty-vt-$VT_VERSION-deps.tar.gz" "libghostty-vt-$VT_VERSION-deps.tar.gz" "$VT_DEPS_SHA"
	[ -d "$CACHE/libghostty-vt-$VT_VERSION" ] || tar -C "$CACHE" -xzf "$CACHE/libghostty-vt-$VT_VERSION.tar.gz"
	[ -d "$CACHE/libghostty-vt-$VT_VERSION-deps" ] || tar -C "$CACHE" -xzf "$CACHE/libghostty-vt-$VT_VERSION-deps.tar.gz"

	set -- --prefix "$PREFIX" --system "$CACHE/libghostty-vt-$VT_VERSION-deps" -Doptimize=ReleaseFast -Dcpu=baseline
	if [ "$TARGET" != native ]; then
		set -- "$@" -Dtarget="$TARGET"
	fi
	# The build wants a new, empty global cache when it reads --system.
	zcache=$(mktemp -d "$CACHE/zig-global.XXXXXX")
	(cd "$CACHE/libghostty-vt-$VT_VERSION" &&
		ZIG_GLOBAL_CACHE_DIR="$zcache" "$CACHE/$ZIG_DIR/zig" build "$@" >&2)
fi

echo "PKG_CONFIG_PATH=$PREFIX/lib/pkgconfig"
