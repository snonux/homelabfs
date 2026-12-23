# shellcheck shell=bash disable=SC2154
# guestgate-pins.sh (task 5d5; batch review 8, N5): what nfs7-rocky.sh's pin-check
# misses, a mount that only one thread of a live process holds, in a mount namespace of
# its own. It reads threads only if the main thread ended.
#
# Not a script of its own: guestgate.sh sends the unchanged nfs7-rocky.sh without its
# last line (main "$@"), then this file, to `bash -s` on Rocky, for `pin-check` and for
# `rollback`, which begins with one. Arguments, output and exit status are those of
# nfs7-rocky.sh.

eval "plain_$(declare -f pin_one)"

# pin_one DIR LABEL process|thread: nfs7-rocky.sh's, then the threads of a live process
# whose mount namespace is not the process's. The comparison is the shell's own, without
# a process for each thread. A namespace that cannot be compared is read.
pin_one() {
	local dir=$1 state t
	state=$(proc_state "$dir")
	plain_pin_one "$@"
	[ "$3" = process ] || return 0
	# That one has read the threads; a main thread that ended does not come back.
	case $state in Z | X) return 0 ;; esac
	if [ ! -d "$dir/task" ]; then
		[ ! -e "$dir/mountinfo" ] || echo "UNREADABLE $2: $dir/task cannot be read (state ${state:-unknown})"
		return 0
	fi
	for t in "$dir"/task/[0-9]*; do
		[ "${t##*/}" != "${dir##*/}" ] || continue
		[ "$t/ns/mnt" -ef "$dir/ns/mnt" ] || pin_one "$t" "$2/${t##*/}" thread
	done
}

main "$@"
