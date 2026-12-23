# REVIEW cc5, round 1: is guest_vm the NFS client

Reviewed: `cc5-guest-is-client`, first `6817b377`, then its next commit `cf015d27` (measured
formats), to which every statement and test below refers. Report only: no product code was
changed. My tests are `reviewcc5_test.go` in `internal/vmproc`, `internal/csihost` and
`internal/daemoncli`, on this branch only. **One fails on purpose:**
`TestReviewRefusalIsLogged` (point 1). Nothing ran on FreeBSD here; what f3 showed is taken
from the task and the spec.

**Result.** The chain does what it is for: a wrong name alone never proves, and without a
proof nothing is tied, claimed or ended. I found no fault that matters while `guest_vm` is
refused at the start. **PASS is for the merge with `guestVMReleased = false`.** It is not a
release: the list at the end is.

## Can the end of a VM that is not the client free a stage?

**Not by a wrong name alone. Yes, if the wrong name meets one of the cases below.** A stage
ends only by the end of the process that its boot is tied to, and a tie is written only
after a proof. So the question is what proves a wrong VM W while R is the client
(`TestReviewWhatProvesAWrongVM`):

| Case | Proves W? | In the spec? |
|---|---|---|
| W runs on the same bridge, nothing else is wrong | No | Yes |
| **W has R's address with a MAC of its own**: a duplicate address, or proxy ARP | **Yes**, if W's ARP answer came last | **No** (point 2) |
| **The client is behind W**: W does NAT for it, or routes with proxy ARP | **Yes** | **No** (point 2) |
| **`nfs_client` is a shared address** (CARP, VRRP) that moves from W to R after the `Stage` | **Yes**, it was true at that time | Only as "the address moves later" |
| W has R's MAC too (a clone) and sent the last frame | Yes | Yes, but "and worker key" is not needed |
| Root gave a tap a description with line breaks | Yes | No (point 4) |

What it costs then: R gets IO and loses its unwritten pages. It does not let another worker
in: the end is `rebooted`, so the claim keeps this worker and the old stage as unproven.

## BLOCKING

None.

## The questions, link by link

| Question | Answer |
|---|---|
| **Forged** | A station that is not W only prevents a proof: its member has another PID or none. W itself can forge one (above) |
| **Stale** | The bridge entry must be at most 10 s old, and the number is the time left, as measured. An ARP entry may be up to 1200 s old. That is harmless for a stale entry, but not for one that changed after the handshake (point 2) |
| **Raced between the passes** | A change at any command from the third on refuses, also a VM that starts again (`TestChangeDuringTheLook`; with one pass instead of two it fails). An entry that alternates at every look is refused (`TestReviewFlapping`); one that is the same at both looks passes |
| **The VM ends between proof and tie** | The tie names the process that is gone; the same `Stage` answers `other-boot`, nothing is served, the next boot stages (`TestReviewEndDuringTheProof`) |
| **IPv6** | Refused when the observer is made. The export and the host API admit one address, so no other family gets in |
| **VLANs** | A tag other than 0 and 1 is refused, and so is a MAC with two entries. An ARP entry on a VLAN interface of the bridge finds no bridge. With a bridge that filters by VLAN and a port VLAN other than 1, a good guest is always refused: safe |
| **An address on two bridges** | Two ARP entries, or a member of two bridges: refused |
| **MAC flapping** | As "raced": the last sender counts. It costs a good guest its `Stage` until it stops |
| **Two taps of one VM** | Both name the same PID, which is right: they end together. The way must be the same in both passes |
| **A VM name inside another** | The whole title is compared (`TestReviewSimilarNames`) |
| **The proof is asked for again at a tied boot** | Yes. Without it that `Stage` is refused, and the stage serves on (`TestLostProofFreesNothing`; it fails with that check taken out) |

**`abandoned` with an unknown boot: right.** `abandoned` is only ever written from
`claiming` (`csirecord/store.go`, `end`), and a stage is answered and served only after
`staged` is durable. I cut the first `Stage` at every disk step, with a power loss after
each: whatever was answered is `staged` on disk, and nothing served after an error
(`TestReviewDiskFaults`, `TestReviewServedIsNeverClaiming`). Finishing it while the guest
runs is also safe: claim named or not, claim store away, restart in the middle; the guest's
own late `Unstage` succeeds and its next `Stage` gets a higher generation
(`TestReviewAbandonedWhileTheGuestRuns`). `unmounted` still needs the look. Without
`guest_vm` nothing changes.

**The commands.** Fixed absolute paths, no shell, an environment of `LC_ALL=C` alone, so
neither locale, `PATH`, `IFCONFIG_FORMAT` nor libxo's options reach them. At most 1 MiB; any
text on standard error or an exit status refuses. Long lines are fine. Interface and VM
names cannot become options. A one-line description, also one that says "Opened by PID 500",
changes nothing. An interface with a space in its name refuses every guest of the host.

## NON-BLOCKING

1. **The log does not have the reason, although the spec says so. Fix before a release.**
   `docs/spec/CSI-records.md:255` ("the log has the reason"). `errClient` is a known error for
   `csihostapi.wireError` (`api.go:357-361`), so `dispatch.go:99-102` does not log it, and
   `enterBoot` does not either. The guest gets the bare label `guest-not-client`. `Status`
   says ready meanwhile. So for a good guest that is refused for good, nobody can see which
   link failed (`TestReviewRefusalIsLogged` **fails**: three refusals, no line). The same
   holds for `guest-launch-unknown`.
   **Fix:** log the text in the Backend when it changes, like `notClosed`, and once when the
   proof is back. Add a counter or a metric for refused proofs.
2. **"He can prevent a `Stage`, but not prove a wrong VM" is not true for the named VM**
   (`CSI-records.md`, "A forger"), and "Why an old ARP entry is harmless" does not cover it.
   The handshake shows where the answers went then; the table is read afterwards, and an ARP
   answer of W in between changes it. Neither ill will nor the worker's key is needed: a
   duplicate address is enough.
   **Fix:** say so, and add the condition: `nfs_client` is the fixed address of the VM's own
   interface; never one that NAT, proxy ARP, a router or a shared address (CARP, VRRP) puts
   in front of the client. Code cannot see the difference, so it belongs to the release list.
3. **A proof has no limit as a whole, and everybody waits for it.** Six commands of up to
   3 s, plus 1 s each to give up the pipes: 24 s, and the request itself ends at 30 s. During
   that time the Backend's one step is taken: `settle`, an `Unstage` and the withdrawal after
   a lost claim get `busy` (`TestReviewOthersWaitForTheProof`). A command that hangs in the
   kernel does not die by SIGKILL; `Run` then waits for it without end, and with it every
   later `Stage`, `Unstage` and look, and the daemon's stop. Mounts that exist serve on.
   **Fix:** one limit for the proof, 5 s for example (36 ms were measured), and give up
   waiting for a process that survives its kill, as the supervisor does with a hung disk.
4. **`ifconfig` prints a description unescaped.** With line breaks in it, a tap's text can
   hold a PID and start a made-up interface that takes the real "Opened by PID" line. Only
   root can set it, but the VM manager builds it from a VM's name.
   **Fix:** compare the interfaces found with `net.Interfaces()` and refuse a difference.
5. **What a refusal does to a good guest:** no harm to an existing mount. The driver answers
   `UNAVAILABLE`, kubelet repeats it with growing pauses, and each try sends new frames, so
   the 10 s bound does not hit it. What stays refused for good, without an alarm (point 1): a
   daemon in a jail, a port VLAN, a second MAC user, any new form of either table after an
   upgrade of FreeBSD. A pod then hangs in `ContainerCreating` while the host says ready.
6. **"It must not be tried beside Rocky" is right, but the case can be tried without it.**
   The lab's three FreeBSD guests may run together when Rocky is off. Their bridge has an
   address of the host. `TestRealClient` with `HOMELABFS_GUEST_WRONG=1`, the name of one and
   the address of another, is exactly the mistake that this task is for.
7. The bridge's `timeout` is read now, not as it was when the entry was made. If root lowers
   it, an old entry looks fresh. The request's own frames renew it, so this is only a note.

## Before `guestVMReleased` may become true

All of these, each with its evidence in the lab results:

1. Points 1 and 3 fixed and tested; the text of point 2 corrected.
2. **A wrong, running VM is refused on f3** (point 6), in both directions, right after a
   frame of each guest. The right name is proved in the same setting.
3. The same with a duplicate address on purpose, to see what point 2 looks like there.
4. **The end of a real VM is observed:** ended by a shutdown in the guest, by a reboot in the
   guest, and by the VM manager's stop. `Ended` stays false until the process is gone, then
   becomes true, and the new run has another launch. Also that a guest that restarts without
   the end of its process stays blocked.
5. **"Opened by PID" after the end:** the tap names nobody, or the new run. A helper that
   outlives the VM must not keep the old PID there.
6. **The whole way in a real daemon**, outside a jail, as the user it will have: `Stage`,
   guest reboot, IO or JUKEBOX for the old boot, `Stage` of the new boot, claim with one
   unproven stage. Then a kill of the daemon in the middle of that end.
7. Where that daemon runs is decided. The jail of the NFS7 window cannot use the key.
8. A disposable canary volume only, and `nfs_client` checked by hand: the VM's own fixed
   address, one bridge, no NAT, proxy ARP, CARP or VRRP, no second user of address or MAC.
9. `TestRealTable` with `HOMELABFS_VMPROC_LAB=1`, as the daemon's user and as root, and the
   hosts' UUIDs compared (from `xb5`).
10. An alarm for a guest that stays refused, and a line in the runbook: after each upgrade of
    FreeBSD, `TestRealClient` again before the daemon starts with the key.
11. The operator knows the limit of 128 unproven stages, one for each guest reboot, and that
    no tool removes one.
12. A review of the change that sets the constant.

## Checks

`go test -race -count=1` of `vmproc`, `csihost`, `csihostapi`, `csidriver`, `csirecord`, and of
`TestCSI*`, `TestNFS*`, `TestSuperv*` in `daemoncli`: ok. FreeBSD/amd64: `go build ./...` and
`go vet` of `vmproc`, `csihost`, `daemoncli`: clean. Taking out the second pass, or the proof
for a tied boot, makes the author's tests fail.

## Not checked

- Anything on FreeBSD, and its kernel source: that every frame renews the entry, and when a
  tap forgets its PID, rests on f3's measurements and on what I know of the code.
- A real process that hangs in the kernel (point 3 is by reading Go's `os/exec`).
- NAT, proxy ARP and shared addresses on a real network; the tests only change the tables.
- `golangci-lint` and the documentation tools.

PASS
