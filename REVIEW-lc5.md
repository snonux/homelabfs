# Security and exclusivity review: lc5, several host APIs in one CSI driver

> **What:** An independent, report-only review of `lc5-many-volumes` at `5fe37879`, only lc5's own
> commits (`e8c26188`, `6737d0a`, `381254a`, `44c2b56` and the merges; `xa5` and `kc5` were reviewed
> before). **When:** Before lc5 is merged, or when N1 is repaired. **Sections:** Result; Blocking;
> Non-blocking; Answers; Each rule undone; Also run; Not checked; Verdict.

"Tried" means that I ran it. "Read" means that I only read the code or the text.

## Result

No blocking finding. The volume alone chooses the API. Every wrong configuration that I tried or read
ends in a refusal, not in a call, a mount or a claim for the wrong volume. One point should be repaired
soon (N1): an API that is *slow*, not silent, still delays every call for the other volumes, up to 5 s
each time. That is against the sentence "at most once a minute" in the spec. It costs time, not safety.

**K05 did not run here**: this container has no `mount.nfs` and no NFS in its kernel. All five cases
were skipped. What I say about K05 is read.

## Blocking

None.

## Non-blocking

**N1. A slow API delays the others at every call** (`internal/csidriver/node.go:665-714`, `:296`).
The pause of a minute starts only when a look gets *no answer*, and any answered `Status` ends it.
`lookAgain` waits for all looks. Two cases, both tried with a leftover stage at A:

| API of A | Calls for B waited |
|---|---|
| `Status` answers; `Unstage` answers `claim-store-unavailable` after 3 s | 3 s, six times out of six |
| `Status` answers; `Unstage` hangs; nobody calls for A | 5 s, then 0, 0, 0 |
| the same, and a `Status` for A comes before each call for B, as with kubelet's retries | 5 s, four times out of four |

The first case is what a daemon with an unreachable claim store looks like. The limit of 5 s holds, so B
still works. *Fix:* also pause an API after a look that took longer than about 1 s, in a map of its
own that `status` does not clear, and skip the pause for the volume that the call is for. I tried this:
the waits became 3, 0, 0, 0, 0, 0 and 5, 0, 0, 0 and then 0 each, and the existing tests of `csidriver`,
`nodemount` and `csicommand` passed. Otherwise change the sentence in `CSI.md`.

**N2. "The 5 s of one later look, at most once a minute" is for one silent API** (`docs/spec/CSI.md:458`).
With four silent APIs whose minutes do not start together, a fifth volume that was called every second
lost 90 s in five minutes (tried): 18 looks of 5 s. Say "for each silent API", or let them share one minute.

**N3. A removed entry: the text does not give the way back** (`docs/spec/CSI-deployment.md`, "State").
What it says is right (see [Answers](#answers)). Add that putting the entry back and starting the driver
again lets the unpublish and the unstage finish (tried). The start could also warn: the driver knows from
its state directory which volumes of this boot have no API.

**N4. The credentials' metric does not say which volume** (`internal/csicommand/service.go:110`). It has
the first end, as documented. Only the log tells the operator which directory to renew. Fine for now.

**N5. No limit on the number of APIs.** Only the 64 KiB of `nodes.json` bounds it: 400 entries were
accepted, 700 refused (tried). Each API with a leftover costs one goroutine and one connection in a look.
The file belongs to the operator, so this is no attack. A limit such as 16 would catch a mistake.

**N6. Small gaps in the tests.** The rules hold, but nothing outside K05 notices when they go; see the
table below. The two worth a line each: `Unstage` that goes to every API, and the client's address.

**N7. Text.** The filter rules in `CSI-deployment.md` still say "the address of `--host-api`" (lines 138
and 204). With `--host-apis` it is the one address of the list.

## Answers

**Can a call for A reach the API of B?** No.

| Case | What happens | |
|---|---|---|
| Volume not in the list | `NOT_FOUND`, no API asked, for all operations | Tried |
| Ports of two entries swapped | The other daemon refuses the volume (`view-not-allowed`); nothing new is staged, the old mount stays | Tried with a stand-in that refuses as the daemon's allowlist does |
| Volume or API twice, two addresses, both forms or neither, an invalid volume | The start stops, in the launcher and in the node | Tried by undoing each |
| Other order | No effect: the list becomes a map by volume | Read |
| An API that answers for another volume | The client refuses a `Status` that carries another view's stage, and an export at another address. An export at the same address with B's port is mounted and then fails the check of the root's inode number, which comes from a random UUID of each volume; the mount is taken back. If B is mounted already, the library refuses first | Read |

**Credentials.** Each API uses only `--credentials/UUID/`. A missing file stops the start; there is no
fallback (tried by undoing). With swapped directories TLS fails if the daemons have separate CAs. With one
shared CA it does not matter, because the certificate is the same worker's; then only the daemon's
allowlist separates volumes. Both are read, not tried. The text says so.

**Mounts.** Records, claims and generations are bound to volume and view as before. All mounts come from
the one address, and volumes differ by port.

**Guest filter.** One table for the one address. It is checked before every new mount, whatever the
volume. It names no port, so it does not separate volumes from each other, and the text does not claim it.

**Does one silent API hold up the others?**
- Calls for the other volume that run at the same time: no wait (existing test).
- Later calls: one look of 5 s, then a minute of rest, except for N1 and N2.
- `NodeGetInfo` and `Probe` ask no API: about 1 ms together while a stage at a silent API ran (tried).
- Shutdown: the service ended when its grace time was over, 2 s in my test, and without an error (tried).
  The real value is 40 s, as before lc5, and does not grow with the number of APIs (read).

**One API.** Same argument, same place of the credentials, same log and metric, no `Hosts` in between, and
the old rule for silence, which has its own test. One text differs: without any address the error now names
both arguments.

**A removed entry** (tried with the real mount library over its fake kernel). Both mounts stay and the pod
goes on. Unpublish is `UNAVAILABLE` (`export-unknown`), unstage is refused because the pod's mount is
there, and a new stage is refused. The stage record and the claim stay, so no other worker can take the
volume. The other volume works. After the entry is back, unpublish and unstage finish and the claim is
free. It fails closed.

**Limits.** 5 s for all looks of a call together, 45 s for a call to an API, a limit of open calls for each
client, no new metric labels. For the number of APIs see N5.

**Does K05 with the real driver show both volumes?** By reading, yes. `startDriverForAll` runs the real
`csicommand.Run` with `--host-apis`; the routing stand-in of `xa5` is gone. There is one daemon, one API
and one NFS mount for each volume. `TestK05UnevenReadiness` writes `a` and `b` to the same file name in the
two volumes and then still reads `a` in the first, so they are two volumes and not one mounted twice.
The other cases check that a volume without an API is refused, that B's wrong CA stops only B, that a
missing filter stops both, and that dropped packets to A's API do not stop B. A read of B's file at the end
would make it complete.

**The spec text "Multi-volume pods"** matches the code, except for N1 and N2. The rules above the new
paragraph were only wrapped again; no rule was lost. The merge `5fe3787` resolved its conflict correctly.

## Each rule undone

33 changes, one at a time, with the package's own tests and without my probes. 25 were noticed.

| Rule undone | Noticed by |
|---|---|
| Unlisted volume goes to some API; `NewHosts` takes an empty list, no volume or no API | `TestHostsUnknownVolume` |
| `Status` asks every API | `TestHostsVolumeChooses` and 2 more |
| One silence for all; never ends by time; no pause; a look without its limit | `TestHostsSilenceIsOneAPIs` |
| The single API is asked again after a minute | `TestOneHostStaysSilent` |
| An answer does not end the silence | `TestOneHostStaysSilent` and 4 more |
| Both forms or neither (file, arguments); API twice; two addresses; no valid volume; unchecked address | `TestSeveralHostAPIsRefused` |
| Volume twice | `TestSeveralHostAPIsRefused`, `TestSeveralRunChecks` |
| One host at two nodes | `TestNodesRefused`, `TestSeveralHostAPIsRefused` |
| Credentials from the parent, as a fallback or always | `TestSeveralCredentials`, `TestSeveralRunChecks` |
| Credentials of the first volume for all; one API treated as a list | `TestSeveralCredentials` |
| Mounts from another address; the end's log without the volume | `TestSeveralService` |
| The launcher hands on only the first API | `TestSeveralHostAPIs` |
| **`Unstage` goes to every API** | **nobody** |
| **Every client at the first API's address** | **nobody here**; the other daemon would refuse, and K05 needs it right (read) |
| **Filter check without the list's address** | **nobody here**; the check then refuses everything, and K05 needs it right (read) |
| **APIs looked at one after the other** | **nobody**; the 5 s are shared, so only the order suffers |
| **Metric of the last end instead of the first** | **nobody** |
| **The start's log without the APIs** | **nobody** |
| `NewHosts` keeps the caller's map; a volume in capital letters is accepted | nobody; harmless |

## Also run

- `csidriver`, `csicommand`, `csihostapi`, `csihost` and `nodemount` under the race detector: pass.
- `go vet` of the changed packages: clean. Document size, links and index at `5fe37879`: pass. This
  report is not in the index.
- A trial merge with `main` as fetched here: no conflict.

## Not checked

- K05 and every other case over a real NFS mount, for the reason above.
- Two real daemons with swapped ports or with one shared CA.
- kubelet, Rocky, systemd, a real nftables table, the lab. No lab host was used.
- `Mounts.Clear` has no time limit. If it blocked in the guest's kernel for A, a look would hold up B too.
  It is older than lc5, and I did not try it.

## Verdict

PASS
