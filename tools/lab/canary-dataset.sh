#!/bin/sh
# canary-dataset.sh (task qk5, CN2 of docs/design/Canary-plan.md): the ZFS
# dataset with a quota that holds one canary run. It is mounted where the
# jail tool wants its run directory, so that everything the run writes on the
# host counts against the quota. docs/design/Canary-plan.md, "The dataset
# tool": the rules, the defaults taken, what only real ZFS shows.
#
# Runs on the host as root, on stdin like the other lab tools:
#     ssh -o BatchMode=yes HOST "doas -n /bin/sh -s -- ACTION --run RUN [...]" \
#         < tools/lab/canary-dataset.sh
# Nothing calls it today: no driver, no other tool. It starts nothing itself.
#
# Actions (create and destroy are dry runs unless --apply: they print every
# changing command as "+ ..." and run only reads):
#   create   POOL/hfs-canary (not mounted, only if it is absent), then
#            POOL/hfs-canary/RUN with the quota, mounted at /var/tmp/hfs-nfs7-RUN
#            with mode 0700, then verify. Refused: a pool that is not ONLINE
#            or keeps less than 20% free after every canary quota is used; a
#            snapshot or replication job that covers the dataset; a mount
#            point that exists; a dataset of that name that this run did not
#            make. Run again after a cut it makes what is missing
#   verify   read-only: the dataset is this run's (name, run, mark, guid),
#            is as create left it, has no child, snapshot or bookmark, no
#            property that create did not set, no job covers it, and the
#            pool still has the room
#   destroy --dataset NAME
#            exactly one dataset, named in full: this run's, or the parent
#            if this run made it and it has no child. All of verify but the
#            room, and: no file in it, no jail on it, no open file. Checked
#            again directly before "zfs destroy NAME", which has no -r, -R
#            or -f; a busy dataset makes it fail and nothing is removed
#
# Review qk5 (K1 to K5, K8): the mount table must show the dataset at the run
# directory, once and with nothing over it; a zrepl file that is not understood
# in full counts as covering; a check that does not reach its end counts as
# failed; a dataset is absent only when ZFS says "dataset does not exist"; a
# name has one line; each call of zfs, zpool, jls, fstat and mount ends after
# 60 s, and the tool with it. A caller still bounds the whole call.
# Second look (L2 to L4): a changing command that the time limit ended is told
# as that (FAIL, status 1): what it did is not known, and the same action again
# reads what is there. Once a destroy of the run's dataset began and did not
# fail, create and verify pass no more: only destroy goes on. A dataset that a
# cut destroy left unmounted is mounted by a person ("zfs mount NAME").
#
# Options: --pool NAME only for a test pool on a file (hfsct...); --quota
# BYTES from 16 MiB to the default 4 GiB.
# A dataset is this run's when its two user properties, both set locally,
# name the run and the mark that this run's journal wrote before it made
# the dataset, and the guid is the one recorded after. Journal:
# /var/tmp/hfs-nfs7-keep/RUN/dataset.journal. Without it nothing is this
# run's, and a person removes the dataset.
# Exit status: 0 done, 1 failed (FAIL; also a command that the time limit
# ended), 2 refused or usage.
set -eu

ROOT=
NAMES=hfs-nfs7 # the jail tool's prefix: its run directory is /var/tmp/hfs-nfs7-RUN
KEEP_BASE=$ROOT/var/tmp/$NAMES-keep
ZREPL_CONF=$ROOT/usr/local/etc/zrepl/zrepl.yml
SANOID_CONF=$ROOT/usr/local/etc/sanoid/sanoid.conf
PERIODIC_CONF=$ROOT/etc/periodic.conf
POOL=zroot
LEAF=hfs-canary
QUOTA_MAX=4294967296
QUOTA_MIN=16777216
FLOOR_PCT=20
P=org.homelabfs:canary
AUTO=com.sun:auto-snapshot
TYPES=filesystem,volume,snapshot,bookmark
LIMIT=60          # seconds for one call of zfs, zpool, jls, fstat or mount
USED_MAX=8388608  # an emptied dataset uses less than 8 MiB (M11, FreeBSD 15.1: 5 s after 96 MiB were removed)
END=canary-dataset-check-ended

APPLY=0 RUN='' QUOTA='' TARGET='' BAD=0

usage() {
	echo "Usage: canary-dataset.sh {create|verify|destroy} --run canary-YYYYMMDD-rN [--apply] [--quota BYTES] [--pool hfsctNAME] [--dataset NAME (destroy)]" >&2
	exit 2
}
say() { printf '%s\n' "$*"; }
refuse() {
	printf 'REFUSED %s\n' "$*" >&2
	exit 2
}
fail() {
	printf 'FAIL %s\n' "$*" >&2
	exit 1
}
bad() {
	printf 'FAIL %s\n' "$*" >&2
	BAD=1
}
journal() {
	[ "$APPLY" = 1 ] || return 0
	printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >>"$JOURNAL"
}
# cmd COMMAND...: a changing command. One that the time limit ended is not
# "failed": it may go on in the kernel, so the journal says "cut" and no result.
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	rc=0
	timeout "$LIMIT" "$@" || rc=$?
	case $rc in 124 | 137) ;; *) return "$rc" ;; esac
	[ "$2" != destroy ] || journal "cut destroy dataset=${3-} after=${LIMIT}s end=unknown"
	fail "'$*' was ended by the time limit of $LIMIT s: whether it still goes on, and what it did, is not known. $(way_on)"
}
# way_on: what a person or the driver does after a call that was cut.
way_on() {
	echo "Call $ACTION again: it reads what is there. If $DS is there and not mounted after a destroy that was cut, a person runs 'zfs mount $DS' and calls destroy again"
}
# destroy_begun WHAT: 1 or 0 from the journal's lines for the run's dataset.
# "open": an intent that no line closes; zfs destroy may still run, or have run
# in part. "ever": zfs destroy was called at least once. A "not-run" result
# says that the last check refused and zfs destroy was not called.
destroy_begun() {
	[ -f "$JOURNAL" ] || { echo 0; return 0; }
	awk -v what="$1" -v a="intent destroy dataset=$DS" -v b="result destroy dataset=$DS rc=" '
		{ l = $0; sub(/^[^ ]* /, "", l) }
		l == a { o = 1; n++ } l == b "1" { o = 0 } l == b "not-run" { o = 0; n-- }
		END { print (what == "ever") ? (n > 0) : o + 0 }' "$JOURNAL"
}
# t COMMAND...: a read that ends after LIMIT seconds (status 124), so that no
# later step runs on what was read before a hang.
t() { timeout "$LIMIT" "$@"; }
# journaled 'TEXT': the journal has a line that ends with TEXT.
journaled() { [ -f "$JOURNAL" ] && grep -q " $1\$" "$JOURNAL"; }
# jget 'KIND WORD' KEY: the value of KEY= in the journal's last such line.
jget() {
	[ -f "$JOURNAL" ] || return 0
	sed -n "s/^[^ ]* $1 \\(.* \\)\\{0,1\\}$2=\\([^ ]*\\).*/\\2/p" "$JOURNAL" | tail -n 1
}

parse() {
	ACTION=${1-}
	[ $# -gt 0 ] && shift
	while [ $# -gt 0 ]; do
		case $1 in
		--apply) APPLY=1 ;;
		--run | --quota | --pool | --dataset)
			[ $# -ge 2 ] || usage
			case $1 in --run) RUN=$2 ;; --quota) QUOTA=$2 ;; --pool) POOL=$2 ;; --dataset) TARGET=$2 ;; esac
			shift
			;;
		*) usage ;;
		esac
		shift
	done
	case $RUN$POOL in *[!a-z0-9-]*) usage ;; esac # one line each: grep looks at every line by itself
	printf '%s\n' "$RUN" | grep -Eq '^canary-[0-9]{8}-r[0-9]{1,3}$' || usage
	[ "$POOL" = zroot ] || printf '%s\n' "$POOL" | grep -Eq '^hfsct[a-z0-9]{1,16}$' || usage
	case $QUOTA in *[!0-9]* | 0*) usage ;; esac
	[ ${#QUOTA} -le 10 ] || usage
	PARENT=$POOL/$LEAF
	DS=$PARENT/$RUN
	MNT=$ROOT/var/tmp/$NAMES-$RUN
	KEEP=$KEEP_BASE/$RUN
	JOURNAL=$KEEP/dataset.journal
	keep_safe
	MARK=$(jget 'intent create' mark)
	case $MARK in *[!0-9a-f]*) refuse "the journal's mark is not whole: $JOURNAL; a person looks" ;; esac
	[ ! -s "$JOURNAL" ] || [ ${#MARK} = 32 ] || refuse "the journal's first line was cut: $JOURNAL; a person looks"
	quota_of_run
	case $ACTION in
	destroy) [ "$TARGET" = "$DS" ] || [ "$TARGET" = "$PARENT" ] || refuse "destroy takes --dataset $DS (or $PARENT, if this run made it), nothing else" ;;
	*) [ -z "$TARGET" ] || usage ;;
	esac
}

# keep_safe: the journal and its folders are the caller's own, no links and
# closed to others (/var/tmp is open to every user), and the last line is whole.
keep_safe() {
	for f in "$KEEP_BASE" "$KEEP" "$JOURNAL"; do
		[ ! -h "$f" ] || refuse "$f is a link: the journal is not read or written through it"
		[ -e "$f" ] || continue
		# shellcheck disable=SC2012 # one fixed path; owner and mode as ls prints them
		l=$(ls -ldn "$f") || refuse "cannot read $f"
		[ "$(printf '%s\n' "$l" | awk '{print $3}')" = "$(id -u)" ] || refuse "$f does not belong to the caller"
		case $l in ?????w* | ????????w*) refuse "$f can be written by others" ;; esac
	done
	[ ! -s "$JOURNAL" ] || [ -z "$(tail -c 1 "$JOURNAL")" ] || refuse "the journal's last line was cut: $JOURNAL; a person looks"
}

# quota_of_run: the journal's quota decides once a create began.
quota_of_run() {
	q=$(jget 'intent create' quota)
	if [ -n "$q" ]; then
		[ -z "$QUOTA" ] || [ "$QUOTA" = "$q" ] || refuse "this run's dataset was begun with quota $q, not $QUOTA"
		QUOTA=$q
	fi
	[ -n "$QUOTA" ] || QUOTA=$QUOTA_MAX
	[ "$QUOTA" -ge "$QUOTA_MIN" ] && [ "$QUOTA" -le "$QUOTA_MAX" ] || refuse "quota $QUOTA is not between $QUOTA_MIN and $QUOTA_MAX bytes"
}

# --- what is there (read-only) -------------------------------------------------

# exists NAME: 0 it is there; 1 only when ZFS says that it does not exist.
# Any other answer ends the call: a failed read is not "absent".
exists() {
	if answer=$(t zfs list -H -o name "$1" 2>&1); then
		[ "$answer" = "$1" ] || refuse "zfs list $1 answered '$answer': nothing is known, nothing is done"
		return 0
	fi
	case $answer in *"dataset does not exist"*) return 1 ;; esac
	fail "cannot tell whether $1 exists: $answer"
}
prop() { t zfs get -Hp -o value "$2" "$1" 2>/dev/null; }

# mode_of PATH: as ls prints it, "drwx------" (the same on FreeBSD and Linux).
# shellcheck disable=SC2012 # one fixed path, and stat(1) differs between the two
mode_of() { ls -ld "$1" 2>/dev/null | cut -c1-10; }

# local_is DATASET PROPERTY VALUE: set on the dataset itself, not inherited.
# A read that fails or is ended by the time limit is not "not this run's".
local_is() {
	is=$(t zfs get -Hp -o value,source "$2" "$1" 2>&1) || fail "cannot read $2 of $1 (an error, or the time limit of $LIMIT s): $is"
	[ "$is" = "$(printf '%s\tlocal' "$3")" ]
}

# mine DATASET KIND: refused unless this run made it (mark, run, guid).
mine() {
	[ -n "$MARK" ] || refuse "$1 exists and this run's journal names no create: not made by this run; left as it is"
	[ "$(jget 'intent create' dataset)" = "$DS" ] || refuse "this run's journal is for another dataset than $DS"
	local_is "$1" "$P-mark" "$MARK" || refuse "$1 does not carry this run's mark as its own property: not made by this run; left as it is"
	local_is "$1" "$P-run" "$RUN" || refuse "$1 does not name run $RUN as its own property: not made by this run; left as it is"
	g=$(jget "made $2" guid)
	[ -n "$g" ] || [ "$ACTION" = create ] || refuse "this run's journal notes no guid for $1: only create goes on without one"
	[ -z "$g" ] || has=$(prop "$1" guid) || fail "cannot read the guid of $1 (an error, or the time limit of $LIMIT s)"
	[ -z "$g" ] || [ "$has" = "$g" ] || refuse "$1 has another guid than the one this run made: left as it is"
}

# expect DATASET TABLE: TABLE has lines "property<TAB>value<TAB>source"
# ("*": any source); each difference is one FAIL line.
expect() {
	names=$(printf '%s\n' "$2" | cut -f1 | tr '\n' ',' | sed 's/,$//')
	got=$(t zfs get -Hp -o property,value,source "$names" "$1" 2>&1) || { bad "cannot read the properties of $1: $got"; return 0; }
	while IFS='	' read -r name value source; do
		is=$(printf '%s\n' "$got" | awk -F'\t' -v n="$name" '$1 == n {print $2; exit}')
		from=$(printf '%s\n' "$got" | awk -F'\t' -v n="$name" '$1 == n {print $3; exit}')
		[ "$source" != '*' ] || from='*'
		[ "$is" = "$value" ] && [ "$from" = "$source" ] || bad "$1: $name is '$is' ($from), create left '$value' ($source)"
	done <<EOF
$2
EOF
}

# nothing_else DATASET ALLOWED...: no child, snapshot or bookmark, and no
# locally set or received property but ALLOWED.
nothing_else() {
	ds=$1
	shift
	if all=$(t zfs list -H -o name -r -t "$TYPES" "$ds" 2>&1); then
		more=$(printf '%s\n' "$all" | grep -Fvx "$ds" | tr '\n' ' ')
		[ -z "$more" ] || bad "$ds has children, snapshots or bookmarks that create did not make: $more"
	else
		bad "cannot list what is below $ds: $all"
	fi
	if set_here=$(t zfs get -H -o property -s local,received all "$ds" 2>&1); then
		for name in $set_here; do
			case " $* " in *" $name "*) ;; *) bad "$ds: property $name was not set by create" ;; esac
		done
	else
		bad "cannot read the set properties of $ds: $set_here"
	fi
}

# dataset_state: the run's dataset is as create left it, and mounted.
dataset_state() {
	expect "$DS" "type	filesystem	*
origin	-	*
mounted	yes	*
quota	$QUOTA	local
mountpoint	$MNT	local
canmount	on	local
readonly	off	local
sync	standard	local
$AUTO	false	local
reservation	0	*
refreservation	0	*
refquota	0	*"
	nothing_else "$DS" quota mountpoint canmount readonly sync "$AUTO" "$P-run" "$P-mark" reservation refreservation refquota
	[ -d "$MNT" ] && [ ! -h "$MNT" ] || { bad "$MNT is not a directory"; return 0; }
	reasons mounted_here
	mode=$(mode_of "$MNT")
	[ "$mode" = drwx------ ] || bad "$MNT has mode $mode, create left drwx------"
}

# mounted_here: prints why the run directory is not the dataset. The property
# "mounted" does not say where: the mount table must have the dataset once, at
# the run directory, and nothing else on or below that directory. The line
# must go on with " (zfs, ": a directory "RUN-DIRECTORY (old)" is another one.
mounted_here() {
	table=$(t mount 2>&1) || { echo "cannot read the mount table: $table"; return 0; }
	printf '%s\n' "$table" | awk -v ds="$DS" -v mnt="$MNT" '
		index($0, ds " on ") == 1 { d++; if (index($0, ds " on " mnt " (zfs, ") == 1) here++ }
		index($0, " on " mnt " (") { m++ }
		index($0, " on " mnt "/") { below++ }
		END {
			if (d != 1 || m != 1 || here != 1)
				print "the mount table does not show " ds " at " mnt ", once and with nothing over it (" d + 0 " mounts of the dataset, " m + 0 " on the directory)"
			if (below) print "something is mounted below " mnt
		}'
}

parent_state() {
	expect "$PARENT" "type	filesystem	*
origin	-	*
mounted	no	*
mountpoint	none	local
canmount	off	local"
	nothing_else "$PARENT" mountpoint canmount "$P-run" "$P-mark"
}

# zrepl_covers: prints the pattern of a zrepl job that selects the dataset,
# and "UNREAD why" for everything that this reader does not follow in full;
# UNREAD counts as covering. Each "filesystems:" block is one job's filter;
# in it the longest pattern that matches decides, and "x<" is x with all
# below it. Every line that names a filter must be a block that was read,
# and every job of a type with a filter must have one.
zrepl_covers() {
	! grep -Eqs '^[^#]*zrepl_config' "$ROOT/etc/rc.conf" "$ROOT/etc/rc.conf.local" || echo "UNREAD rc.conf names a zrepl configuration of its own"
	if [ ! -e "$ZREPL_CONF" ]; then
		rc=0
		t pgrep -x zrepl >/dev/null 2>&1 || rc=$?
		case $rc in 1) return 0 ;; 0) echo "UNREAD zrepl runs and $ZREPL_CONF is absent" ;; *) return 1 ;; esac
		return 0
	fi
	[ -r "$ZREPL_CONF" ] || { echo "UNREAD it cannot be opened"; return 0; }
	awk -v ds="$DS" "$ZREPL_AWK" "$ZREPL_CONF"
}
# shellcheck disable=SC2016 # awk's own variables
ZREPL_AWK='
function indent(s) { match(s, /^ */); return RLENGTH }
function unread(why) { print "UNREAD line " NR ": " why }
function close_block() { if (!inblock) return; if (!entries) unread("a filter without entries"); else if (yes > no) print yes_pat; inblock = 0 }
function score(pat,   base) {
	base = pat; sub(/<$/, "", base)
	if (pat !~ /<$/) return (base == ds) ? 2 * length(base) + 1 : -1
	return (base == "" || base == ds || index(ds, base "/") == 1) ? 2 * length(base) : -1
}
BEGIN { split("push snap source", f, " "); for (i in f) filtered[f[i]] = 1
	n = split("pull sink periodic cron manual tcp tls ssh+stdinserver stdinserver local grid last_n regex not_replicated stdout syslog prometheus command", o, " ")
	for (i = 1; i <= n; i++) other[o[i]] = 1 }
/\t/ { unread("a tab") }
/^ *(#|$)/ { next }
{ line = $0; sub(/ +#.*$/, "", line); sub(/ +$/, "", line); low = tolower(line) }
/^---|^\.\.\.|<<:|: *[&*!|>]|^ *- *[&*!]|[{}\[\]]/ { unread("YAML that this reader does not follow") }
inblock && indent(line) <= block { close_block() }
low ~ /filesystems|datasets|include/ && line !~ /^ *(- )?filesystems:$/ { unread("a filter in a form that is not read"); next }
line ~ /^ *(- )?filesystems:$/ {
	sub(/- /, "  ", line); block = indent(line); inblock = 1; entries = 0; first = yes = no = -1; blocks++; next
}
low ~ /(^|[ "\047-])type["\047]? *:/ {
	if (line !~ /^ *(- )?type: *["\047]?[a-z_+]+["\047]?$/) { unread("a type in a form that is not read"); next }
	kind = line; sub(/^.*: *["\047]?/, "", kind); sub(/["\047]$/, "", kind)
	if (kind in filtered) jobs++; else if (!(kind in other)) unread("the type " kind " is not known")
	if (inblock) unread("a type inside a filter")
	next
}
inblock {
	ind = indent(line); gsub(/^ *|["\047]/, "", line)
	if (first < 0) first = ind
	if (ind != first) unread("a filter entry with another indent than the first: no YAML that zrepl takes")
	if (line ~ /\\/) unread("a pattern with an escape")
	if (line !~ /: *(true|false)$/) { unread("a filter entry that is not a pattern with true or false"); next }
	entries++; value = line; sub(/^.*: */, "", value); sub(/ *: *(true|false)$/, "", line)
	if ((blocks, line) in seen) unread("the same pattern twice")
	seen[blocks, line] = 1
	s = score(line)
	if (value == "true" && s > yes) { yes = s; yes_pat = line }
	if (value == "false" && s > no) no = s
}
END { close_block(); if (blocks != jobs) unread(jobs + 0 " jobs of a type with a filter, " blocks + 0 " filters read") }'

# other_jobs: prints why another known snapshot tool may take the dataset.
# It returns 1 when it could not read something.
other_jobs() {
	if [ -e "$SANOID_CONF" ]; then
		[ -r "$SANOID_CONF" ] || { echo "the sanoid configuration cannot be read"; return 0; }
		sections=$(sed -n 's/^ *\[ *\(.*[^ ]\) *\] *$/\1/p' "$SANOID_CONF") || return 1
		for name in $sections; do
			case $DS/ in "$name"/*) echo "sanoid has a section for $name" ;; esac
		done
	fi
	for f in "$PERIODIC_CONF" "$PERIODIC_CONF.local"; do
		[ -e "$f" ] || continue
		[ -r "$f" ] || { echo "$f cannot be read"; continue; }
		! grep -Eiq '^[^#]*snap.*enable.*=.*yes' "$f" || echo "$f enables periodic snapshots"
	done
	if exists "$PARENT"; then # a list that fails or hangs is not "no snapshot"
		snaps=$(t zfs list -H -o name -d 1 -t snapshot "$PARENT" 2>&1) || return 1
		[ -z "$snaps" ] || echo "$PARENT has snapshots: something takes them"
	fi
	for ds in "$DS" "$PARENT" "$POOL"; do # the nearest that exists: what the dataset inherits
		exists "$ds" || continue
		props=$(t zfs get -H -o property all "$ds" 2>&1) || return 1
		printf '%s\n' "$props" | sed -n "s|^org\\.znapzend:.*|$ds has the snapshot property &|p"
		return 0
	done
	echo "pool $POOL does not exist"
}

# covered: every reason why a snapshot or replication job may take the dataset.
covered() {
	z=$(zrepl_covers) || return 1
	why=$(printf '%s\n' "$z" | sed -n 's/^UNREAD //p' | head -n 1)
	[ -z "$why" ] || echo "the filters of $ZREPL_CONF cannot be read with certainty ($why): that counts as covered"
	hit=$(printf '%s\n' "$z" | grep -v '^UNREAD ' | head -n 1)
	[ -z "$hit" ] || echo "a zrepl job selects the dataset with '$hit'"
	other_jobs
}

# room: the pool keeps FLOOR_PCT of its size free after every dataset below
# the parent has used its whole quota, this run's included. Prints the reason if not.
room() {
	line=$(t zpool list -Hp -o size,free,health "$POOL" 2>&1) || { echo "cannot read pool $POOL: $line"; return 0; }
	size=$(printf '%s\n' "$line" | cut -f1) free=$(printf '%s\n' "$line" | cut -f2)
	case "$size$free" in '' | *[!0-9]*) echo "cannot read size and free space of pool $POOL: $line"; return 0 ;; esac
	[ "$(printf '%s\n' "$line" | cut -f3)" = ONLINE ] || { echo "pool $POOL is $(printf '%s\n' "$line" | cut -f3), not ONLINE"; return 0; }
	claims=$QUOTA
	if exists "$PARENT"; then
		rows=$(t zfs list -Hp -o name,quota,used -d 1 -t filesystem,volume "$PARENT" 2>&1) || { echo "cannot list $PARENT: $rows"; return 0; }
		claims=$(printf '%s\n' "$rows" | awk -F'\t' -v parent="$PARENT" -v ds="$DS" -v q="$QUOTA" '
			$1 == parent { next }
			$1 == ds { seen = 1 }
			$2 !~ /^[1-9][0-9]*$/ || $3 !~ /^[0-9]+$/ { print "none " $1; bad = 1; exit }
			{ sum += ($2 > $3) ? $2 - $3 : 0 }
			END { if (!bad) printf "%.0f\n", sum + (seen ? 0 : q) }')
		case $claims in none*) echo "${claims#none } has no quota: the room cannot be bounded"; return 0 ;; esac
	fi
	floor=$((size * FLOOR_PCT / 100))
	[ $((free - claims)) -ge "$floor" ] || echo "pool $POOL has $free bytes free; with $claims still claimed by canary quotas less than $FLOOR_PCT% ($floor) would stay"
}

# in_use: prints what holds the mounted dataset or is in it.
in_use() {
	paths=$(t jls path 2>&1) || { echo "cannot list the jails: $paths"; return 0; }
	printf '%s\n' "$paths" | while read -r path; do
		case $path/ in "$MNT"/*) echo "a jail has its root at $path" ;; esac
	done
	open=$(t fstat -f "$MNT" 2>&1) || { echo "cannot list open files on $MNT: $open"; return 0; }
	case $open in USER*) ;; *) echo "cannot list open files on $MNT: fstat printed no header"; return 0 ;; esac
	open=$(printf '%s\n' "$open" | sed 1d)
	[ -z "$open" ] || echo "files are open on $MNT: $(printf '%s\n' "$open" | head -n 3 | tr '\n' ';')"
	entries=$(ls -A "$MNT" 2>&1) || { echo "cannot list $MNT: $entries"; return 0; }
	[ -z "$entries" ] || echo "$MNT is not empty ($(printf '%s\n' "$entries" | wc -l | tr -d ' ') entries): a kept volume goes only after a person has looked"
	used=$(prop "$DS" used) || used=''
	case $used in '' | *[!0-9]*) echo "cannot read how much $DS uses"; return 0 ;; esac
	[ "$used" -le "$USED_MAX" ] || echo "$DS uses $used bytes although $MNT looks empty: after files were removed ZFS follows some seconds later, else a person looks"
}

# reasons CHECK: each line that CHECK prints is a FAIL line. A CHECK that
# failed or did not reach its end is one too: no answer is not a good answer.
reasons() {
	found=$("$1" && echo "$END") || true
	case $found in *"$END") ;; *) bad "the check '$1' did not reach its end: it counts as failed" ;; esac
	each_bad "$(printf '%s\n' "$found" | grep -Fvx "$END" || true)"
}

# each_bad: one FAIL line per line on stdin.
each_bad() {
	while read -r why; do [ -z "$why" ] || bad "$why"; done <<EOF
$1
EOF
}

# --- actions -----------------------------------------------------------------------

parent_make() {
	if exists "$PARENT"; then
		[ "$(prop "$PARENT" type)" = filesystem ] || refuse "$PARENT exists and is no filesystem"
		if [ -n "$MARK" ] && local_is "$PARENT" "$P-mark" "$MARK" && [ -z "$(jget 'made parent' guid)" ]; then
			journal "made parent guid=$(prop "$PARENT" guid)" # the create before was cut here
		fi
		say "$PARENT exists"
		return 0
	fi
	cmd zfs create -o canmount=off -o mountpoint=none -o "$P-run=$RUN" -o "$P-mark=${MARK:-NEW-MARK}" "$PARENT"
	journal "made parent guid=$(prop "$PARENT" guid)"
}

# finish_create: the dataset exists and is this run's.
finish_create() {
	[ -n "$(jget 'made dataset' guid)" ] || journal "made dataset guid=$(prop "$DS" guid)"
	if [ "$APPLY" = 1 ]; then # a dataset that ZFS made and did not mount here: no chmod of another directory
		reasons mounted_here
		[ "$BAD" = 0 ] || refuse "$DS was made and is not mounted at $MNT (lines above); a person looks"
	fi
	[ "$(mode_of "$MNT")" = drwx------ ] || cmd chmod 0700 "$MNT"
	[ "$APPLY" = 1 ] || return 0
	verify
	journal "result create rc=0"
	say "PASS create $DS at $MNT"
}

create() {
	if exists "$DS"; then
		mine "$DS" dataset
		[ "$(destroy_begun ever)" = 0 ] || refuse "a destroy of $DS was begun: create confirms nothing after that, the dataset may go at any time. $(ACTION=destroy way_on)"
		say "$DS exists and is this run's"
		finish_create
		return 0
	fi
	! journaled "intent destroy dataset=$DS" && [ -z "$(jget 'made dataset' guid)" ] || refuse "this run's dataset was made before and is gone; a new one takes a new run name"
	reasons room
	reasons covered
	[ "$BAD" = 0 ] || refuse "no dataset is made (lines above)"
	if [ -e "$MNT" ] || [ -h "$MNT" ]; then
		[ -n "$MARK" ] && [ -d "$MNT" ] && [ ! -h "$MNT" ] && [ -z "$(ls -A "$MNT")" ] || refuse "$MNT exists: a mount would hide it; left as it is"
	fi
	if [ -z "$MARK" ] && [ "$APPLY" = 1 ]; then
		MARK=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
		[ ${#MARK} = 32 ] || fail "no mark could be made"
		journal "intent create dataset=$DS quota=$QUOTA mark=$MARK"
	fi
	parent_make
	cmd zfs create -o "quota=$QUOTA" -o "mountpoint=$MNT" -o canmount=on -o readonly=off -o sync=standard \
		-o "$AUTO=false" -o "$P-run=$RUN" -o "$P-mark=${MARK:-NEW-MARK}" "$DS"
	finish_create
}

verify() {
	exists "$DS" || fail "$DS is absent"
	mine "$DS" dataset
	[ "$(destroy_begun open)" = 0 ] || fail "a destroy of $DS was begun and its end is not known: the dataset may go at any time. $(ACTION=destroy way_on)"
	dataset_state
	reasons covered
	reasons room
	[ "$BAD" = 0 ] || fail "$DS is not as create left it or may not be used (lines above)"
	say "PASS verify $DS: quota $QUOTA, mounted at $MNT"
}

# may_go: every check of a destroy; refused with the reasons.
may_go() {
	BAD=0
	if [ "$TARGET" = "$PARENT" ]; then
		[ -n "$(jget 'made parent' guid)" ] || refuse "$PARENT was not made by this run; left as it is"
		mine "$PARENT" parent
		parent_state
	else
		mine "$DS" dataset
		dataset_state
		reasons in_use
	fi
	[ "$BAD" = 0 ] || ! journaled "intent destroy dataset=$TARGET" || [ "$TARGET" != "$DS" ] || say "A destroy of $DS was begun before. $(way_on)" >&2
	[ "$BAD" = 0 ] || refuse "$TARGET is in use or not as create left it (lines above); nothing is removed"
}

destroy() {
	if ! exists "$TARGET"; then
		t zpool list -Hp -o size,free,health "$POOL" >/dev/null 2>&1 || fail "pool $POOL cannot be read: whether $TARGET is absent is not known"
		say "$TARGET is absent"
		journaled "intent destroy dataset=$TARGET" || return 0 # else a destroy of this run was cut
		[ "$TARGET" != "$DS" ] || [ ! -d "$MNT" ] || cmd rmdir "$MNT" || fail "$MNT is left: not empty"
		journaled "result destroy dataset=$TARGET rc=0" || journal "result destroy dataset=$TARGET rc=0"
		return 0
	fi
	may_go
	journal "intent destroy dataset=$TARGET"
	if [ "$APPLY" = 1 ]; then # again, directly before; a refusal here closes the intent
		(may_go) || { rc=$?; journal "result destroy dataset=$TARGET rc=not-run"; exit "$rc"; }
	fi
	cmd zfs destroy "$TARGET" || { journal "result destroy dataset=$TARGET rc=1"; fail "zfs destroy $TARGET failed; nothing is forced"; }
	[ "$TARGET" != "$DS" ] || [ ! -d "$MNT" ] || cmd rmdir "$MNT" || fail "$MNT is left: not empty"
	journal "result destroy dataset=$TARGET rc=0"
	[ "$APPLY" = 0 ] || say "PASS destroy $TARGET"
}

main() {
	parse "$@"
	case $ACTION in
	create | destroy) ;;
	verify) [ "$APPLY" = 0 ] || refuse "verify is read-only; it takes no --apply" ;;
	*) usage ;;
	esac
	umask 077
	if [ "$APPLY" = 1 ]; then
		mkdir -p "$KEEP"
	elif [ "$ACTION" != verify ]; then
		say "DRY RUN: nothing is changed (add --apply)"
	fi
	"$ACTION"
	[ "$APPLY" = 1 ] || [ "$ACTION" = verify ] || say "RESULT DRY RUN $ACTION: nothing was done"
}

main "$@"
