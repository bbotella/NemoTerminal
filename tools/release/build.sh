#!/bin/sh
# Copyright 2026 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Builds one release archive of nemo with the libghostty-vt engine
# (spec/architecture/libghostty-vt.md, step 6):
#
#   tools/release/build.sh VERSION TARGET [OUTDIR]
#
# VERSION is the release version without a leading "v" (0.1.0). TARGET is
# darwin-arm64, linux-amd64 or linux-arm64. Linux binaries are static (musl),
# built with the pinned Zig as the C compiler, so they can be built on any
# host the build script supports; darwin-arm64 is built on an Apple Silicon
# Mac. The archive, OUTDIR/nemo-VERSION-TARGET.tar.gz (OUTDIR defaults to
# dist), holds the binary, README.md, LICENSE, NOTICE and
# THIRD_PARTY_LICENSES.
set -eu

if [ $# -lt 2 ]; then
	echo "usage: tools/release/build.sh VERSION TARGET [OUTDIR]" >&2
	exit 2
fi
VERSION=${1#v}
TARGET=$2
OUT=${3:-dist}

case "$TARGET" in
darwin-arm64) GOOS=darwin GOARCH=arm64 ZIG_TARGET=native ;;
linux-amd64) GOOS=linux GOARCH=amd64 ZIG_TARGET=x86_64-linux-musl ;;
linux-arm64) GOOS=linux GOARCH=arm64 ZIG_TARGET=aarch64-linux-musl ;;
*) echo "build: unknown target $TARGET (darwin-arm64, linux-amd64, linux-arm64)" >&2; exit 2 ;;
esac
if [ "$GOOS" = darwin ] && [ "$(uname -s)-$(uname -m)" != Darwin-arm64 ]; then
	echo "build: darwin-arm64 is built on an Apple Silicon Mac" >&2
	exit 2
fi

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
pc=$(NEMO_GHOSTTY_TARGET=$ZIG_TARGET tools/ghostty/build-libghostty-vt.sh | sed -n 's/^PKG_CONFIG_PATH=//p')

pkg=github.com/bbotella/NemoTerminal/internal/cli
commit=$(git rev-parse HEAD)
built=$(git show -s --format=%cI HEAD)
ldflags="-s -w -X $pkg.Version=$VERSION -X $pkg.Commit=$commit -X $pkg.BuiltAt=$built"

set -- env PKG_CONFIG_PATH="$pc" CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH
libc=
if [ "$GOOS" = linux ]; then
	# The Zig the build script fetched cross-compiles C for musl.
	cache=${NEMO_GHOSTTY_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/nemo/ghostty}
	zig=$(find "$cache" -maxdepth 2 -path '*/zig-*-0.17.1/zig' -type f | head -n 1)
	if [ ! -x "$zig" ]; then
		echo "build: no Zig 0.17.1 in $cache" >&2
		exit 1
	fi
	set -- "$@" CC="$zig cc -target $ZIG_TARGET" CXX="$zig c++ -target $ZIG_TARGET"
	ldflags="$ldflags -linkmode external -extldflags '-static -s'"
	libc=musl # linked in: its licence goes in THIRD_PARTY_LICENSES
fi

name=nemo-$VERSION-$TARGET
stage=$(mktemp -d)
trap 'rm -r "$stage"' EXIT
mkdir -p "$stage/$name" "$OUT"
"$@" go build -trimpath -tags ghostty -ldflags "$ldflags" -o "$stage/$name/nemo" ./cmd/nemo
ln -s nemo "$stage/$name/nemo-open"
go run ./tools/licenses -tags ghostty ${libc:+-libc "$libc"} -o "$stage/$name/THIRD_PARTY_LICENSES"
cp README.md LICENSE NOTICE "$stage/$name/"
tar -C "$stage" -czf "$OUT/$name.tar.gz" "$name"
echo "$OUT/$name.tar.gz"
