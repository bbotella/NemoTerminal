#!/bin/sh
# Copyright 2026 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
#   tools/release/build.sh VERSION TARGET [OUTDIR]
#
# Include a separately launched network helper. macOS and Linux use
# libghostty-vt (static musl on Linux). The Windows ZIP uses the pure Go
# engine and needs no compiler runtime. Cross-build Windows or Linux on a
# POSIX build host. macOS requires Apple Silicon and the macOS SDK.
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
windows-amd64) GOOS=windows GOARCH=amd64 ;;
windows-arm64) GOOS=windows GOARCH=arm64 ;;
*) echo "build: unknown target $TARGET (darwin-arm64, linux-amd64, linux-arm64, windows-amd64, windows-arm64)" >&2; exit 2 ;;
esac
if [ "$GOOS" = darwin ] && [ "$(uname -s)-$(uname -m)" != Darwin-arm64 ]; then
	echo "build: darwin-arm64 is built on an Apple Silicon Mac" >&2
	exit 2
fi

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
pkg=github.com/bbotella/NemoTerminal/internal/cli
commit=$(git rev-parse HEAD)
built=$(git show -s --format=%cI HEAD)
ldflags="-s -w -X $pkg.Version=$VERSION -X $pkg.Commit=$commit -X $pkg.BuiltAt=$built"

case "$VERSION" in
""|*[!0-9A-Za-z.+-]*) echo "build: invalid version" >&2; exit 2 ;;
esac
tags=
ext=
if [ "$GOOS" = windows ]; then
	ext=.exe
	set -- env CGO_ENABLED=0 GOOS=$GOOS GOARCH=$GOARCH
else
	tags=ghostty
	config=$(NEMO_GHOSTTY_TARGET=$ZIG_TARGET tools/ghostty/build-libghostty-vt.sh)
	pc=$(printf '%s\n' "$config" | sed -n 's/^PKG_CONFIG_PATH=//p')
	test -n "$pc"
	set -- env PKG_CONFIG_PATH="$pc" CGO_ENABLED=1 GOOS=$GOOS GOARCH=$GOARCH
fi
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
dir="$stage/$name"
if [ "$GOOS" = darwin ]; then
	platform/macos/NemoAudio/build.sh "$dir"
	digest=$(go run ./tools/audiopack "$dir/NemoAudio.driver")
	test -n "$digest"
	ldflags="$ldflags -X github.com/bbotella/NemoTerminal/internal/coreaudio.BundleHash=$digest"
fi
"$@" go build -mod=readonly -trimpath -tags "$tags" -ldflags "$ldflags" -o "$dir/nemo$ext" ./cmd/nemo
CGO_ENABLED=0 GOOS=$GOOS GOARCH=$GOARCH go build -mod=readonly -trimpath \
	-tags ts_omit_logtail,ts_omit_netlog -ldflags "-s -w" -o "$dir/nemo-net$ext" ./cmd/nemo-net
go run ./tools/licenses -tags "$tags" -libc "$libc" -o "$dir/THIRD_PARTY_LICENSES"
cp README.md LICENSE NOTICE "$dir/"
mkdir -p "$dir/docs"
cp docs/platforms.md docs/rex-preview.md "$dir/docs/"
if [ "$GOOS" = windows ]; then
	# Windows ZIP extractors do not reliably preserve symbolic links.
	cp "$dir/nemo.exe" "$dir/nemo-open.exe"
	if command -v zip >/dev/null 2>&1; then
		(cd "$stage" && zip -Xq -r "$name.zip" "$name")
	else
		# Stock Windows runners provide Git Bash and PowerShell.
		# shellcheck disable=SC2016 # PowerShell expands its own variables.
		(cd "$stage" && NEMO_PACKAGE="$name" pwsh -NoLogo -NoProfile -NonInteractive -Command '$ErrorActionPreference = "Stop"; Compress-Archive -LiteralPath $env:NEMO_PACKAGE -DestinationPath ($env:NEMO_PACKAGE + ".zip")')
	fi
	mv "$stage/$name.zip" "$OUT/$name.zip"
	echo "$OUT/$name.zip"
else
	ln -s nemo "$dir/nemo-open"
	# macOS may add hidden AppleDouble files and extended attributes,
	# even to a Linux archive. Keep the builder's uid and name out too.
	if [ "$(uname -s)" = Darwin ]; then
		set -- /usr/bin/tar --no-mac-metadata --no-xattrs --no-acls --no-fflags --uid 0 --gid 0
	elif tar --version | grep -q 'GNU tar'; then
		set -- tar --owner=0 --group=0
	else
		set -- tar --uid 0 --gid 0
	fi
	COPYFILE_DISABLE=1 "$@" --numeric-owner -C "$stage" -czf "$OUT/$name.tar.gz" "$name"
	echo "$OUT/$name.tar.gz"
fi
