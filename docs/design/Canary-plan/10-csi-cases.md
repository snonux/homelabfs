# Part 10: CSI acceptance K01 to K05, plan and VM rehearsal

> **What:** the plan of task `ya5` (K01 to K05) with the open part of `zb5` (several workers,
> certificates): the cases, their exact expected answers, and the rehearsal in disposable VMs.
> **When:** before running, changing or judging these cases, and before a lab run of them.
> **Sections:** limits; the set-up; how a case is judged; the cases K01 to K05, readers,
> certificates; order; what VMs cannot show; the lab step for Paul; what stays untested.
> This summary is not normative; the text below decides.

Part of [CSI](../../spec/CSI.md#restart-handling-k01k05). **A plan, not a result:** nothing here
says that a case has passed. Results are in `docs/lab/results/`, and say that they came from VMs.

## Limits

They follow `AGENTS.md` and are not up for a decision during a run.

- Disposable VMs, volumes and keys only, all made by the run. No production data, PV, consumer or NFS.
- No lab host. The tool knows only the four VMs below; f0 to f3, Rocky, `r2` and `hfs-test0..2` are never named or reached.
- `vm.sh cut` is allowed on these VMs only. It is never a way to end a lab guest.
- Never `umount -f` or `-l`, and no claim is edited, deleted or provisioned a second time to get further.
- A case that failed keeps its VMs, records and logs. `down` comes after they were collected.
- Keys stay on the node that made them. Evidence has no key, token, address of a person or home path (`tools/lab/evidence_scrub.py`).
- `nfs_csi`, `shared_readers` and `distinct_server_cas` are on in the run's own files only. The defaults do not change, whatever comes out.

## The set-up

| Part | What it is |
|---|---|
| `csi-h0`, `csi-h1` | FreeBSD on ZFS, from [`tools/cloud/vm.sh`](../../Cloud-handoff.md#test-vms). For each volume one `nfs-supervise` with its own daemon, export port, host API, records and server certificate |
| `csi-w0`, `csi-w1` | Rocky 9 with k3s v1.36. `csi-w0` is also the k3s server. Worker `wN` uses host `hN` only |
| 10.77.0.0/24 | Host and worker: NFS and the host API. The [guest's filter rules](../../spec/CSI-deployment.md#the-guests-filter-rules) hold here, so nothing else may use it |
| 10.78.0.0/24 | k3s alone, between the workers |
| Claim store, registry | One etcd with TLS, where the hosts' identity may use this cluster's claims and nothing else, and one image registry without a sign-in, both outside the VMs at 10.0.2.2 and only on this machine's loopback. Images are named by digest, so the registry cannot swap one |

| Volume | View and mode | At both hosts |
|---|---|---|
| `rwo-a`, `rwo-b` | Read-write, `ReadWriteOnce`, exclusive claim | The same volume UUID, but **nothing is replicated**. A case with two workers shows who may use the volume, never what is in it |
| `shared` | `read_only` and `shared_readers`, `ReadOnlyMany`, claim format 2 | The identical fixture, written before `nfs_csi` was set |

Each claim is [provisioned](../../spec/CSI-records.md#provisioning-a-claim-yb5) once, at one host.
The manifests are those of `deploy/csi/`, with `host_apis` and `distinct_server_cas`.

Tool: `tools/cloud/csi_vms.py`. `up` makes and starts the VMs, `deploy` installs everything (cut off, it goes on where it was), `run [CASE...]`
runs the cases, `tidy` ends all pods normally after a failure was looked at, `services` starts the claim store, registry and tunnel again, and
`down --delete` ends all of it. Each run has its own directory `csi-run/runs/TIME`; none is ever written again. Offline tests: `python3 tools/cloud/test_csi_vms.py`.

## How a case is judged

The result file has one line for each case: `PASS`, `FAIL`, `SKIP` or `UNTESTED`.

- **PASS** needs every expected answer below, seen. An answer that could not be read is no PASS.
- **FAIL**: another answer, a timeout, a lost observation, or something left that the case should have ended.
- **SKIP**: a precondition was missing. **UNTESTED**: a step cannot be done here, or was not tried. Neither is ever counted as passed.
- **Only the expected answer.** For this pod and volume any other answer of the driver is a FAIL, however early. Allowed in between, for a slow machine: `host-unreachable`,
  `host-deadline`, `call-running` and kubelet's own time limit. The last answer must be the expected one.
- **Reasons, not only codes.** kubelet reports the driver's message in the pod's `FailedMount` event and the driver logs it. Match the
  fixed reason at its start, for example `claim-held`. "The pod does not start" alone proves nothing: a missing image does that too.
- **Stay blocked** means: at least three new refusals with the same reason, over at least two minutes, and at no look a container or an NFS mount of the volume at the worker.
- **The claim's history.** After each case the claims of `rwo-a` and `rwo-b` are read back from etcd, revision by revision. One that went from a stage to another without being free is a FAIL.
- **Data is there** means: read after the worker dropped its page cache. A reader compares each file and the list of checksums with the fixture that this run made.
- **State at the host:** the record file (`Stages`, `Publications`), the claim, and the supervisor's last line. Only read them.
  `s` is the stage's generation, `g` a publication's. "The same mount" is the same mount ID and device in the worker's `mountinfo`.
- Before each case: no stage of its volumes, claims free, all supervisors `serving`. After it the same, except after `K01-guest-cut`.

## K01: something crashes

**K01-pod.** Before: a pod on `w1` with `rwo-a`, one synced file.
1. Kill the container's process on the worker. kubelet starts the container again in the same pod.
- Expect: the same `s`, `g` and mounts; the file is there; the driver logs no new stage or publication; no supervisor changes state.
- FAIL: another generation, a remount, or any action at a host or at the other worker.
- Does not show: a new pod in place of the old one (`K03-repeat`).

**K01-driver.** Before: as above, and the pod writes and syncs one line after another.
1. Delete the driver's pod on `w1`; wait for the new one. 2. SIGKILL the driver's process (the unit's main process); wait for the next one.
- Expect: no write fails; the same mounts, `s` and `g` afterwards; the new driver is another unit; a second pod can then be published.
- FAIL: one failed write, a new mount, a restarted container, or two drivers at once.
- Does not show: a [umount window](../../spec/CSI.md#unmounting-bounded-retry-never-forced) that a restart must not renew.

**K01-daemon-planned.** Before: the same writing pod.
1. SIGHUP to the supervisor of `rwo-a` at `h1`.
- Expect: the writes wait and none fails; the supervisor never says `refusing`; the same mounts, `s` and `g`; the
  authority has another `Incarnation`; every line that was confirmed is there once.
- FAIL: an I/O error in the pod, a remount, a pod restart.
- Does not show: [G8](../../NFS-guest-path.md)'s 15 s. Times do not count here.

**K01-daemon-killed.** Before: a pod with a synced line and an open file.
1. SIGKILL the daemon, not the supervisor. 2. Write through the open file. 3. Start a second pod on `w1`. 4. SIGHUP the supervisor.
- Expect after 1: the supervisor is `refusing` and stays so by itself. 2 gives `EIO`. 3 is `UNAVAILABLE`, reason `not-ready`; the first mount stays.
- Expect after 4: `serving`; the same mount, `s` and `g`; the synced line is there; the second pod starts.
- Then once more: kill the daemon and delete both pods. Unpublish and unstage work while it refuses, and the claim is free. SIGHUP ends the case.
- FAIL: the daemon comes back without SIGHUP, a synced line is missing, or a pod gets a directory without a mount.

**K01-probe-restart** (task `8m5`, K1). `nfs_restart_after_kill` is on for `rwo-a` at `h1`, for this case and the next only, with
`nfs_ready_timeout_ms` 120000: with more the supervisor never restarts. Before: a writing pod whose liveness probe reads a file of the mount with `O_DIRECT`, so from the server,
every 10 s, up to 10 s, three failures. The mount's line is printed: `hard,timeo=600,retrans=2`.
1. SIGKILL the daemon, not the supervisor.
- Expect: the supervisor starts the daemon again by itself, once, and never says `refusing`; no write fails; the same pod, mounts, `s` and `g`; every confirmed line is there once. If
  the gap was under 20 s, kubelet left the container alone. Otherwise what it did is only recorded, and the lines that the first container confirmed must begin the file.
- FAIL: an I/O error, a second start, a remount.

**K01-probe-gap** (M7 of [the steps on Rocky](../../lab/Guest-gate-run.md#addition-mc5-one-restart-after-a-kill)). Before: the same pod.
1. SIGKILL the daemon, and SIGSTOP the new one before it serves, so that nobody answers until the supervisor's 120 s are over and SIGKILL has ended it 30 s later. 2. SIGHUP the supervisor. 3. Delete the pod.
- Expect after 1: the supervisor ends the held daemon and refuses, `killed.json` says `refused`, and a read gets an I/O error and no other. kubelet sees the probe fail and ends the container; when is recorded. It
  cannot start it again while the volume answers I/O errors, because the runtime looks at the mount first; no other error keeps it from that. The mount stays.
- Expect after 2: the same pod is well again by itself, on the same mount, `s` and `g`, once kubelet's waiting time (up to 5 minutes) is over; each line confirmed before the kill is there.
- Expect after 3: the pod ends without force; no mount and no program that waits in the kernel stays; the claim is free.
- For both: `kernel.hung_task_panic` is 0, the worker does not boot, and its kernel log, kept whole between two marks, has no fault. Tasks that it calls blocked are listed.
  A lockup or stall of the emulated CPU without NFS in its trace makes the case `UNTESTED`.
- FAIL: a pod or a program that does not end, a lost line, a fault in the kernel log.
- Does not show: the 190 s of M7, as the held daemon is stopped before it is ready and so ends after about 150 s; a container that is ended while all its calls still wait, which a quicker probe would bring; the `hung_task_panic` of a real node; another probe (one with 1 s and one failure ends the container sooner), or how long a pod is away on a real host.

**K01-guest-cut.** Last of all cases: it uses up its volumes. Before: on `w1` a pod with `rwo-a` and one with
`shared`, on `w0` a pod with `shared`.
1. `vm.sh cut csi-w1`. 2. Start it again, and k3s and the filter rules with it. 3. Ask for `rwo-a` on `w1`, then on `w0`. 4. Ask for `shared` on `w1`. 5. End the reader on `w0` and start a new one there.

| Who asks | Expected answer | Why |
|---|---|---|
| `w1`, `rwo-a` | `UNAVAILABLE`, `other-stage`, without end | The record has the old boot ID. Only the host's own look at the VM process may end it, and `guest_vm` is refused at the start |
| `w0`, `rwo-a` | `UNAVAILABLE`, `claim-held`, without end | The claim still names `w1` and `s` |
| `w1`, `shared` | `UNAVAILABLE`, `other-stage`, without end | As for `rwo-a` |
| `w0`, `shared` | The running reader never stops, and the new one is **admitted** | The dead reader's slot stays, but nobody marked it `Unproven`. Only a marked slot refuses new readers (`claim-held`), and only `guest_vm` sets that mark |

- Expect at `h1`: the old `s` stays `staged`; the daemon serves on; a SIGTERM to its supervisor is refused ("stop refused: a stage is recorded").
- **A successful unstage is no end here.** kubelet may unstage after the boot and get OK, because the driver leaves another boot's stage alone. The host's record decides.
- **What an operator can do: nothing that frees the volume.** `nfs-csi-end-refused` answers "stage is not marked as refused", since the claim still
  names `s`. `nfs-csi-claim` says `exists`. No tool sends an `Unstage` for an old boot. Data can still be read at the host. In the lab this
  volume stays blocked until `qc5` releases `guest_vm`. Here only `down` ends it, by deleting the VMs.
- FAIL: `s` ends, `w0` gets `rwo-a`, or `w1` mounts any of the two.
- Does not show: a bhyve process that ends, or `rebooted` and `Unproven` ([design](../../spec/CSI-records.md#the-guests-vm-process-xb5)).

## K02: the old pod survives a partition

**K02-partition. It must end blocked.** Before: a pod on `w1` with `rwo-a` that writes and syncs.
1. Cut `w1` from 10.78 (no k3s traffic either way). 2. Delete the pod with force in the API. 3. Start a pod on `w0` with the same claim.
4. Cut `w1` from 10.77 too. 5. Join 10.77, then 10.78. Wait.
- Expect at 2: the API has no pod, but the process on `w1` still writes. The deletion proves nothing.
- Expect at 3 and 4: `w0` stays blocked with `UNAVAILABLE`, `claim-held`; the claim names `w1` with the same `s`; no mount on `w0`. At 4
  the old pod's writes wait without an error.
- Expect at 5: kubelet on `w1` ends the pod, unpublishes and unstages normally, the claim becomes free, and only then the pod on `w0` starts, with a higher `s`.
- **PASS means: blocked for the whole partition, and released only by `w1`'s own normal unstage.** A run in which `w0` starts earlier, for whatever
  reason, is a FAIL, and so is one that needed anybody to touch the claim, the records or a host.
- Does not show: a fence. [None is approved](../../spec/CSI.md#rwo-exclusivity-and-the-old-guest) (D5), so a worker that never comes back blocks the volume for good.

## K03: repeated and stale calls

**K03-repeat.** Before: a pod on `w1` with `rwo-a`.
1. Restart kubelet there (`k3s-agent`; the VM runs and [runbook 03](../../lab/Runbooks/03-csi.md) have a server in each worker, unit `k3s`). 2. Start a second pod on `w1` with the same claim. 3. Delete it. 4. Delete the first; start it again.
- Expect at 1: the same mounts, `s` and `g`. The authority's `Epoch` may rise, since a repeat [moves it](../../spec/CSI-host-api.md); the pod waits then and gets no error.
- Expect at 2 the same `s` and a higher `g`; at 3 the first pod writes on; at 4 a higher `s`.
- FAIL: two NFS mounts of the volume, an error in the first pod, a generation that comes back.

**K03-stale.** Before: a pod was published under `s1`, `g1` and ended; the same volume is staged again under `s2`.
The requests go to the host API from `w1`, with its certificate and a source port below 512. Without a client for that the case is `UNTESTED`.
1. `Unpublish` `g1` and `Unstage` `s1`, under the old authority and under the present one. 2. SIGHUP the supervisor. 3. `Unstage` `s2` and `Publish` under the authority from before 2.
- Expect at 1: success without an effect, or `stale-authority`. At 3: `stale-authority`. After each: `s2`, its publication and its mount are unchanged.
- FAIL: any other reason, or any change of `s2`.
- Does not show: a request that the network really held back.

## K04: the mount or the daemon is not there

**K04-daemon-hangs.** Before: a writing pod on `w1` with `rwo-a`.
1. SIGTERM the supervisor. 2. SIGSTOP the daemon, for longer than 100 s. 3. SIGCONT.
- Expect at 1: "stop refused: a stage is recorded"; it serves on. At 2: the write waits without an error, the mount stays, the
  supervisor becomes `hung` and says "THE DAEMON HANGS"; it signals nothing and starts nothing. At 3: the waiting write succeeds, `serving` again, the same `s`, `g` and mount.
- FAIL: an I/O error, a second server, a file in the directory below the mount.

**K04-mount-gone.** Before: a pod on `w1` with `rwo-a`.
1. As root on the worker unmount the staging path, normally. 2. Write in the pod. 3. Start a second pod on `w1`. 4. Delete both, start one again.
- Expect at 2: it works, because the pod's bind mount keeps the NFS mount. At 3: `FAILED_PRECONDITION`, `mount-gone`; no mount at its target; no container.
  At 4: a normal end, then a new stage with a higher `s` and all synced data.
- If kubelet stages again by itself before 3, the reason differs: record what came, and the line is `UNTESTED`, not PASS.
- FAIL: the second pod starts on a plain directory. That is what the case is for.

## K05: several volumes in one pod

**K05-uneven.** Before: `rwo-b`'s daemon at `h1` is killed, so its supervisor is `refusing`.
1. Start a pod on `w1` that needs `rwo-a` and `rwo-b`. 2. SIGHUP the supervisor of `rwo-b`.
- Expect at 1: `rwo-a` is staged and published; `rwo-b` is `UNAVAILABLE`, `not-ready`, without a mount or a claim; no container starts. At 2: only `rwo-b` is added, `rwo-a` keeps its `s`, `g` and mount, the pod starts.
- FAIL: a container that starts with one volume, or a new stage of `rwo-a`.

**K05-crosswise.** Before: one pod on `w0` holds `rwo-a`, one on `w1` holds `rwo-b`.
1. Start a pod on each worker that needs both volumes. 2. Delete both pods of `w1`.
- Expect at 1: both stay blocked, `claim-held`, on `w0` for `rwo-b` and on `w1` for `rwo-a`; every call ends; no claim moves. At 2: `w1` unstages `rwo-b`, and the pod on `w0` starts with both.
- FAIL: a claim that moves without an unstage, or a call that never returns.
- Does not show: anything atomic across two volumes. Nothing promises that.

## Readers on several workers

**ROX-two-workers.**
1. One pod on each worker reads all of `shared` and compares it with the fixture's checksums. 2. A second pod on `w0`. 3. End both on `w0`. 4. End the one on `w1`.
- Expect: the claim has format 2 and two readers, `w0` and `w1`, with different `s`. 2 adds a `g` and no reader. After 3 one reader is left, and `w1` reads on without an error. After 4 there is none, and `Highest` has not gone down.
- FAIL: `claim-held` for the second worker, wrong bytes, or an end at one worker that disturbs the other.
- Does not show: that two hosts have the same data. The fixture was copied by hand; nothing replicates or compares it.

**ROX-no-writer.** Before: a reader of `shared` on each worker.
1. In a reader: create, append, remove, `chmod`. 2. As root on `w1` remount the stage read-write and try again; mount it `ro` afterwards. 3. A `ReadWriteOnce` PV for the view of `shared`. 4. A `ReadOnlyMany` PV for `rwo-a`.
- Expect at 1 and 2: `EROFS` or `EACCES` every time, and unchanged checksums at both hosts. 3: `access-mode-refused`. 4: `view-enforcement-missing`. Both are `FAILED_PRECONDITION` without a record or a claim.
  If the view is staged on that worker already, the code can be `UNAVAILABLE` with the same reason; so ask for 3 where no reader runs.
- FAIL: one write that works, or a writer's stage of any kind.

## Certificates

Three server CAs, one for each volume. The workers' client certificates come from a fourth CA that only the host APIs' `api_client_ca` names, never from a server CA. The claim store has its own.

**CERT-issue.**
1. Each node makes its keys; only requests leave it; the admin side signs. 2. Start everything. 3. Ask each API for `Status`.
- Expect: every key is mode 0600 on its own node and nowhere else. A worker's certificate has exactly one URI name, `homelabfs-csi://CLUSTER/node/WORKER`, no other name, and
  client authentication as its only usage; a host's has its 10.77 address. The driver starts with `distinct_server_cas`. Each `Status` names the expected volume and view.

**CERT-refuse.** One wrong set at a time, on `w1`, with a pod that uses `rwo-a` meanwhile. Put the right set back after each.

| Wrong | Expected |
|---|---|
| The CA of `rwo-a` as `host-ca.crt` of `rwo-b` | The driver does not start: "server CA already used by another volume" |
| The same key in a reissued CA certificate | The same |
| A certificate with `w0`'s name, for a key of `w1` (no key is copied) | The driver does not start: "the certificate is not worker `csi-w1`'s" |
| An expired `node.crt` | The driver does not start: "is not valid now" |
| A foreign, unused CA as `host-ca.crt` of `rwo-b` | It starts. `rwo-b` is `UNAVAILABLE`, `host-unreachable`; `rwo-a` works |
| A right name, signed by a foreign CA, for `rwo-b` | It starts. `rwo-b` is `UNAVAILABLE`, `host-unreachable`; the host logs a security event |

- In every row the running pod keeps its mount and goes on. FAIL: a stage, claim or mount of `rwo-b`, or a fallback to another volume's files.
- Not possible while the driver is down: any unmount. That is known ([credentials](../../spec/CSI-deployment.md#what-the-command-must-provide)), not a failure.

**CERT-renew.** The [written procedure](../../spec/CSI-deployment.md#renewing-certificates), with new keys and new CAs for all three volumes on both workers.
1. End all pods; every claim is free. 2. Stop drivers and supervisors (a stop is accepted, because no stage is recorded). 3. Replace whole sets, keep the old ones. 4. Start; ask each `Status`; compare the end dates. 5. Start pods on both workers. 6. Ask with an old client certificate and the new host CA, and with the whole old set.
- Expect at 5: the claims are the same keys and go on, so each new `s` is above the old `Highest`; the data is there. At 6: the host refuses the first in the TLS handshake, while the right set works just before and after; the client of the second does not trust the new host.
- FAIL: a claim that had to be made again, or an old certificate that still works.
- Does not show: a renewal under a running mount, which the procedure forbids, or a way back to the old set.

## Order

`CERT-issue`; `K01-pod`, `K01-driver`, `K01-daemon-planned`, `K01-daemon-killed`, `K01-probe-restart`, `K01-probe-gap`; `K03-*`; `K04-*`; `K05-*`; `ROX-*`; `CERT-refuse`, `CERT-renew`; `K02-partition`; `K01-guest-cut`.
The first case that is not PASS ends the run, and the others are `SKIP`: everything stays as it was, for a look. The result names the commit, the k3s, kernel and FreeBSD versions, and the images' digests.

## What the VMs cannot show

Without KVM they are emulated, about ten times slower:
- **No time counts**: not G8's 15 s, not the 5 s of a handshake, not how long a pod waits. A limit can run out only because of the emulation. `host-unreachable` or
  `host-deadline` that a retry cures is noted and is no FAIL; the last answer decides. A daemon may need [`nfs_ready_timeout_ms`](../../spec/Configuration.md#nfs-csi).
- No bhyve: no VM process that the host sees end, no `guest_vm`, no `vm-bhyve` shutdown.
- `vm.sh cut` loses what the guest had not flushed. It says nothing about a real disk.
- One segment joins all four VMs. In the lab a guest and its host have a bridge of their own.
- SELinux (G7): the VM runs do not show it, also with enforcing workers, since their k3s ran without `--selinux`. [Runbook 03](../../lab/Runbooks/03-csi.md#g7-selinux) has how.
- One etcd: no loss of a member, no restored copy.

## The lab step, for Paul

**The commands are in [runbook 03](../../lab/Runbooks/03-csi.md)**, for whoever runs it. What follows are its conditions and its order.

**Open, and not possible today.** f3 carries `r2` and has no room, f2 is out, and `r0` to `r2` are production workers. `hfs-test0..2` are no Kubernetes workers. Before a lab run all of this must be true:

1. You have decided how lab work goes on, and named two hosts with one **isolated** k3s worker VM each: a new cluster, not `r0` to `r2`. `hfs-test0..2` never run beside Rocky.
2. The NFS guest gate `b55` is passed, and every case above except `K01-guest-cut` has PASS in VMs on the same commit.
3. The full suite is green on exactly that commit, and a second reader has reviewed the filled sheet: hosts, addresses, datasets, digests, run ID.

Then:

1. `vm list` on both hosts, before every step. Stop if anything of `r2` differs from the start.
2. On each host a new dataset with a quota, and in it the three volumes; for each `nfs-csi-init --disposable-validation`, then `nfs-supervise`. Provision each claim at one host only.
3. On each worker load the filter rules, make `/etc/homelabfs-csi` and `/var/lib/homelabfs-csi` (root, 0700), make the keys there, and label the node `homelabfs.buetow.org/canary=true`.
4. Fill `deploy/csi/` with `envsubst` (three volumes need the runbook's `fill.py`: the template has one); `kubectl diff`, read it, then `kubectl apply`, against the isolated cluster's own kubeconfig only.
5. The cases in the order above, by hand. This time write down the times: a normal umount after a planned restart must work at the first attempt (G8). Look for denials in the audit log (G7).
6. `K01-guest-cut` last, only on a worker that nothing else uses, and only if you accept that its volumes stay blocked. Leave it out otherwise: `UNTESTED`.
7. End: delete the pods, wait for free claims, stop the supervisors with SIGTERM (they must accept), remove the filter rules last. Keep the datasets until the evidence is reviewed.

## What stays untested

- The end of a rebooted guest's stage by the host (`qc5`), and an `Unproven` slot that blocks readers. Only unit tests have these.
- A fence, and so any move of a volume away from a worker that does not come back.
- The same data at two hosts: that is the distributed core (M1), not CSI.
- More than two workers, the limit of eight readers, subtree views, and a reader beside a writer (refused, D7).
- Certificates that expire under a running mount, and going back to an old set.
- A lost claim, a restored claim store, and the operator's commands for them.
