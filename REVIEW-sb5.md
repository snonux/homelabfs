# Security review sb5: the command homelabfs-csi

> **What:** independent security review of task `sb5`, round 1; drop at the merge.
> **When:** before branch `sb5-csi-command` is merged.
> **Sections:** report, the packet test, answers to the eight questions, not verified.

## Report

```text
Review round 1 for sb5 (3250cf47, 227700f7, 5c9ac152, 92aafdd9, fd253bff)
Checks run:
  go test -race ./internal/csicommand ./deploy/csi ./internal/csidriver: ok
  go test ./internal/nodemount ./internal/csihostapi: ok
  HFS_CSI_SYSTEMD=1 go test -run ^TestSystemd$ ./internal/csicommand: PASS (systemd 255)
  go vet of the changed packages, golangci-lint: clean; GOOS=freebsd go build ./...: ok
  govulncheck ./cmd/homelabfs-csi: no vulnerability that the code calls
  packet test of the filter rules, probes over the CSI socket, TLS probes: below
  crap-check.sh: not available on this machine, not run
BLOCKING: B1 (sb5, docs/spec/CSI-deployment.md:182-190, docs/Security.md)
NON-BLOCKING: N1 to N8
Verdict: BLOCKED
```

### BLOCKING

**B1. What the filter rules leave open is understated, and `Security.md` does not say it.**
`docs/spec/CSI-deployment.md:183` says that `out` leaves the guest only connections
from reserved ports to the host. The packet test disproves that: an unprivileged
process (uid 65534, port 46046) in the guest's own network namespace reaches the host
through a Service. Lines 188 to 190 name this gap, but dismiss it because "such pods"
are outside the protection anyway. It is not limited to pods with `hostNetwork`: the
guest's own daemons act for ordinary pods. A `tcpSocket` or `httpGet` probe may name any
`host` (the field is in `deploy/csi/testdata/k8s-schema.json`), and kubelet connects from
the guest's own namespace. That can be a Service whose endpoint is the host.
(The kubelet step is from the Kubernetes API, not run here.)
`docs/Security.md` was not changed at all: it has neither the CSI rules nor this gap.

*How bad:* low. The connection has an unreserved port, and both servers refuse that at
once (`internal/csihostapi/server.go:87`, `internal/nfsfront/server.go:243`), before a
handshake place is taken. No data is reachable. A process that can bind a reserved
port is let through directly by `out` anyway.

*To fix, one of:*

1. Preferred: a fourth chain in the specified table, which sees the translated address.
   With it the packet test shows the gap closed and the intended path working:

   ```text
   chain post {
       type filter hook postrouting priority -300; policy accept;
       oifname "INTERFACE" ip saddr GUEST ip daddr HOST tcp sport 1-1023 accept
       oifname "INTERFACE" counter drop
   }
   ```

   `wantedTable` and `noEarlierChain` then need the chain and the hook too.
2. Or keep the rules and correct the text.

In both cases `docs/Security.md` has to state the rules and what remains: root and
`hostNetwork` with a reserved port, N2, N3, and rules changed after staging.

### NON-BLOCKING

- **N1. Any path of the guest is a valid target. Fix before first use (`b55`).** The
  driver checks only that a path is absolute and clean (`internal/csidriver/volume.go:118`);
  the library makes the missing directory in any existing, link-free parent
  (`internal/nodemount/system.go:100`). Seen over the real socket with the stand-in guest: a
  publish at `…/etc/systemd/system/sshd.service.d` succeeds, and `NodeUnpublishVolume`
  removes an empty directory that was never a target. The second works
  even while the filter check refuses every stage. The registrar container has
  this socket and neither the bus nor the binaries' directory. If it is compromised and a
  canary volume holds a prepared file, that makes it root on the guest. The spec
  (`CSI-deployment.md:100`) gives this power only to whoever can start units. Accept only
  staging paths below `/var/lib/kubelet/plugins/` and targets below
  `/var/lib/kubelet/pods/`, or at least name the registrar there.
- **N2. kube-proxy in IPVS mode is not covered, by reading only.** IPVS sends a pod's
  packet on through the `output` hook, not `forward`. `out` would then accept a pod's
  reserved port, and masquerading keeps the port reserved. The host would see the guest's
  address. This kernel has no IPVS, so it is not tested. State that the rules need the
  iptables or nftables mode; `ip saddr GUEST` in the chain of B1 should also stop it.
- **N3. `ip_unprivileged_port_start` is not checked.** With 0, the exact table passes and
  uid 65534 reached the host from port 702. Reading that one number and refusing below
  1024 is cheap.
- **N4. The mounts have neither `nosuid` nor `nodev`** (`internal/nodemount/mount.go:18`).
  They follow `CSI.md`, which does not mention them. A root pod can leave a
  setuid file or a device node on the volume, and the mount is in the guest's root
  namespace. Add both to the specified options, and to the bind mounts. The SELinux
  context is openly left to G7.
- **N5. The filter is checked at each stage, a repeated one included, never at a publish.**
  Seen: with the rules gone, a new pod still gets the staged volume. The documents say
  so. A check at publish too would narrow it.
- **N6. An expired certificate is only visible as a failed call.** It is read once. After it
  expires each call fails with `remote error: tls: expired certificate`, so umounts
  stop too, since the library must first ask the host. Log the end date at the start, and
  warn some days before.
- **N7. A bus error ends the launcher and leaves the driver running**
  (`internal/csicommand/launch.go:143`). The next launcher stops it. The document says this
  only of a launcher that was killed.
- **N8.** `docs/Security.md:216` still says that no daemon starts the host API; `sa5` does.
  Older than this task, but in the file that B1 changes.

## The packet test

Three private network namespaces (guest, host, pod) joined by veth pairs; a Service
address translated in `prerouting` and `output` as kube-proxy does in iptables mode; a
listener on the host that prints its caller. The rules are the document's.

| Caller | No filter | Specified rules | With the chain of B1 |
|---|---|---|---|
| Guest, uid 65534, high port, directly | reached | blocked | blocked |
| **Guest, uid 65534, high port, through the Service** | reached | **reached** | blocked |
| Guest, root, reserved port, directly (the driver) | reached | reached | reached |
| Guest, root, reserved port, through the Service | reached | reached | blocked |
| Pod, root, reserved port, directly | reached | blocked | blocked |
| Pod, root, reserved port, through the Service | reached | blocked | blocked |

So the rules do what they are for: they keep ordinary pods off the port, also where
masquerading would have given them a reserved one (the host saw 626 and 770).

## The eight questions

1. **The bus: no fault found.** Only a new unit under a random name is started, with
   mode `fail`; only `homelabfs-csi-node-*.service` is stopped. Nothing from the
   environment reaches the bus address or the unit. The command line has checked values
   only. The one free text, `--metrics-dir`, refuses `$`; with `%n`, quotes, `;`,
   `\x41` and `{}` in it, a real systemd passed it on literally. The binary is written
   through an open directory, by exclusive creation and rename, under its own hash. A
   lock keeps a second launcher out. By design, whoever controls the launcher's
   container is root on the guest.
2. **Credentials: no fault found.** Owner, mode, links, second names, pipes and every
   parent directory are checked on open descriptors, so there is no race between check
   and read. No key in arguments, unit properties, logs, metrics or errors. TLS probes: a
   host of another CA, another address, an expired one and another worker's certificate
   used as a host's are all refused before one byte of the request is sent. The host's
   checks are in its own tests, which pass. Reload: N6.
3. **Requests:** N1, N4. Traversal, relative and unclean paths and a parent that is a link
   are refused. `mount` runs without a shell and with a fixed environment.
4. **The filter check: exact equality is really checked**, at every stage, before the host
   is asked. Changed, added, moved and missing rules, a dormant table and earlier chains are
   refused. It can be changed after the check (N5). The known gap is not covered, and
   `Security.md` does not state it (B1).
5. **The mapping: no fault found.** Duplicates and foreign or repeated fields are refused in
   every line. A swapped worker fails at the certificate; a swapped host refuses the
   worker. `views.json` is the controller's only and grants nothing; the host has its own
   list. A compromised guest root can use its own host's allowed views, for one worker.
   It can take a volume whose claim is free, and it can lie about its own umounts, as
   `CSI-host-api.md` says. It cannot take a claim that another worker holds.
6. **godbus v5.2.4:** the latest version, of 2026-10-13, BSD-2, no further modules. One
   package is linked. Only its unix socket and EXTERNAL login are used, never its
   search for a session bus. It is needed: the image has no other program that could ask systemd,
   and writing the protocol by hand would be worse.
7. **Defaults: hold.** Without the table every stage is refused before the host is asked.
   No file of the daemon, the host API, the mount library or the manifests changed,
   and a test keeps the driver out of every other command. An unpublish is not
   behind the filter check (N1).
8. **The metrics file: no fault found.** Off by default. The directory must be root's, with
   safe parents. The file is made exclusively and renamed, so a planted link is
   replaced, not followed (tested). Mode 0644, with volume and view names only.

## Not verified

A kubelet, a real NFS mount, Rocky's `nft`, kernel and systemd, SELinux, IPVS. The probes
were temporary tests and are not in this branch.
