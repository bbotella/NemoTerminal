#!/bin/bash
# Copyright 2027 The nemo Authors
# SPDX-License-Identifier: Apache-2.0
#
# Exercise a native extracted Ghostty build and a pinned, independently
# acquired reference. Keep transcripts (which can include tickets) private.
set -euo pipefail
if [ "$#" != 2 ]; then
    echo "usage: tools/release/verify-unix.sh PACKAGE_DIR REX_DIR" >&2
    exit 2
fi
package=$(cd "$1" && pwd)
reference=$(cd "$2" && pwd)
test -x "$package/nemo"
test -x "$package/nemo-net"
test -x "$package/nemo-open"
test -x "$reference/rex"
cd "$(dirname "$0")/../.."
work=$(mktemp -d /tmp/nemo-verify.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
go test -mod=readonly -tags ghostty -c -o "$work/check" ./conformance
cd conformance
result=0
for role in nemo rex-cli nemo-cli; do
    mkdir -m 700 "$work/$role"
    log="$work/$role.log"
    env -i HOME="$work/$role" USER="$(id -un)" PATH="$reference:$PATH" \
        GOMAXPROCS=4 NEMO_IMPL="$role" "$work/check" -test.v -test.timeout=15m \
        -nemo-bin "$package/nemo" >"$log" 2>&1 || result=1
    # Print only scenario names and counts. Require every script to run,
    # including the SSH tests. Do not silently skip a missing reference.
    python3 - "$role" "$log" <<'PY' || result=1
from pathlib import Path
import re
import sys
role, log = sys.argv[1:]
cases = {f.stem for f in Path("../spec/behavior").glob("*.txtar")}
rows = re.findall(r"^\s*--- (\w+): TestScenarios/([\w.-]+) \(", Path(log).read_text(errors="replace"), re.M)
expected = set() if role == "nemo" else {"socket-path-long", "server-install-ssh"}
skips = {name for status, name in rows if status == "SKIP"}
passed = {name for status, name in rows if status == "PASS"}
print(f"{role}: {len(passed)} passed, {len(skips)} skipped, {len(cases)} expected")
if not cases or len(rows) != len(cases) or skips != expected or passed != cases - expected:
    print("Unexpected results", *sorted((skips ^ expected) | (passed ^ (cases - expected))))
    sys.exit(1)
PY
done
exit "$result"
