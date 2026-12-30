# Stage 2 live smoke runner

> **What:** The Stage 2 live smoke runner `hfs-smoke-driver`, its plan,
> deployment adapter and Rocky probe. **When:** Before running or changing the
> live smoke stage. **Sections:** Prepare a concrete plan; Deployment adapter
> protocol; The NFS mount check; Rocky probe and failure preservation; Remaining
> slices of the adapter (what is not built, and what the daemon lacks). This
> summary is not normative; the text below decides.

> The guest path is [local NFS](NFS-guest-path.md). Since the first slice of `cw3`
> (2026-12-24) the protocol is `hfs-live-v2`; plans, requests and receipts of the
> 9p version are refused. **The deployment adapter is built in part**
> (`preflight`, `create`, L01, `collect`, the probes that write and the [questions to the replicas](Live-smoke-tests.md#how-the-adapter-asks) if the plan switches them on, and L10 after a clean run; `preflight`, `create` and L02-L06 can pass),
> and no smoke run is possible: see [the remaining slices](#remaining-slices-of-the-adapter-cw3).
> **The baseline as a whole cannot pass today**: `replicas-ready` in L01 is mandatory and nothing
> proves it, and L02 to L06 cannot read the journal of a [volume on three nodes](Live-smoke-tests.md#a-volume-on-three-nodes).
> A volume that `create` makes without `formation` has no replicas at all, so [`collect`](Live-smoke-tests.md#the-last-look-collect) fails for it.

`cmd/hfs-lab` supports `stage: "stage2"`, `profile: "live-smoke"` using the
same hash-bound approval, atomic journal, uncertainty/reconciliation handling,
bounded process execution and JSON/JUnit reporting as [Stage 1](Lab-runner.md).
This implements a controller and a deployment-adapter protocol. No deployment
or live smoke run has been performed. Stage 1 approval never authorizes Stage 2.

The baseline requires an already deployed candidate, dedicated smoke volumes,
one local-primary volume per selected running Rocky guest, and all L01–L09
checks. L10 is mandatory cleanup, separately visible in the report. There are
no VM lifecycle actions, daemon restarts, fault injection, ownership transfers,
production paths or package installation actions. Kubernetes is off by default
and currently unsupported: a Kubernetes profile is rejected instead of claiming
unimplemented publication checks passed.

## Prepare a concrete plan

Build the two controller executables:

```sh
go build -o bin/hfs-lab ./cmd/hfs-lab
go build -o bin/hfs-smoke-driver ./cmd/hfs-smoke-driver
go build -o bin/hfs-smoke-adapter ./cmd/hfs-smoke-adapter
```

Supply the normal complete plan fields described in [Lab runner](Lab-runner.md)
with `prepared_guests: false`, an empty `disruptions` array,
`preserve_failures: true`, and this additional `live` object:

```json
{
  "driver": "smoke-driver",
  "adapter": "deployed-adapter",
  "probe": "rocky-probe",
  "candidate": "candidate-package",
  "known_hosts": "pinned-keys",
  "stage1_plan": "passed-stage1-plan",
  "stage1_evidence": "passed-stage1-report",
  "deployment_evidence": "authorized-deployment-record",
  "max_operations": 1000,
  "uid": 21001,
  "gid": 21001,
  "denied_uid": 21002,
  "volumes": [{
    "id": "hfs-smoke-RUN_ID-f0",
    "guest": "r0",
    "owner": "f0",
    "epoch": 1,
    "replicas": ["f0", "f1", "f2"],
    "guest_mount": "/mnt/hfs-smoke/hfs-smoke-RUN_ID-f0",
    "host_dir": "/var/db/homelabfs-smoke/RUN_ID/hfs-smoke-RUN_ID-f0",
    "export": "/",
    "nfs_server": "HOST_ONLY_ADDRESS_OF_f0",
    "nfs_port": 32049,
    "nfs_client": "HOST_ONLY_ADDRESS_OF_r0",
    "max_bytes": 16777216,
    "guest_ssh": {"address": "192.0.2.10", "port": 22, "user": "GUEST_LOGIN", "host_key_alias": "r0"},
    "host_ssh": {"address": "192.0.2.20", "port": 22, "user": "HOST_LOGIN", "host_key_alias": "f0"}
  }]
}
```

These are illustrative inputs, not live inventory or approved limits. Replace
the run ID, topology, owner epoch, users, versions and budgets with reviewed
values. Every named input is a pinned artifact with an absolute controller
path, version and SHA-256. `driver` is the built `hfs-smoke-driver`; `probe` is
`tools/lab/smoke-probe.py`. The controller checks that the successful Stage 1
report matches its pinned plan and includes the exact candidate bytes/version.
The deployment adapter must additionally verify that these bytes are deployed
and that the deployment authorization applies to this topology.

There must be one corresponding `targets` entry per volume, identifying its
Rocky guest name/address, colocated FreeBSD host, `Running` state, kernel and
package-manifest versions. Each corresponding resource must have the volume
ID as `name`, `kind: "smoke-volume"`, guest as `target`, guest mount as
`location`, and exactly the volume quota as `max_bytes`. Volume IDs begin
`hfs-smoke-RUN_ID-`; `guest_mount` and `host_dir` use exactly the dedicated
namespaces above. `host_dir` is the run-owned directory of the serving daemon on
the host, with its configuration and all of its data; nothing is mounted there. It is
persistent, because FreeBSD empties `/var/run` at each boot (the daemon's control directory
is there, [below](#create-and-l10-slice-a3)); one directory per run holds
the run's volumes, and the adapter never removes it after a failure. The operator makes
`/var/db/homelabfs-smoke` beforehand, for example as a dataset of its own. A target's
`packages` is `sha256:` and the digest of the package list
([below](#preflight-and-l01-slice-a2)). `nfs_server` and `nfs_port` are the daemon's
`nfs_listen`, with its limits: one private address in its usual spelling, and a
port of 1024-65535 that is not 2049. It must be IPv4: the kernel lists a mount over
IPv6 with `proto=tcp6`, which the mount check does not accept. `nfs_client` is the one address of the guest that the daemon answers, private IPv4
too, and `max_bytes` becomes the daemon's `nfs_logical_bytes`: 4-128 whole MiB (64 or 512 KiB with a [`formation`](Live-smoke-tests.md#a-volume-on-three-nodes)). The daemon exports
only `/`, so server and port, not the path, tell volumes apart: no two volumes of a
plan may name the same pair, also not on two hosts that use one host-only address. Controller state and evidence directories cannot overlap each other
or these mounts. Neither raw backing trees nor existing application volumes
are permitted.

`guest_ssh` and `host_ssh` say how the adapter reaches the guest and the owner:
address, port, login user and the name of the host key in `known_hosts`. They are
plan fields, so they are in the approved hash. An address is a plain IP address, not
a name and not loopback; the guest's must be its target's `address`. A machine has one
endpoint in the whole plan, and no two machines share an address or an alias.
`known_hosts` is one file with exactly one plain line for each alias, each with
another key, in plain ASCII: no hashed name, pattern, `[name]:port`, certificate authority or
revocation.

Use explicit ordered selections `L01` through `L09`, each with a seed. Budgets
include positive host headroom, disk/I/O/evidence caps, retention hours and
execution/cleanup seconds. Guest memory, CPUs and restoration seconds are
zero because this runner does not allocate or restore guests. Set `steps: []`
and generate the entire supported schedule locally:

```sh
bin/hfs-lab smoke-plan --input proposed-live.json --out reviewed-live.json --step-seconds 30
```

This reads local artifacts, validates the Stage 1 evidence, writes the complete
canonical plan and prints its hash. It never contacts a host, invokes an
adapter, creates a smoke volume or runs a probe. All generated steps and
deadlines are visible before approval. The generic `plan` command also accepts
an already complete Stage 2 schedule. Sum of deadlines must fit the execution
and cleanup allowances. Changing the schedule, epochs, endpoints, artifacts or
limits changes the hash and requires fresh approval.

After reviewing that plan and the pinned deployment adapter, record the
operator approval using the [existing approval format](Lab-runner.md#record-approval-and-execute).
Use `execute`, `status`, `cleanup` and explicit reconciliation exactly as for
Stage 1. Critical live operations retain their per-run approval boundary.

## Deployment adapter protocol

The adapter is `cmd/hfs-smoke-adapter`, built in part
([slices](#remaining-slices-of-the-adapter-cw3)) and never used on a real host; the daemon
answers it with `status`, `nfs-status`, `inspect`, `metrics`, `health` and `replica-inspect`, and has no
operation for deleting a volume. A plan must pin the adapter executable before
this runner can execute. There is no successful stub or SSH-to-arbitrary-shell
fallback. The adapter receives one strict JSON `SmokeRequest` on stdin and
returns exactly one `SmokeReceipt` on stdout; stderr must not be used for
unbounded diagnostics. Stdout JSON and stderr diagnostics have one shared
aggregate byte cap, enforced while reading both streams concurrently. The
driver parses stdout alone and records captured stderr in the returned
receipt's `adapter_diagnostics` field, including on malformed output, process
failure or truncation at the cap. The driver owns this field; an adapter cannot
replace captured diagnostics through its stdout JSON. Receipts are printed to
the bounded step log. The Go wire types are in
[`smoke_driver.go`](../internal/labrunner/smoke_driver.go).

The request includes protocol `hfs-live-v2`, plan hash, complete approved plan,
exact step, operation and volume ID. Adapters receive no custom argv. Only a
fixed PATH, HOME and optional SSH agent socket are inherited. The adapter must
use the pinned known-hosts artifact, strict host-key checking and the approved
endpoints. No guest private keys belong in the request, guest or evidence.

### SSH transport (slice A1)

`cmd/hfs-smoke-adapter` checks a request and answers `preflight` and L01
([below](#preflight-and-l01-slice-a2)), `create` and, after a clean run, L10
([below](#create-and-l10-slice-a3)), and [`collect`](Live-smoke-tests.md#the-last-look-collect); a step that the plan
does not switch on gets a terminal failed receipt that says so, and nothing is sent. Its transport is
`internal/smokeadapter`:

- `/usr/bin/ssh` runs without any configuration file (`-F none`), jump host, proxy,
  forwarding or shared connection, and with only the pinned `known_hosts`. The login
  key comes from the agent (`SSH_AUTH_SOCK`) alone; without an agent nothing is sent.
- Every remote command is a constant of the package, with at most checked plain
  arguments, under a remote time limit
  (`timeout`), which ends before the local deadline. A step therefore needs more than
  18 s. Output is limited to 256 KiB.
- The probe goes over stdin and leaves no file. A loader in the guest compares its
  SHA-256 and runs exactly those bytes.
- Only an exit status that the command itself uses proves its end; for the probe its
  report must also name no process that is left, or the loader must say in its fixed
  words that the probe did not run. Everything else is `uncertain`: a lost
  connection, a refused host key or login (ssh gives them the same status), either
  deadline, too much output.
- A command with effects ends with fixed last words of its own, done, failed and where, or
  in use. Without them, whatever the status, its end is `uncertain`.
- A command with effects goes only to a machine that has just said that it runs the
  expected system. So a wrong key, login or address is noticed by a harmless read.
- It is recorded in the state directory before it is sent
  (`smoke-sent.VOLUME.STEP.COMMAND.json`), its end after it (`smoke-ended.…`). While one
  has no recorded end, no other with effects goes to that volume, L10 included. From
  the look at the records until the end is written the adapter holds a lock
  (`smoke-lock.VOLUME`), so two adapters cannot both send.
- It is never sent twice. Only a command that is known to have ended, said that
  something was in use and changed nothing (`busy`, for the unmount in L10), or that ssh
  never sent, may be followed by a new attempt with its own number
  (`….COMMAND.2.json`), at most 20 in a step. `hfs-lab` reconciliation does not change these records:
  the operator, having seen that the remote command ended, writes the missing
  `smoke-ended.…` file by hand, for example `{"sent": true, "exit": -1, "busy": false, "at": "TIME"}`,
  with all four members, or nothing more is sent; this command is then not tried again in its step.

`TestRealSSHD` tries this against a real `sshd` on loopback, with its own keys, as an
ordinary user and on a free port. Without OpenSSH, or as root, it is skipped with
`NOT TESTED against a real sshd`. **A skip is not a pass**; this command cannot skip:

```sh
HFS_REQUIRE_OPENSSH=1 go test -count=1 -v -run TestRealSSHD ./internal/smokeadapter
```

### Preflight and L01 (slice A2)

Both only read. A receipt lists in `checks` what is proven and names in `message` every
check that is not, with the reason; `success` needs all of them. A check of
several machines needs every one of them, and a field that the daemon does not say is not
proven. If the end of a read is unknown there is no receipt. **Every** operation that
contacts a machine first checks for itself that the candidate passed Stage 1, that the
authorization matches and that the plan is valid now (cleanup may follow after it
expired); otherwise nothing is sent. Of a machine's output at most 1000 bytes go into a
reason, and at most 16 KiB of evidence into a check.

| Check | What the adapter compares |
|---|---|
| `deployment-authorized` | `deployment_evidence` is exactly `{"schema": "hfs-smoke-authorization-v1", "run_id", "candidate_sha256", "machines": [{"guest", "guest_address", "guest_port", "guest_user", "guest_host_key", "owner", "owner_address", "owner_port", "owner_user", "owner_host_key"}]}` for this run, candidate and the plan's volumes in their order. A host key is its fingerprint as `ssh-keygen -l` shows it (`SHA256:…`). No name may be there twice. With `live.replica_inspect` a machine also has [`replicas`](Live-smoke-tests.md#how-the-adapter-asks) |
| `versions` (preflight) | Guest: `uname -r` is the target's `kernel`; the SHA-256 of its package lines in byte order, after `sha256:`, is the target's `packages`. Owner: `/usr/local/bin/homelabfs` has the candidate's SHA-256 and then prints its version, so `candidate` is the FreeBSD binary itself, not a package. With `replica_ssh` the other replicas as the owner |
| `pinned-ssh` | Both machines, and with `replica_ssh` the other replicas, answer with the pinned key and run the expected system |
| `headroom` | Free pages of the owner cover `host_headroom_bytes`, and `/var/db/homelabfs-smoke` is there, not on a memory disk, and has `disk_bytes` free, and beyond them `live.min_free_bytes` if the plan sets it: else the run could end below that floor. With `live.daemon_facts` a plan without the floor fails here too. With `replica_ssh` the other replicas as the owner |
| `health-before` | Nothing is mounted at the guest mount. The owner, and with `replica_ssh` each other replica, says its boot ID (`kern.boot_id`), and the pool that holds `/var/db/homelabfs-smoke`, with a `formation` also the one of `/var/db/hfs-smoke` or the nearest directory above it, is `ONLINE`; `zpool status -x` calls it healthy, so without a device error or a known data error. Another file system than ZFS fails. `not_known` in the evidence names what nobody asked: other services, the load, errors that no scrub has read, services in the guest, anything later |
| `owner-ready` (L01) | `nfs-status`, `status` and `inspect` with `HOST_DIR/config.json`: it serves, at the plan's address and epoch, state `SERVING`, no refused writes, no test hooks; volume and generation of `source_position` are those of `inspect` (the `generation` beside it is new at every start). The login user must be the daemon's |
| `versions` (L01) | As in `preflight`, and `binary_sha256` of `nfs-status` is the candidate's. It is of the program that runs, so a file installed since then is not mistaken for it. The daemon takes it after its export answers; while it is absent L01 asks again, at most five times and never at the cost of the probe, and then calls it not proven yet |
| `nfs-mount-options` (L01) | The guest's mount table has exactly one mount at the guest mount, no other mount hides it (a walk from the root by parent ID, as the kernel goes), and it passes the [mount check](#the-nfs-mount-check) but for the root |
| `live-mount-chain` (L01) | Only if `owner-ready` and `nfs-mount-options` hold, the guest probe opens the mount. The adapter judges what it saw by the whole [mount check](#the-nfs-mount-check), with `root_file_id` and the address from `nfs-status`; the report must name that number and its one check |

L01 needs ten SSH connections one after the other, and the last, the probe, still 22 s of
the step: plan steps of 60 s. That is enough for `create` and L10 too. `preflight` needs 13 for a
volume and nine for each other replica, with a `formation` one more for each host; a host is looked at once.

`health-before` has no key in the plan (decided by default, 2026-12-30): it only reads, no plan's hash changes, and no
receipt changes its meaning, because until then the check failed in every one.

**A healthy ZFS host may fail `headroom`.** The ARC takes most of the memory and gives
part of it back, but nothing says how much for certain, so only free pages count. Then
limit the ARC (`vfs.zfs.arc.max`); do not lower the number in the plan.

The digest for `packages` is made in the guest with:

```sh
rpm -qa --qf '%{NAME}-%{EPOCHNUM}:%{VERSION}-%{RELEASE}.%{ARCH}\n' | LC_ALL=C sort | sha256sum
```

Not proven today is `replicas-ready`, so L01 fails: nothing asks the replicas there yet (A6).

### Create and L10 (slice A3)

Tried only with fake machines and, on Linux, the real daemon; never on a real host. The
login users must be the owner of the host directories (the daemon runs as this user) and
root in the guest. All that is made is recorded: on the owner in `HOST_DIR/run.json` (run,
plan hash, volume, and the volume's UUID, which follows from the last two), on the
controller in `smoke-made.VOLUME.json` (UUIDs, digests of `run.json` and `config.json`,
daemon PID, mount ID, device, source). The second is written before the mount's end is.

`create`, each a command of its own, and each refusing what is there already:

1. Look: candidate installed, nothing mounted at the guest mount.
2. `host-dir`, `node-init`, `config`, `volume-init`: `HOST_DIR` with `run.json`,
   `config.json`, `volume/`. The control directory with the admin socket is
   `/var/run/homelabfs-smoke/HASH`, 12 digits of the SHA-256 of `RUN/VOLUME`, because
   `HOST_DIR` is too long for a socket's name.
3. `serve`: `nfs-serve` under `daemon(8)`, PID in `HASH.pid` beside the control directory,
   output in `HOST_DIR/daemon.log`. This one command runs under `timeout --foreground`:
   otherwise FreeBSD's `timeout` waits for the daemon and ends it at the limit.
4. The daemon answers as in L01: `local-primary`; its volume is the recorded one:
   `dedicated-volume`; its `logical_bytes` are `max_bytes`: `quota`.
5. `mount` with the [CSI options](spec/CSI.md#mount-options); the mount passes the
   [mount check](#the-nfs-mount-check).

A failed step ends `create` and undoes nothing. If a command was sent but the
controller's mount record is missing or invalid, L10 contacts nobody. After a failed
run, once every command has a recorded end and no removal was sent, this refusal
includes the counts of recorded outcomes for `volume-init`, `serve` and `mount`
under `normal-unpublish` → guest → `recorded`. Each command lists only observed
outcomes (`not_sent`, `busy`, `done` or `failed`). An empty object means no end
on record for that command. The current mount and daemon states remain unknown.
A person checks both. An open command still leaves the entire operation uncertain.

**L10 after a clean run** goes on only while all before it is proven. What it cannot prove
stays as it is, and the runner, started once more with cleanup, asks for preservation: [slice A5](Live-smoke-tests.md#after-a-failed-run-slice-a5), off. For that the generated schedule gives L10 `max_attempts` 2, and a plan with `failed_run`, which `daemon_facts` needs too, must have at least that. The second attempt is never a clean one:

1. **Nothing in the run's records is a failure or unknown**, on any of its volumes: ends of commands, a step
   without a done probe, the runner's journal. That must be there and readable. Else L10 sends nothing, whatever the request says. A busy
   unmount may be tried again, and a step that a person reconciled as passed counts so. Then the daemon
   must serve the recorded volume, and the one mount has the recorded ID, device and source and passes the mount check.
2. `views-before` reads the mount tables of all tasks in the guest and the kernel's list of
   NFS superblocks. An NFS mount counts if it has the recorded device, whatever its root, or
   comes from the server's address without showing another port. Beside the recorded mount
   only its copies may be there: same device, root `/`, source and path. The guest's
   services with a mount namespace of their own get one, and it goes with the mount.
3. `unmount` compares ID, device and source once more in the guest and runs one `umount -i`.
   In use: L10 fails and nothing else is touched. The
   [umount rule](spec/CSI.md#unmounting-bounded-retry-never-forced) allows more attempts
   only after a restart of the server.
4. `views-after`: no such mount, copy or superblock is left, nothing is mounted at the guest
   mount, and `open_connections` of `nfs-status` is 0: `clients-stopped`.
5. **If any other check of L10 is open or failed, it ends here**, before the daemon is
   stopped. `health-unchanged` is proven only with
   [`live.daemon_facts`](Live-smoke-tests.md#what-the-daemon-says-daemon_facts): without it a
   real L10 unmounts, fails, and keeps the daemon and the volume.
6. `stop`: SIGTERM to the recorded PID if it is this daemon, at most 15 s, never killed.
7. `log`: the whole `daemon.log` goes to `smoke-daemon.VOLUME.log` in the plan's evidence
   directory; its digest, size and end go into the receipt. One over 240 KiB, or one that
   does not arrive whole, is not removed, and neither is the volume.
8. `remove` first looks at everything, and one doubt ends it before anything changes: the
   run's, the volume's and the control directories are no links and the login user's; mark,
   configuration and log have the recorded digests; no process has this configuration in its
   command line; the script takes the volume's lock and keeps it, so no daemon can start;
   the host's mount table names neither the run's nor the control directory, and each is on
   one device; host directory, `volume/` and control directory hold exactly the names that
   create and its daemon make; below them are only directories and files of the login user,
   each file with one name, and nothing has a flag that forbids to remove it (`schg`, `sappnd`,
   `sunlnk`, `uchg`, `uappnd`, `uunlnk`; not the archive flag, which ZFS sets on every file).
   A foreign plain file deeper in `volume/` cannot be told from the daemon's own. Then the
   quick part of the look once more, and the removal in this order: `run.json` becomes
   `run.json.removing`; the control directory; all else in the host directory; that file; the
   empty directory. The daemon has no operation that deletes a volume. The run's directory
   goes with its last volume.
9. The empty mount point goes too. The three fixed roots stay.

**A removal that was cut off**, or that left a name it could not remove, is uncertain or
failed, and the adapter never sends `remove` again. A person can: the written script (below)
with the same seven arguments ends it from any state that it can leave. With
`run.json.removing` and the recorded digest in it, or with nothing but empty directories left,
the look takes what is missing for removed, and asks all else as before. The arguments: run,
volume, `mark_sha256` and `config_sha256` from `smoke-made.VOLUME.json`, the control
directory's name (the script refuses any but the one that belongs to this run and volume), `volume_id` from there, and the SHA-256 of `smoke-daemon.VOLUME.log`. While
an orphaned `find` of the first call still runs, the lock is taken; call again when it ended.

The last words of each script begin with plan hash, step, volume and a random number, so an
answer to another sending is not taken for this one. For measurements by hand,
`HFS_WRITE_SCRIPTS=DIR go test -count=1 -run WriteHostScripts ./internal/smokeadapter` writes
the host's scripts as files.

**After a boot of the owner** the control directory with `node.json`, the PID
file and the audit log are gone: the data stays, the daemon does not start, L10 touches
nothing, and the guest's `hard` mount waits. An operator can write `node.json` again from the
`node_id` in `config.json`.

The adapter owns every child and remote action. It must enforce remote
deadlines, quota/operation/I/O/evidence limits, capture evidence, and establish
termination before returning `terminal: true`. Lost transport, a timeout kill,
malformed/truncated output or an unknown adapter exit is uncertain and blocks
all cleanup pending explicit reconciliation. A receipt with matching protocol,
plan hash, step and volume, `terminal: true`, `success: false` is a known failed
assertion. Empty or missing evidence cannot pass.

Every successful receipt supplies the exact ordered `checks` below and a
nonempty structured object/array under `evidence[CHECK]` for each check. These
objects contain the actual inventory, syscall outcomes, hashes, histories,
timings, versions, health observations and administrative replies supporting
the check, not a boolean assertion or a label saying “passed”. Receipts become
bounded step logs outside the smoke volumes.

| Operation | Required ordered checks and adapter behavior |
|---|---|
| `preflight` | `stage1-candidate-pass`, `deployment-authorized`, `versions`, `pinned-ssh`, `headroom`, `health-before`; reject unavailable or changed live inputs before provisioning |
| `create` | `dedicated-volume`, `quota`, `local-primary`, `run-ownership`; create only the exact exclusive run-owned volume through the deployed management API, publish normally and establish the reviewed epoch |
| `L01` | `live-mount-chain`, `nfs-mount-options`, `owner-ready`, `replicas-ready`, `versions`; verify the guest's NFS mount and the daemon that serves it ([below](#the-nfs-mount-check)), never merely directory existence |
| `L02` | `write-fsync-reopen-checksum`, `numeric-identities`; the probe gives its file to the plan's `uid` and `gid` and reads the same numbers back |
| `L03` | `mkdir-rmdir`, `rename-replace`, `truncate`, `hardlink`, `unlink-open` |
| `L04` | `uid-gid-mode`, `allowed-access`, `denied-access` |
| `L05` | `flock-contention`, `fcntl-contention`, `mmap-flush-sync`; two-process contention in the selected guest mount, without claiming independent-client locking |
| `L06` | `sqlite-delete-full`, `sqlite-wal-full`, `sqlite-reopen-integrity` |
| `L07` | `sync-contract`, `async-catchup`; observe the checkpoint belonging to this run's mutations and poll all configured replicas with a deadline |
| `L08` | `checkpoint-inspection`, `content-metadata-match`; use supported passive-replica inspection at that checkpoint, never ordinary reads from passive mounted replicas |
| `L09` | `bounded-mix`, `health-after`, `bounded-lag`, `bounded-resources`; supplement the guest probe with bounded administrative health observations |
| `collect` | `versions`, `checksums`, `operation-history`, `replication-positions`, `health`; read-only collection remains eligible after a known forward failure ([what each proves](Live-smoke-tests.md#the-last-look-collect)) |
| `L10`, successful run | `clients-stopped`, `normal-unpublish`, `volume-deleted`, `no-residue`, `health-unchanged`; stop only run clients, normally unpublish, delete through supported APIs and verify exact run ownership; never force unmount or delete other resources |
| `L10`, failed run | `clients-stopped`, `normal-unpublish`, `failed-data-preserved`, `retained-inventory`, `health-unchanged`; normally stop/unpublish run resources, preserve the failed payload/volume and return the bounded manifest described below |

Per-volume receipts identify the exact guest, owner, epoch, guest mount, host
directory, export, guest `filesystem: "nfs"`, `host_filesystem: "homelabfs-nfs"`
(the daemon's own NFS front end, not the host's NFS server) and the observed mount
in `nfs`. The adapter must derive this chain from the live deployment; a raw ZFS
export cannot satisfy it. Revalidate
identity/readiness before each probe, not just once during L01. Create/L10
receipts retain the identity observed while publishing/unpublishing that same
volume; disappearance alone does not prove cleanup.

### Probes that write (slice A4)

L02-L06 and L09 are **off**: without `"guest_writes": true` in the plan's `live` object the
adapter refuses them before anything is sent. The key is part of the approved hash; left
out, it changes no hash. Keep it off on real hosts for now: L09 cannot pass, and after a failed step cleanup is
[slice A5](Live-smoke-tests.md#after-a-failed-run-slice-a5), off too. With it, each step:

1. reads the record of `create` and the ledger: an unknown end stops it;
2. reads again both systems, the binary, `status`, `nfs-status`, `inspect` and the guest's mount table. Volume,
   daemon and mount must be those that `create` recorded, and the mount the approved one;
3. writes `smoke-operation.VOLUME.STEP.json` in the state directory, once: directory, and name, size, SHA-256
   (for L02 and L04 also owner, L04 mode) of each file that the probe will leave, from the plan alone. For the
   two SQLite files of L06 only the names, because their bytes are not determined. It says what was to be written, not
   that it was; if it exists, the step is not run again. `only_if_cut` has the names that a killed or failed step
   may leave besides, SQLite's and an NFS client's `.nfs*` among them; A5 does not take them for foreign ones;
4. runs the probe once. Exit 0 or 10 with no child left certifies its end; everything else is
   uncertain and stops all later commands with effects on the volume. Before it reads a file back the probe syncs it
   and drops the guest's cached pages, or it would only see what it wrote itself;
5. compares the report with the mount, the exact checks, the plan's share of bytes and operations and, in
   L02, with the record;
6. asks the daemon again: same volume, binary and generation, so it was not started again meanwhile;
7. copies the last three segments of the owner's journal, replays all frames between the positions that `status`
   gave before and after the probe, and compares names, sizes, digests, owners and modes in the step's directory
   with the record. The journal is used because the volume's `source` directory has no files by name, and no command
   of the daemon reads one. A frame that is missing, of another volume, without its commit or of a kind that the
   adapter does not know fails the step, and so does a change of any name or object outside that directory, which
   must be in the root that is mounted. L06's files must have the size and SHA-256 that the probe read back after SQLite's last close. A `.nfs*` name gets two more tries.

L09 proves only `bounded-mix`, and `bounded-resources` and `health-after` with
[`live.daemon_facts`](Live-smoke-tests.md#what-the-daemon-says-daemon_facts). `bounded-lag` has no replicas; the receipt names what is open.

### The NFS mount check

`nfs` holds the values themselves, and the driver judges them in every per-volume
receipt, not only L01's; a check's name proves nothing. From the guest:
`type`, `source`, `root`, `device`, `options` and `super_options` of the one line of
`/proc/self/mountinfo` at the guest mount, and `root_device`, `root_inode` and
`parent_device` from `stat`. From the daemon: `root_file_id` (the inode number of its
export's root) and `daemon_listen`. The mount must be:

| What | Must be | Refused, for example |
|---|---|---|
| Server | `source` is `nfs_server:/`; `addr` and `mountaddr`, which the kernel uses, are that address; `daemon_listen` is `nfs_server:nfs_port` | Another server, a host name, a right source with another address |
| Export | Path and `root` `/`; `port` and `mountport` are `nfs_port` | `/data/...`, a directory of the export, port 2049, another volume's port |
| Version | Type `nfs`, `vers=3`, TCP for NFS and MOUNT | `nfs4`, `vers=4.2`, `vers=2`, UDP, 9p, a local filesystem |
| Failure | `hard`, `timeo=600`, `retrans=2` | `soft`, `softerr`, `softreval` |
| Cache and locks | `actimeo=1`, `lookupcache=positive`, `nolock`, as the kernel lists them | `noac`, `nocto`, `fsc`, longer attribute times, remote locks |
| Rights | `rw`, `nosuid`, `nodev`; no `noresvport` | A read-only or setuid mount |
| Root | Device as in mountinfo and not the parent's; inode is `root_file_id` | The directory below the mount point, another volume's root |

This is the mount that the CSI node service makes and accepts
([mount options](spec/CSI.md#mount-options)). The driver uses that service's own rule
(`internal/guestmount/options.go`). The probe is staged alone in the guest and repeats
it; `tools/lab/testdata/smoke-nfs-mounts.json` tests both with the same accepted and
refused mounts. An option listed twice, or no address shown, is refused.

`nfs` holds one mount and no count, so the driver cannot see that two are stacked at
the guest mount. The probe refuses that. In `create`, L07, L08 and L10, where no probe
runs, the adapter must count the lines itself and refuse any number but one.

**L10 and whose mount it is.** The adapter unmounts only the mount that it recorded
making: at `create` it records mount ID, device and source, and in every L10, after a
clean run too, it compares them just before the unmount, and before it deletes
anything. If they differ, or it has no record, it leaves the mount as it is and fails
L10. The driver cannot protect a foreign mount: it sees the receipt only afterwards.

After a failed run the driver does not judge the mount: a wrong mount may be what
failed, and it must still be possible to unpublish the adapter's own. The receipt for
an existing volume must still hold `nfs`, so that the report says what was unmounted,
and in every receipt `filesystem` must be the same as `nfs.type`.

L07/L08 receipts include a nonzero run checkpoint, an external expected
`oracle_digest`, and exactly the configured
replica set. Every replica's received, durable and applied positions must reach
it before the deadline. L08 additionally includes matching SHA-256 digests of
content **and metadata** at the common checkpoint, in [this form](Live-smoke-tests.md#the-digest-of-the-replicas-l08-slice-a6). Missing inspection
support fails the selected baseline; it never silently reduces the profile.
The adapter derives the expected digest from its controller-side oracle for the
run's known operations. The driver persists the L07 receipt under controller
state. The saved JSON object must match the controller's encoding, including
explicit zero counters and a single value for each typed field.
Before invoking L08 the driver checks the saved receipt again against the planned
L07 step for this volume, including the terminal status, mount, checks, budget
and replica positions. It passes that checkpoint and digest in the L08 request
and rejects inspection of a different pair. Agreement between replicas alone cannot
replace the expected oracle.

I/O counters count reserved logical workload bytes and high-level operations.
Each of the six mutating probe operations receives at most `io_bytes / (7 *
volume_count)` and `max_operations / (7 * volume_count)`; the spare seventh
slice covers conservative reservations. All other receipt workload counters
are zero. Adapter administrative calls remain bounded by deadlines and quotas.
These reservations are safety budgets, not throughput measurements. The adapter
must enforce the budget before issuing I/O; rejecting an over-budget receipt
afterward is only an additional guard.

`max_operations` reserves high-level probe calls including reads, opens, fsync,
permission/lock checks and SQLite work; it is **not** a workload-mutation
counter. The minimum of 700 reservations per volume admits seven slices of 100,
including the probe's conservative 100-operation SQLite reservation. Likewise,
`io_bytes` reserves logical read/write traffic rather than live file payload.
This functional `live-smoke` profile is separate from the calibrated acceptance
profiles' 256 workload mutations and 4 MiB live payload. The runner does not
implement their exact mutation ledger, latency/rate limits or physical-I/O
accounting, and a smoke pass makes no claim that those numeric profiles passed.
Do not reuse the illustrative budgets above as numeric acceptance approval.

## Rocky probe and failure preservation

The adapter invokes the pinned Python 3 probe **inside the real selected Rocky
guest** for L01–L06/L09, forwarding the request on stdin and verifying the
remote probe digest first. In that copy it sets `root_file_id`, read from the daemon
just before; the driver's request has 0, which the probe refuses. For L01 the probe only
looks at the mount (`nfs-mount-options`); the adapter supplies the other checks. Python 3 and its SQLite module must be available;
the adapter must not install packages automatically. The probe validates the
exact [NFS mount](#the-nfs-mount-check) from `/proc` before it touches the mount (a
`hard` mount of a dead server blocks without end), then the open mount ID, device and
root inode. It reports the mount in `nfs`, also when it refuses it. It refuses
two mounts at one place, rejects symlink mount
paths, opens a unique operation directory exclusively, and never adopts or
deletes an existing directory. Local deadlines and file-size caps complement
the adapter's remote termination and management quota enforcement. The probe's own
alarm cannot end a call that the kernel blocks on a `hard` mount: the adapter's
deadline then finds the probe still running, and the result is uncertain.

It performs real fsync/reopen/checksum, metadata operations, numeric permission
checks, two-process flock/fcntl contention, mmap flush/fsync, and tiny SQLite
DELETE/WAL FULL-sync transactions with reopen/integrity checks. Permission
checks require a root probe that drops to the two approved positive numeric
UIDs in short-lived children; missing privileges are a failed gate. SQLite
uses fixed transactions, eight-page main database caps and a conservative
1 MiB logical-I/O reservation. The probe's L09 performs eight independent tiny
file writes/reads; the adapter supplies the additional health checks. None of
these results claim distributed crash durability or cross-client lock safety.

The driver reads the durable run journal before L10. It always invokes the
deployment adapter for applicable known-terminal teardown. A known failure sets
`preserve_failed_data: true` in the request: stop/reap all run clients, normally
unpublish guest/host access, check service health and preserve failed data.
Preservation does not leave test clients or live publications running. Uncertain
effects already block teardown in the shared runner pending reconciliation.

A successful preservation receipt must set `clients_stopped: true`,
`preserved_failed_data: true`, `volume_deleted: false`, `no_residue: false`,
and supply exactly one `retained_volumes` inventory entry for this step's
declared volume. The typed entry contains exact `id`, `guest`, `owner`,
`exists`, `published: false`, the approved `max_bytes`, observed `used_bytes`
between zero and that quota, and `retain_until` equal to the plan's creation
time plus `retention_hours`. The management API must establish absence
explicitly (`exists: false`, `used_bytes: 0`) if creation failed before a
volume existed; that receipt uses `epoch: 0` and empty guest/host filesystem
fields instead of claiming an observed live mount chain. Approved endpoint,
volume/export and mount-path fields still identify exactly what the absence
inspection covered. A missing mount alone is not absence evidence. No destructive
volume/payload deletion is allowed in preservation mode. Retention deadlines
remain visible even if delayed recovery passes them; there is no automatic
delayed deletion or implicit retention extension.

Successful-run cleanup has `preserve_failed_data: false` and requires
`clients_stopped: true`, `preserved_failed_data: false`, `volume_deleted: true`,
`no_residue: true` and no retained inventory. An adapter that cannot normally
unpublish or provide preservation inventory must fail cleanup explicitly;
missing support cannot become a cleanup pass. Successful preservation teardown
does not erase the original failure: JSON/JUnit remain unsuccessful and list
the potentially retained resources alongside the detailed cleanup receipt.

Local unit tests use fake executors/adapters and temporary files. Probe method
tests bypass mount entry and operate only in temporary directories. They do
not establish that any real NFS path, deployment adapter or replica API
works. No production deployment, VM action or mount operation is exercised by
these unit tests.

## Remaining slices of the adapter (`cw3`)

Plan of 2026-12-24. [A4](#probes-that-write-slice-a4) and A5 are built and off. A1 ([SSH transport](#ssh-transport-slice-a1)), and as far as the daemon answers A2 ([preflight and
L01](#preflight-and-l01-slice-a2)) and A3 ([create and L10](#create-and-l10-slice-a3)), are built and were never used on a real host. Each slice is its own reviewed change, tested without a
host, off until a reviewed plan pins the adapter. "Missing" is what the daemon at this
commit cannot answer; the adapter then fails the check and never fills it in.

| Slice | Content | Missing in the daemon |
|---|---|---|
| A1 Transport (built) | `cmd/hfs-smoke-adapter`: strict request, SSH with the pinned `known_hosts` only, `BatchMode`, fixed argv per operation, output and time limits, probe staged and its SHA-256 checked. A lost connection, a deadline or an unknown exit is uncertain, and the call is not sent again; only reads may be repeated | Nothing |
| A2 Host facts, `preflight`, L01 (built as far as the daemon answers) | `nfs-status`, `status`, `inspect` and `-version` on the owner, the probe's L01 in the guest; versions, headroom, readiness; the count of mounts at the guest mount, also for steps without the probe; the health of every storage host before the run; [`collect`](Live-smoke-tests.md#the-last-look-collect) | `nfs-status` does not name the volume; root inode and running binary it names since this slice. The name `hfs-smoke-...` is not in the daemon: volumes have UUIDs |
| A3 `create` and clean L10 (built as far as the daemon answers) | [Above](#create-and-l10-slice-a3) | No operation deletes a volume, and only `volume-init --disposable-validation` makes one: the adapter removes the directories. No mark of the owning run: the adapter writes `run.json`. `health-unchanged` needs `live.daemon_facts`; without it a real L10 keeps the volume |
| A4 Probes L02-L06, L09 (built, off; L09 as far as the daemon answers) | Host facts read again before each probe; reaping certified by exit 0 or 10, everything else uncertain; an external record of each operation, written on the controller before it is sent | `bounded-resources` and the used bytes of the retained inventory need `live.daemon_facts` |
| A5 [Failed run](Live-smoke-tests.md#after-a-failed-run-slice-a5) (built, off; as far as the daemon answers) | Stop clients, normal unmount of only the recorded mount by the [umount rule](spec/CSI.md#unmounting-bounded-retry-never-forced), keep the data, inventory | Used bytes as in A4. A successful receipt for an existing volume still requires an observed mount. Without a usable mount record, L10 reports [command outcomes](#create-and-l10-slice-a3) and leaves the volume alone |
| A6 Replicas: `create` on three nodes, L07 and L08 (built, off; tried in VMs); `replicas-ready` | [How the adapter asks](Live-smoke-tests.md#how-the-adapter-asks): the checkpoint, the positions of every replica, and its digest compared with the one from the external record | A replay of its journal, and an operation that removes it. [What is missing](Live-smoke-tests.md#what-a6-still-needs) |

Order: A1, A2, A3, A4, A5; the rest of A6 waits for the distributed core behind NFS. Until then the
baseline cannot pass, because L07 and L08 are mandatory. Defaults recorded here
(standing rule, safest and smallest):

- No single-node profile that leaves out L07 and L08. If one is wanted before A6 it
  gets its own name and report, and is never called a Stage 2 pass.
- The adapter does not turn an unanswered question into evidence. So the daemon
  itself reports root inode and running binary in `nfs-status`, an
  addition that changes nothing else.
- The adapter does not edit a production export, install a package or filter rule,
  or force an unmount.
