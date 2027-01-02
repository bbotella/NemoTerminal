# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build and test the optional engine on a Windows x64 or ARM64 machine. Everything
# built here stays on this machine, apart from the source download cache.
# The Windows archive uses the pure Go engine.
[CmdletBinding()]
param([string]$Cache = (Join-Path ([IO.Path]::GetTempPath()) "nemo-vt-test"))

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
Set-StrictMode -Version Latest
$native = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
switch ($native) {
    'X64' {
        $cpu = 'x86_64'
        $arch = 'amd64'
        $digest = 'b03f477a1943673e02aca0f570e8030dffd536ce1f45cbc4d3326ec31159562e'
    }
    'Arm64' {
        $cpu = 'aarch64'
        $arch = 'arm64'
        $digest = '4789895bdb1e312a2ea73b2a7c0a0cc8d2ab62ba6976e834a7c54cf443377c15'
    }
    default { throw 'Windows x64 or ARM64 required' }
}
if ((go env GOARCH) -ne $arch -or (go env GOOS) -ne 'windows') { throw 'Use the native Windows Go toolchain' }
$target = "$cpu-windows-gnu"
Set-Location "$PSScriptRoot\..\.."
# Keep the library and dependency revisions shared with the other platforms.
$defs = Get-Content "$PSScriptRoot\build-libghostty-vt.sh" |
    Where-Object { $_ -match '^(VT_VERSION|VT_SRC_SHA|VT_DEPS_SHA|ZIG_VERSION)=' } |
    ConvertFrom-StringData
$pin = @{}
foreach ($d in $defs) { $pin += $d }
$v = $pin.VT_VERSION
if ($pin.ZIG_VERSION -ne '0.17.1') { throw 'Update the Windows Zig pin' }
$zig = "zig-$cpu-windows-0.17.1"
$dist = "https://release.files.ghostty.org/libghostty-vt/$v"
New-Item -ItemType Directory -Force $Cache | Out-Null
$Cache = (Resolve-Path $Cache).Path
function Expand-PinnedArchive([string]$Uri, [string]$Digest) {
    $file = Join-Path $Cache ($Uri.Split('/')[-1])
    if (!(Test-Path $file)) {
        Invoke-WebRequest -Uri $Uri -OutFile "$file.part" -MaximumRetryCount 2
        Move-Item "$file.part" $file
    }
    if ((Get-FileHash $file -Algorithm SHA256).Hash -ne $Digest) { throw "Checksum mismatch for $file" }
    tar.exe -xf $file -C $Cache
}
Expand-PinnedArchive "https://ziglang.org/download/0.17.1/$zig.zip" $digest
Expand-PinnedArchive "$dist/libghostty-vt-$v.tar.gz" $pin.VT_SRC_SHA
Expand-PinnedArchive "$dist/libghostty-vt-$v-deps.tar.gz" $pin.VT_DEPS_SHA
$env:PATH = "$Cache\$zig;" + $env:PATH
if (!(Get-Command pkg-config.exe -ErrorAction SilentlyContinue)) {
    $env:PATH += ';C:\msys64\mingw64\bin;C:\msys64\ucrt64\bin;C:\msys64\clangarm64\bin'
}
if (!(Get-Command pkg-config.exe -ErrorAction SilentlyContinue)) {
    throw 'Install Windows pkgconf (pkg-config.exe) before running this check'
}
$prefix = Join-Path $Cache "install"
Push-Location "$Cache\libghostty-vt-$v"
try {
    $env:ZIG_GLOBAL_CACHE_DIR = (Join-Path $Cache ([guid]::NewGuid().ToString()))
    zig build --prefix $prefix --system "$Cache\libghostty-vt-$v-deps" -Doptimize=ReleaseFast -Dcpu=baseline "-Dtarget=$target"
} finally {
    Pop-Location
}
$env:PKG_CONFIG_PATH = "$prefix\lib\pkgconfig"
$env:CC = "zig cc -target $target"
$env:CXX = "zig c++ -target $target"
$env:CGO_ENABLED = '1'
$env:TEST_NEMO_EXE = "$Cache\nemo.exe"
pkg-config.exe --static --cflags --libs libghostty-vt-static
go build -mod=readonly -trimpath -tags ghostty -o $env:TEST_NEMO_EXE ./cmd/nemo
& $env:TEST_NEMO_EXE version
go test -mod=readonly -count=1 -tags ghostty -v -timeout=4m -run '^TestWindows(Lifecycle|ConPTY)' ./internal/cli ./internal/server
go test -mod=readonly -count=1 -tags ghostty -timeout=4m ./internal/vt
if ($env:TEST_REX_EXE) {
    go test -mod=readonly -count=1 -tags ghostty -timeout=5m -v -run '^TestInteropWindows$' ./internal/cli
}
Write-Host "Local $native libghostty-vt build: $env:TEST_NEMO_EXE"
