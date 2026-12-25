#!/usr/bin/env bash
# Explicit lifecycle and separately approved faults for the fixed f3 lab.
# Fault stops are never fencing proof and never target Rocky or the host.
# start-guest0 (NFS7 phase B) starts hfs-test0 alone after its memory check.
# start-rocky and start-lab refuse while an hfs-zq3-* direct-launch VM exists
# (vmm context or process title); test_vms_sh.py exercises the HOST script.
# No action starts anything beside a VM that is not the lab's: since 2026-12-25
# f3 also carries r2, a production k3s node of 12 GiB. Nothing here stops it.
# start-rocky and stop-rocky judge f3 in the text that runs there, right before
# vm(8) is called: a caller's own reading may be minutes old by then (wk5, W2).
# A VM that is just starting, that starts by itself, or that only the kernel
# knows counts as well: `vm list` says Stopped for the first two (X1, X2).
# stop-rocky-stay-down is for the case that Rocky harms another VM on f3: one
# clean stop without a question, and no start after it. No driver uses it.
set -euo pipefail
# This branch acknowledges approval already checked by the plan-bound driver.
# A flag or environment value does not authorize a future run.
if [[ ${1-} == --approved-fault ]]; then
    if [[ $# != 4 || ! $2 =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$ ||
          ! $3 =~ ^hfs-test[012]$ || ! $4 =~ ^(clean|abrupt)$ ||
          ${HFS_LAB_RUN_ID-} != "$2" ||
          ! ${HFS_LAB_PLAN_HASH-} =~ ^[0-9a-f]{64}$ ]]; then
        echo "Fault stop requires an approved run, exact target and mode." >&2
        exit 2
    fi
    # Values are restricted above. Host script takes a run launch lock before
    # checking the private enrollment; it cannot create its own authorization.
    # shellcheck disable=SC2029
    ssh -o BatchMode=yes -o StrictHostKeyChecking=yes \
        -o ConnectTimeout=10 -o ServerAliveInterval=5 \
        -o ServerAliveCountMax=2 f3 \
        "doas -n /bin/sh -s -- '$2' '$3' '$4' '$HFS_LAB_PLAN_HASH'" <<'FAULT_HOST'
set -eu
run=$1 target=$2 mode=$3 plan_hash=$4
root="/var/tmp/hfs-run-$run"
# Approved setup must create root-owned private, real ancestors and enroll the
# live launch. Never source this file, evaluate its contents, or create a lease.
for directory in / /var /var/tmp "$root"; do
    test -d "$directory"
    test ! -L "$directory"
    test "$(stat -f '%u' "$directory")" = 0
done
# /var/tmp is the root-owned system sticky temporary parent. The run root is
# private; only the approved exclusive administrator may alter it in this window.
# FreeBSD %Op preserves special mode bits; %Lp reports only the low permissions.
for directory in / /var; do
    permissions=$(stat -f '%Lp' "$directory")
    test "$((0$permissions & 0022))" -eq 0
done
test "$(stat -f '%u:%Op' /var/tmp)" = 0:41777
test "$(stat -f '%u:%Op' "$root")" = 0:40700
lock="$root/vm-launch.lock"
test -f "$lock"
test ! -L "$lock"
test "$(stat -f '%u:%Op:%l' "$lock")" = 0:100600:1
lock_identity=$(stat -f '%d:%i' "$lock")
# -n refuses a missing file; -k preserves this setup-owned lock after use.
# No run directory or lock is created by the fault path.
lockf -kn -t 0 "$lock" /bin/sh -s -- \
    "$run" "$target" "$mode" "$plan_hash" "$lock_identity" <<'LOCKED_FAULT'
set -eu
run=$1 target=$2 mode=$3 plan_hash=$4 lock_identity=$5
root="/var/tmp/hfs-run-$run"
lock="$root/vm-launch.lock"
# Recheck paths, the exact lock inode and all enrollment while the lock is held.
for directory in / /var /var/tmp "$root"; do
    test -d "$directory"
    test ! -L "$directory"
    test "$(stat -f '%u' "$directory")" = 0
done
for directory in / /var; do
    permissions=$(stat -f '%Lp' "$directory")
    test "$((0$permissions & 0022))" -eq 0
done
test "$(stat -f '%u:%Op' /var/tmp)" = 0:41777
test "$(stat -f '%u:%Op' "$root")" = 0:40700
test -f "$lock"
test ! -L "$lock"
test "$(stat -f '%u:%Op:%l' "$lock")" = 0:100600:1
test "$(stat -f '%d:%i' "$lock")" = "$lock_identity"
lease="$root/$target.vm-enrollment"
test -f "$lease"
test ! -L "$lease"
test "$(stat -f '%u:%Op:%l' "$lease")" = 0:100600:1
# Fixed seven-line data format: run, target, plan hash, UUID, config digest,
# launch PID, exact ps lstart. Additional/missing lines fail closed.
test "$(wc -l < "$lease" | tr -d ' ')" = 7
exec 3< "$lease"
IFS= read -r enrolled_run <&3
IFS= read -r enrolled_target <&3
IFS= read -r enrolled_plan <&3
IFS= read -r enrolled_uuid <&3
IFS= read -r enrolled_config <&3
IFS= read -r enrolled_pid <&3
IFS= read -r enrolled_birth <&3
exec 3<&-
test "$enrolled_run" = "$run"
test "$enrolled_target" = "$target"
test "$enrolled_plan" = "$plan_hash"
case "$enrolled_pid" in ''|*[!0-9]*) exit 2 ;; esac
test "$enrolled_pid" -gt 1
test -n "$enrolled_birth"
test -n "$enrolled_uuid"
config="/zroot/bhyve/homelabfs-lab/$target/$target.conf"
for directory in /zroot /zroot/bhyve /zroot/bhyve/homelabfs-lab \
    "/zroot/bhyve/homelabfs-lab/$target"; do
    test -d "$directory"
    test ! -L "$directory"
done
test -f "$config"
test ! -L "$config"
test "$(stat -f '%u' "$config")" = 0
test "$(sha256 -q "$config")" = "$enrolled_config"
test "$(sysrc -f "$config" -n uuid)" = "$enrolled_uuid"
test "$(sysrc -f "$config" -n memory)" = 2G
# The prepared profile excludes concurrent lifecycle administrators/autostarts.
# This run lock is not the takeover broker's durable launch inhibition guard.
current_pid=$(vm list | awk -v n="$target" '$1==n {gsub(/[()]/,"",$NF);print $NF}')
test "$current_pid" = "$enrolled_pid"
test "$(ps -p "$enrolled_pid" -o lstart=)" = "$enrolled_birth"
test "$(procstat -b "$enrolled_pid" | awk 'NR==2 {print $NF}')" = /usr/sbin/bhyve
# Journal intent before asking vm-bhyve. Ambiguous/failed actions retain it.
intent="$root/$target.vm-fault-started"
test ! -e "$intent"
(umask 077; set -C; printf '%s\n' "$plan_hash" "$mode" > "$intent")
sync
started=$(date +%s)
case "$mode" in
    clean) timeout 10 vm stop "$target" ;;
    # Abrupt synthetic power loss is distinct from approved graceful fencing.
    abrupt) timeout 10 vm poweroff -f "$target" ;;
esac
while :; do
    state=$(vm list | awk -v n="$target" '$1==n {print $NF}')
    if test "$state" = Stopped && test ! -e "/dev/vmm/$target"; then
        printf '{"run":"%s","target":"%s","mode":"%s","stopped":true,"fence_proof":false}\n' \
            "$run" "$target" "$mode"
        exit 0
    fi
    test "$(( $(date +%s) - started ))" -lt 120 || {
        echo 'Bounded guest stop failed; preserve intent and resources.' >&2
        exit 1
    }
    sleep 2
done
LOCKED_FAULT
FAULT_HOST
    exit $?
fi
# NFS7 (task a55, docs/lab/NFS7-window-plan.md section 2, phase B):
# start-guest0 starts hfs-test0 alone; --dry-run start-guest0 runs only its
# admission checks (check-guest0) and prints the command it would run.
if [[ $# == 2 && $1 == --dry-run && $2 == start-guest0 ]]; then
    set -- --approved-action check-guest0
fi
if [[ $# != 2 || $1 != --approved-action ]]; then
    echo "Usage: $0 --approved-action {start-lab|stop-lab|start-rocky|stop-rocky|stop-rocky-stay-down|start-guest0} | --dry-run start-guest0" >&2
    exit 2
fi
case $2 in start-lab|stop-lab|start-rocky|stop-rocky|stop-rocky-stay-down|start-guest0|check-guest0) ;; *) exit 2 ;; esac
# shellcheck disable=SC2029 # action is checked against a fixed allowlist.
ssh -o BatchMode=yes f3 "doas -n /bin/sh -s -- '$2'" <<'HOST'
set -eu
action=$1
# The last word of NAME's row. With $seen set (a start sets it to the list that
# it has just judged) from that list: one more `vm list` before the start would be
# time in which another VM can come up unseen (Y3).
seen=
state() {
    if test -n "$seen"; then printf '%s\n' "$seen"; else vm list; fi | awk -v n="$1" '$1==n {print $NF}'
}
stopped() { test "$(state "$1")" = Stopped; }
# Launch guard of the lab guests (docs/spec/Fence-store.md, "Launch guard"): off,
# or on. Every script that starts one has these lines, and paths_test.go in
# internal/fencebroker/launchguard compares them and finds other launches.
launch_guard=off
start_guest() {
case $launch_guard in
off) vm start "$1" ;;
on) /var/db/homelabfs-fence/bin/hfs-fence launch -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy -name "$1" ;;
*) echo "launch guard: $launch_guard" >&2; exit 1 ;;
esac
}
stop_vm() {
    stopped "$1" && return 0
    vm stop "$1"
    count=0
    until stopped "$1"; do
        count=$((count+1))
        test "$count" -le 60 || { echo "Timed out stopping $1" >&2; exit 1; }
        sleep 2
    done
}
# zq3 plan risk R3: a direct launch boots Rocky's real disk under its own bhyve
# VM named hfs-zq3-<run>, outside vm-bhyve, so `vm list` cannot show it and a
# normal Rocky start would open the same disk concurrently. Both start actions
# therefore inspect the kernel vmm contexts and process titles first. bhyve
# retitles itself `bhyve: <vm>`, or `4: <vm>` when exec'd as /dev/fd/4, so
# titles are split into tokens on blanks and colons. Any hfs-zq3-* token
# refuses (fail closed). Detection only: nothing is stopped, killed or
# destroyed; the run's own cleanup must end it first.
refuse_zq3_launch() {
    zq3_contexts=
    # devfs creates /dev/vmm only while some vmm context exists. A failing ls
    # or ps aborts under set -e instead of reading as "nothing found".
    if test -e /dev/vmm; then
        vmm_names=$(ls /dev/vmm)
        zq3_contexts=$(printf '%s\n' "$vmm_names" |
            awk '/^hfs-zq3-/ {printf "%s ", $0}')
    fi
    # Snapshot ps before filtering so the filter never inspects itself.
    process_lines=$(ps -ax -ww -o pid= -o args=)
    zq3_processes=$(printf '%s\n' "$process_lines" | awk -F '[ \t:]+' '
        {for (i = 1; i <= NF; i++) if ($i ~ /^hfs-zq3-/) {print; next}}')
    test -z "$zq3_contexts" && test -z "$zq3_processes" && return 0
    echo "Refusing $action: an hfs-zq3 direct-launch VM may hold Rocky's disk (zq3 plan risk R3)." >&2
    test -z "$zq3_contexts" || echo "vmm contexts: $zq3_contexts" >&2
    test -z "$zq3_processes" || printf 'processes:\n%s\n' "$zq3_processes" >&2
    echo 'Nothing was stopped or killed; let the zq3 run exit and clean up first.' >&2
    exit 1
}
# available_bytes: section 2 of the NFS7 plan: free and inactive pages plus
# the ARC above its floor (ZFS gives that back under pressure).
available_bytes() {
    pagesize=$(sysctl -n hw.pagesize)
    free=$(sysctl -n vm.stats.vm.v_free_count)
    inactive=$(sysctl -n vm.stats.vm.v_inactive_count)
    arc=$(sysctl -n kstat.zfs.misc.arcstats.size)
    arc_min=$(sysctl -n kstat.zfs.misc.arcstats.c_min)
    for value in "$pagesize" "$free" "$inactive" "$arc" "$arc_min"; do
        case "$value" in ''|*[!0-9]*) echo 'Unavailable current memory evidence.' >&2; exit 1 ;; esac
    done
    above=$((arc - arc_min))
    test "$above" -gt 0 || above=0
    echo $(( (free + inactive) * pagesize + above ))
}
# vm_processes: "NAME PID" of every process on stdin (ps -o pid=,args=) that is a
# VM or makes one: `vm start|_run|restart|install NAME`, also with vm-bhyve's own
# options before the verb; a loader or bhyve of NAME; the launch guard that waits
# for NAME (Go takes -name N, -name=N and both with two dashes).
# `bhyve: system.pwd` and the like are bhyve's own helpers beside each guest, the
# names of helperName in internal/vmproc: no VM (Y1).
vm_processes() {
    awk '
        function say(name) {if (name!="") print name, $1}
        {for (i=2; i<=NF; i++) {
            word=$i; sub(/^.*\//, "", word)
            if (word=="vm") {
                v=i+1; while (v<=NF && $v ~ /^-/) v++
                if ($v=="startall") {say("startall"); next}
                if ($v ~ /^(start|_run|restart|install)$/) {
                    for (k=v+1; k<=NF; k++) if ($k !~ /^-/) say($k)
                    next
                }
            }
            if (word=="hfs-fence" && $(i+1)=="launch") {
                for (k=i+2; k<=NF; k++) {
                    if ($k ~ /^--?name$/) say($(k+1))
                    if ($k ~ /^--?name=/) {name=$k; sub(/^[^=]*=/, "", name); say(name)}
                }
                next
            }
            if (word=="bhyve:") {if ($(i+1) !~ /^(system\..*|zygote|casper)$/) say($(i+1)); next}
            if (word ~ /^bhyve(load)?$/ && (i==2 || $i ~ /^\/usr\/sbin\//)) {say($NF); next}
        }}'
}
# find_beside "NAME ...": every VM on f3 but these, in $beside; empty if none.
# `vm list` alone is not enough: it says Stopped while `vm start` works and until
# the loader runs, and it knows no bhyve that has no configuration. So three
# readings, each whole before it is judged (a failure ends the script, set -e):
# - the inventory: a last word other than Stopped, whatever the name; or, for a VM
#   that is not the lab's, Yes under AUTO: r2 starts by itself, so Rocky would
#   meet it later. A list whose first line is no header is not understood.
# - the kernel's contexts. devfs has /dev/vmm only while there is one.
# - the processes (vm_processes).
find_beside() {
    inventory=$(vm list)
    contexts=
    if test -e /dev/vmm; then contexts=$(ls /dev/vmm); fi
    process_lines=$(ps -ax -ww -o pid= -o args=)
    beside=$(printf '%s\n' "$inventory" | awk -v own=" $1 " '
        NR==1 {if ($1!="NAME") printf "(vm list has no header) "; next}
        !NF || index(own, " " $1 " ") {next}
        $NF!="Stopped" {printf "%s ", $1; next}
        $1 !~ /^(rocky|hfs-test[012])$/ {for (i=2; i<NF; i++) if ($i=="Yes") {printf "%s (starts by itself) ", $1; next}}')
    beside=$beside$(printf '%s\n' "$contexts" | awk -v own=" $1 " '
        NF && !index(own, " " $0 " ") {printf "%s (vmm context) ", $0}')
    beside=$beside$(printf '%s\n' "$process_lines" | vm_processes | awk -v own=" $1 " '
        !index(own, " " $1 " ") {printf "%s (process %s) ", $1, $2}')
}
# Rocky has 12 GiB of f3's 16, so it runs beside no other VM: not beside a lab
# guest, and not beside r2 (production, 12 GiB). An inventory that has no row of
# Rocky, or two, refuses too.
refuse_beside_rocky() {
    find_beside rocky
    known=$(printf '%s\n' "$inventory" | awk 'NR>1 && $1=="rocky" {print $1}')
    test -z "$beside" && test "$known" = rocky && return 0
    test "$known" = rocky || beside="${beside}(vm list has no row of rocky)"
    echo "Refusing $action: not stopped: $beside" >&2
    echo "Nothing was started or stopped. A VM that is not the lab's (r2 is production) is never stopped for Rocky." >&2
    case "$inventory" in *Locked*)
        echo 'A VM is Locked. If it is not just starting (look for its process), a crash of f3 left the lock: a person clears it.' >&2 ;;
    esac
    rocky_later
}
# Rocky is not Stopped: running or on its way is what was asked for. Any other
# word (Locked after a crash of f3) is said, for nothing was started (X5).
rocky_is_up() {
    row=$(printf '%s\n' "$inventory" | awk '$1=="rocky"')
    case "$row" in *' Running'*|*' Bootloader'*) return 0 ;; esac
    echo "Refusing $action: Rocky is neither Stopped nor running: $row" >&2
    echo 'Nothing was started or stopped. Locked: look for a process of Rocky first, it may be starting. A lock that a crash of f3 left is cleared by a person.' >&2
    exit 1
}
# The lab guests run beside each other and nothing else. Asked again before each
# of them: another VM may come up while the first one starts.
refuse_beside_lab() {
    find_beside 'hfs-test0 hfs-test1 hfs-test2'
    test -n "$beside" || return 0
    echo "Another VM runs or starts (r2 is production): the lab guests are not started beside it: $beside" >&2
    exit 1
}
# rocky_later: the end of a refusal. It is no lock: nothing was noted down, and
# the same command judges anew each time. A run that owes Rocky's start says so.
rocky_later() {
    if stopped rocky; then
        echo 'Rocky stays stopped. Once that is over, give the same command again (a run that was cut off: its own command): it starts Rocky then.' >&2
    else
        echo 'Rocky is left as it is. Once that is over, give the same command again.' >&2
    fi
    exit 1
}
# read_swap: the KiB of swap in use, in $swap_kib; empty if swapinfo fails or
# says nothing, which is no zero.
read_swap() {
    swap_lines=$(swapinfo -k) || swap_lines=
    swap_kib=$(printf '%s\n' "$swap_lines" | awk 'NR==1 && $1=="Device" {head=1} NR>1 {used+=$3} END {if (head) printf "%d", used}')
}
# Swap in use: Rocky would not be started again (below), so it is not stopped
# either.
refuse_swap() {
    read_swap
    test "$swap_kib" != 0 || return 0
    echo "Refusing $action: f3 has ${swap_kib:-an unknown number of} KiB of swap in use, it must be 0." >&2
    echo 'f3 may keep pages there for good: with memory free, a person takes them back by swapoff and swapon of the swap device.' >&2
    rocky_later
}
# The memory rule of the NFS7 plan, section 2, phase C: swap 0 and 13 GiB
# available (Rocky's 12 and 1 for its bhyve and f3).
admit_rocky_memory() {
    refuse_swap
    available=$(available_bytes)
    test "$available" -lt 13958643712 || { echo "admitted: available $available bytes"; return 0; }
    echo "Refusing $action: available $available bytes < 13 GiB (Rocky's 12 GiB and 1 GiB)." >&2
    echo 'The ZFS cache gives memory back slowly: some minutes may be enough.' >&2
    rocky_later
}
refuse_guest0() {
    echo "Refusing $action: $*" >&2
    echo 'Nothing was started.' >&2
    exit 1
}
refuse_beside_guest0() {
    find_beside hfs-test0
    test -z "$beside" || refuse_guest0 "another VM runs or starts: $beside"
}
# rocky_is_starting: `vm list` says Stopped, but a process or a context of Rocky
# is there. Without an answer of ps or ls it is not known, and that is no reason
# to withhold a stop.
rocky_is_starting() {
    stopped rocky || return 1
    if test -e /dev/vmm/rocky; then return 0; fi
    test -n "$(ps -ax -ww -o pid= -o args= | vm_processes | awk '$1=="rocky"')"
}
# Phase B admission: hfs-test0 alone, Rocky and every other VM stopped, no
# other vmm context, swap 0, config memory 2G, available >= 6 GiB.
admit_guest0() {
    refuse_zq3_launch
    for other in rocky freebsd hfs-test1 hfs-test2; do
        stopped "$other" || refuse_guest0 "$other is not stopped (phase B runs hfs-test0 alone)"
    done
    refuse_beside_guest0
    read_swap
    test "$swap_kib" = 0 || refuse_guest0 "swap is in use (${swap_kib:-an unknown number of} KiB)"
    test "$(sysrc -f /zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf -n memory)" = 2G ||
        refuse_guest0 'hfs-test0 config memory is not 2G'
    available=$(available_bytes)
    test "$available" -ge 6442450944 ||
        refuse_guest0 "available $available bytes < 6 GiB (2 GiB guest + 4 GiB host)"
    echo "admitted: available $available bytes"
}
case "$action" in
    check-guest0)
        admit_guest0
        echo 'would run: vm start hfs-test0'
        ;;
    start-guest0)
        admit_guest0
        refuse_beside_guest0
        seen=$inventory
        if stopped hfs-test0; then start_guest hfs-test0; fi
        ;;
    stop-rocky)
        # Not stopped where it could not be started again. The 13 GiB are the
        # caller's to project: they can be read only after the stop.
        stopped rocky || { refuse_beside_rocky; refuse_swap; }
        stop_vm rocky
        ;;
    stop-rocky-stay-down)
        # Asks for no other VM, no swap and no memory: beside r2, or with f3
        # swapping, this clean stop is what helps. Never a kill.
        # A Rocky that is just starting reads as Stopped and would come up after
        # "nothing to stop" (Y5).
        if rocky_is_starting; then
            echo 'Rocky is starting: vm list still says Stopped, but a process or a vmm context of it is there. Nothing was stopped. Give the command again.' >&2
            exit 1
        fi
        echo 'Rocky is being shut down cleanly, and nothing starts it after that. start-rocky judges f3 by its own rules later.'
        echo "If a mount is pinned (nfs7-rocky.sh pin-check), the shutdown may not end in 120 s; nothing is forced then."
        stop_vm rocky
        ;;
    stop-lab) for i in 0 1 2; do stop_vm "hfs-test$i"; done ;;
    start-rocky)
        refuse_zq3_launch
        refuse_beside_rocky
        for i in 0 1 2; do
            stopped "hfs-test$i" || { echo "Refusing $action: hfs-test$i is not known as Stopped. Nothing was started." >&2; exit 1; }
        done
        if stopped rocky; then
            admit_rocky_memory
            refuse_beside_rocky
            seen=$inventory
            # One line, as the launch inventory knows it (docs/spec/Fence-store.md).
            if stopped rocky; then vm start rocky; fi
        else
            rocky_is_up
        fi
        ;;
    start-lab)
        # The lab guests do not use Rocky's disk, but a live zq3 child means
        # its critical window is still open, and the vm-bhyve inventory checks
        # below cannot see that 6 GiB bhyve VM.
        refuse_zq3_launch
        stopped rocky || { echo 'Stop Rocky in an approved window first.' >&2; exit 1; }
        stopped freebsd || { echo 'Other FreeBSD VM is running; reassess memory.' >&2; exit 1; }
        refuse_beside_lab
        # Fixed profile: 6 GiB guests plus at least 4 GiB host/overhead.
        test "$(sysctl -n hw.physmem)" -ge 10737418240
        read_swap
        test "$swap_kib" = 0 || { echo "f3 has ${swap_kib:-an unknown number of} KiB of swap in use, it must be 0." >&2; exit 1; }
        # Preflight may inspect Rocky while it still occupies RAM. Actual
        # guest-start admission must use available memory after its clean stop.
        memory_pagesize=$(sysctl -n hw.pagesize)
        memory_free=$(sysctl -n vm.stats.vm.v_free_count)
        memory_inactive=$(sysctl -n vm.stats.vm.v_inactive_count)
        for memory_value in "$memory_pagesize" "$memory_free" "$memory_inactive"; do
            case "$memory_value" in
                ''|*[!0-9]*) echo 'Unavailable current memory evidence.' >&2; exit 1 ;;
            esac
        done
        test "$memory_pagesize" -gt 0
        memory_available=$(( (memory_free + memory_inactive) * memory_pagesize ))
        test "$memory_available" -ge 10737418240 || {
            echo 'Insufficient current free+inactive memory for 6 GiB lab + 4 GiB host.' >&2
            exit 1
        }
        for i in 0 1 2; do
            config="/zroot/bhyve/homelabfs-lab/hfs-test$i/hfs-test$i.conf"
            test "$(sysrc -f "$config" -n memory)" = 2G
        done
        for i in 0 1 2; do
            refuse_beside_lab
            seen=$inventory
            if stopped "hfs-test$i"; then start_guest "hfs-test$i"; fi
        done
        ;;
esac
vm list
HOST
