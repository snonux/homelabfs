#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-only
#
# Offline, workstation-only rebuild of the f3 host fdescfs window artifacts
# (task v34, zq3 gap G12): the FreeBSD CGO controlledruntime test binary, the
# fdescfs-namespace helper and, as a toolchain cross-check, the candidate
# daemon hfs-controlled-runtime. No SSH, network, VM, mount or install.
#
# Usage: build-fdescfs-window-artifacts.sh OUT_DIR [COMMIT]
#
# OUT_DIR must not exist yet; its parent must. COMMIT defaults to the zq3 candidate source
# 80288f3739257c6f82ab72f7f080e63971a4a3d9 (d45 rebuild for the d45 recall timing diagnostic, task j45: c45, g45 and 6z4's off-by-default R20 wiring; earlier 1a9c605b for the r39 rebuild, w35, x35, 435 and the normalnode lint fix; 43fbbcf5 for the r38 rebuild, a25, z25, e25 and the off-by-default R10/R11 wiring; 5ecabfd8 for the r35 rebuild, 225 and 825; e3440e6 for the r32 rebuild, qx4, by4, cy4 and tx4; bf7cfd2 for the r31 rebuild, the same daemon bytes as r30; 31e7803 for the r30 rebuild, ou4, rt4, mv4, sv4, uv4 and tv4; 3564a52 for the r29 rebuild, jt4/kt4 and the module path move; 64a9e58 for the r28 rebuild, 1q4/7q4; 0795549 for the r27 rebuild, zp4; 9994339 for the r26 rebuild, hp4; e9ae706 for the r25 rebuild, gn4; 21d8478 for the r23 rebuild, km4, reused by r24; 3081d31 for the second r21 rebuild, Fedora 45 go1.27.4, reused by r22; 91b9ee1 for the first r21 rebuild, d71ae02 for r20, e160370 for r19, 633509e for r18, 3430758 for r17, 2f34b60 for r15, b7d107b for xc4, 1b0a306 for 5a4, dfdcdd9 for b94, cc6beed for r84, e92eaa1 for l84, b869710 for
# y64, 060dea0 for c64+d64, a20aca1 for z54, defd974 for f44 and e0cca0c). The source is exported with
# `git archive`, so no worktree state or VCS metadata reaches the build.
# Every artifact is built twice with separate fresh Go caches; the script
# fails unless both builds are byte-identical. The Go environment mirrors the
# candidate's daemon recipe (freebsd/daemon-build.json in the package): the
# pinned clang cross wrapper and captured f3 sysroot, GOPROXY=off,
# -mod=readonly, -trimpath, -buildvcs=false and bounded parallelism. The C
# helper uses the flags of the merged gate recipe (-std=c11 -Wall -Wextra
# -Werror -O1 -g); its DWARF records the source directory, so a byte-identical
# rebuild needs the same OUT_DIR/src path.
# The captured sysroot is verified against its pinned inventory hash before
# the builds and again after them; that verified capture, not the archive it
# was unpacked from, is what toolchain.sha256 and sysroot-record.txt record.
set -euo pipefail

readonly CANDIDATE=80288f3739257c6f82ab72f7f080e63971a4a3d9
readonly TOOLROOT=/home/paul/tmp/codex/hfs-r24-20261105-0h1d6esn
readonly CC_WRAPPER=$TOOLROOT/freebsd-cc
readonly SYSROOT=$TOOLROOT/sysroot-capture/root
# sha256 of $SYSROOT/capture.json, the inventory of the 2026-11-05 f3 capture
# (sysroot_capture_sha256 in docs/lab/zq3-fdescfs-window/build-record.json).
readonly SYSROOT_CAPTURE_SHA256=c16fdc1cf25a9c36a959dc935df7e4d40a2dd094fd565677961a445091197de8
readonly GO_BIN=/usr/bin/go
readonly MODCACHE=/home/paul/go/pkg/mod

usage() {
    echo "usage: $0 OUT_DIR [COMMIT]" >&2
    exit 2
}

# log_run records the exact argv (one shell-quoted line) before running it,
# so the committed record can cite the commands verbatim.
log_run() {
    printf '%q ' "$@" >>"$out/commands.log"
    printf '\n' >>"$out/commands.log"
    "$@"
}

export_source() {
    local repo
    repo=$(git -C "$(dirname -- "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
    mkdir -m 0700 "$out/src"
    git -C "$repo" archive --format=tar "$commit" | tar -x -C "$out/src"
    git -C "$repo" rev-parse "$commit^{commit}" >"$out/source-commit"
}

# go_env prints the fixed environment for build number $1 as env(1) words.
go_env() {
    local cache=$out/cache-$1
    mkdir -m 0700 "$cache" "$cache/build" "$cache/tmp"
    printf '%s\n' HOME="$HOME" PATH=/usr/bin:/bin LC_ALL=C TZ=UTC \
        GOOS=freebsd GOARCH=amd64 CGO_ENABLED=1 CC="$CC_WRAPPER" \
        "CGO_CFLAGS=-O2 -g -ffile-prefix-map=$SYSROOT/=/" CGO_CPPFLAGS= \
        "CGO_LDFLAGS=-O2 -g" "GOFLAGS=-p=1 -mod=readonly" GOMAXPROCS=2 \
        GOGC=50 GOENV=off GOPROXY=off GOTOOLCHAIN=local GOWORK=off \
        GOMODCACHE="$MODCACHE" GOCACHE="$cache/build" \
        GOTMPDIR="$cache/tmp" TMPDIR="$cache/tmp"
}

build_once() {
    local n=$1 dest=$out/run-$1
    local -a environment
    mapfile -t environment < <(go_env "$n")
    mkdir -m 0700 "$dest"
    cd "$out/src"
    log_run env -i "${environment[@]}" "$GO_BIN" test -c -a -trimpath \
        -buildvcs=false -o "$dest/controlledruntime.test" \
        ./internal/controlledruntime
    log_run env -i "${environment[@]}" "$GO_BIN" build -a -trimpath \
        -buildvcs=false -o "$dest/hfs-controlled-runtime" \
        ./cmd/hfs-controlled-runtime
    log_run env -i PATH=/usr/bin:/bin LC_ALL=C TZ=UTC "$CC_WRAPPER" \
        -std=c11 -Wall -Wextra -Werror -O1 -g tools/lab/fdescfs-namespace.c \
        -o "$dest/fdescfs-namespace"
}

# verify_sysroot_capture ROOT EXPECTED checks the sysroot the compiler really
# reads: ROOT/capture.json must hash to EXPECTED, and ROOT must hold exactly
# the files that inventory lists, with their recorded sizes and hashes (the
# daemon recipe's daemon_cgo.verify_sysroot, taken from this checkout). It
# prints "<capture.json sha256> <file count>".
verify_sysroot_capture() {
    local root=$1 expected=$2 artifacts
    artifacts=$(dirname -- "${BASH_SOURCE[0]}")/../integration/artifacts
    python3 -B - "$artifacts" "$root" "$expected" <<'PY'
import sys
from pathlib import Path

sys.path.insert(0, sys.argv[1])
import daemon_cgo

try:
    capture, found = daemon_cgo.verify_sysroot(Path(sys.argv[2]))
except (OSError, ValueError) as error:
    sys.exit('sysroot capture refused: %s' % error)
if found != sys.argv[3]:
    sys.exit('sysroot capture hash %s is not the pinned %s' % (found, sys.argv[3]))
print(found, len(capture['files']))
PY
}

# record_sysroot OUT TOOLROOT EXPECTED appends the sysroot identity to
# OUT/toolchain.sha256 and says in OUT/sysroot-record.txt what was hashed.
# The identity is the verified capture, because that is the build input. The
# compressed archive it was once unpacked from (sysroot.tar.gz) is not read by
# any build step and cannot be recreated byte for byte, so it is hashed only
# when it is still there and its absence is recorded, not fatal (task 3u4:
# the r29 rebuild exited 1 here after two complete, equal builds).
record_sysroot() {
    local dest=$1 toolroot=$2 expected=$3 verified note
    local capture=$toolroot/sysroot-capture/root/capture.json
    local archive=$toolroot/sysroot-capture/sysroot.tar.gz
    verified=$(verify_sysroot_capture "$toolroot/sysroot-capture/root" "$expected")
    sha256sum "$capture" >>"$dest/toolchain.sha256"
    note="hashed: sysroot capture $capture sha256 ${verified% *} (${verified#* } files verified against it)"
    if [[ -e $archive ]]; then
        sha256sum "$archive" >>"$dest/toolchain.sha256"
        note+=$'\n'"hashed: archive $archive (not a build input)"
    else
        note+=$'\n'"not hashed: archive $archive is absent; it is not a build input"
    fi
    printf '%s\n' "$note" >"$dest/sysroot-record.txt"
}

record_outputs() {
    local name
    (cd "$out" && sha256sum run-1/* run-2/*) >"$out/sha256.txt"
    for name in controlledruntime.test hfs-controlled-runtime fdescfs-namespace; do
        cmp "$out/run-1/$name" "$out/run-2/$name"
        llvm-readelf --file-header --program-headers --dynamic-table \
            "$out/run-1/$name" >"$out/readelf-$name.txt"
        stat -c '%s %n' "$out/run-1/$name" >>"$out/sizes.txt"
    done
    sha256sum "$CC_WRAPPER" "$GO_BIN" /usr/bin/clang /usr/bin/ld.lld \
        >"$out/toolchain.sha256"
    # Re-verified after both builds: the sysroot did not change under them.
    record_sysroot "$out" "$TOOLROOT" "$SYSROOT_CAPTURE_SHA256"
    "$GO_BIN" version >"$out/go-version"
}

main() {
    [[ $# -ge 1 && $# -le 2 ]] || usage
    out=$1
    commit=${2:-$CANDIDATE}
    [[ $out == /* && ! -e $out ]] || { echo "OUT_DIR must be absolute and new" >&2; exit 2; }
    # Refuse a missing or changed sysroot before the long builds, not after.
    verify_sysroot_capture "$SYSROOT" "$SYSROOT_CAPTURE_SHA256" >/dev/null
    mkdir -m 0700 "$out"  # the parent must already exist
    : >"$out/commands.log"
    export_source
    build_once 1
    build_once 2
    record_outputs
    cat "$out/sha256.txt"
}

# Run main only when executed: the unit test sources this file to call
# record_sysroot on stub tool roots without starting a build.
if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
