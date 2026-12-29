# CSI with two workers, in throwaway VMs

**VMs in a cloud container, not the lab.** 2026-12-27, tasks `ya5` and `zb5`, by the
[plan](../../../design/Canary-plan/10-csi-cases.md). Two FreeBSD 15.1 hosts and two Rocky 9 workers with k3s v1.36.8, SELinux enforcing,
**emulated without KVM: no time here counts**. The driver ran for the first time against real kubelets. `nfs_csi`, `shared_readers` and
`distinct_server_cas` were on in the run's own files only; they stay off by default.

RESULT_TABLE

Each case's `log.txt` has every look with what was seen. Addresses are the VMs' own; the volumes and keys are deleted.

## In several runs, not in one

A run stops at the first case that is not PASS. It is then repeated from that case on, and cases that had passed were not run again.
RUNS

## What it shows

- One volume is never given to a second worker while the first may still use it: not in a partition, not after a power cut, not when two pods
  wait for each other. A force-deleted pod went on writing at `csi-w1`, and `csi-w0` got the volume only after `csi-w1` had unstaged it.
- Readers on both workers at once work, each through its own host, and root on a worker can change nothing.
- Certificates: issued without a key leaving its node, six wrong sets refused, all replaced offline while the claims went on.
- A driver or kubelet restart, a planned daemon restart and a daemon that hangs cost no write; a killed daemon gives an I/O error until SIGHUP.

## What it does not show

- **After the power cut `rwo-a` stays blocked for everybody.** That is the expected answer while `guest_vm` is refused (`qc5`), not a way back.
- Nothing is replicated: both hosts had the reader's fixture by a copy, and a writer's data stays at its host.
- No real disk, no bhyve, no time limit, no third worker. The rest is in the plan, "What stays untested". **The lab step is still open.**
