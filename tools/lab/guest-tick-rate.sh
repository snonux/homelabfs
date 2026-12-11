#!/bin/sh
# Measure how fast the kernel's tick counter (jiffies) runs against
# CLOCK_MONOTONIC (task fv4). Runs as root inside the zq3 test guest (Rocky 9
# with the 6.1.190-hfs-xz3 kernel); needs only sh, awk, sleep and, for the
# `times` source, the guest's python3. It reads /proc and /sys and changes
# nothing.
#
# Why: the guest's hfs deadlines are counted in jiffies (`jiffies + 30 * HZ`).
# In zq3-r29 every such 30 s window took 39-43 s, so jiffies seemed to run at
# about 75 % of CONFIG_HZ under bhyve (ev4, inferred). This tool measures it.
#
# It takes two samples of a tick counter, INTERVAL seconds apart, and prints
# one result line, then `#` context lines (config, clocksource, tick devices):
#
#   guest-tick-rate/1 source=times clock=clock_gettime interval_s=60.004
#     jiffies_delta=11251 hz=250 hz_from=boot-config ticks_per_s=187.504
#     ratio=0.7500 verdict=slow clocksource=hpet t0_ns=… t1_ns=… c0=… c1=…
#     unit_hz=100 cpu0_ticks_per_s=187.6 loc0_per_s=187.5      (one line)
#
# verdict: ok when ratio is within 0.98..1.02, else slow or fast.
#
# Tick counter sources (-s, default auto = the first that is available):
#   timer_list  the "jiffies: N" line of /proc/timer_list, paired with the
#               "now at N nsecs" line (ktime_get, CLOCK_MONOTONIC) of the same
#               read. The kernel prints that line only with CONFIG_TICK_ONESHOT
#               (NO_HZ or HIGH_RES_TIMERS). The zq3 candidate config has
#               neither, so this source is absent there.
#   times       times(2)'s return value, which is jiffies_64 scaled to USER_HZ
#               (kernel/sys.c), read by python3 in the same process as
#               clock_gettime(CLOCK_MONOTONIC). This is the source on the
#               candidate kernel: jiffies itself, at 10 ms resolution.
#   stat        the sum of cpu0's times in /proc/stat. With
#               CONFIG_TICK_CPU_ACCOUNTING each tick on a CPU adds one tick
#               there, so this counts cpu0's ticks, not jiffies: jiffies are
#               advanced by one CPU's tick only (normally the boot CPU).
# /proc/sched_debug is no source on 6.1: it moved to debugfs in 5.13 and the
# candidate has no CONFIG_DEBUG_FS.
#
# cpu0_ticks_per_s (from /proc/stat) and loc0_per_s (cpu0's local timer
# interrupts, /proc/interrupts LOC) are cross-checks: on a periodic kernel
# both should equal ticks_per_s. "-" means not available.
#
# HZ comes from /boot/config-$(uname -r), else /proc/config.gz, else -z HZ.
#
# -r ROOT [-R ROOT2] read the two samples from saved file trees (ROOT/proc/…,
# ROOT/boot/…, ROOT/sys/…, and ROOT/clock_ticks holding "NS TICKS" for the
# times source) instead of the live system; use -i 0 then (no sleep).
#
# -c FIRST LAST joins two saved outputs of the same boot: it prints the rate
# from FIRST's first sample to LAST's second sample, e.g. across T1 to T5.
#
# Exit status: 0 a result line was printed (whatever the verdict), 1 the rate
# could not be measured, 2 usage.
set -eu

VERSION=guest-tick-rate/1
interval=60
hz_arg=
source=auto
root=
root2=
root2_set=0
compare=0

usage() {
    echo "Usage: $0 [-i SECONDS] [-z HZ] [-s auto|timer_list|times|stat] [-r ROOT [-R ROOT2]]" >&2
    echo "       $0 -c FIRST_OUTPUT LAST_OUTPUT" >&2
    exit 2
}

fail() {
    echo "guest-tick-rate: $*" >&2
    exit 1
}

# timer_list_fields ROOT: "NOW_NS JIFFIES" from one read of /proc/timer_list;
# "-" for a value the file does not show (or when it is not readable: 0400).
# The values are printed as read, never converted, so no awk rounds them.
timer_list_fields() {
    [ -r "$1/proc/timer_list" ] || { echo "- -"; return 0; }
    awk '/^now at [0-9]+ nsecs/ && now == "" { now = $3 }
         /^jiffies: [0-9]+/ && j == "" { j = $2 }
         END { print (now == "" ? "-" : now), (j == "" ? "-" : j) }' "$1/proc/timer_list"
}

# uptime_ns ROOT: /proc/uptime in ns (CLOCK_BOOTTIME, 10 ms steps; equal to
# CLOCK_MONOTONIC's rate while the guest never suspends), or "-".
uptime_ns() {
    [ -r "$1/proc/uptime" ] || { echo "-"; return 0; }
    awk '{ printf "%.0f\n", $1 * 1000000000; exit }' "$1/proc/uptime"
}

python_bin() {
    if command -v python3 > /dev/null 2>&1; then
        command -v python3
    elif [ -x /usr/libexec/platform-python ]; then
        echo /usr/libexec/platform-python
    fi
}

# times_fields ROOT: "MONOTONIC_NS CLOCK_TICKS" or "- -". Live, one python
# process reads both, so the pair is at most microseconds apart.
times_fields() {
    if [ -n "$1" ]; then
        if [ -r "$1/clock_ticks" ]; then cat "$1/clock_ticks"; else echo "- -"; fi
        return 0
    fi
    py=$(python_bin)
    [ -n "$py" ] || { echo "- -"; return 0; }
    "$py" -I -c 'import os, time
print(time.clock_gettime_ns(time.CLOCK_MONOTONIC), round(os.times()[4] * os.sysconf("SC_CLK_TCK")))' 2> /dev/null || echo "- -"
}

# cpu0_ticks ROOT: cpu0's user+nice+system+idle+iowait+irq+softirq+steal in
# USER_HZ (guest time is already part of user and nice), or "-".
cpu0_ticks() {
    [ -r "$1/proc/stat" ] || { echo "-"; return 0; }
    awk '$1 == "cpu0" { printf "%.0f\n", $2 + $3 + $4 + $5 + $6 + $7 + $8 + $9; found = 1; exit }
         END { if (!found) print "-" }' "$1/proc/stat"
}

# cpu0_loc ROOT: cpu0's local timer interrupt count, or "-".
cpu0_loc() {
    [ -r "$1/proc/interrupts" ] || { echo "-"; return 0; }
    awk '$1 == "LOC:" { print $2; found = 1; exit } END { if (!found) print "-" }' "$1/proc/interrupts"
}

# pick_source ROOT: the first available tick counter source (auto).
pick_source() {
    # shellcheck disable=SC2046 # two words on purpose
    set -- "$1" $(timer_list_fields "$1")
    if [ "$3" != - ]; then echo timer_list; return 0; fi
    # shellcheck disable=SC2046
    set -- "$1" $(times_fields "$1")
    if [ "$3" != - ]; then echo times; return 0; fi
    echo stat
}

# sample ROOT: "NS COUNTER CPU0_TICKS CPU0_LOC CLOCK" for $source. The clock
# and the counter are read as close together as the source allows.
sample() {
    s_root=$1
    s_stat=$(cpu0_ticks "$s_root")
    s_loc=$(cpu0_loc "$s_root")
    # shellcheck disable=SC2046
    set -- $(timer_list_fields "$s_root")
    s_ns=$1
    s_jiffies=$2
    s_clock=timer_list
    case $source in
        timer_list) s_counter=$s_jiffies ;;
        stat) s_counter=$s_stat ;;
        times)
            # shellcheck disable=SC2046
            set -- $(times_fields "$s_root")
            s_ns=$1
            s_counter=$2
            s_clock=clock_gettime
            ;;
    esac
    if [ "$s_ns" = - ] && [ "$source" != times ]; then
        s_ns=$(uptime_ns "$s_root")
        s_clock=uptime
    fi
    echo "$s_ns $s_counter $s_stat $s_loc $s_clock"
}

# config_lines ROOT: "FROM" on the first line, then the tick lines of the
# kernel config; FROM is boot-config, proc-config or none.
config_lines() {
    c_pattern='^(# )?CONFIG_(HZ|HZ_PERIODIC|NO_HZ|NO_HZ_IDLE|NO_HZ_FULL|HIGH_RES_TIMERS|TICK_ONESHOT)[= ]'
    c_boot="$1/boot/config-$(uname -r)"
    if [ -r "$c_boot" ]; then
        echo boot-config
        grep -E "$c_pattern" "$c_boot" || true
    elif [ -r "$1/proc/config.gz" ]; then
        echo proc-config
        gzip -dc "$1/proc/config.gz" | grep -E "$c_pattern" || true
    else
        echo none
    fi
}

# result_line T0 C0 T1 C1 UNIT HZ STAT0 STAT1 LOC0 LOC1 CLK_TCK: the numbers
# of the result line, or exit 1 when the samples give no rate.
result_numbers() {
    awk -v t0="$1" -v c0="$2" -v t1="$3" -v c1="$4" -v unit="$5" -v hz="$6" \
        -v s0="$7" -v s1="$8" -v l0="$9" -v l1="${10}" -v tck="${11}" 'BEGIN {
        dt = (t1 - t0) / 1000000000
        if (dt <= 0 || c1 < c0 || unit <= 0 || hz <= 0) exit 1
        delta = (c1 - c0) * hz / unit
        rate = delta / dt
        ratio = rate / hz
        verdict = ratio < 0.98 ? "slow" : (ratio > 1.02 ? "fast" : "ok")
        cpu0 = (s0 == "-" || s1 == "-") ? "-" : sprintf("%.1f", (s1 - s0) * hz / tck / dt)
        loc0 = (l0 == "-" || l1 == "-") ? "-" : sprintf("%.1f", (l1 - l0) / dt)
        printf "interval_s=%.3f jiffies_delta=%.0f ticks_per_s=%.3f ratio=%.4f verdict=%s %s %s\n",
            dt, delta, rate, ratio, verdict, cpu0, loc0
    }'
}

# tick_context ROOT: `#` lines naming the tick devices and timer modes, since
# a bad clock event device or clocksource under bhyve is the likely cause.
tick_context() {
    [ -r "$1/proc/timer_list" ] || { echo "# tick-devices unreadable (needs root)"; return 0; }
    awk '/^Tick Device: mode:/ { mode = $4 }
         /^Broadcast device/ { cpu = "broadcast" }
         /^Per CPU device:/ { cpu = $4 }
         /^Clock Event Device:/ { dev = $4 }
         /^ event_handler:/ { print "# tick-device cpu=" cpu " mode=" mode " device=" dev " handler=" $2 }
         /^cpu: [0-9]+/ { percpu = $2 }
         /^  \.(hres_active|nohz_mode) *:/ { extra = extra " cpu" percpu "." substr($1, 2) "=" $NF }
         END { if (extra != "") print "# tick-sched" extra }' "$1/proc/timer_list"
}

measure() {
    case $interval in '' | *[!0-9.]* | *.*.*) usage ;; esac
    [ "$root2_set" = 1 ] || root2=$root
    cfg=$(config_lines "$root")
    cfg_from=$(echo "$cfg" | head -n 1)
    hz_from=$cfg_from
    hz=$(echo "$cfg" | sed -n 's/^CONFIG_HZ=\([0-9][0-9]*\)$/\1/p' | head -n 1)
    if [ -z "$hz" ]; then
        hz=$hz_arg
        hz_from=argument
    fi
    case $hz in '' | *[!0-9]* | 0*) fail "no CONFIG_HZ in /boot/config-$(uname -r) or /proc/config.gz; pass -z HZ" ;; esac
    [ "$source" != auto ] || source=$(pick_source "$root")
    tck=$(getconf CLK_TCK 2> /dev/null || echo 100)
    unit=$tck
    [ "$source" != timer_list ] || unit=$hz

    # shellcheck disable=SC2046
    set -- $(sample "$root")
    t0=$1 c0=$2 stat0=$3 loc0=$4 clock=$5
    [ "$t0" != - ] && [ "$c0" != - ] || fail "source $source gives no sample (root? python3?)"
    [ "$interval" = 0 ] || sleep "$interval"
    # shellcheck disable=SC2046
    set -- $(sample "$root2")
    t1=$1 c1=$2 stat1=$3 loc1=$4
    [ "$t1" != - ] && [ "$c1" != - ] || fail "source $source gave no second sample"

    numbers=$(result_numbers "$t0" "$c0" "$t1" "$c1" "$unit" "$hz" "$stat0" "$stat1" "$loc0" "$loc1" "$tck") ||
        fail "samples give no rate (t0=$t0 t1=$t1 c0=$c0 c1=$c1)"
    cs_dir="$root2/sys/devices/system/clocksource/clocksource0"
    clocksource=$(cat "$cs_dir/current_clocksource" 2> /dev/null || echo unknown)
    echo "$VERSION source=$source clock=$clock ${numbers% * *} hz=$hz hz_from=$hz_from clocksource=$clocksource" \
        "t0_ns=$t0 t1_ns=$t1 c0=$c0 c1=$c1 unit_hz=$unit" \
        "cpu0_ticks_per_s=$(echo "$numbers" | awk '{ print $(NF - 1) }') loc0_per_s=${numbers##* }"
    echo "# kernel $(uname -r) config=$cfg_from$(echo "$cfg" | sed -n '2,$p' |
        sed -e 's/^# \(CONFIG_[A-Z_]*\) is not set$/\1=n/' | awk '{ printf " %s", $0 }')"
    echo "# clocksource current=$clocksource available=$(cat "$cs_dir/available_clocksource" 2> /dev/null || echo unknown)"
    tick_context "$root2"
}

# field FILE KEY: KEY's value in FILE's result line, or nothing.
field() {
    awk -v version="$VERSION" -v key="$2" '$1 == version {
        for (i = 2; i <= NF; i++) { n = index($i, "="); if (substr($i, 1, n - 1) == key) value = substr($i, n + 1) }
    } END { print value }' "$1"
}

# join_outputs FIRST LAST: the rate from FIRST's first sample to LAST's second
# one. Both must be of one boot and use the same source, clock and HZ.
join_outputs() {
    for key in source clock hz unit_hz; do
        [ -n "$(field "$1" "$key")" ] || fail "$1 has no result line with $key"
        [ "$(field "$1" "$key")" = "$(field "$2" "$key")" ] || fail "the two outputs differ in $key"
    done
    hz=$(field "$1" hz)
    numbers=$(result_numbers "$(field "$1" t0_ns)" "$(field "$1" c0)" "$(field "$2" t1_ns)" "$(field "$2" c1)" \
        "$(field "$1" unit_hz)" "$hz" - - - - 100) || fail "the two outputs give no rate (another boot, or LAST before FIRST?)"
    echo "$VERSION source=$(field "$1" source) clock=$(field "$1" clock) ${numbers% * *} hz=$hz hz_from=joined" \
        "clocksource=$(field "$2" clocksource) t0_ns=$(field "$1" t0_ns) t1_ns=$(field "$2" t1_ns)" \
        "c0=$(field "$1" c0) c1=$(field "$2" c1) unit_hz=$(field "$1" unit_hz) cpu0_ticks_per_s=- loc0_per_s=-"
}

while getopts i:z:s:r:R:c option; do
    case $option in
        i) interval=$OPTARG ;;
        z) hz_arg=$OPTARG ;;
        s) source=$OPTARG ;;
        r) root=$OPTARG ;;
        R) root2=$OPTARG root2_set=1 ;;
        c) compare=1 ;;
        *) usage ;;
    esac
done
shift $((OPTIND - 1))
case $source in auto | timer_list | times | stat) ;; *) usage ;; esac
if [ "$compare" = 1 ]; then
    [ $# = 2 ] && [ -r "$1" ] && [ -r "$2" ] || usage
    join_outputs "$1" "$2"
else
    [ $# = 0 ] || usage
    measure
fi
