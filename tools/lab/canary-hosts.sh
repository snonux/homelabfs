# shellcheck shell=bash disable=SC2034 # the steps that source it read them
# canary-hosts.sh (CN5): what the steps smoke, load, unload, verdict and the rule
# for f3's ZFS cache know of the two hosts: every name, address and size, here
# and nowhere else in them. A host profile (the rehearsal's two VMs) replaces
# this one file before `plan`, which copies and hashes it. The logins are
# guestgate.sh's; canary-load.sh, which runs alone on the client, has its own
# line SERVER= at its top.

H_CLIENT_NAME=Rocky     # how the messages call the client's host
H_JAIL=hfsnfs7          # the jail in which the daemon runs (nfs7-jail.sh)
H_ARC_MAX=1610612736    # the most that the server's ZFS cache may be allowed: 1.5 GiB
H_ARC_WHY='a limit set at runtime is gone after a start of the host' # said when it is missing
H_MNT_PROFILE=p2        # the mount's options (nfs7-client.sh)
H_CLOCKS_S=3            # how far a host's clock may be from this machine's (the evaluator: 5)
