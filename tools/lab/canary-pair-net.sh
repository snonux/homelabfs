#!/bin/bash
# canary-pair-net.sh (task yk5): a command in a network of its own that has the
# loopback and nothing else. docs/lab/Canary-rehearsal.md, "The network of the pair".
#
#   canary-pair-net.sh COMMAND [ARGS...]      most often: canary-pair-net.sh bash
#
# From there no host of the lab can be reached by the network, whatever stands on
# PATH. Both VMs and canary-rehearse.sh run in the SAME one: each call makes a new
# one, so start one shell with it and do everything there. No root is needed; the
# capabilities that set the loopback up are given away before COMMAND begins.
# A socket file leads out of it all the same (an open ssh ControlMaster, libvirt).
#
# Exit status: that of COMMAND; 2 usage; 9 there is more than the loopback.
set -u
[ $# -gt 0 ] || { sed -n '5p' "$0" >&2; exit 2; }
# shellcheck disable=SC2016 # the inner bash expands it
exec unshare --user --map-current-user --keep-caps --net bash -c '
ip link set lo up
[ "$(ip -o link | wc -l)" = 1 ] && [ -z "$(ip route)$(ip -6 route | grep -v "dev lo")" ] || { echo "REFUSED more than the loopback is here" >&2; exit 9; }
exec setpriv --inh-caps=-all --ambient-caps=-all --bounding-set=-all "$@"' canary-pair-net "$@"
