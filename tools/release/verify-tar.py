#!/usr/bin/env python3
# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0

"""Read every archived member, including entries Finder and bsdtar hide."""
from pathlib import Path
import sys
import tarfile


def check(path):
    if not path.name.endswith(".tar.gz"):
        raise ValueError(f"expected a .tar.gz archive, got {path.name}")
    root = path.name[:-7]
    contents = {
        "nemo", "nemo-net", "nemo-open", "LICENSE", "NOTICE", "README.md",
        "THIRD_PARTY_LICENSES", "docs/platforms.md", "docs/rex-preview.md",
    }
    if root.endswith("-darwin-arm64"):
        contents.update("NemoAudio.driver/Contents/" + name for name in (
            "Info.plist", "_CodeSignature/CodeResources", "MacOS/NemoAudio", "Helpers/nemo-audio",
        ))
    remaining = {root + "/" + name for name in contents}
    directories = {str(d) for f in remaining for d in Path(f).parents}
    with tarfile.open(path, "r:gz") as archive:
        for member in archive:
            if member.uid or member.gid or member.uname or member.gname:
                raise ValueError(f"build owner in {member.name}")
            if any(k.startswith(("LIBARCHIVE.", "SCHILY.")) for k in member.pax_headers):
                raise ValueError(f"host attributes in {member.name}")
            if member.isdir() and member.name in directories:
                continue
            if member.name not in remaining:
                raise ValueError(f"unexpected archive entry {member.name}")
            remaining.remove(member.name)
            if member.name == root + "/nemo-open":
                if not member.issym() or member.linkname != "nemo":
                    raise ValueError("unexpected nemo-open link")
            elif not member.isreg() or member.size == 0:
                raise ValueError(f"unexpected file type or size for {member.name}")
    if remaining:
        raise ValueError(f"missing files in {root}: {sorted(remaining)}")
    print(f"Verified {len(contents)} entries in {root}")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        raise SystemExit("usage: verify-tar.py ARCHIVE...")
    for arg in sys.argv[1:]:
        check(Path(arg))
