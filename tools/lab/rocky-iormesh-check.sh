#!/bin/bash
# Is an iormesh test series active in the Rocky guest? (task 0y4; replaces
# zq3-r30's private sh/p0-iormesh.sh)
#
# iormesh is another agent session's work. It runs root test series inside
# the Rocky guest, staged under /opt/iormesh-<task>; a series loads eBPF
# programs and creates network namespaces and removes them afterwards. A zq3
# run stops Rocky in Phase 5, which would kill a series in the middle. The
# run sheet therefore runs this check in Phase 0 and again right before
# Phase 5's `select`.
#
# Run it as root on Rocky, always on stdin, so that no command line on Rocky
# names it:
#     rocky 'bash -s' < tools/lab/rocky-iormesh-check.sh
#
# Read-only: it lists the directories themselves (nothing below them is
# opened), processes, network namespaces and eBPF programs. It writes
# nothing, stops nothing and never touches /opt/iormesh-* or /run/iormesh.
#
# A finding is any of:
#   - a process with "iormesh" in its command line (pgrep -af);
#   - a process whose cwd or exe is /opt/iormesh-* or /run/iormesh, or below
#     one of them. zq3-r30's script matched command lines only, so a series
#     started as `cd /opt/iormesh-zw4 && ./run` was invisible to it;
#   - a named network namespace (`ip netns list`, or an entry in /run/netns);
#   - an eBPF program whose name does not start with sd_ (systemd's:
#     sd_devices, sd_fw_egress, sd_fw_ingress; 15 at the 2026-12-11 facts),
#     or that has no name;
#   - a listing that failed, a missing bpftool, no readable /proc/PID/cwd at
#     all, or bpftool output without any "ID: TYPE" program line (empty, or
#     another format): what could not be listed was not checked.
#
# NOT YET RUN ON ROCKY. So far it has only run against stand-ins for pgrep,
# ip and bpftool and a fixture /proc tree (test_rocky_iormesh_check.py).
# Untested until the next run's Phase 0: the real `bpftool prog list`
# format, `pgrep -af` leaving out the ssh'd `bash -s`, /proc/PID/cwd of
# kernel threads, and `ip netns list`. A false finding there stops before
# the GO, which is the safe side; read the output before trusting "clean".
# An existing /opt/iormesh-* directory alone is recorded and is no finding
# (r30: /opt/iormesh-zw4 stayed between series). Processes in another
# network namespace than PID 1's are recorded too, not judged: systemd
# units with PrivateNetwork=yes (systemd-hostnamed) have one as well.
#
# Exit status: 0 and a last line "iormesh-check: clean", or 1 and
# "iormesh-check: N finding(s)" after one "FINDING: ..." line each. zq3-r30's
# script always exited 0, so the sheet's "rc=0 required" could not fail.
#
# -r ROOT reads ROOT/proc, ROOT/run and ROOT/opt instead of the live system
# (tests only; pgrep, ip and bpftool still come from PATH).
#
# bash reads this script from stdin, so no command here may read stdin:
# the three tools get /dev/null, everything else reads a pipe or a file.
set -u

root=
if [ "${1:-}" = -r ] && [ $# -eq 2 ]; then
    root=$2
elif [ $# -ne 0 ]; then
    echo "Usage: bash -s [-- -r ROOT] < rocky-iormesh-check.sh" >&2
    exit 2
fi
findings=0

finding() {
    findings=$((findings + 1))
    echo "FINDING: $*"
}

# is_iormesh_path PATH: PATH is a staging or run directory of iormesh, or below one.
is_iormesh_path() {
    case $1 in
        /opt/iormesh-* | /run/iormesh | /run/iormesh/*) return 0 ;;
    esac
    return 1
}

check_command_lines() {
    local out rc=0
    out=$(pgrep -af iormesh < /dev/null) || rc=$?
    # This script's own bash is no finding, should it ever be run from a file.
    out=$(printf '%s\n' "$out" | grep -v -e "^$$ " -e '^$')
    if [ "$rc" -gt 1 ]; then
        finding "pgrep failed (rc $rc): command lines not checked"
    elif [ -n "$out" ]; then
        printf '%s\n' "$out"
        finding "a process names iormesh in its command line"
    else
        echo no-iormesh-process
    fi
}

check_process_paths() {
    local proc link target hit=0 read_cwd=0
    for proc in "$root"/proc/[0-9]*; do
        for link in cwd exe; do
            target=$(readlink "$proc/$link" 2>/dev/null) || continue
            [ "$link" != cwd ] || read_cwd=$((read_cwd + 1))
            if is_iormesh_path "$target"; then
                hit=1
                finding "process ${proc##*/} has its $link at $target"
            fi
        done
    done
    # Fail closed: with no readable entry (no /proc, not root) nothing was checked.
    if [ "$read_cwd" -eq 0 ]; then
        finding "no /proc/PID/cwd could be read: process directories not checked"
    elif [ "$hit" -eq 0 ]; then
        echo "no-process-in-an-iormesh-directory ($read_cwd processes read)"
    fi
}

check_netns() {
    local named entries own proc target
    if named=$(ip netns list 2>&1 < /dev/null); then
        named=$(printf '%s\n' "$named" | grep -c .)
        [ "$named" -eq 0 ] || finding "$named named network namespace(s) (ip netns list)"
    else
        finding "ip netns list failed: named network namespaces not checked"
    fi
    entries=$(find "$root/run/netns" -mindepth 1 -maxdepth 1 2>/dev/null | grep -c .)
    [ "$entries" -eq 0 ] || finding "$entries entry in /run/netns"
    echo "named=${named:-?} run-netns-entries=$entries"
    # Recorded, not judged (see the header).
    own=$(readlink "$root/proc/1/ns/net" 2>/dev/null)
    for proc in "$root"/proc/[0-9]*; do
        target=$(readlink "$proc/ns/net" 2>/dev/null) || continue
        [ "$target" = "$own" ] || echo "other-netns pid=${proc##*/} $target"
    done
}

check_bpf() {
    local list programs foreign
    if ! command -v bpftool > /dev/null 2>&1; then
        finding "no bpftool: eBPF programs not checked"
        return
    fi
    if ! list=$(bpftool prog list 2>&1 < /dev/null); then
        finding "bpftool prog list failed: eBPF programs not checked"
        return
    fi
    # "ID: TYPE  name NAME  tag …" per program; a program may have no name.
    programs=$(printf '%s\n' "$list" | awk '/^[0-9]+:/ { name = "(unnamed)"; for (i = 3; i < NF; i++) if ($i == "name") name = $(i + 1); print $2, name }')
    # Fail closed: Rocky always has systemd's programs (15 at the facts), so
    # no program line means the output was empty or in another format.
    if [ -z "$programs" ]; then
        finding "bpftool listed no program line: eBPF programs not checked"
        return
    fi
    foreign=$(printf '%s\n' "$programs" | grep -v -e ' sd_' -e '^$')
    printf '%s\n' "$programs" | grep . | sort | uniq -c
    if [ -n "$foreign" ]; then
        while IFS= read -r line; do
            finding "eBPF program that is not systemd's: $line"
        done <<EOF
$foreign
EOF
    else
        echo "$(printf '%s\n' "$programs" | grep -c .) programs, all systemd's"
    fi
}

echo '== time'
date -u
echo '== directories (recorded only)'
find "$root/opt" "$root/run" -mindepth 1 -maxdepth 1 -name 'iormesh*' -exec ls -ld {} + 2>/dev/null | grep . || echo no-iormesh-directory
echo '== processes by command line'
check_command_lines
echo '== processes by cwd and exe'
check_process_paths
echo '== network namespaces'
check_netns
echo '== eBPF programs'
check_bpf
if [ "$findings" -eq 0 ]; then
    echo "iormesh-check: clean"
    exit 0
fi
if [ "$findings" -eq 1 ]; then
    echo "iormesh-check: 1 finding"
else
    echo "iormesh-check: $findings findings"
fi
exit 1
