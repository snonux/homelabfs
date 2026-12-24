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
# Options: --pool NAME only for a test pool on a file (hfsct...); --quota
# BYTES from 16 MiB to the default 4 GiB.
# A dataset is this run's when its two user properties, both set locally,
# name the run and the mark that this run's journal wrote before it made
# the dataset, and the guid is the one recorded after. Journal:
# /var/tmp/hfs-nfs7-keep/RUN/dataset.journal. Without it nothing is this
# run's, and a person removes the dataset.
# Exit status: 0 done, 1 failed (FAIL), 2 refused or usage.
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
cmd() {
	say "+ $*"
	[ "$APPLY" = 1 ] || return 0
	"$@"
}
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
	printf '%s\n' "$RUN" | grep -Eq '^canary-[0-9]{8}-r[0-9]{1,3}$' || usage
	[ "$POOL" = zroot ] || printf '%s\n' "$POOL" | grep -Eq '^hfsct[a-z0-9]{1,16}$' || usage
	case $QUOTA in *[!0-9]* | 0*) usage ;; esac
	[ ${#QUOTA} -le 10 ] || usage
	PARENT=$POOL/$LEAF
	DS=$PARENT/$RUN
	MNT=$ROOT/var/tmp/$NAMES-$RUN
	KEEP=$KEEP_BASE/$RUN
	JOURNAL=$KEEP/dataset.journal
	MARK=$(jget 'intent create' mark)
	quota_of_run
	case $ACTION in
	destroy) [ "$TARGET" = "$DS" ] || [ "$TARGET" = "$PARENT" ] || refuse "destroy takes --dataset $DS (or $PARENT, if this run made it), nothing else" ;;
	*) [ -z "$TARGET" ] || usage ;;
	esac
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

exists() { zfs list -H -o name "$1" >/dev/null 2>&1; }
prop() { zfs get -Hp -o value "$2" "$1" 2>/dev/null; }

# mode_of PATH: as ls prints it, "drwx------" (the same on FreeBSD and Linux).
# shellcheck disable=SC2012 # one fixed path, and stat(1) differs between the two
mode_of() { ls -ld "$1" 2>/dev/null | cut -c1-10; }

# local_is DATASET PROPERTY VALUE: set on the dataset itself, not inherited.
local_is() {
	[ "$(zfs get -Hp -o value,source "$2" "$1" 2>/dev/null)" = "$(printf '%s\tlocal' "$3")" ]
}

# mine DATASET KIND: refused unless this run made it (mark, run, guid).
mine() {
	[ -n "$MARK" ] || refuse "$1 exists and this run's journal names no create: not made by this run; left as it is"
	[ "$(jget 'intent create' dataset)" = "$DS" ] || refuse "this run's journal is for another dataset than $DS"
	local_is "$1" "$P-mark" "$MARK" || refuse "$1 does not carry this run's mark as its own property: not made by this run; left as it is"
	local_is "$1" "$P-run" "$RUN" || refuse "$1 does not name run $RUN as its own property: not made by this run; left as it is"
	g=$(jget "made $2" guid)
	[ -z "$g" ] || [ "$(prop "$1" guid)" = "$g" ] || refuse "$1 has another guid than the one this run made: left as it is"
}

# expect DATASET TABLE: TABLE has lines "property<TAB>value<TAB>source"
# ("*": any source); each difference is one FAIL line.
expect() {
	names=$(printf '%s\n' "$2" | cut -f1 | tr '\n' ',' | sed 's/,$//')
	got=$(zfs get -Hp -o property,value,source "$names" "$1" 2>&1) || { bad "cannot read the properties of $1: $got"; return 0; }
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
	if all=$(zfs list -H -o name -r -t "$TYPES" "$ds" 2>&1); then
		more=$(printf '%s\n' "$all" | grep -Fvx "$ds" | tr '\n' ' ')
		[ -z "$more" ] || bad "$ds has children, snapshots or bookmarks that create did not make: $more"
	else
		bad "cannot list what is below $ds: $all"
	fi
	if set_here=$(zfs get -H -o property -s local,received all "$ds" 2>&1); then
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
	mode=$(mode_of "$MNT")
	[ "$mode" = drwx------ ] || bad "$MNT has mode $mode, create left drwx------"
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
# or UNREAD when a filter cannot be read. Each "filesystems:" block is one
# job's filter; in it the longest pattern that matches decides, and "x<" is
# x with all below it.
zrepl_covers() {
	[ -e "$ZREPL_CONF" ] || return 0
	[ -r "$ZREPL_CONF" ] || { echo UNREAD; return 0; }
	awk -v ds="$DS" '
	function indent(s) { match(s, /^ */); return RLENGTH }
	function close_block() { if (!inblock) return; if (!entries) print "UNREAD"; else if (yes > no) print yes_pat; inblock = 0 }
	function score(pat,   base) {
		base = pat; sub(/<$/, "", base)
		if (pat !~ /<$/) return (base == ds) ? 2 * length(base) + 1 : -1
		return (base == "" || base == ds || index(ds, base "/") == 1) ? 2 * length(base) : -1
	}
	/^ *(#|$)/ { next }
	inblock && indent($0) <= block { close_block() }
	/^ *(- )?filesystems:/ {
		if ($0 !~ /filesystems: *(#.*)?$/) print "UNREAD"
		line = $0; sub(/- /, "  ", line); block = indent(line); inblock = 1; entries = 0; yes = no = -1; next
	}
	inblock {
		line = $0; sub(/ *#.*$/, "", line); gsub(/^ *|["\047]/, "", line)
		if (line !~ /: *(true|false)$/) { print "UNREAD"; next }
		entries++; value = line; sub(/^.*: */, "", value); sub(/ *: *(true|false)$/, "", line)
		s = score(line)
		if (value == "true" && s > yes) { yes = s; yes_pat = line }
		if (value == "false" && s > no) no = s
	}
	END { close_block() }' "$ZREPL_CONF"
}

# other_jobs: prints why another known snapshot tool may take the dataset.
other_jobs() {
	if [ -e "$SANOID_CONF" ]; then
		sed -n 's/^\[\(.*\)\] *$/\1/p' "$SANOID_CONF" 2>/dev/null | while read -r name; do
			case $DS/ in "$name"/*) echo "sanoid has a section for $name" ;; esac
		done
		[ -r "$SANOID_CONF" ] || echo "the sanoid configuration cannot be read"
	fi
	for f in "$PERIODIC_CONF" "$PERIODIC_CONF.local"; do
		[ ! -e "$f" ] || ! grep -Eiq '^[^#]*snap.*enable.*=.*yes' "$f" 2>/dev/null || echo "$f enables periodic snapshots"
		[ ! -e "$f" ] || [ -r "$f" ] || echo "$f cannot be read"
	done
	! exists "$PARENT" || [ -z "$(zfs list -H -o name -d 1 -t snapshot "$PARENT" 2>&1)" ] || echo "$PARENT has snapshots: something takes them"
	for ds in "$DS" "$PARENT" "$POOL"; do # the nearest that exists: what the dataset inherits
		exists "$ds" || continue
		zfs get -H -o property all "$ds" 2>/dev/null | grep '^org\.znapzend:' | sed "s|^|$ds has the snapshot property |"
		return 0
	done
}

# covered: every reason why a snapshot or replication job may take the dataset.
covered() {
	z=$(zrepl_covers)
	case $z in
	*UNREAD*) echo "the filters of $ZREPL_CONF cannot be read with certainty" ;;
	?*) echo "a zrepl job selects the dataset with '$(printf '%s\n' "$z" | head -n 1)'" ;;
	esac
	other_jobs
}

# room: the pool keeps FLOOR_PCT of its size free after every dataset below
# the parent has used its whole quota, this run's included. Prints the reason if not.
room() {
	line=$(zpool list -Hp -o size,free,health "$POOL" 2>&1) || { echo "cannot read pool $POOL: $line"; return 0; }
	size=$(printf '%s\n' "$line" | cut -f1) free=$(printf '%s\n' "$line" | cut -f2)
	case "$size$free" in '' | *[!0-9]*) echo "cannot read size and free space of pool $POOL: $line"; return 0 ;; esac
	[ "$(printf '%s\n' "$line" | cut -f3)" = ONLINE ] || { echo "pool $POOL is $(printf '%s\n' "$line" | cut -f3), not ONLINE"; return 0; }
	claims=$QUOTA
	if exists "$PARENT"; then
		rows=$(zfs list -Hp -o name,quota,used -d 1 -t filesystem,volume "$PARENT" 2>&1) || { echo "cannot list $PARENT: $rows"; return 0; }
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

# in_use: prints what holds the mounted dataset.
in_use() {
	paths=$(jls path 2>&1) || { echo "cannot list the jails: $paths"; return 0; }
	printf '%s\n' "$paths" | while read -r path; do
		case $path/ in "$MNT"/*) echo "a jail has its root at $path" ;; esac
	done
	open=$(fstat -f "$MNT" 2>&1) || { echo "cannot list open files on $MNT: $open"; return 0; }
	open=$(printf '%s\n' "$open" | sed 1d)
	[ -z "$open" ] || echo "files are open on $MNT: $(printf '%s\n' "$open" | head -n 3 | tr '\n' ';')"
	entries=$(ls -A "$MNT" 2>&1) || { echo "cannot list $MNT: $entries"; return 0; }
	[ -z "$entries" ] || echo "$MNT is not empty ($(printf '%s\n' "$entries" | wc -l | tr -d ' ') entries): a kept volume goes only after a person has looked"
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
	[ "$(mode_of "$MNT")" = drwx------ ] || cmd chmod 0700 "$MNT"
	[ "$APPLY" = 1 ] || return 0
	verify
	journal "result create rc=0"
	say "PASS create $DS at $MNT"
}

create() {
	if exists "$DS"; then
		mine "$DS" dataset
		say "$DS exists and is this run's"
		finish_create
		return 0
	fi
	! journaled "intent destroy dataset=$DS" && [ -z "$(jget 'made dataset' guid)" ] || refuse "this run's dataset was made before and is gone; a new one takes a new run name"
	each_bad "$(room)"
	each_bad "$(covered)"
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
	dataset_state
	each_bad "$(covered)"
	each_bad "$(room)"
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
		each_bad "$(in_use)"
	fi
	[ "$BAD" = 0 ] || refuse "$TARGET is in use or not as create left it (lines above); nothing is removed"
}

destroy() {
	if ! exists "$TARGET"; then
		say "$TARGET is absent"
		journaled "intent destroy dataset=$TARGET" || return 0 # else a destroy of this run was cut
		[ "$TARGET" != "$DS" ] || [ ! -d "$MNT" ] || cmd rmdir "$MNT" || fail "$MNT is left: not empty"
		journaled "result destroy dataset=$TARGET rc=0" || journal "result destroy dataset=$TARGET rc=0"
		return 0
	fi
	may_go
	journal "intent destroy dataset=$TARGET"
	[ "$APPLY" = 0 ] || may_go # again, directly before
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
