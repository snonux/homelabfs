# Security and exclusivity review: lc5, several host APIs in one CSI driver

> **What:** An independent, report-only review of `lc5-many-volumes` at `5fe37879`, only lc5's own
> commits (`e8c26188`, `6737d0a`, `381254a`, `44c2b56` and the merges; `xa5` and `kc5` were reviewed
> before). **When:** Before lc5 is merged, or when N1 is repaired. **Sections:** Result; Blocking;
> Non-blocking; Answers; Each rule undone; Also run; Not checked; Verdict. Then **round 2** (the fixes on
> `72933b3d`) and the review of **`tc5`**, each with its own verdict. Those two count now.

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

PASS (round 1, `5fe37879`)

# Round 2 of lc5: `72933b3d`

Reviewed: only `ceb032fc`, `33a809e6` and `0e28c7f1`.

## Result of round 2

No blocking finding. The new pause cannot make an unpublish or unstage succeed too early or fail for ever.
Both end their own volume by asking its own API, and the pause never covers that one. What the
pause changes is when a leftover of **another** volume is ended: up to about a minute later while calls go
on, and at the next call if there are none (R1).

## Can the pause hide a volume that is there?

**Success too early: no.** `NodeUnstageVolume` and `NodeUnpublishVolume` read `Status` at their own API after the
unmount (`internal/csidriver/node.go`, `end` and `unpublish`). They do this whatever the look before them did.
A skipped view stays in the list of views to look at, so a failed stage is also still reported as
"may be left".

**An error for ever: no.** An own call takes no part in the pause. As soon as its API answers, it ends the volume at
the first try, also in the middle of a pause.

Tried, with three volumes and three APIs. Each API changed at random between healthy, silent, everything 1.5 s late,
an unstage that fails after 3 s, one that takes effect but gives no answer, and one that fails at once:

| Test | Result |
|---|---|
| 1,500 random orders of 40 steps (stage, lost answers, publish, unpublish, unstage, faults, time) | 10,530 unstages and 6,899 unpublishes succeeded; none left a stage, publication or mount |
| Calls at a healthy API in these orders | None failed because of another API |
| After each order all APIs answer | Every own unstage succeeded at the first try and freed the claim |
| 300 orders with calls for all three volumes at the same time | 5,823 unstages succeeded and none left a stage; 103 got `call-running`, as before |

## Leftovers at a healthy API meanwhile

- **While calls go on:** 252 of the orders ended with a leftover at a healthy API. Calls for another volume every
  second ended each of them; the longest took 1 min 6 s. After a pause the first call looks at all APIs side
  by side, so a slow one cannot keep a healthy one out.
- **Its own calls** end it at once.
- **Without calls:** see R1.
- Until then the claim is held, so another worker gets `claim-held`. No data is at risk.

## Non-blocking findings of round 2

**R1. The specification still promises more** (`docs/spec/CSI-host-api.md:80-95`, "Late `Stage`"). It says that the
node looks "at every contact" and that "any CSI node call that names a volume ends it". Not in a pause. Tried: API C is
slow, B's `Stage` arrives late, and the guest's last call, for A, falls into the pause. B's claim was still held a
day later. The next call ended it. With the pause undone, that last call for A ended it. This needs a slow API, a late request and a
guest that then gets no calls, so the text is enough: add the pause to the limit there. The summary in
`CSI-driver.md` already has it.

**R2. The warning at the start misses stages without a mount** (`internal/csidriver/node.go`, `warnUnserved`).
Tried, each time without A's API:

| State of A | Stage and claim held | Warned |
|---|---|---|
| Mounted | yes | yes |
| The first mount failed | yes | yes, although nothing is mounted |
| The answer to `Stage` was lost, never mounted | yes | **no** |
| Unmounted, but the unstage failed at the host | yes | **no** |
| Mounted before a reboot of the guest | yes, until the host sees the old VM end | no; right, it is not this boot's |
| Ended | no | no |
| Mounted, and the driver now has a single `--host-api` for another volume | yes | **no** |

In all these cases the unstage is refused and the claim stays, so it is safe, but the operator is not told. *Suggested, not tried:*
also warn if the note of this boot is there and the view may still be staged, and say "may still be
staged". The last row cannot be found by volume; one sentence in `CSI-deployment.md` is enough.

**R3. One half of the new rule has no test.** If a call that is slow at its **own** API also starts the pause, no test
fails. That would delay other volumes' leftovers without need. It is harmless.

**R4. `main` moved.** `72933b3d` conflicts with today's `main` (`a845ec0`) in `docs/spec/CSI.md`, in the list of open
points. `main` changed only the point about the supervisor.

## The limit of 16

One function checks the file of nodes and the arguments, so launcher and node agree. 16 are accepted and 17
refused, before anything is started. A limit of 15 or none is noticed by `TestSeveralHostAPIsRefused`. Nothing is dropped
silently: a longer list is an error. A look then costs at most 15 other APIs side by side, 5 s in all (read).

## Points of round 1

| Point | State |
|---|---|
| N1 slow API, N2 several silent ones | Repaired. The text now says up to 5 s, all together once a minute, and that up to 1 s is not counted |
| N3 way back for a removed entry | In the text and tested; the warning has the gaps of R2 |
| N4 metric | The text says that only the log names the volume |
| N5 limit | 16 |
| N6 tests | Added: an end goes to its own API only, each client's address, the filter's address, side by side, first end, the start's log |
| N7 text | Repaired |

`0e28c7f1` changes only the reason of a skipped test, and it is right.

## Rules undone in round 2

| Rule undone | Noticed by |
|---|---|
| The pause also covers the call's own API; it never ends; it lasts an hour | `TestHostsSilenceIsOneAPIs` |
| No pause | `TestHostsSlowAPI`, `TestHostsSilenceIsShared` |
| A pause of 5 s | `TestHostsSilenceIsShared` |
| Slow means over 4 s | `TestHostsSlowAPI` |
| Every look starts the pause | `TestHostsLookedAtSideBySide` |
| No warning; also for what is ended; also with an API | `TestHostsWithoutAMountedVolume` |
| No limit; 15 | `TestSeveralHostAPIsRefused` |
| Slowness of the own API starts the pause | **nobody** (R3) |

Also run on `72933b3d`: `csidriver`, `csicommand`, `nodemount` and `csiintegration` with the race detector; `go vet`; document
sizes and links. All pass.

**Not checked:** K05 and all other cases over a real NFS mount (skipped here), real slow daemons, kubelet, the lab.
The APIs were stand-ins over the real records and claims.

**lc5, round 2: PASS**

# Review of tc5: `df67e786`

One commit, tests only: `internal/csicommand/packets_test.go`. Question: can an open way still pass as closed?

## Result of tc5

**A way that is really open, no.** With the first packet always lost and the machine under load, every way on which a
connection can be made was found. **A half-open way, yes** (T1): packets reach the host, but no answer comes back.
The commit did not cause that, and the specified rules have no such way.

| Tried | Result |
|---|---|
| The test 5 times alone; 25 times with the race detector beside other race suites | All pass |
| An open way while the probe's thread got a signal every 20 ms | Reached after 1.03 s |
| A closed way with the same signals for 3.5 s | Blocked after 7.7 s: each signal starts the 4 s again, so it waits longer, never shorter |
| `out` and `post` without the port rule | Caught: the user's way |
| `post` without its drop, or without the guest's address | Caught: the Service and the other address |
| `forw` empty and `post` without the guest's address | Caught: also both ways of the pod |
| `forw` empty, `out` without its port or drop, each alone | The packets stay blocked, rightly: `post` stops them too. The comparison at the end of the test refuses the rules |
| The old wait of 0.7 s | Caught: every open way fails without the filter |

Refused, unreachable and every other error now fail the test and no longer count as blocked (read). The control run without
the filter has to reach the host on all seven ways.

## Non-blocking findings of tc5

**T1. A half-open way counts as blocked** (`packets_test.go`, `reach` and `uninterrupted`). Tried:

| Filter | Probe says | The host got |
|---|---|---|
| Only the first packet of a connection may leave | `read: blocked`, although `connect` succeeded | the packet |
| Everything may leave, the answers are dropped | `connect: blocked` | the packet |
| Everything is dropped | `connect: blocked` | nothing |

With `out` and `post`, or `post` alone, changed to let first packets pass, all seven results of the test were as wanted. Only the
comparison with the code's own copy of the rules failed, and somebody who changes the rules changes that too.

*Fix (tried):* the host already keeps a list of the ports whose first packet arrived, the set `seen` of `packetLoss`. After
`run(true)`, read it with `nft list set inet lossy seen` and require the driver's port 801 and none of 802 to 805, 46101 and
46102. It passes with the specified rules and catches both changes, and it also found all the broken rules above that
open a way. It does not depend on time, so it also covers a machine that stalls for 4 s. The smaller step is to let a time
limit in `read` fail the test, because `connect` has then already shown an open way.

**T2. Three rules of the test can go unnoticed.** A signal that counts as blocked, every error that counts as blocked, and
no lost first packet: the test passes with each. The first two are the faults that this commit repairs. A small test of
`uninterrupted` with made-up errors would hold them.

Also run: the whole package on `df67e786`, and `go vet`: pass. A trial merge with `72933b3d` has no conflict. The packet test took about
6 s for each run.

**Not checked:** other kernels, Rocky's nftables, kube-proxy itself (the Service is a rule of the test), UDP and IPv6, which
the test does not send.

**tc5: PASS**
