# CSI deployment manifests

> **What:** the manifests in `deploy/csi/`, applied in throwaway VMs only, and the command that they start.
> **When:** before you change either.
> **Sections:** state of the command, decisions, the node service, what the command
> must provide, several volumes and certificate renewal, the guest's filter rules, the canary PVs, checks.

Part of [CSI](CSI.md) (task `wa5`). The manifests are in `deploy/csi/`.
**Applied only in [throwaway VMs](../design/Canary-plan/10-csi-cases.md)**, with an image that the run built
(see [the command](#state-of-the-command)). By default they cannot work: the host side is [off by default](Configuration.md#nfs-csi).
Tests tie this document, the manifests and the command together. Nothing here
grants an installation; use waits for the NFS guest gate (`b55`).

| File | Holds |
|---|---|
| `driver/namespace.yaml` | The driver's own namespace, `homelabfs-csi` |
| `driver/csidriver.yaml` | The `CSIDriver` object ([why these values](CSI.md#roles)) |
| `driver/rbac.yaml` | Two service accounts without any right |
| `driver/config.yaml` | Workers with their host's API address; the views |
| `driver/controller.yaml`, `driver/node.yaml` | Deployment and DaemonSet |
| `canary/namespace.yaml`, `canary/volumes.yaml` | Example: one run's namespace and two static PVs with their claims |
| `example.env` | The variables with documentary values that cannot work |

`${NAME}` is a variable; `envsubst` fills it from the environment. There is no
StorageClass, no provisioner and no Secret.

## State of the command

`cmd/homelabfs-csi` over `internal/csicommand` (task `sb5`; Linux only) has the three
modes `controller`, `node-launch` and `node`, with every check named below.
**It stages nothing by default:** nothing in this repository installs the guest's
[filter rules](#the-guests-filter-rules), and without exactly those each
`NodeStageVolume` and `NodePublishVolume` answers `guest-filter-missing`. No image is
published. It has run over the real daemon on one machine ([`csi-nfs.sh`](../Test-automation.md#local-nfs-runs-task-665), `xa5`),
and with kubelets on two Rocky workers in [throwaway VMs](../design/Canary-plan/10-csi-cases.md) (2026-12-29); never on a real host.
**One volume per worker by default:** it takes one host API, and that serves one volume.
[Several](#several-volumes-on-one-worker) have to be configured (`lc5`).

## Decisions

Defaults taken under Paul's standing rule, each the narrowest that works:

- **Two namespaces.** Pod Security is set per namespace, and the node pod needs
  host paths. So the driver has its own (`privileged`), and each canary run has
  one with `restricted`. A run's pods cannot use the driver's service accounts.
- **No API rights.** With static PVs and `attachRequired: false` there is no
  provisioner, attacher or resizer. The registrar speaks only to kubelet. So
  there is no Role or binding, and no pod mounts a token. A sidecar that needs a right
  must bring exactly that right.
- **No Secret.** Each worker has its own certificate, and all pods of a DaemonSet
  mount the same Secret: every worker would hold every worker's key. So key and
  certificate are files on the guest that only root can read, placed there by the
  administrator. See [renewal](#renewing-certificates).
- **Opt-in nodes.** Pods run only on nodes that an administrator labelled
  `homelabfs.buetow.org/canary=true`. `OnDelete` lets them decide when a node
  gets a new version.
- **The controller has no caller.** Kubernetes calls it only through sidecars that
  are absent here. It is deployed because the [roles](CSI.md#roles) name it; the
  node service makes the same checks again. Leaving it out loses nothing today.

## The node service

The mount library works only in the guest's root mount and network namespaces and
its initial PID namespace, and its mount children must survive the driver. A
container has a mount namespace of its own, and the runtime kills every process
in the pod's cgroup when the pod stops. So the pod does not contain the driver:

1. `node-launch` copies its own binary to the guest, under a name with its
   SHA-256, and looks up its worker by the node's name. An unknown node is an error.
   It locks the directory of the binaries, so a second launcher on the node fails.
2. It stops every unit `homelabfs-csi-node-*.service` that an earlier launcher
   left, and waits until each is `inactive` or `failed`: two drivers cannot share the
   state directory. It does not wait until systemd forgets the unit, because that
   keeps an ended one for as long as a mount child of it goes on.
3. Over the system bus it asks the guest's systemd (`StartTransientUnit`) for a
   new unit `homelabfs-csi-node-<random>.service` that runs `homelabfs-csi node`.
   systemd gives it the guest's own namespaces and **a cgroup outside the pod's**.
4. `KillMode=process` and `SendSIGKILL=no`: stopping the unit signals the driver
   only. Its mount and umount children stay in the unit's cgroup and go on, and
   the next driver joins them through their lock files. `OOMPolicy=continue` keeps
   a killed child from ending the driver.
5. It waits. On `SIGTERM` it stops the unit and waits for the driver's end. When the
   unit ends by itself it exits with an error, and kubelet starts it again.

If the bus answers with an error, the launcher asks for the unit's stop once more and exits
with an error. If the launcher is killed, or the bus stays dead, the driver goes on until
the next launcher or an administrator stops the unit. That loses no mount. On its stop the driver waits 40 s
for running calls, cancels them, and waits 15 s more. If it still does not end, the
unit counts as `failed` while the process lives, and the lock on `mounts` keeps the
next driver out until it is gone.

The driver logs to the guest's journal alone, under the unit's name, which the
launcher's own log says. A failed call is logged with its status, never its request.

**Tried with systemd 255 in private namespaces, 2026-12-22** (`TestSystemd`; Rocky
has another version, and nobody has run it there). systemd and its bus accept root
without any capability. The driver is in `system.slice`, not in the launcher's
cgroup. A blocked child survives the stop of the unit, which does not wait for it;
the ended unit stays loaded until the child ends, and the next driver starts beside
it. The driver and the child were stand-ins. A killed launcher's driver is stopped by
the next one. Open: the stop of a real pod by a container runtime; the SELinux types
(`spc_t` for the pod, and the label that the copied binary gets), with gate G7.
Old binaries stay in the guest's directory until the administrator removes them.

**The pod is not a sandbox.** It has no privileged flag, no host namespace and no
capability, but whoever can start units on the guest is root there. The
flags only keep accidents small. Protection is that nobody but the administrator can
create pods in the driver's namespace.

## What the command must provide

The test reads this block. A change here without the manifests, or the other way
round, fails.

```json contract
{
  "command": "/homelabfs-csi",
  "controller": ["controller", "--endpoint=unix:///run/homelabfs-csi/csi.sock", "--views=/config/views.json"],
  "node-launch": ["node-launch", "--node=$(NODE_NAME)", "--nodes=/config/nodes.json", "--install-dir=/guest-libexec", "--metrics-dir=/var/lib/node_exporter/textfile_collector"],
  "registrar": ["--csi-address=/plugin/csi.sock", "--kubelet-registration-path=/var/lib/kubelet/plugins/csi.homelabfs.buetow.org/csi.sock"],
  "node": ["node", "--endpoint=unix:///var/lib/kubelet/plugins/csi.homelabfs.buetow.org/csi.sock", "--cluster=CLUSTER", "--worker=WORKER", "--host-api=HOST_API", "--credentials=/etc/homelabfs-csi", "--state=/var/lib/homelabfs-csi", "--metrics-dir=/var/lib/node_exporter/textfile_collector"],
  "unit": {"Name": "homelabfs-csi-node-RANDOM.service", "Type": "exec", "CollectMode": "inactive-or-failed", "KillMode": "process", "SendSIGKILL": "no", "Restart": "no", "OOMPolicy": "continue", "TimeoutStopSec": "60"},
  "host_paths": {
    "/run/dbus": "node-launch: the guest's system bus",
    "/usr/local/libexec/homelabfs-csi": "node-launch: installed binaries",
    "/var/lib/kubelet/plugins/csi.homelabfs.buetow.org": "registrar: the driver's socket",
    "/var/lib/kubelet/plugins_registry": "registrar: kubelet's registration directory"
  },
  "images": {
    "DRIVER_IMAGE": "homelabfs-csi: this command alone, statically linked, for linux/amd64",
    "REGISTRAR_IMAGE": "csi-node-driver-registrar of kubernetes-csi; the version is chosen when it is first used"
  }
}
```

- **Images** are named by digest, never by tag.
- **`node`** gets its flags from `node-launch`, not from a manifest. `CLUSTER`,
  `WORKER` and `HOST_API` come from `nodes.json`. The host's address there is also the
  only NFS server that it mounts from. The API's port is open. The client accepts
  private addresses only, so the example's `192.0.2.10` is refused.
- **`/etc/homelabfs-csi`** on the guest has `node.crt`, `node.key` and
  `host-ca.crt`: owned by root, mode 0700 for the directory and 0600 for the key.
  `node` refuses anything wider, links, a file with a second name, a path that
  another user can change, and a certificate that is not valid now or is another
  worker's. No pod mounts it. The files are read once, at the start: replace them, then
  restart the pod. **Once they have expired nothing can be unmounted either**, because a
  umount asks the host first. So the driver logs their end at the start, warns daily from 14
  days before, logs an error daily afterwards, and has a [metric](CSI-driver.md#metrics).
- **`/var/lib/homelabfs-csi`** on the guest, mode 0700, has `mounts` (the mount
  library's records) and `intents` ([state directory](CSI-driver.md#state-directory)).
  The administrator makes it. `node` makes the two directories inside, but not one
  that is missing while the other has files: its records may have named a mount or a claim.
- **`nodes.json`** is `{"cluster", "nodes": [{"node", "worker", "host_api"}]}`, and
  **`views.json`** is `{"views": [{"volume", "view", "read_only", "subtree"}]}`: exactly
  these fields, in this order; `read_only` as in the daemon's file. A node, worker, host address or view that is there twice is
  an error, in every line and not only in this node's.
- **Arguments** use `--name=value`, each once. The metrics and kubelet paths are
  optional. For several volumes the launcher can also request distinct server CAs. With `--metrics-dir=DIR` the driver writes its
  [metrics](CSI-driver.md#metrics) there. `--kubelet-dir=DIR`, which no manifest has, names
  kubelet's root directory if it is not `/var/lib/kubelet`; the manifests' host paths then
  have to change too. An error never repeats an argument that it does not know.
- **`/var/lib/node_exporter/textfile_collector`** on the guest is the manifest's metrics
  directory: without it only the log would warn of the credentials' end. It gives the pod
  nothing new: the unit writes there, which is root on the guest anyway, and the pod mounts no
  path for it. The administrator makes it, for root to write and others to read, and points
  the guest's node_exporter at it. **If it is missing, or others can write there, the driver
  does not start.** An administrator without node_exporter takes the argument out.
- **Kubelet's root directory** has to exist, belong to root and be reached over no link and no
  place that another user can change. The driver mounts and removes only
  [below it](CSI-driver.md#paths).

### Several volumes on one worker

Off unless `nodes.json` has it; the rules are in [CSI](CSI.md#multi-volume-pods-k05-gv3-p2). A node's
entry then has `host_apis` in place of `host_api`, one line for each volume:

```json
{"node": "NODE", "worker": "WORKER", "host_apis": [
  {"volume": "UUID-1", "host_api": "ADDRESS:PORT-1"},
  {"volume": "UUID-2", "host_api": "ADDRESS:PORT-2"}
]}
```

`node-launch` hands them on as `--host-apis=UUID-1=ADDRESS:PORT-1,UUID-2=ADDRESS:PORT-2` in place of
`--host-api`. Both commands refuse an entry with neither or both, a volume or an API that is there
twice, more than 16 APIs, and APIs at two addresses.

- **One address.** A guest has one colocated host. The mount library mounts from one server, and the
  filter rules below let the guest reach one `HOST`. A second address would need both changed.
- **Credentials.** Each API has its own directory below `--credentials`, named by the volume's UUID,
  with the three files and the rules above. A file in `--credentials` itself is not used: one that is
  missing stops the start. `node.crt` is the same worker's everywhere. All APIs have the same address,
  so address checks alone cannot tell their certificates apart. Give each daemon its own
  server CA dedicated to that volume.
- **Optional check.** Append `"distinct_server_cas": true` after `host_apis` in the
  node entry. The launcher passes `--distinct-server-cas=true`. Both require at
  least two volume entries. Omit the setting for the default behavior. During
  startup the driver compares the public identities of the loaded server CAs.
  It refuses an unknown identity or reuse on that worker, including a reissued
  CA certificate with the same public key. It checks neither other workers nor
  how the CAs issue certificates. Distinct roots alone cannot rule out overlapping
  chains or a server certificate assigned to the wrong volume.
- **The end of the credentials** is logged for each volume. The metric has the first one;
  only the log says whose directory to renew.
- **State.** The directory stays the same, also from one API to several. End a volume's stage before
  you take it out of the list: afterwards the driver keeps its mount and refuses its unpublish and
  unstage. Put the entry back and start the driver again: both then finish. The start warns of a
  volume without an entry that is mounted, or was asked for and never mounted. It does **not** warn of
  one that is unmounted but whose unstage failed, which only the host can tell from an ended one, nor
  with a single `--host-api`, which names no volume.

### Renewing certificates

The administrator arranges issuance and renewal for disposable volumes. The
driver reads files only at startup. Its expiry warnings cover the worker leaf
and configured server CA. Track server leaves and client CAs separately.

1. Before expiry, prepare complete replacement sets with the same worker and
   cluster identity, host address and volume assignments. Keep each server CA
   dedicated to its volume. Preserve the file ownership and modes above.
2. Pause new publications. Unpublish and unstage normally on every affected
   worker while the old credentials still work. If that fails, preserve the
   records and claims and resolve the failure before proceeding.
3. Stop the affected services cleanly. Replace each complete set while stopped,
   retaining the previous sets for rollback. Restart the affected daemons and
   node services. Check each API's authenticated `Status` for its expected
   volume and view, and verify the new expiry dates before resuming.
4. If checks fail, keep publications paused. Restore the complete prior sets
   and restart only if they are still valid and trusted. Otherwise obtain
   corrected replacements. Never recreate a claim to fix a certificate error.

## The guest's filter rules

They follow the reviewed ones of NFS7; the chain `post` is from the security review of
`sb5`. The administrator would load them; `node` only
[compares](CSI-driver.md#the-guest-filter-check). `INTERFACE` is the guest's one interface
on the host-only network, `GUEST` its address there, `NETWORK` its IPv4 prefix, `HOST`
the address of `--host-api`, or the one of all `--host-apis`.

```text guest-filter
table inet homelabfs_csi {
	chain forw {
		type filter hook forward priority -300; policy accept;
		ip daddr NETWORK counter drop
		oifname "INTERFACE" counter drop
	}
	chain in {
		type filter hook input priority -300; policy accept;
		iifname "INTERFACE" ct state established,related accept
		iifname "INTERFACE" counter drop
	}
	chain out {
		type filter hook output priority -300; policy accept;
		oifname "INTERFACE" ip daddr HOST tcp sport 1-1023 accept
		oifname "INTERFACE" counter drop
	}
	chain post {
		type filter hook postrouting priority -300; policy accept;
		oifname "INTERFACE" ip saddr GUEST ip daddr HOST tcp sport 1-1023 accept
		oifname "INTERFACE" counter drop
	}
}
```

- `forw` drops what a pod sends there, also through a Service, whose address is
  translated before this hook.
- `out` stops what the guest itself sends there directly. It sees a Service's address
  before the translation, so alone it leaves a gap: any process in the guest's own
  network namespace, kubelet with a pod's probe included, reaches the host through a
  Service whose endpoint is the host.
- `post` sees the translated address and closes that gap. What passes is a connection
  from the guest's own address on that network and a reserved port, which an
  unprivileged process cannot bind. The kernel's NFS client and the host API's client
  use such ports.
- `node` also refuses if `net.ipv4.ip_unprivileged_port_start` is below 1024 in the
  guest's network namespace: then every user can bind a reserved port.
- NFS7 also names the one NFS port and lets `ping` out. Here an export's port comes
  from the host's answer, so no port is named; `ping` is dropped.
- **kube-proxy has to run in its iptables or nftables mode.** In IPVS mode a pod's packet
  goes on through the `output` hook and not `forward`. By reading, `ip saddr GUEST` stops
  it too, because the pod's address is masqueraded only after `post`. Nobody tried it.
- What remains is in [Security](../Security.md#pods-and-the-csi-services).

`TestGuestFilterPackets` sends real packets past these rules, in three private network
namespaces, directly and through a Service, from the guest and from a pod. It needs root.

## The canary PVs

One PV and one claim per view, bound to each other by name in both directions.
`Retain`, an empty `storageClassName` (so no default class applies), no mount
options, no attributes, no `fsType`, RWO only. The test passes each PV to the
driver's own validation. Names follow the
[canary mapping](../Canary-volumes.md#identity-derivation-and-durable-manifest).

## Checks

`go test ./internal/csicommand` tests the command: the services over the stand-ins of
`va5` through a real socket, the launcher against a fake systemd. The form for several APIs is read from this document. The run above is off
unless asked for, because it needs root, systemd and dbus-daemon:

```sh
HFS_CSI_SYSTEMD=1 go test -run '^TestSystemd$' -v ./internal/csicommand
```

`go test ./deploy/csi` needs no network, no cluster and no other tool. It fills in the variables
and checks every object against the schemas of Kubernetes v1.36.5, the version of
the canary cluster. Unknown fields are errors. It also checks references between
objects, the exact rights, Secrets, StorageClasses, names and addresses.

The schemas (`testdata/k8s-schema.json`) are cut from Kubernetes' own OpenAPI file by
`testdata/extract_schema.py`, which names the source and its hash. They are under the
Apache License 2.0. A schema does not say everything that an API server checks. So on 2026-12-22 the
rendered objects also went once, by hand, through the validation code of Kubernetes
v1.36.5: no errors. The Deployment meets Pod Security `restricted`; the node pod is
refused by `baseline`, for its host paths and SELinux type only.
