# Runbook 03: the CSI cases with two hosts and two k3s workers

> **What:** how to run K01 to K05, the readers and the certificates of
> [part 10](../../design/Canary-plan/10-csi-cases.md) (task `ya5`), first by the tool on a machine with KVM, then by hand in the lab.
> **When:** with the hosts named and the preconditions below true; for an agent that has only this repository.
> **Sections:** State; What it shows; Stage A, the tool with KVM; Stage B, what the lab run needs; When to stop; Set up;
> The cases; G8, the times; G7, SELinux; The end and the way back; Evidence and report; The two scripts.
> This summary is not normative; the text below decides, and for what a case must answer part 10 decides.

## State

**Nothing of this has run on the lab.** In VMs without KVM all cases of part 10 passed on 2026-12-29 ([17](../results/20261229-csi-vms/about.txt),
[the two with a probe](../results/20261229-csi-probe/about.txt)). The commands of stage B are those of `tools/cloud/csi_vms.py` with other addresses. What
could be tried without a lab was, on 2026-12-31 on one Linux machine: every verb of `fill.py`, the claim store and registry, and one host's three volumes from
`node-init` to the first claim, `Status` over the host API, a kill, SIGHUP, new certificates and SIGTERM. No VM, no kubelet and no FreeBSD took part.

Read [01, before every run](01-before-every-run.md) first: access, the look that a host is free, evidence, report. It is not repeated here.

## What it shows

- **`ya5`**: the cases on real hosts, each worker on a bridge of its own to its host, with real times.
- **G8** through the driver: how long a normal umount needs after a restart. **G7** with k3s, which the VM runs do **not** show ([why](#g7-selinux)).
- **`8m5`**: the two probe cases with the gaps of a real host ([K1, K4, K5](../../Deployment-readiness.md#3-before-the-automatic-restart-k4-and-k5)).
- It does not show replication, a fence, or a worker that never comes back:
  [what stays untested](../../design/Canary-plan/10-csi-cases.md#what-stays-untested).

## Stage A: the tool on a machine with KVM

Any Linux machine that carries nothing of value, with 4 CPUs, 9 GB of free memory and the internet. Not a lab host. It gives real-time numbers for everything
but bhyve and a real disk, and it proves the commit. Do it before stage B, on the same commit.

1. `test -w /dev/kvm && echo yes` must print `yes`. Otherwise it works too, but no time counts.
2. `tools/cloud/setup.sh`, then `go install github.com/google/go-containerregistry/cmd/crane@v0.21.7`: `setup.sh` does not install `crane`.
3. `git status --short` must be empty. `python3 tools/cloud/test_csi_vms.py` must end with `OK`.
4. `python3 tools/cloud/csi_vms.py up`, then `... deploy`. The last line is `deployed`. If `deploy` breaks off, read the error and call it again: it goes on
   where it was.
5. `python3 tools/cloud/csi_vms.py run`, or in the parts of step 6 (then each part ends with exit code 0 and only `PASS`, and all parts together have the 19 cases). It must end with `total: 19 PASS, 0 FAIL, 0 SKIP, 0 UNTESTED, of 19 cases` and exit code 0. Without KVM: 20 minutes
   for step 4, 80 for the 17 older cases. With KVM nobody has measured it: write it down. Anything else: keep the VMs, read
   `~/hfs-vms/csi-run/runs/TIME/CASE/log.txt`, and do not start stage B.
6. The umount counters of both workers, for the [table](#g8-the-times), begin at 0 with each new driver, and the last case boots `csi-w1`. So give `run` the names of the cases in parts, in
   [their order](../../design/Canary-plan/10-csi-cases.md#order) (`run CERT-issue K01-pod`, then the next), and read them before `K01-driver`, `CERT-refuse`, `CERT-renew` and `K01-guest-cut`. For `csi-w1` (`csi-w0`: port 2420):
   `ssh -i ~/hfs-vms/csi-w1/key -p 2421 -o UserKnownHostsFile=~/hfs-vms/csi-w1/known_hosts root@127.0.0.1 'cat /var/lib/node_exporter/textfile_collector/*.prom'`
7. Copy every `runs/TIME` of this run, never the rest of `csi-run` (it has keys and a token), then go to [Evidence](#evidence-and-report). `result.txt` must say `KVM yes`.
   Then `python3 tools/cloud/csi_vms.py down --delete`.

## Stage B: what the lab run needs

**The tool cannot do this stage, by design.** Fixed in `tools/cloud/csi_lab.py`: the four VM names with their ssh ports on `127.0.0.1` and root's key from
`vm.sh` (`SSH_PORTS`, `ssh`), the addresses (`wire`), the claim store and registry at `10.0.2.2` (`OUTSIDE`); in `csi_vms.py` and `csi_cases.py` the pool
`hfsdata0`, the interfaces `eth1` and `eth2`, and `vm.sh cut`. A version for other machines is **not built**. So `fill.py` below only makes the files, with
the tool's own functions, and a person sends them and runs the cases.

All of this must be true first. If one line is not, stop and say which in `TODO.md`:

1. Paul has decided how lab work goes on, and named two hosts with one **isolated** k3s worker VM each: a new cluster. Never `r0` to `r2`, `hfs-test0..2` or
   Rocky.
2. Stage A passed on exactly this commit, all but `K01-guest-cut` at least; the full suite is green on it.
3. The two worker VMs exist. No script here makes them on a lab host (**not built**). Each: Rocky 9, 2 GiB (`csi-w0` 3), SELinux enforcing, the hostname
   `csi-w0` or `csi-w1`, and **three** interfaces: management (ssh for root by key), storage (a bridge of its host without an uplink, nothing else on it) and
   cluster (between the two workers). The storage addresses have the prefix **/24**, since the filter rules are written for that, and no other interface of the
   worker is in that network; else every stage ends with `guest-filter-missing`. `systemctl is-active firewalld` says `inactive`. K02 cuts the last two, so ssh must not use them. Have the console ready.
4. A third machine, "here", Linux on amd64, with this checkout, `go`, `crane`, `openssl`, `curl` and `python3`. The hosts reach it at one RFC 1918 address on
   port 2379, and the workers on 5000, not over the storage bridge. The registry has no sign-in, so that network must be closed to others.
5. On each host a pool with 10 GiB free and no `/hfs` (the paths are fixed). No replication or snapshot job may take the new dataset in: look at the
   configuration of `zrepl`. A packet filter of the host must let its worker reach ports 20490 to 20492 and 7443 to 7445 on the storage address, and nobody
   else.
6. The filled sheet has the values of `values.json`, the pools, the commit, the image digests (`images` in `run.json`, which has the k3s token too) and the
   run ID, and a second reader has reviewed it. It has no secret; keep it out of the repository if an address is not there yet.

## When to stop

Besides [the common rules](01-before-every-run.md):

- `doas vm list` on both hosts before every numbered step and every case. Stop if anything but the two workers differs from the first look.
- The first case that is not `PASS` ends the run. Change nothing, collect, write it down. The other cases are `SKIP`.
- Never `umount -f` or `-l`, never SIGKILL to a supervisor. No claim is edited, deleted or provisioned a second time, whatever seems to block.
- A volume that a dead worker holds stays blocked. No command here frees it, and none is to be looked for.
- Never print a file of `$RUN/csi-run/ca`, `etcd-tls`, `*.key`, `token`, `run.json` or `kubeconfig`.

## Set up

1. **Here.** Make the run's directory outside the checkout, put [the two scripts](#the-two-scripts) in it, and write `values.json` and `ssh_config`
   (`Host csi-h0`, `csi-h1`, `csi-w0`, `csi-w1`, each with `HostName`, `User`, `UserKnownHostsFile` and `StrictHostKeyChecking yes`; the workers with
   `User root`). Interface names as `ip link` shows them in the workers.

   ```sh
   umask 077; export RUN=$HOME/hfs-csi-lab-1; mkdir "$RUN" "$RUN/nodes" "$RUN/req"; cd CHECKOUT
   cat >"$RUN/values.json" <<'EOF'
   {"store": "HERE_ADDRESS", "storage_if": "eth1", "cluster_if": "eth2",
    "storage_ip": {"csi-h0": "...", "csi-w0": "...", "csi-h1": "...", "csi-w1": "..."},
    "cluster_ip": {"csi-w0": "...", "csi-w1": "..."}}
   EOF
   . "$RUN/helpers.sh"; for m in $ALL; do on $m 'hostname; id -u'; done     # four names, each with 0
   F new && F store                                                          # no output; some minutes
   claims; echo $?                                                           # nothing, then 0
   ```
   **Never call `F store` twice:** it would give the claim store a new CA under a running etcd, so `fill.py` refuses. If only the images failed, `F services`. If the claim store failed
   ("not within 60 s"), read `$RUN/csi-run/etcd.log`, stop it **and the registry** (the PIDs in
   `$RUN/csi-run/*.pid`), and begin with a new `RUN`. Behind a proxy, `no_proxy` must have the address.
2. **The hosts.** `POOL` is the host's own. `failmode` must be `wait`; if it is not, **do not change it**: leave out both probe cases (`UNTESTED`).

   ```sh
   on csi-h0 'zpool get -H -o value failmode POOL; ls -d /hfs'               # wait; No such file or directory
   on csi-h0 'zfs create -o mountpoint=/hfs -o quota=8G POOL/hfs-csi && chmod 700 /hfs && mkdir -m 700 /hfs/bin /hfs/keys /hfs/keys/etcd'
   on csi-h0 'cat >/hfs/bin/homelabfs && chmod 755 /hfs/bin/homelabfs' <"$RUN/csi-run/bin/homelabfs"
   for v in $VOLS; do on csi-h0 "zfs create -o quota=2G POOL/hfs-csi/$v && chmod 700 /hfs/$v && mkdir -m 700 /hfs/$v/mount"
     on csi-h0 "/hfs/bin/homelabfs node-init --control /hfs/$v/control" >"$RUN/nodes/csi-h0-$v"; done
   ```
   The same for `csi-h1`. Each file in `nodes` has one line with a `node_id`. Then `F hosts; send csi-h0; send csi-h1`, and on both hosts for each volume:
   `on csi-h0 "/hfs/bin/homelabfs volume-init --config /hfs/$v/config.json --disposable-validation"`, which prints one JSON line.
3. **The workers.** The first command must print four paths, `Enforcing`, 1024 or more, and 0. If `nft` or `mount.nfs` is missing:
   `dnf install nftables nfs-utils`.

   ```sh
   for w in csi-w0 csi-w1; do
     on $w 'command -v nft mount.nfs python3 openssl; getenforce; sysctl -n net.ipv4.ip_unprivileged_port_start kernel.hung_task_panic'
     on $w 'mkdir -p -m 700 /etc/homelabfs-csi /var/lib/homelabfs-csi; mkdir -p -m 755 /var/lib/node_exporter/textfile_collector /etc/rancher/k3s'; done
   F workers; send csi-w0; send csi-w1
   for w in csi-w0 csi-w1; do on $w 'nft delete table inet homelabfs_csi 2>/dev/null; nft -f /etc/homelabfs-csi.nft && nft list table inet homelabfs_csi | grep -c drop'; done   # 5
   ```
   The rules do not survive a boot. Without exactly them the driver answers `guest-filter-missing`.
4. **Fill the volumes,** before anything is published. For each worker `N` (0, 1) and volume `v` with its port (`rwo-a` 20490, `rwo-b` 20491, `shared` 20492):

   ```sh
   on csi-hN "nohup /hfs/bin/homelabfs nfs-serve --config /hfs/$v/config.json --disposable-validation >/hfs/$v/fill.jsonl 2>/hfs/$v/fill.log </dev/null & echo \$! >/hfs/$v/pid"
   on csi-hN "cat /hfs/$v/fill.jsonl"      # repeat until there is one line with "listen"
   on csi-wN "mount -t nfs -o vers=3,proto=tcp,mountproto=tcp,nolock,hard,timeo=600,retrans=2,nosuid,nodev,port=PORT,mountport=PORT HOST_STORAGE_ADDRESS:/ /mnt && findmnt -no FSTYPE /mnt"   # nfs
   on csi-wN 'mkdir /mnt/data && chown 65532:65532 /mnt/data'                                    # rwo-a and rwo-b
   on csi-wN 'tar -C /mnt -xf - --no-same-owner' <"$RUN/csi-run/fixture.tar"                      # shared
   on csi-wN 'chmod 755 /mnt; sync -f /mnt; umount /mnt'
   on csi-hN "kill -TERM \$(cat /hfs/$v/pid); sleep 5; kill -0 \$(cat /hfs/$v/pid)"               # No such process
   ```
   Go on only if `findmnt` said `nfs`: otherwise the next lines write into the worker's own `/mnt`.
5. **Certificates.** `requests; F sign first; for m in $ALL; do send $m; done; take first`. Every key is made on its own machine and stays there. It ends
   without an error.
6. **Publish.** `F hosts csi; send csi-h0; send csi-h1`, then on both hosts for each volume, and the claim **at `csi-h0` only, once**:

   ```sh
   on csi-h0 "/hfs/bin/homelabfs nfs-csi-init --config /hfs/$v/config.json --disposable-validation"      # no output
   supervise csi-h0 $v; sleep 15; on csi-h0 "tail -n 1 /hfs/$v/out.jsonl"                                # "supervisor":"serving"
   on csi-h0 "/hfs/bin/homelabfs nfs-csi-claim --config /hfs/$v/config.json --confirm 'first claim of $(of $v)'"   # "state":"created"
   ```
   Not `serving`: read `/hfs/$v/log`. `"state":"exists"` at the first call: stop, somebody else made this claim.
7. **k3s.** Send the program, then start `csi-w0`, and `csi-w1` after it. Both units are named `k3s`.

   ```sh
   for w in csi-w0 csi-w1; do on $w 'cat >/usr/local/bin/k3s && chmod 755 /usr/local/bin/k3s && restorecon /usr/local/bin/k3s' <"$RUN/csi-run/bin/k3s"
     on $w 'systemctl daemon-reload; systemctl enable --now k3s'; done
   on csi-w0 'cat /etc/rancher/k3s/k3s.yaml' >"$RUN/kubeconfig"
   ssh -F "$RUN/ssh_config" -N -L 127.0.0.1:6443:127.0.0.1:6443 csi-w0 & k get nodes      # csi-w0 and csi-w1, both Ready, and no other
   ```
   Another node in the list: stop, this is not the isolated cluster.
8. **The driver.** `F objects` fills `deploy/csi/driver` into `$RUN/driver.yaml`. `$RUN/objects.json` replaces its `config.yaml` and `deploy/csi/canary`,
   because these have one volume for each worker and the cases need three. Read both files, then
   `k apply -f "$RUN/driver.yaml" && k apply -f "$RUN/objects.json" && k label nodes --all homelabfs.buetow.org/canary=true`. There is nothing yet that
   `kubectl diff` could compare; use it for every later change. After some minutes `k get csinodes -o wide` must show one driver at each node, and `state` a
   unit `homelabfs-csi-node-*` at each worker. Otherwise: `k -n homelabfs-csi get pods`, and `journalctl -u 'homelabfs-csi-node-*'` on the worker.

## The cases

In [the order of part 10](../../design/Canary-plan/10-csi-cases.md#order), each judged
[by its rules](../../design/Canary-plan/10-csi-cases.md#how-a-case-is-judged). Open part 10 beside this page: the steps and the expected answers are there and
not here. The exact looks of the tool are in the function of the same name in `tools/cloud/csi_cases.py` and `csi_probe.py`.

- **Before and after each case** `state` must show: claims with an empty `Worker` and no `Readers`, every supervisor `serving`, every `Stage` null, no NFS
  mount, one driver at each worker. Save it. After a case: `k -n $NS delete pod --all`, then `state` again.
- **A pod:** `pod NAME WORKER KIND VOLUME...`, with the kind `write`, `read`, `idle` or `probe`. `uid NAME` gives its UID, `said WORKER UID` what it printed.
  A writer prints `ok N` for each line that was synced and `ERR` for a failed one; a reader must print exactly the line of `F right`. `why NAME` gives the
  driver's refusals.
- **`s`, `g`, mounts:** `ask WORKER VOLUME` (`Stage.Generation`, `Publications`) and `mounts WORKER`. Keep both from before the fault, and compare.
- Names used below: `DPID` is the `pid` of the last line of `out.jsonl`, `SUP` is `$(cat /hfs/VOLUME/pid)`, both on the host. Never mix them up: SIGKILL is
  for the daemon only.

| Case | The fault, by hand |
|---|---|
| CERT-issue | `openssl x509 -noout -ext subjectAltName,extendedKeyUsage -in FILE` for each `node.crt` and `api.crt`; `stat` for the keys; `ask` for all six |
| K01-pod | `on csi-w1 'c=$(k3s crictl ps -q --label io.kubernetes.pod.uid=UID); k3s crictl inspect -o go-template --template "{{.info.pid}}" $c'`, then `kill -9` that process |
| K01-driver | `k -n homelabfs-csi delete pod` for the `homelabfs-csi-node` pod at `csi-w1`; then `kill -9` the `MainPID` of the new unit |
| K01-daemon-planned | `on csi-h1 'kill -HUP SUP'` of `rwo-a` |
| K01-daemon-killed | A pod `idle`; `k -n $NS exec k01 -- sh -c "($(F text open)) >/dev/null 2>&1 & sleep 0"`; `kill -9 DPID`; in the pod `touch /tmp/go`, and `/tmp/result` must have an I/O error and `exit 1` |
| K01-probe-restart | `F hosts csi probe; send csi-h1`, SIGHUP, wait until `/hfs/rwo-a/csi/killed.json` does not exist; a pod `probe`; `kill -9 DPID` |
| K01-probe-gap | The same, but [hold the new daemon](#hold-the-new-daemon). Afterwards `F hosts csi; send csi-h1` and SIGHUP: the key is off again |
| K03-repeat | `systemctl restart k3s` on `csi-w1` (part 10 names `k3s-agent`; here the unit is `k3s`) |
| K03-stale | `ask csi-w1 rwo-a >"$RUN/s1"` before the first pod ends and `>"$RUN/s2"` with the second; then `ask csi-w1 rwo-a Unpublish "$RUN/s1" "$RUN/s1"` and `Unstage`, both again with `s2` as the last file; after SIGHUP `Unstage` and `Publish` with `s2` `s2` |
| K04-daemon-hangs | `kill -TERM SUP`, then `kill -STOP DPID`, after more than 100 s `kill -CONT DPID` |
| K04-mount-gone | `umount -i` the target with `/globalmount` in `mounts csi-w1` |
| K05, both | Nothing new: `kill -9 DPID` of `rwo-b`, or pods with two volumes |
| ROX-two-workers | Pods `read`; `claims` for the readers |
| ROX-no-writer | `F text mutate \| on csi-w1 'python3 - TARGET'` must print six refusals. For the wrong kinds delete the PVC `shared` and the PV `$NS-shared`, then `F pv wrong-rwo shared ReadWriteOnce \| k apply -f -`; likewise `wrong-rox rwo-a ReadOnlyMany`; put the right ones back with `F pv shared shared ReadOnlyMany` and `F pv rwo-a rwo-a ReadWriteOnce` |
| CERT-refuse | Save `/etc/homelabfs-csi/UUID` of `rwo-b` at `csi-w1` with `cp -a`. A request with the present key: `openssl req -new -key node.key -subj /CN=csi-w1`, into `$RUN/req/wrong`. Then `F wrong KIND; send csi-w1` and delete the driver pod, for `other-ca`, `same-key`, `other-name`, `expired`, `foreign-ca`, `foreign-signer`. Put the saved set back after each |
| CERT-renew | End all pods; label both nodes `canary=false`; SIGTERM to all six supervisors, each must end; step 5 of the set-up with `second` for `first`; `supervise` all; label `true`, both with `--overwrite`. Part 10's step 6: the whole old set with `F ask csi-w1 rwo-a \| sed 's#"credentials": "[^"]*"#"credentials": "/root/old-credentials/second/rwo-a"#' \| on csi-w1 'python3 /root/csi_ask.py'` gives `CERTIFICATE_VERIFY_FAILED`; the same with a folder of the old `node.*` and the new `host-ca.crt` gives `TLSV1_ALERT_UNKNOWN_CA` |
| K02-partition | `F cut 78 CLUSTER_IF \| on csi-w1 'nft -f -'`; later `F cut 77 STORAGE_IF`. Back: `nft delete table inet cut77`, then `cut78`. At `csi-w1` read the old pod with `said`, not through the API |
| K01-guest-cut | **Optional; the default is to leave it out: `UNTESTED`.** It means a power-off of `csi-w1` without a shutdown, and its volumes stay blocked until `qc5`. Only as the very last, only with Paul's word, never on another VM |

### Hold the new daemon

One command on `csi-h1`, because a loop over ssh is too slow. It prints the PID that it stopped; the supervisor ends that daemon by itself after 120 to 150 s.

```sh
on csi-h1 'old=DPID; sup=$(cat /hfs/rwo-a/pid); kill -9 $old; i=0; while [ $i -lt 3000 ]; do n=$(pgrep -P $sup -f "[n]fs-serve --config" | grep -vx $old | head -n 1)
  [ -n "$n" ] && kill -STOP $n && echo $n && exit 0; i=$((i+1)); sleep 0.02; done; exit 1'
```

## G8: the times

[The rule](../../NFS-guest-path.md#guest-gate-replaces-zq3): after a clean stop a normal umount works at the first attempt; after SIGKILL it may be tried
again for up to 15 s, never forced, and every wait is written down. The driver counts this itself, in
`/var/lib/node_exporter/textfile_collector/homelabfs-csi-WORKER.prom`, new every 30 s. The counters begin at 0 with each new driver, so read them **before**
K01-driver, CERT-refuse and CERT-renew and at the end.

| Write down | From | Must be |
|---|---|---|
| `homelabfs_csi_umount_defects_total`: tries again after a clean stop | the file | 0 or absent |
| `homelabfs_csi_umount_overruns_total`: more than 15 s | the file | 0 or absent |
| `..._attempts_total`, `..._waits_total`, `..._wait_seconds_total`, for each volume | the file | recorded |
| SIGHUP until `serving`, and kill until `serving` | `start_ms` in `/hfs/VOLUME/log`, and the pod's longest pause | recorded; `start_ms` far below 120000 |
| Deleting a pod until its claim is free | a clock | recorded |
| K02: joining the cluster network until the new pod runs | a clock | recorded |
| Probe cases: gap, failed probes, containers started again | `k -n $NS get events` | part 10 |

## G7: SELinux

**The VM runs do not answer G7, although their result says `SELinux Enforcing`.** Their k3s runs without `--selinux`, which is off by default, so containerd
gives the containers no domain of their own. [The guest gate](../Guest-gate.md#g7-the-positive-control) asks for `container_t` with own categories. So do this
after K02-partition, with every claim free. It has never been tried, and a refusal is a likely and useful result:

1. On both workers: `dnf install container-selinux` and the package `k3s-selinux` of Rancher's repository; its version goes on the sheet. Add ` --selinux` at
   the end of `ExecStart` in `/etc/systemd/system/k3s.service`, `systemctl daemon-reload; systemctl restart k3s`. The driver must come back at both (`state`).
   If it does not, keep the journal and the denials, take the flag away again, and G7 is `UNTESTED`.
2. `auditctl -m hfs-g7-begin`, two pods `write` with `rwo-a` on `csi-w1`, one minute, delete them, `auditctl -m hfs-g7-end`.
3. While they run, `ps -eZ | grep container_t` must show both with different categories. Without that, G7 is `UNTESTED`.
4. `ausearch --input-logs -m AVC,USER_AVC -ts today </dev/null` for denials; the same with `-m USER` must find both marks, else the search proves nothing.

**PASS**: both write, no denial. If they are denied `nfs_t`: that is the finding, G7 is `FAIL` for the driver as it is (it sets no `context=`). Then, for the
report only, `setsebool virt_use_nfs on` (without `-P`) and once more; `off` afterwards. For the other cases look for denials too, with the same command; list
each one.

## The end and the way back

1. `k -n $NS delete pod --all`; wait until `state` is clean. A supervisor that is `refusing`: look at the claim, then SIGHUP. Never force a pod or a mount.
2. `k label nodes --all --overwrite homelabfs.buetow.org/canary=false`; the units at the workers end.
3. SIGTERM to each supervisor. It must end; its last log line has "no stage is recorded". "stop refused: a stage is recorded": go back to 1.
4. On the workers `systemctl disable --now k3s`, and last `nft delete table inet homelabfs_csi`. Here: end the ssh tunnel, and etcd and the registry by the
   PIDs in `$RUN/csi-run/*.pid`.
5. **Keep** the datasets, the workers and `$RUN` until the evidence is reviewed. Then, on each host: `zfs destroy -rnv POOL/hfs-csi`, read
   every name, also of snapshots, and only then the same without `n`; nothing above it. The two VMs go the way they were made. Delete `$RUN` with its keys.
6. `doas vm list` on both hosts is as at the first look.

If "here" was started anew in between: `F services` starts the claim store and the registry again and pushes the images again, because the registry forgets
them. The digests in `run.json` must be the same as before. A lost claim store is a stop, not a repair.

## Evidence and report

- `docs/lab/results/DATE-csi-lab/` (stage A: `DATE-csi-kvm/`): `about.txt` in the form of [the VM run's](../results/20261229-csi-vms/about.txt); `result.txt`
  with commit, versions, digests, one line for each case; `CASE/log.txt` with each look and its time; the counters; the denials.
- Then [the scrub](01-before-every-run.md): `python3 tools/lab/evidence_scrub.py DIRECTORY --keep-from FILE`, with the run's volume UUIDs in FILE, and once
  more with `--check`.
- In `TODO.md`, entry `ya5`: State and Next. In `docs/todo-notes/ya5.md` one dated line with the result, G7, G8 and what is `UNTESTED`. The probe cases also
  in the notes of `8m5`. If all passed, the row in [Deployment readiness](../../Deployment-readiness.md#2-before-kubernetes-the-csi-cases-in-the-lab). No
  default changes, whatever comes out.

## The two scripts

`$RUN/helpers.sh`, for bash. `on` gives a root shell: `doas` on the hosts, root's own on the workers.

```sh
ALL='csi-h0 csi-h1 csi-w0 csi-w1' VOLS='rwo-a rwo-b shared' B=$RUN/csi-run/bin T=$RUN/csi-run/etcd-tls
F() { python3 -B "$RUN/fill.py" "$@"; }
on() { local m=$1; shift; case $m in csi-h*) set -- "doas -n sh -c '$(printf %s "$*" | sed "s/'/'\\\\''/g")'";; esac; ssh -F "$RUN/ssh_config" "$m" "$@"; }
of() { python3 -c 'import json,sys; s=json.load(open(sys.argv[1])); n=sys.argv[2]; print(s.get(n) or {v["name"]: v["uuid"] for v in s["volumes"]}[n])' "$RUN/csi-run/run.json" "$1"; }
send() { (cd "$RUN/files/$1" && find . -type f | tar -T - -cf -) | on "$1" 'tar -C / -xpof -' && rm -r "$RUN/files/$1"; }
k() { "$B/kubectl" --kubeconfig="$RUN/kubeconfig" --request-timeout=60s "$@"; }
claims() { "$B/etcdctl" --endpoints="https://$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["store"])' "$RUN/values.json"):2379" --cacert="$T/ca.crt" \
  --cert="$T/reader.crt" --key="$T/reader.key" get --prefix "/homelabfs/v1/clusters/$(of cluster)/claims/"; }
supervise() { on "$1" "nohup /hfs/bin/homelabfs nfs-supervise --config /hfs/$2/config.json --disposable-validation ${3:+--textfile $3} >>/hfs/$2/out.jsonl 2>>/hfs/$2/log </dev/null & echo \$! >/hfs/$2/pid"; }
ask() { F ask "$@" | on "$1" 'python3 /root/csi_ask.py'; }
mounts() { on "$1" 'grep " - nfs" /proc/1/mountinfo'; }
pod() { NS=$(of namespace); F pod "$@" | k create -f -; }
uid() { k -n "$NS" get pod "$1" -o 'jsonpath={.metadata.uid}'; }
said() { on "$1" "cat /var/log/pods/*_$2/c/*.log" | cut -d' ' -f4-; }
why() { k -n "$NS" get events --field-selector "involvedObject.uid=$(uid "$1"),reason=FailedMount" -o 'jsonpath={range .items[*]}{.count} {.lastTimestamp} {.message}{"\n"}{end}'; }
state() { local n v; claims; for n in 0 1; do for v in $VOLS; do on csi-h$n "tail -n 1 /hfs/$v/out.jsonl"; ask csi-w$n $v; done; mounts csi-w$n
  on csi-w$n "systemctl list-units --plain --no-legend --state=active 'homelabfs-csi-node-*'"; done; }
requests() { local n v d; for n in 0 1; do for v in $VOLS; do d=/etc/homelabfs-csi/$(of $v); request csi-w$n $d node.key csi-w$n "$(of $v)"; request csi-h$n /hfs/keys/$v api.key csi-h$n-$v $v; done; done; }
request() { on "$1" "umask 077; mkdir -p -m 700 $2; openssl genpkey -algorithm ed25519 -out $2/$3.new && openssl req -new -key $2/$3.new -subj /CN=$4" >"$RUN/req/$1-$5"; }
take() { local n v; for n in 0 1; do for v in $VOLS; do swap csi-w$n /etc/homelabfs-csi/$(of $v) /root/old-credentials/$1/$v; swap csi-h$n /hfs/keys/$v /hfs/old-keys/$1/$v; done; done; }
swap() { on "$1" "set -e; umask 077; mkdir -p $3; cd $2; for n in *.new.tmp; do mv \$n \${n%.tmp}; done; for n in *.new; do o=\${n%.new}; if [ -e \$o ]; then mv \$o $3/; fi; mv \$n \$o; done"; }
[ ! -e "$RUN/csi-run/run.json" ] || NS=$(of namespace)
```

`$RUN/fill.py`. Run it from the checkout. It reaches no machine but this one: it writes below `$RUN/files` what `send` then copies.

```python
import json, os, pathlib, secrets, sys, uuid
REPO, RUN = pathlib.Path.cwd(), pathlib.Path(os.environ['RUN'])
sys.path.insert(0, str(REPO / 'tools/cloud'))
import csi_cases, csi_lab, csi_pki, csi_pods, csi_probe, csi_vms
V = json.loads((RUN / 'values.json').read_text())
STORE = V['store']
here = lambda argv: [str(a).replace('127.0.0.1:2379', f'{STORE}:2379').replace('127.0.0.1:5000', f'{STORE}:5000') for a in argv]
run, sign, serve = csi_vms.run, csi_pki.sign, csi_vms.local_service
csi_vms.wire = csi_pki.wire = lambda name, net=77: V['cluster_ip' if net == 78 else 'storage_ip'][name]
csi_vms.OUTSIDE, csi_vms.REGISTRY = STORE, f'{STORE}:5000'
csi_vms.UNIT = csi_vms.UNIT.replace('eth2', V['cluster_if'])
csi_vms.run = lambda argv, *a, **k: run(here(argv), *a, **k)
csi_vms.local_service = lambda lab, name, argv, env=None: serve(lab, name, here(argv), env)
csi_vms.upload = lambda *a: None
csi_pki.sign = lambda ca, request, names, *a: sign(ca, request, names.replace('10.0.2.2', STORE), *a)
csi_pki.request_on = lambda lab, vm, key, name: (RUN / 'req' / f'{vm}-{pathlib.Path(key).parent.name}').read_text()


class Fill(csi_lab.Lab):
    """Reaches no machine: what the tool would send to one is written below RUN/files."""
    def put(self, vm, path, content, mode='600'):
        to = RUN / 'files' / vm / path.lstrip('/')
        to.parent.mkdir(parents=True, exist_ok=True)
        to.write_text(content)
        to.chmod(int(mode, 8))

    def ssh(self, vm, command, *a, **k):
        return ''


os.umask(0o077)
lab, (what, *args) = Fill(RUN), sys.argv[1:]
if what == 'new':
    if (lab.dir / 'run.json').exists():
        sys.exit('this RUN has a run already')
    lab.state = {'cluster': str(uuid.uuid4()), 'run': secrets.token_hex(4), 'token': secrets.token_hex(24)}
    lab.state['namespace'] = 'hfs-' + lab.state['run']
    lab.volumes = {v.name: v for v in csi_lab.new_volumes()}
    lab.save()
    csi_vms.build(lab)
    csi_vms.make_fixture(lab.dir / 'fixture.tar')
    lab.save()  # the commit, from build
lab.load()
vol, both = lab.volumes, [(w, csi_lab.host_of(w)) for w in csi_lab.WORKERS]
if what == 'store':
    if (lab.dir / 'etcd-tls').exists():
        sys.exit('the claim store is there: F services starts it again and pushes the images')
    csi_vms.claim_store(lab)
    csi_vms.images(lab)
elif what == 'services':
    csi_vms.services(lab)
    csi_vms.images(lab)  # the registry keeps its manifests in memory only
elif what == 'hosts':  # with "csi" the volumes are published, with "probe" one restart after a kill is allowed too
    for w, h in both:
        for name in ('ca.crt', 'publisher.crt', 'publisher.key'):
            lab.put(h, f'/hfs/keys/etcd/{name}', (lab.dir / 'etcd-tls' / name).read_text())
        for v in vol.values():
            node = json.loads((RUN / 'nodes' / f'{h}-{v.name}').read_text())['node_id']
            config = json.loads(csi_vms.host_config(v, node, w, bool(args)))
            if 'probe' in args and (h, v.name) == ('csi-h1', 'rwo-a'):
                config |= {csi_probe.KEY: True, csi_probe.READY: csi_probe.READY_MS}
            lab.put(h, f'{v.dir}/config.json', json.dumps(config))
            lab.put(h, f'{v.dir}/csi.json', csi_vms.csi_config(lab, v, w))
elif what == 'workers':
    spec = (REPO / 'docs/spec/CSI-deployment.md').read_text()
    for w, h in both:
        lab.put(w, '/etc/homelabfs-csi.nft', csi_lab.filter_rules(spec, csi_vms.wire(w), csi_vms.wire(h), V['storage_if']))
        lab.put(w, '/root/csi_ask.py', (csi_lab.HERE / 'csi_ask.py').read_text())
        csi_vms.k3s(lab, w)
elif what == 'sign':  # a whole new generation of CAs: "first", later "second"
    csi_pki.issue_all(lab, args[0])
elif what == 'objects':
    ns = {'apiVersion': 'v1', 'kind': 'Namespace', 'metadata': {'name': lab.state['namespace'], 'labels': {
        'homelabfs-run': lab.state['run'], 'pod-security.kubernetes.io/enforce': 'restricted'}}}
    pvs = [o for v in vol.values() for o in csi_vms.pv_and_claim(lab, v.name, v, 'ReadOnlyMany' if v.read_only else 'ReadWriteOnce')]
    (RUN / 'driver.yaml').write_text(csi_vms.manifests(lab))
    (RUN / 'objects.json').write_text(json.dumps({'apiVersion': 'v1', 'kind': 'List', 'items': [csi_vms.driver_config(lab), ns, *pvs]}))
elif what == 'pv':  # NAME VOLUME MODE
    print(json.dumps({'apiVersion': 'v1', 'kind': 'List', 'items': csi_vms.pv_and_claim(lab, args[0], vol[args[1]], args[2])}))
elif what == 'pod':  # NAME WORKER KIND VOLUME...
    script = {'write': csi_pods.WRITER, 'read': csi_pods.READER, 'idle': csi_pods.IDLE, 'probe': csi_probe.WRITER}[args[2]]
    print(json.dumps(csi_pods.spec(lab, args[0], args[1], args[3:], script, csi_probe.PROBE if args[2] == 'probe' else None)))
elif what == 'right':  # what a reader must print
    print(csi_pods.fixture_line(lab))
elif what == 'cut':  # NET INTERFACE
    print(csi_cases.cut_rules(*args))
elif what == 'text':
    print({'open': csi_cases.OPEN_FILE, 'mutate': csi_cases.MUTATE}[args[0]])
elif what == 'wrong':  # one wrong file for rwo-b at csi-w1 (CERT-refuse); RUN/req/wrong is a request with the present key
    ca, bad, cluster = lab.dir / 'ca' / lab.state['certificates'], lab.dir / 'ca/wrong', lab.state['cluster']
    foreign = bad / 'foreign.crt' if bad.exists() else csi_pki.new_ca(bad, 'foreign')
    leaf = lambda by, name, days: csi_pki.sign(by, (RUN / 'req/wrong').read_text(), csi_pki.worker_name(cluster, name), days)
    name, text = {'other-ca': lambda: ('host-ca.crt', (ca / 'rwo-a.crt').read_text()),
                  'same-key': lambda: ('host-ca.crt', csi_pki.new_ca(bad, 'reissued', ca / 'rwo-a.key').read_text()),
                  'other-name': lambda: ('node.crt', leaf(ca / 'clients.crt', 'csi-w0', 1)),
                  'expired': lambda: ('node.crt', leaf(ca / 'clients.crt', 'csi-w1', 0)),
                  'foreign-ca': lambda: ('host-ca.crt', foreign.read_text()),
                  'foreign-signer': lambda: ('node.crt', leaf(foreign, 'csi-w1', 1))}[args[0]]()
    lab.put('csi-w1', f'{csi_lab.CREDENTIALS}/{vol["rwo-b"].uuid}/{name}', text)
elif what == 'ask':  # WORKER VOLUME [OPERATION, OLD-STATUS-FILE, STATUS-FILE-WITH-THE-AUTHORITY]
    v, request = vol[args[1]], {'Volume': vol[args[1]].uuid, 'View': vol[args[1]].view}
    if args[2:]:
        old, by = (json.loads(pathlib.Path(f).read_text())['Result'] for f in args[3:])
        _, publish, late = csi_cases.late_requests(None, v, old['Stage'], old['Stage']['Publications'][0], by['Authority'])
        request = {**late, 'Publish': publish}[args[2]]
    print(json.dumps({'operation': (args[2:] or ['Status'])[0], 'request': request, 'host': csi_vms.wire(csi_lab.host_of(args[0])),
                      'port': v.api, 'credentials': f'{csi_lab.CREDENTIALS}/{v.uuid}'}))
lab.save()
```
