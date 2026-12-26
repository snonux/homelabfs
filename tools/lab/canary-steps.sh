# shellcheck shell=bash
# canary-steps.sh (task tk5, CN5): prepare, cleanup and kept of canary-window.sh,
# which sources it. docs/design/Canary-plan/04-driver.md says what they do and
# the defaults taken. It never ran on a host: every answer in its tests is
# played, or comes from a model.
#
# Rules of every step here:
# - The journal first: "intent NAME" is on the disk before the first call of a
#   step, "result NAME rc=N" after it. A line that cannot be written stops.
# - A changing call is made once. One that the time limit ended, or that ssh
#   lost, is "not known": the journal says so, nothing more is started, and the
#   one command that goes on is cleanup, which first looks whether it still runs.
# - An answer counts only with its own last line.
# - cleanup undoes only what the journal names, in reverse, by the tools' own
#   undo (each proves by its journal that a thing is this run's) and, for files,
#   by name and SHA-256, never by a pattern. It can be started again after a
#   kill at any step. Nothing of f3's or Rocky's own configuration is touched,
#   and no VM is stopped or started.
# - prepare ends before the daemon's first start: a daemon needs a heartbeat
#   every 30 s, and the watcher that gives it is CN7's.

CVOL=canary # the one volume of a canary (VOL is the gate's)
DS_PARENT=zroot/hfs-canary
SNAP_S=${CANARY_SNAP_S:-660} # more than one interval of the snapshot job (10 min)
STEPS='' RD='' RD_WHY='' NOT_KNOWN='' KEPT_WHY='' BACK=''
PARTS=() CLIENT_LINES=()
# The steps that this file writes and can undo. Any other name in the journal is
# a later task's (smoke, restart, ...): cleanup then undoes nothing.
KNOWN_STEPS='^(dataset|stage-f3|jail|net|stage-rocky|vol canary|daemon|watcher|daemon-stop|watcher-stop|watcher-finish|take|end-volume|F[123](-[a-z-]+)?|(smoke|load|unload)-[a-z-]+|rocky-stopped|rocky-started|undo-[a-z0-9-]+)$'

# The texts that run on a host. Each begins with its name and ROOT=, which is
# empty on a host (the tests set it, as for canary-dataset.sh), and ends with a
# mark. RUN and LIST are filled in by text_of: a run name has only plain characters.
# shellcheck disable=SC2016 # the hosts' sh expands them
T_HEAD='ROOT=
sum() { sha256 -q "$1" 2>/dev/null || sha256sum "$1" | cut -d" " -f1; }
cd "$ROOT/var/tmp" || { echo "FAILED cd /var/tmp"; exit 1; }
'
# shellcheck disable=SC2016
T_STATE_F3='echo "== vms"; v=$(vm list) || v="FAILED vm list"; printf "%s\n" "$v" | sed "s/ ([0-9]*)$//"
echo "== datasets"; zfs list -H -o name,guid -t filesystem,volume || echo "FAILED zfs list"
echo "== listeners"; s=$(sockstat -46l) || s="FAILED sockstat"; printf "%s\n" "$s" | awk "/^FAILED/ || \$5 ~ /^tcp/ {print \$2, \$5, \$6}" | sort -u
echo "== interfaces"; i=$(ifconfig -l) || i="FAILED ifconfig"; printf "%s\n" $i | sort
echo "== pf rules"; pfctl -sr || echo "FAILED pfctl"
echo "== jails"; jls name || echo "FAILED jls"
'
# Left out of the comparison, because it comes and goes by itself (D4 of the
# second review of tk5; decided by Paul, 2026-12-25):
# - Rocky: every transient unit, but one with a name of ours (hfs, homelabfs,
#   canary), so that a unit that we left behind is still seen. Each read is an
#   ssh login whose own session is in the list (seen on the real Rocky:
#   session-102.scope, then session-104.scope), and Rocky runs a cluster whose
#   pods' scopes and run-*.scope come and go. Whatever of ours ever starts a
#   transient unit must give it such a name.
# - f3: sockets that are not TCP: an unconnected UDP socket gets a new port at
#   each restart of its service. The run's own listener is TCP.
# - Rocky: the UUID of a connection that NetworkManager holds in memory only (its
#   file is below /run, or it has none), for F3 restarts Rocky: it finds lo, wg0
#   (wg-quick) or a cluster's bridge there and gives each a new UUID at every
#   boot (trial 3 on the pair: lo; the lab's Rocky in the evidence of nfs7: lo
#   and wg0). Its name and type count, and every other connection by its UUID.
#   The lists are sorted: their order is the boot's.
# shellcheck disable=SC2016
T_STATE_ROCKY='echo "== connections"; c=$(nmcli -t -f NAME,UUID,TYPE,FILENAME connection show) || c="FAILED nmcli"; printf "%s\n" "$c" | sed -E "/^FAILED/b; s/\\\\:/%3A/g; s/:[^:]*:([^:]*):(\/run\/[^:]*)?\$/ (\1)/; t; s/:[^:]*:[^:]*\$//" | sort
echo "== tables"; t=$(nft list tables) || t="FAILED nft"; printf "%s\n" "$t" | sort
echo "== unit files"; u=$(systemctl list-unit-files --no-legend --no-pager) || u="FAILED systemctl"; printf "%s\n" "$u" | awk "\$2 != \"transient\" || \$1 ~ /hfs|homelabfs|canary/" | sort
'
# The folder hfs-nfs7-keep itself is not named, only what is in it: it is every
# run's, the first run on a new host makes it, and nobody takes it away.
# shellcheck disable=SC2016
T_VAR_TMP='echo "== var tmp"; for d in hfs-nfs7-* hfs-nfs7-keep/*; do if [ "$d" = hfs-nfs7-keep ] && [ -d "$d" ] && [ ! -L "$d" ]; then continue; fi; if [ -e "$d" ] || [ -L "$d" ]; then echo "$d"; fi; done
echo "== end"'
# shellcheck disable=SC2016
T_CALLS='echo "== calls"; p=$(ps -ax -ww -o pid= -o args=) || p="FAILED ps"
printf "%s\n" "$p" | grep -E "^FAILED|--run RUN( |\$)|hfs-nfs7-RUN([/ ]|\$)|zfs (create|destroy|mount|unmount|set|rename) .*hfs-canary" | grep -Ev "nfs7-serve\.sh deadman --run RUN | nfs-serve --config | nfs7-life |canary-watch\.sh run --run RUN |/bin/nfs7-serve\.sh status --run RUN " || true
echo "== end"'
T_DATASETS='zfs list -H -o name,guid -t filesystem,volume || echo "FAILED zfs list"
echo "== end"'
# shellcheck disable=SC2016
T_SUMS='for f in LIST; do if [ -f "$f" ] && [ ! -L "$f" ]; then echo "$f $(sum "$f")"; else echo "$f absent"; fi; done
echo "== end"'
# shellcheck disable=SC2016
T_VOLUME='v=hfs-nfs7-RUN/LIST
if [ ! -e "$v" ] && [ ! -L "$v" ]; then echo "VOLUME absent"; elif [ -d "$v" ] && [ ! -L "$v" ]; then
	n=0; for l in "$v"/life-*; do if [ -e "$l" ]; then n=$((n + 1)); fi; done
	echo "VOLUME present lives=$n failed=$([ -e "$v/FAILED" ] && echo yes || echo no)"
else echo "VOLUME odd"; fi
echo "== end"'
# shellcheck disable=SC2016
T_FETCH='for f in LIST; do
	if [ -f "$f" ] && [ ! -L "$f" ]; then
		echo "== file $f $(sum "$f") $(wc -c <"$f" | tr -d " ")"; cat "$f"; echo
	elif [ -e "$f" ] || [ -L "$f" ]; then echo "== odd $f"; else echo "== absent $f"; fi
done
echo "== end"'
# The removal: "only DIR NAME,NAME" (DIR holds nothing else), "unlink FILE
# SHA-256", "rmdir DIR". Everything is checked first, and each file again right
# before it goes. What is gone already is passed over: a second call finishes.
# shellcheck disable=SC2016
T_REMOVE='checked() {
	while read -r op p want; do
		if [ ! -e "$p" ] && [ ! -L "$p" ]; then continue; fi
		case $op in
		unlink) [ -f "$p" ] && [ ! -L "$p" ] && [ "$(sum "$p")" = "$want" ] || { echo "STOP $p is not the file whose SHA-256 this run holds"; return 1; } ;;
		rmdir) [ -d "$p" ] && [ ! -L "$p" ] || { echo "STOP $p is no directory"; return 1; } ;;
		only) n=$(ls -A "$p" | while IFS= read -r n; do case ",$want," in *",$n,"*) ;; *) echo "$n"; break ;; esac; done)
			[ -z "$n" ] || { echo "STOP $p holds $n, which the list of this run does not name"; return 1; } ;;
		esac
	done
}
removed() {
	while read -r op p want; do
		if [ ! -e "$p" ] && [ ! -L "$p" ]; then continue; fi
		case $op in
		unlink) [ "$(sum "$p")" = "$want" ] && unlink "$p" || { echo "STOP $p was not removed"; return 1; } ;;
		rmdir) rmdir "$p" || { echo "STOP $p was not removed"; return 1; } ;;
		esac
	done
}
checked <<EOF || exit 1
LIST
EOF
removed <<EOF || exit 1
LIST
EOF
echo "REMOVED ok"'
# What comes home (T_FETCH): each file whole, with the SHA-256 that the host
# gave. Written below DIR; DIR/sums keeps "SHA-256  NAME" of the newest copy.
HOME_PY='
import hashlib, os, re, sys
data, out = open(sys.argv[1], "rb").read(), sys.argv[2]
sums = dict(reversed(l.split("  ", 1)) for l in open(out + "/sums").read().splitlines()) if os.path.exists(out + "/sums") else {}
at = 0
while True:
    end = data.index(b"\n", at)
    line = data[at:end].decode()
    at = end + 1
    if line == "== end" and at == len(data):
        break
    m = re.fullmatch(r"== file (\S+) ([0-9a-f]{64}) (\d+)", line)
    if not m:
        if re.fullmatch(r"== absent \S+", line):
            continue
        if len(sys.argv) > 3 and re.fullmatch(r"== odd \S+", line):
            print(line[7:])
            continue
        sys.exit("not a whole answer, or a file that is no plain file: " + line[:80])
    name, sha, size = m.group(1), m.group(2), int(m.group(3))
    body = data[at:at + size]
    at += size + 1
    if len(body) != size or hashlib.sha256(body).hexdigest() != sha:
        sys.exit(name + " changed while it was read, or came cut")
    os.makedirs(os.path.dirname(out + "/" + name), exist_ok=True)
    with open(out + "/" + name, "wb") as f:
        f.write(body)
    sums[name] = sha
with open(out + "/sums.new", "w") as f:
    f.write("".join("%s  %s\n" % (sums[n], n) for n in sorted(sums)))
os.replace(out + "/sums.new", out + "/sums")'

# --- calls and the journal --------------------------------------------------------------

# say: also into driver.log once an action with --apply has begun (dlog_on, in
# canary-watchsteps.sh). The evidence check reads that file's last line.
say() {
	printf '%s\n' "$*"
	[ -z "${DLOG-}" ] || printf '%s\n' "$*" >>"$DLOG" || true
}

# text_of NAME BODY [LIST]: a text for a host: its name, the common head, BODY.
text_of() {
	local body=${2//RUN/$RUN}
	printf '# canary-window.sh: %s\n%s%s\n' "$1" "$T_HEAD" "${body//LIST/${3-}}"
}
# HOST_text TEXT [WORDS]: WORDS are arguments that the text never reads: ps on
# the host shows them, so a removal that still runs is seen by its run (D3).
f3_text() { "${F3[@]}" "doas -n /bin/sh -s${2:+ -- $2}" <<<"$1"; }
rocky_text() { "${ROCKY[@]}" "bash -s${2:+ -- $2}" <<<"$1"; }

# jline TEXT: one line of the journal, on the disk (the window's journal).
jline() { journal "$1" && [ -s "$E/journal" ]; }

# out_of NAME: a new file for one call's answer, numbered in the order of the calls.
out_of() {
	mkdir -p "$STEPS" || return 1
	printf '%s/%03d-%s' "$STEPS" "$(($(find "$STEPS" -maxdepth 1 -name '*.txt' | wc -l) + 1))" "${1// /-}"
}

# rd NAME LAST CMD...: one read (look: bounded, a lost ssh tried three times). It
# counts with status 0, a last line that matches LAST and no line FAILED (not asked
# with RD_FILES set: the answer holds whole files). RD is
# its file; else RD_WHY is the reason, and 1. Never in a subshell: RD is the caller's.
rd() {
	local name last=$2 D
	name=$(basename "$(out_of "$1")") D=$STEPS
	shift 2
	look "$name" "$@"
	RD=$D/$name.txt
	RD_WHY=$(got "$name") || return 1
	if [[ $(tail -n 1 "$RD") =~ $last ]] && { [ -n "${RD_FILES-}" ] || ! grep -q '^FAILED' "$RD"; }; then return 0; fi
	RD_WHY="the read '$name' did not come to its last line, or a command in it failed ($RD$(err_note "$RD")): not known"
	return 1
}

# cstep NAME LAST CMD...: one changing step. 0 done; 4 not known (NOT_KNOWN is
# its name); else failed. The call is never made a second time here. Its stderr
# lies beside its answer (NAME.err, look). AGAIN, a regexp of the caller's: a
# refusal with these words is one that the caller waits out: no STOP is said.
cstep() {
	local name=$1 last=$2 rc=0 f why
	shift 2
	f=$(out_of "$name").txt || return 1
	jline "intent $name" || { say "STOP $name: $E/journal does not take its line; the step was not begun"; return 1; }
	"$@" >"$f" 2>"${f%.txt}.err" </dev/null || rc=$?
	case $rc in
	124 | 137 | 255)
		jline "not-known $name rc=$rc limit=$CALL_S" || true
		NOT_KNOWN=$name
		say "NOT KNOWN $name: its call was ended by the driver's time limit of $CALL_S s ($LOOK_S s for status, heartbeat and fail of nfs7-serve.sh), or ssh lost it (status $rc). What it did, and whether it still runs on the host, is not known; it is not tried again ($f$(err_note "$f"))"
		return 4
		;;
	esac
	[ "$rc" != 0 ] || [[ $(tail -n 1 "$f") =~ $last ]] || rc=90 # no last line: not done
	jline "result $name rc=$rc" || { say "STOP $name: $E/journal does not take its result"; return 1; }
	[ "$rc" != 0 ] || return 0
	if [ -n "${AGAIN-}" ] && grep -Eq "$AGAIN" <<<"$(told "$f")"; then return "$rc"; fi
	why=$(err_note "$f")
	[ "$rc" != 90 ] || why=": an answer without its last line$why"
	say "STOP $name (status $rc; $f$why)"
	return "$rc"
}

# canary_lock: the lab's one lock, as the gate's one_lock, with the canary's
# name. prepare takes it before it reads anything and holds it to its end (C3 of
# the review of tk5): an earlier check counts for nothing. cleanup and kept only
# undo or close: they go on when another run owes, or the file cannot be written.
canary_lock() {
	# shellcheck disable=SC2034 # note_lock's and undo_command's
	local FRUN=$RUN LOCK_LOG=$E/journal CHECKOUT=${RESULTS%/docs/lab/results} REPO=${RESULTS%/docs/lab/results} undo='' debts
	# watch starts a daemon: as prepare, it starts nothing while another run owes (review 5, F10).
	# fail as well, but not F3's way back, which only brings Rocky up again.
	case $ACTION${BACK:+-back} in prepare | watch | fail | smoke | load) ;; *) undo=1 ;; esac
	[ -n "$undo" ] || [ -e "$LOCK" ] || die "no record of a driver of this user ($LOCK is missing): a run elsewhere would not be seen (B8). $ACTION starts nothing"
	take_lock
	debts=$(owing)
	if [ -n "$debts" ]; then
		say "$debts"
		[ -n "$undo" ] || die "another run owes its end (the lines above): $ACTION starts nothing"
	fi
	# shellcheck disable=SC2119 # not its end: that is canary_end's
	note_lock || [ -n "$undo" ] || die "cannot write $LOCK"
}
# canary_end: the lock's line says "owes nothing" only if the journal does.
canary_end() {
	# shellcheck disable=SC2034 # note_lock's
	local FRUN=$RUN LOCK_LOG=$E/journal REPO=${RESULTS%/docs/lab/results}
	note_lock ended || say "$LOCK does not take the end of $ACTION: owed reads this run's journal still"
}

# way_out: the one command after a stop of prepare or cleanup.
way_out() { undo_command cleanup "$RUN" "$E"; }

# --- prepare ---------------------------------------------------------------------------------

# state_read NAME: what is there on both hosts, as two files in $E/NAME. cleanup
# compares the state after it with the one before prepare.
state_read() {
	local h why
	mkdir -p "$E/$1" || return 1
	for h in f3 rocky; do
		case $h in f3) why=$T_STATE_F3 ;; *) why=$T_STATE_ROCKY ;; esac
		rd "$1-$h" '^== end$' "${h}_text" "$(text_of "state-$h" "$why$T_VAR_TMP")" || { say "$RD_WHY"; return 1; }
		cp "$RD" "$E/$1/$h.txt" || return 1
	done
}

# ds_verify NAME: the dataset tool's verify passes: the dataset is this run's, it
# is mounted at the run directory with nothing on or below it, no job covers it
# and it has no snapshot.
ds_verify() {
	rd "$1" '^PASS verify ' f3_tool canary-dataset.sh verify --run "$RUN" && return 0
	say "$RD_WHY"
	told "$RD" | grep -E '^(FAIL|REFUSED) ' | sed 's/^/canary-dataset.sh verify: /'
	return 1
}

# sums_are HOST DIR "NAME SHA"...: the files in DIR on HOST have these hashes.
sums_are() {
	local host=$1 dir=$2 names='' want='' p
	shift 2
	for p; do names+=" $dir/${p% *}" want+="$dir/$p"$'\n'; done
	rd "sums-$host" '^== end$' "${host}_text" "$(text_of sums "$T_SUMS" "${names# }")" || { echo "$RD_WHY"; return 1; }
	[ "$(grep -v '^== end$' "$RD")" = "${want%$'\n'}" ] || { echo "a staged file on $host is not the reviewed one ($RD)"; return 1; }
	echo "STAGED ok"
}
# stage_text DIR NAME SHA MODE: the command that takes one file on its stdin.
# A line that is lost while the file is sent ends cat with status 0 and a part
# of the file (D2 of the second review of tk5: the program is the longest
# transfer, so this is the likeliest cut). So the file is written as NAME.part
# and gets its name only when its SHA-256 is the plan's. No quote in it but
# double ones: f3's login shell gets it inside single quotes.
stage_text() {
	local f=$1/$2.part
	# shellcheck disable=SC2016 # the host's sh expands it
	printf 'umask 077; mkdir -p %s && cat >%s && h=$(sha256 -q %s 2>/dev/null || sha256sum %s | cut -c1-64) && [ "$h" = %s ] && chmod %s %s && mv %s %s' \
		"$1" "$f" "$f" "$f" "$3" "$4" "$f" "$f" "$1/$2"
}
do_stage_f3() {
	local dir=/var/tmp/hfs-nfs7-$RUN/bin TEXT
	reviewed nfs7-serve.sh || return
	"${F3[@]}" "doas -n /bin/sh -c '$(stage_text "$dir" homelabfs "${WANT[homelabfs]}" 0700)'" <"$E/homelabfs.bin" || return
	"${F3[@]}" "doas -n /bin/sh -c '$(stage_text "$dir" nfs7-serve.sh "${WANT[nfs7-serve.sh]}" 0600)'" < <(printf '%s' "$TEXT") || return
	# The watcher runs from its staged copy, beside the serve tool that it calls (part 6).
	reviewed canary-watch.sh || return
	"${F3[@]}" "doas -n /bin/sh -c '$(stage_text "$dir" canary-watch.sh "${WANT[canary-watch.sh]}" 0600)'" < <(printf '%s' "$TEXT") || return
	# F2's way back runs from its staged copy, as the dead-man does (part 7).
	reviewed canary-fail.sh || return
	"${F3[@]}" "doas -n /bin/sh -c '$(stage_text "$dir" canary-fail.sh "${WANT[canary-fail.sh]}" 0600)'" < <(printf '%s' "$TEXT") || return
	sums_are f3 "hfs-nfs7-$RUN/bin" "homelabfs ${WANT[homelabfs]}" "nfs7-serve.sh ${WANT[nfs7-serve.sh]}" "canary-watch.sh ${WANT[canary-watch.sh]}" "canary-fail.sh ${WANT[canary-fail.sh]}"
}
# do_stage_rocky: the client tool into Rocky's run directory, on stdin. No
# holder and no mount: they belong to the step that starts the daemon.
do_stage_rocky() {
	local dir=/var/tmp/hfs-nfs7-$RUN TEXT
	reviewed nfs7-client.py || return
	"${ROCKY[@]}" "$(stage_text "$dir/bin" nfs7-client.py "${WANT[nfs7-client.py]}" 0600) && chmod 0700 $dir" < <(printf '%s' "$TEXT") || return
	reviewed canary-client.py || return
	"${ROCKY[@]}" "$(stage_text "$dir/bin" canary-client.py "${WANT[canary-client.py]}" 0600)" < <(printf '%s' "$TEXT") || return
	reviewed guestgate-client.py || return # the smoke's ids and sqlite
	"${ROCKY[@]}" "$(stage_text "$dir/bin" guestgate-client.py "${WANT[guestgate-client.py]}" 0600)" < <(printf '%s' "$TEXT") || return
	sums_are rocky "hfs-nfs7-$RUN/bin" "nfs7-client.py ${WANT[nfs7-client.py]}" "canary-client.py ${WANT[canary-client.py]}" "guestgate-client.py ${WANT[guestgate-client.py]}"
}
do_volume() {
	serve volume-init --name "$CVOL" --bin-sha "${WANT[homelabfs]}" --apply || return
	rd volume '^== end$' f3_text "$(text_of volume "$T_VOLUME" "$CVOL")" || { echo "$RD_WHY"; return 1; }
	grep -qx 'VOLUME present lives=0 failed=no' "$RD" || { echo "the volume directory is not as volume-init leaves it ($RD)"; return 1; }
	echo "VOLUME ok"
}

# prepare_steps: the order has a reason. The dataset is mounted before the
# first file is written: a file staged earlier would lie under the mount, and
# without the mount everything would go to f3's pool with no quota. After the
# jail and after the volume the dataset is read again.
# $1: when the check that just passed began (the evidence's first step).
prepare_steps() {
	local rc=0
	check_kept "$1" && jline "before f3=$(sha_of "$E/before/f3.txt") rocky=$(sha_of "$E/before/rocky.txt")" || return 1
	ev_begin prepare || return 1
	prepare_changes || rc=$?
	ev_end prepare "$rc" || return 1
	return "$rc"
}
prepare_changes() {
	cstep dataset '^PASS create ' f3_tool canary-dataset.sh create --run "$RUN" --apply || return
	ds_verify verify-made || return 1
	cstep stage-f3 '^STAGED ok$' do_stage_f3 || return
	cstep jail '^PASS apply$' f3_tool nfs7-jail.sh apply --run "$RUN" --apply || return
	ds_verify verify-jailed || return 1
	cstep net '^PASS prep-net' rocky_tool nfs7-rocky.sh prep-net --run "$RUN" --apply || return
	cstep stage-rocky '^STAGED ok$' do_stage_rocky || return
	cstep "vol $CVOL" '^VOLUME ok$' do_volume || return
	# The running zrepl may not have read the line that excludes the dataset
	# (check reads the file, not the process): one interval later a snapshot
	# would be there, and verify refuses it.
	say "waiting $SNAP_S s: more than one interval of the snapshot job"
	sleep "$SNAP_S"
	ds_verify verify-settled || return 1
	jline "settled after=$SNAP_S"
}

prepare_dry() {
	local rc=0
	check || rc=$?
	say "+ would then: the state before; canary-dataset.sh create; stage homelabfs and nfs7-serve.sh on f3; nfs7-jail.sh apply; nfs7-rocky.sh prep-net; stage nfs7-client.py on Rocky; nfs7-serve.sh volume-init --name $CVOL; wait $SNAP_S s; verify"
	say "RESULT DRY RUN prepare: nothing was changed"
	[ "$rc" != 0 ] || rc=3
	return "$rc"
}

canary_prepare() {
	local rc=0 began
	[ ! -s "$E/journal" ] && [ ! -e "$E/state.json" ] || die "this run has a journal already: prepare runs once. Go on with: $(way_out)"
	[ "$APPLY" = 1 ] || { prepare_dry; return; }
	STEPS=$E/prepare
	dlog_on
	canary_lock
	began=$(utc)
	if ! check; then
		canary_end
		say "RESULT STOP prepare: a point is not true (above); nothing was changed"
		return 1
	fi
	prepare_steps "$began" || rc=$?
	canary_end
	case $rc in
	0) say "RESULT PASS prepare: dataset, jail, network and the volume $CVOL are there; no daemon runs and nothing is mounted. The run owes its cleanup from now on$([ "$SNAP_S" -ge 600 ] || echo " (the wait was shortened to $SNAP_S s: not a lab run)")" ;;
	4) say "RESULT NOT KNOWN prepare at $NOT_KNOWN: nothing more was started. The one command: $(way_out)" ;;
	*) say "RESULT STOP prepare: nothing more was started. The one command: $(way_out)"; rc=1 ;;
	esac
	return "$rc"
}

# --- cleanup --------------------------------------------------------------------------------

named() { grep -q "^[^ ]* intent $1\$" "$E/journal" 2>/dev/null; }

# nothing_runs: no call of this run, and no changing zfs command on a canary's
# dataset, still runs on a host: a call that was cut off may go on there. Not
# counted: the daemon (nfs-serve --config), the shell that waits for it
# (nfs7-life), its dead-man (nfs7-serve.sh deadman) and its watcher
# (canary-watch.sh run). They end only when the daemon or the watcher was
# stopped, and those stops are this cleanup's own (D7, E2). Nor the staged
# nfs7-serve.sh's `status`, which the watcher asks every 10 s and which only
# reads; its other calls are short, so the look is made three times before
# cleanup stops for one (review 5, F7).
# nothing_runs [REGEX]: lines that match REGEX are not counted either.
nothing_runs() {
	local h left i
	for h in f3 rocky; do
		for i in 1 2 3; do
			rd "calls-$h" '^== end$' "${h}_text" "$(text_of calls "$T_CALLS")" || { say "$RD_WHY"; return 1; }
			left=$(grep -Ev "^== ${1:+|$1}" "$RD") || continue 2
			[ "$i" = 3 ] || sleep "$CALLS_S"
		done
		say "a call of this run still runs on $h: $(head -n 1 <<<"$left"). Wait for its end, then cleanup again"
		return 1
	done
}

# may_undo: what stops a cleanup before it changes anything. 3: pinned or not known.
may_undo() {
	may_undo_steps || return
	rd pin-check '^RESULT NOT PINNED$' pins pin-check ||
		{ say "$RD_WHY"; say "RESULT PINNED cleanup: a mount from the server is left on Rocky, or could not be ruled out. Nothing was changed; Rocky must not be stopped"; return 3; }
	nothing_runs || { say "RESULT STOP cleanup: nothing was changed"; return 1; }
}
# may_undo_steps: what the journal alone says against a cleanup.
may_undo_steps() {
	local debt unknown
	debt=$(journal_debt "$E" "$RUN")
	if grep -Eq '^rocky (stopped|starting)$' <<<"$debt"; then
		say "RESULT STOP cleanup: this run stopped Rocky (F3) and did not see it start. This cleanup starts no VM. The one command that brings Rocky back, once f3 has swap 0 and 13 GiB available: $(cmd_of 'fail F3' --apply); then cleanup again"
		return 1
	fi
	unknown=$(sed -n 's/^[^ ]* intent //p' "$E/journal" 2>/dev/null | grep -Ev "$KNOWN_STEPS" | sort -u | paste -sd, -)
	[ -z "$unknown" ] || { say "RESULT STOP cleanup: the journal names steps that this cleanup cannot undo ($unknown). Nothing was changed"; return 1; }
}

# fetch HOST NAME...: the named files of HOST come home, each compared by its
# SHA-256. A NAME may be a pattern for the host's shell (one that matches
# nothing is absent). With FETCH_ODD set, what is no plain file there is said
# and left, and the others come (review 5, F0); else it stops the fetch.
fetch() {
	local host=$1 why
	shift
	mkdir -p "$E/home/$host" || return 1
	# The files' own lines may begin with FAILED: the workload's log of a lost write does. Lengths and sums decide here.
	RD_FILES=1 rd "home-$host" '^== end$' "${host}_text" "$(text_of fetch "$T_FETCH" "$*")" || { say "$RD_WHY"; return 1; }
	why=$(python3 -c "$HOME_PY" "$RD" "$E/home/$host" ${FETCH_ODD:+skip} 2>&1) || { say "the files of $host did not come home whole: ${why##*$'\n'}"; return 1; }
	[ -z "$why" ] || say "no plain file on $host, left there: ${why//$'\n'/, }"
}
# home_sum HOST NAME: the SHA-256 of the copy that came home.
home_sum() { awk -v n="$2" '$2 == n {print $1}' "$E/home/$1/sums" 2>/dev/null; }

# remove HOST LINE...: T_REMOVE with these lines; a file without a hash that
# came home is left out, so its directory stays and the step stops. A path is
# below /var/tmp: none begins with "/" or holds ".." (every caller's begins
# with hfs-nfs7-RUN or hfs-nfs7-keep/RUN).
remove() {
	local host=$1 l list=''
	shift
	for l; do
		case $l in unlink\ *\ ) continue ;; esac
		[[ $l =~ ^[a-z]+\ [A-Za-z0-9._/,-]+(\ [A-Za-z0-9._,-]+)?$ ]] && [[ ! $l =~ ^[a-z]+\ (/|.*\.\.) ]] || { echo "STOP unsafe line: $l"; return 1; }
		list+=$l$'\n'
	done
	"${host}_text" "$(text_of remove "$T_REMOVE" "${list%$'\n'}")" "text remove --run $RUN"
}

# part_lines HOST PATH...: PARTS becomes "unlink PATH SHA-256" for each of
# these files that is there: what a cut staging left (stage_text). Its hash
# is read and written into the journal first; then it goes by that hash, as
# every file does. Never in a subshell: PARTS is the caller's.
part_lines() {
	local host=$1 p h
	shift
	PARTS=()
	rd "parts-$host" '^== end$' "${host}_text" "$(text_of sums "$T_SUMS" "$*")" || { say "$RD_WHY"; return 1; }
	while read -r p h; do
		[[ $h =~ ^[0-9a-f]{64}$ ]] || continue
		jline "part $host $p $h" || return 1
		PARTS+=("unlink $p $h")
	done <"$RD"
}

F3_RUN_FILES=(bin.sha256 serve.journal watchdog.log)
F3_KEEP_FILES=(jail.journal dataset.journal)
ROCKY_KEEP_FILES=(rocky.journal hfsnfs7.nft) # prep-net keeps the text of its table beside its journal
rocky_names() { printf "hfs-nfs7-keep/$RUN/%s\n" "${ROCKY_KEEP_FILES[@]}"; }
f3_names() {
	local f
	for f in "${F3_RUN_FILES[@]}"; do echo "hfs-nfs7-$RUN/$f"; done
	for f in "${F3_KEEP_FILES[@]}"; do echo "hfs-nfs7-keep/$RUN/$f"; done
}

# undo_volume: the volume goes only if no lifetime ever served it: then it holds
# nothing to look at, and it is marked passed and removed by the serve tool.
# One that was served goes only with a verdict PASS over the whole evidence
# (volume_goes). Without it its daemon is stopped, and it stays with its dataset
# (KEPT_WHY).
undo_volume() {
	local rc=0
	rd volume '^== end$' f3_text "$(text_of volume "$T_VOLUME" "$CVOL")" || { say "$RD_WHY"; return 1; }
	case $(head -n 1 "$RD") in
	'VOLUME absent') return 0 ;;
	'VOLUME present lives=0 failed=no')
		again serve logs --name "$CVOL" >"$E/home/f3/daemon.log" && [ "$(tail -n 1 "$E/home/f3/daemon.log")" = 'LOGS END' ] || { say "the volume's logs were not fetched"; return 1; }
		cstep undo-vol-mark '' serve mark --name "$CVOL" --passed --apply && cstep undo-vol '' serve cleanup --name "$CVOL" --pin clear --apply
		;;
	*)
		KEPT_WHY="the volume $CVOL was served or is marked failed ($(head -n 1 "$RD")): it has no verdict, so it stays with its dataset"
		if [[ $(head -n 1 "$RD") == *failed=no ]]; then
			volume_goes || rc=$?
			[ "$rc" != 0 ] || KEPT_WHY=''
			[ "$rc" = 9 ] || return "$rc"
			KEPT_WHY+="; $JUDGED"
		fi
		again serve logs --name "$CVOL" >"$E/home/f3/daemon.log" || true
		cstep undo-vol-stop '' serve stop --name "$CVOL" --pin clear --apply
		;;
	esac
}

undo_rocky() {
	local r=hfs-nfs7-$RUN k=hfs-nfs7-keep/$RUN f lines=()
	if named net; then cstep undo-net '^PASS rollback' pins rollback --apply || return; fi
	# shellcheck disable=SC2046 # names without blanks, one word each
	fetch rocky $(rocky_names) || return 1
	for f in "${ROCKY_KEEP_FILES[@]}"; do lines+=("unlink $k/$f $(home_sum rocky "$k/$f")"); done
	client_files || return 1
	part_lines rocky "$r/bin/nfs7-client.py.part" "$r/bin/canary-client.py.part" "$r/bin/guestgate-client.py.part" || return 1
	cstep undo-rocky-files '^REMOVED ok$' remove rocky "only $r bin${CLIENT_LINES[*]:+,workload,mnt-a,mnt-b,$(IFS=,; echo "${ROCKY_RUN_FILES[*]}")}" \
		"only $r/bin nfs7-client.py,nfs7-client.py.part,canary-client.py,canary-client.py.part,guestgate-client.py,guestgate-client.py.part" "${PARTS[@]}" \
		"unlink $r/bin/nfs7-client.py ${WANT[nfs7-client.py]}" "unlink $r/bin/canary-client.py ${WANT[canary-client.py]}" "unlink $r/bin/guestgate-client.py ${WANT[guestgate-client.py]}" "rmdir $r/bin" "${CLIENT_LINES[@]}" "rmdir $r" \
		"only $k $(IFS=,; echo "${ROCKY_KEEP_FILES[*]}")" "${lines[@]}" "rmdir $k"
}

# undo_f3_files: the run directory is emptied by name and SHA-256. No verify
# is called here (a dataset that is gone, or whose create was cut, would fail
# it): the hashes guard each file, and destroy refuses a dataset with a file.
undo_f3_files() {
	local r=hfs-nfs7-$RUN f lines=()
	fetch f3 $(f3_names) || return 1
	for f in "${F3_RUN_FILES[@]}"; do lines+=("unlink $r/$f $(home_sum f3 "$r/$f")"); done
	part_lines f3 "$r/bin/homelabfs.part" "$r/bin/nfs7-serve.sh.part" "$r/bin/canary-watch.sh.part" "$r/bin/canary-fail.sh.part" || return 1
	SERVED_LINES=()
	if named daemon || named smoke-daemon; then served_files || return 1; fi
	cstep undo-f3-files '^REMOVED ok$' remove f3 "only $r bin,${SERVED_LINES[*]:+watcher,failures,use,}$(IFS=,; echo "${F3_RUN_FILES[*]}")" "${SERVED_LINES[@]}" \
		"only $r/bin homelabfs,nfs7-serve.sh,canary-watch.sh,canary-fail.sh,homelabfs.part,nfs7-serve.sh.part,canary-watch.sh.part,canary-fail.sh.part" "${PARTS[@]}" \
		"unlink $r/bin/homelabfs ${WANT[homelabfs]}" "unlink $r/bin/nfs7-serve.sh ${WANT[nfs7-serve.sh]}" "unlink $r/bin/canary-watch.sh ${WANT[canary-watch.sh]}" "unlink $r/bin/canary-fail.sh ${WANT[canary-fail.sh]}" "rmdir $r/bin" "${lines[@]}"
}

# destroy_ds NAME DATASET: the dataset tool's destroy. "used" falls some seconds
# after files were removed: only for that refusal it is asked again, for a minute,
# and only the last such refusal is a STOP: nobody has to act before.
# After a destroy that was cut before its rmdir, the tool's last line of a good
# end is "+ rmdir" of the run's directory (E4).
destroy_ds() {
	local i rc AGAIN='looks empty' f
	for i in 1 2 3 4 5 6; do
		rc=0
		[ "$i" != 6 ] || AGAIN=''
		cstep "$1" "^(PASS destroy | *[^ ]+ is absent\$|\\+ rmdir [^ ]*/var/tmp/hfs-nfs7-$RUN\$)" f3_tool canary-dataset.sh destroy --run "$RUN" --dataset "$2" --apply || rc=$?
		f=$(last_of "$1")
		[ "$rc" != 0 ] && [ "$rc" != 4 ] && [ -n "$AGAIN" ] && grep -q "$AGAIN" <<<"$(told "$f")" || return "$rc"
		say "WAIT $1: ZFS gives the room of removed files back some seconds late, so the tool did not destroy $2 yet; it is asked again in ${CANARY_USED_S:-10} s, nobody has to act ($f)"
		sleep "${CANARY_USED_S:-10}"
	done
}

# create_cut: the dataset tool's create began, did not come to its end, and no
# destroy began (its journal, as it came home). destroy then refuses, or takes
# the parent for another's (D3: three moments inside create). The tool's own
# way on is create once more; it makes what is missing, then all can go.
create_cut() {
	local j=$E/home/f3/hfs-nfs7-keep/$RUN/dataset.journal
	grep -q ' intent create ' "$j" 2>/dev/null && ! grep -q ' result create rc=0$' "$j" && ! grep -q ' intent destroy ' "$j"
}

# create_again: the tool's create once more. If the tool itself says no (1 or
# 2: no room now, a job covers the dataset, zfs create failed), destroy decides
# with its own checks of mark, run and guid: it asks for less than create (E1).
# Any other status stops. The journal comes home again: it may name more now.
create_again() {
	local rc=0
	cstep undo-create '^PASS create ' f3_tool canary-dataset.sh create --run "$RUN" --apply || rc=$?
	case $rc in
	0) ;;
	1 | 2) say "create once more did not pass (status $rc): destroy decides what is this run's" ;;
	*) return "$rc" ;;
	esac
	# shellcheck disable=SC2046 # names without blanks, one word each
	fetch f3 $(f3_names) || return 1
}

# made_stays: the parent or the run's dataset is there and was not before
# prepare. Then f3's keep directory stays: its journal is the only thing that
# can take them back (E1, the second part; the first alone lost a parent).
made_stays() {
	local n
	rd datasets '^== end$' f3_text "$(text_of datasets "$T_DATASETS")" || { say "$RD_WHY"; return 0; }
	! grep -q '^FAILED' "$RD" || { say "f3's datasets were not read ($RD)"; return 0; }
	for n in "$DS_PARENT" "$DS_PARENT/$RUN"; do
		grep -q "^$n[[:space:]]" "$RD" || continue
		! sed -n '/^== datasets$/,/^== interfaces$/p' "$E/before/f3.txt" 2>/dev/null | grep -q "^$n[[:space:]]" || continue
		say "STOP $n is on f3 and was not there before prepare: f3's keep directory stays, its journal is what can take the dataset back ($RD)"
		return 0
	done
	return 1
}

undo_f3() {
	local k=hfs-nfs7-keep/$RUN f lines=()
	if named dataset && create_cut; then create_again || return; fi
	if named jail; then cstep undo-jail "^(PASS rollback|no jail was made by this run|this run's rollback came to its end before; nothing is left)\$" f3_tool nfs7-jail.sh rollback --run "$RUN" --pin-clear --apply || return; fi
	[ -z "$KEPT_WHY" ] || return 0
	undo_f3_files || return
	if named dataset; then
		destroy_ds undo-dataset "$DS_PARENT/$RUN" || return
		# The parent only if this run made it: its journal, as it came home, says so.
		! grep -q ' made parent ' "$E/home/f3/$k/dataset.journal" 2>/dev/null || destroy_ds undo-parent "$DS_PARENT" || return
	fi
	# The keep directory last: without the dataset's journal nobody may destroy the dataset.
	fetch f3 $(f3_names) || return 1
	! made_stays || return 1
	for f in "${F3_KEEP_FILES[@]}"; do lines+=("unlink $k/$f $(home_sum f3 "$k/$f")"); done
	cstep undo-f3-keep '^REMOVED ok$' remove f3 "only $k $(IFS=,; echo "${F3_KEEP_FILES[*]}")" "${lines[@]}" "rmdir $k"
}

# cleanup_end RC: "undone" is written last, after a new read of both hosts was
# compared with the state before prepare. A canary that keeps its volume gets
# the line "kept" and stays owed until a person closes it (kept).
cleanup_end() {
	local diff
	case $1 in
	0) ;;
	4)
		say "RESULT NOT KNOWN cleanup at $NOT_KNOWN: nothing more was started. The one command, once that call has ended: $(way_out)"
		return 4
		;;
	*)
		say "RESULT STOP cleanup: something is left (above). The one command: $(way_out)"
		return 1
		;;
	esac
	if [ -n "$KEPT_WHY" ]; then
		grep -q '^[^ ]* kept ' "$E/journal" || jline "kept $KEPT_WHY"
		say "RESULT KEPT cleanup: $KEPT_WHY. Network and jail are gone; the dataset $DS_PARENT/$RUN, /var/tmp/hfs-nfs7-$RUN and /var/tmp/hfs-nfs7-keep/$RUN on f3 stay. The run is owed until a person has looked and types: $(cmd_of kept --apply)"
		return 1
	fi
	state_read after || { say "RESULT STOP cleanup: the state after was not read. The one command: $(way_out)"; return 1; }
	diff=$(for h in f3 rocky; do diff "$E/before/$h.txt" "$E/after/$h.txt" | sed "s/^/$h: /"; done 2>&1)
	if [ -n "$diff" ]; then
		say "$diff"
		printf '%s\n' "$diff" >"$E/after/diff.txt"
		grep -q '^[^ ]* differs$' "$E/journal" || jline differs
		say "RESULT STOP cleanup: the hosts are not as before prepare (above: < before, > after). If it is this run's, take it back and run: $(way_out). If it is not, a person closes the run with: $(cmd_of kept --apply)"
		return 1
	fi
	state_json after || say "NOTE the evidence has no state-after.json (above): its verdict will not be PASS"
	ev_end cleanup 0 || true
	jline undone || { say "RESULT STOP cleanup: all is gone, but $E/journal does not take its end"; return 1; }
	say "RESULT PASS cleanup $RUN (both hosts are as before prepare; the files of the run are in $E/home)"
}

# journal_lost: no line in the journal, but the folders of a prepare or a
# cleanup are there: the run began and what it did is not known. The dry run
# says the same as the applied one (fourth look at tk5, F1).
journal_lost() {
	[ ! -s "$E/journal" ] || return 1
	[ -e "$E/before" ] || [ -e "$E/prepare" ] || [ -e "$E/cleanup" ] || [ -e "$E/home" ] || return 1
	LOST="this run's journal is gone or empty, but its folders of a prepare or a cleanup are there ($E). What it did is not known. A person brings the journal back (git, another copy) or looks at both hosts"
}

cleanup_dry() {
	local rc=0
	STEPS=$E/cleanup-dry
	! client_used || say "+ would first stop the workload (after its round), unmount and end the namespace on Rocky; until then a mount is there"
	may_undo || rc=$?
	if [ -s "$E/journal" ]; then
		say "+ would undo, of what the journal names: $(sed -n 's/^[^ ]* intent //p' "$E/journal" | sort -u | paste -sd, -)"
	elif journal_lost; then
		say "RESULT STOP cleanup: $LOST. Nothing was changed"
		return 1
	else
		say "no journal yet: nothing to undo"
	fi
	say "RESULT DRY RUN cleanup: nothing was changed"
	[ "$rc" != 0 ] || rc=3
	return "$rc"
}

# cleanup: from every state, any number of times. Rocky's mounts decide first.
canary_cleanup() {
	local rc=0
	# A closed run stays closed (D1 of the second review of tk5): its tools'
	# journals on a host still name a jail and a table, and those names are
	# every run's. A cleanup typed once more could take a later run's.
	[ "$(tail -n 1 "$E/journal" 2>/dev/null | cut -d' ' -f2-)" != undone ] ||
		die "this run is closed: its journal ends with 'undone'. cleanup does nothing more, and makes no call"
	[ "$APPLY" = 1 ] || { cleanup_dry; return; }
	STEPS=$E/cleanup
	dlog_on
	canary_lock
	if [ ! -s "$E/journal" ]; then
		if journal_lost; then
			say "RESULT STOP cleanup: $LOST, and nothing was changed"
			return 1
		fi
		canary_end
		say "RESULT NOTHING TO UNDO cleanup: this run's journal has no line: no prepare of it began, it owes nothing and wants no 'kept'. Next: check, then prepare"
		return 0
	fi
	may_undo_steps || return
	client_calls_ended || { say "RESULT STOP cleanup: nothing was changed"; return 1; }
	ev_begin cleanup || true
	undo_client || rc=$?
	[ "$rc" = 0 ] || { say "RESULT STOP cleanup: the workload, its mount or its namespace on Rocky did not end (above); the daemon and everything else stay as they are. If no daemon answers, the dead-man starts refuse-all 120 s after the last heartbeat, and then the unmount can end. Again: $(way_out)"; return "$rc"; }
	may_undo || return
	# shellcheck disable=SC2046 # names without blanks, one word each
	{ fetch f3 $(f3_names) && fetch rocky $(rocky_names); } || rc=1
	if [ "$rc" = 0 ] && named watcher; then undo_watcher || rc=$?; fi
	if [ "$rc" = 0 ] && named "vol $CVOL"; then undo_volume || rc=$?; fi
	# What the watcher and the daemon wrote, before anything of theirs could go: as far as it comes.
	# Not again after a take that passed (review 5, F1): the stop above wrote
	# into the text that `logs` gives, and the name daemon.log is taken once.
	if [ "$rc" = 0 ] && named daemon && ! grep -q '^[^ ]* result take rc=0$' "$E/journal"; then take_all || say "not everything of the watcher and the daemon was taken (above); what is on f3 stays there"; fi
	[ "$rc" != 0 ] || undo_rocky || rc=$?
	[ "$rc" != 0 ] || undo_f3 || rc=$?
	cleanup_end "$rc" || rc=$?
	canary_end
	return "$rc"
}

# --- kept: the end of a canary that keeps its volume --------------------------------

# kept: a person's command, after looking: for a canary whose cleanup ended
# with KEPT (its volume stays) or found the hosts not as before prepare. It
# removes nothing. It writes down what stays and where (KEPT.md), then
# "closed-kept" and "undone": the run is owed no more. Its names stay refused:
# B13 takes a run name once, and the dataset tool no dataset that is there.
# The run's name is typed at the terminal, never given as an argument.
canary_kept() {
	local typed h
	[ "$APPLY" = 1 ] || die "kept writes the end of a kept canary: it takes --apply, and removes nothing"
	[ -t 0 ] || die "kept is a person's decision: run it at a terminal, where the run's name is typed"
	grep -Eq '^[^ ]* (kept .*|differs)$' "$E/journal" 2>/dev/null || die "the journal has no line 'kept' or 'differs': cleanup did not end with RESULT KEPT, or with hosts that are not as before. Run cleanup first"
	[ -n "$(journal_debt "$E" "$RUN")" ] || die "this run owes nothing: it is closed already"
	STEPS=$E/kept
	dlog_on
	canary_lock
	may_undo || return
	for h in f3 rocky; do
		rd "stays-$h" '^== end$' "${h}_text" "$(text_of stays "$T_VAR_TMP")" || { say "$RD_WHY"; say "RESULT STOP kept: what stays on $h was not read; nothing was written"; return 1; }
		cp "$RD" "$E/kept/$h.txt"
	done
	printf 'Type the name of the run to close it as kept: ' >&2
	IFS= read -r typed || typed=''
	[ "$typed" = "$RUN" ] || die "the typed name is not $RUN: nothing was written"
	{
		printf '# Kept: %s\n\nClosed by hand on %s, after cleanup ended with:\n\n    %s\n\n' "$RUN" "$(stamp)" "$(grep -E '^[^ ]* (kept .*|differs)$' "$E/journal" | tail -n 1)"
		printf 'Nothing was removed. What stays, until a person removes it:\n\n'
		! grep -q '^[^ ]* kept ' "$E/journal" || printf -- '- on f3: the dataset %s (its quota still counts for B11)\n' "$DS_PARENT/$RUN"
		for h in f3 rocky; do grep -E "^hfs-nfs7-(keep/)?$RUN\$" "$E/kept/$h.txt" | sed "s|^|- on $h: /var/tmp/|"; done
		[ ! -s "$E/after/diff.txt" ] || { printf '\nNot as before prepare (< before, > after):\n\n'; sed 's/^/    /' "$E/after/diff.txt"; }
		printf '\nThe name %s, its dataset and its directories are refused for every later run.\n' "$RUN"
	} >"$E/KEPT.md" || die "$E/KEPT.md could not be written"
	jline "closed-kept by-hand KEPT.md=$(sha_of "$E/KEPT.md")" && jline undone || { say "RESULT STOP kept: $E/journal does not take its end"; return 1; }
	canary_end
	say "RESULT KEPT CLOSED $RUN: nothing was removed; what stays is in $E/KEPT.md"
}

# --- the read-only runs before the first prepare (D5 of the second review) --------------
# Each is one command, takes no --apply, sends only reads, and keeps its answers
# in a new folder of the run (KIND-TIME-PID). The order: check, state (twice, a
# day apart), texts, dry-dataset, dry-net, then prepare and cleanup without --apply.

reads_begin() {
	reads_dir "$1"
	STEPS=$D
}
# one NAME LAST CMD...: a read whose reason is said; 1 if it does not count.
one() {
	rd "$@" && return 0
	say "$RD_WHY"
	return 1
}

# canary_state: the state texts of both hosts, compared with the newest earlier
# answer of this action. After D4 two reads of a quiet lab must be the same.
canary_state() {
	local prev h diff
	# Only a folder with both hosts' answers: one that was cut is no earlier answer (E3).
	prev=$(find "$E" -maxdepth 1 -type d -name 'state-*' | LC_ALL=C sort | while IFS= read -r h; do [ ! -f "$h/f3.txt" ] || [ ! -f "$h/rocky.txt" ] || echo "$h"; done | tail -n 1)
	reads_begin state
	state_read "${D##*/}" || { say "RESULT STOP state: a host was not read to its end ($D)"; return 1; }
	[ -n "$prev" ] || { say "RESULT FIRST state: both hosts read into $D; run it again later to compare"; return 0; }
	diff=$(for h in f3 rocky; do diff "$prev/$h.txt" "$D/$h.txt" | sed "s/^/$h: /"; done 2>&1)
	[ -n "$diff" ] || { say "RESULT SAME state: both hosts as in $prev ($D)"; return 0; }
	say "$diff"
	say "RESULT DIFFERS state: not as in $prev (above: < then, > now; $D). cleanup would stop at such a difference"
	return 1
}

# canary_texts: the reading texts of cleanup with this run's names. Before a
# prepare nothing is there: "absent", no call, no file. It shows ps, sha256
# and wc on the hosts, and each last line through the login shell.
canary_texts() {
	local h bad=0 r=hfs-nfs7-$RUN
	reads_begin texts
	for h in f3 rocky; do one "calls-$h" '^== end$' "${h}_text" "$(text_of calls "$T_CALLS")" || bad=1; done
	one sums-f3 '^== end$' f3_text "$(text_of sums "$T_SUMS" "$r/bin/homelabfs $r/bin/nfs7-serve.sh $r/bin/homelabfs.part")" || bad=1
	one sums-rocky '^== end$' rocky_text "$(text_of sums "$T_SUMS" "$r/bin/nfs7-client.py")" || bad=1
	one volume '^== end$' f3_text "$(text_of volume "$T_VOLUME" "$CVOL")" || bad=1
	one fetch-f3 '^== end$' f3_text "$(text_of fetch "$T_FETCH" "$(f3_names | paste -sd' ' -)")" || bad=1
	one fetch-rocky '^== end$' rocky_text "$(text_of fetch "$T_FETCH" "$(rocky_names | paste -sd' ' -)")" || bad=1
	[ "$bad" = 0 ] || { say "RESULT STOP texts: a text did not come to its last line (above; $D)"; return 1; }
	say "RESULT READ texts: seven answers, each with its last line, in $D"
}

# The dry runs of the tools that prepare calls first. They pass with the
# tool's own last line and no FAIL or REFUSED line.
dry_one() {
	local rc=0
	one "$@" || rc=1
	! grep -E '^(FAIL|REFUSED) ' <<<"$(told "$RD")" || rc=1
	return "$rc"
}
canary_dry_dataset() {
	reads_begin dry-dataset
	dry_one dataset '^RESULT DRY RUN create: nothing was done$' f3_tool canary-dataset.sh create --run "$RUN" ||
		{ say "RESULT STOP dry-dataset: the dry run of canary-dataset.sh create did not pass ($D)"; return 1; }
	say "RESULT PASS dry-dataset: canary-dataset.sh create would run; nothing was changed ($D)"
}
canary_dry_net() {
	local bad=0
	reads_begin dry-net
	dry_one jail '^RESULT DRY RUN dry-run: nothing was done$' f3_tool nfs7-jail.sh dry-run --run "$RUN" || bad=1
	dry_one prep-net '^RESULT DRY RUN prep-net: nothing was done$' rocky_tool nfs7-rocky.sh prep-net --run "$RUN" || bad=1
	[ "$bad" = 0 ] || { say "RESULT STOP dry-net: a dry run did not pass (above; $D)"; return 1; }
	say "RESULT PASS dry-net: nfs7-jail.sh apply and nfs7-rocky.sh prep-net would run; nothing was changed ($D)"
}
