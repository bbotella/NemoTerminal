# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Exercise the extracted ZIP on a Windows machine of the target architecture.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][ValidateSet("amd64","arm64")][string]$Arch,
    [Parameter(Mandatory)][string]$Directory
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
Set-StrictMode -Version Latest
$Version = $Version.TrimStart('v')
$native = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
if ((go env GOARCH) -ne $Arch -or ($Arch -eq "arm64" -and $native -ne "Arm64") -or
    ($Arch -eq "amd64" -and $native -ne "X64")) { throw "Expected a native Windows $Arch build" }
$name = "nemo-$Version-windows-$Arch"
$lab = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
Expand-Archive -LiteralPath (Join-Path $Directory "$name.zip") -DestinationPath $lab
$root = Join-Path $lab $name
foreach ($file in 'nemo.exe','nemo-open.exe','nemo-net.exe','README.md','docs/platforms.md','LICENSE','NOTICE','THIRD_PARTY_LICENSES') {
    if ((Get-Item -LiteralPath (Join-Path $root $file)).Length -eq 0) { throw "Empty file $file" }
}
$exe = Join-Path $root 'nemo.exe'
$helper = Join-Path $root 'nemo-net.exe'
if ((Get-FileHash $exe).Hash -ne (Get-FileHash (Join-Path $root 'nemo-open.exe')).Hash) {
    throw 'The Windows open command is not the packaged executable'
}
$rev = git rev-parse HEAD
foreach ($program in $exe,$helper) {
    $meta = (go version -m $program) -join " "
    foreach ($flag in "GOOS=windows","GOARCH=$Arch","CGO_ENABLED=0","vcs.revision=$rev","vcs.modified=false") {
        if (!$meta.Contains($flag)) { throw "Build information missing $flag" }
    }
    if ($program -eq $helper -and !$meta.Contains("ts_omit_logtail,ts_omit_netlog")) {
        throw 'Missing network build tags'
    }
}
$versionLines = @(& $exe version)
if ($versionLines[0] -ne "nemo $Version") { throw 'Incorrect release version' }
Write-Host "Verified Windows $native package $name ($rev)"
$env:TEST_NEMO_EXE = $exe
go test -mod=readonly -count=1 -timeout=4m -v -run '^TestWindowsLifecycle$' ./internal/cli
if ($env:GITHUB_ENV) { "TEST_NEMO_EXE=$exe" | Out-File -FilePath $env:GITHUB_ENV -Encoding utf8 -Append }
