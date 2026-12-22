# Review batch 5: u55, nb5, rb5, wa5, wb5, pb5

> **What:** independent review of six closed, merged tasks, report only. **When:** before
> b55's G8 run and follow-up work; drop this file at merge. **Sections:** Result; Checks run;
> one section per task; Not run.

```text
Review round 1 for u55, nb5, rb5, wa5, wb5, pb5
Checks run: see below
BLOCKING: nb5, internal/nodemount/unmount.go:292 (finding 1, M)
          u55, docs/NFS5-result.md:144 (finding 1, L; blocks only because the card
          makes every false doc claim blocking)
NON-BLOCKING: nb5 finding 2, wa5 findings 1 and 2, u55 finding 2
Verdict: BLOCKED (nb5 and u55; rb5, wa5, wb5 and pb5 PASS)
```

Doc statements that were true at the task's commit and went stale through later merges are not
counted against the task: wa5 finding 2 and u55 finding 2.

| Task | Result | Findings |
|---|---|---|
| u55 | Small findings | 2 L |
| nb5 | **Finding** | 1 M, 1 L |
| rb5 | OK | none |
| wa5 | OK, small findings | 2 L |
| wb5 | OK | none |
| pb5 | OK | none |

Base: `origin/main` `67795a07`. No code was changed and no lab host was contacted. "Seen"
means that I ran it, "read" that I only read the code. Probes and mutants ran in throwaway
worktrees inside the clone.

## Checks run

| Check | Result |
|---|---|
| `go vet` of the touched packages | clean |
| `go test -race -count=1`: `deploy/csi`, `nodemount`, `csidriver`, `csihostapi`, `fencebroker/...`, `normalnode` | ok |
| The same for `controlledruntime` | **not finished**: Go's default limit of 10 min ended it on a busy machine. No test had failed |
| `controlledruntime` without `-race`, limit 20 min | ok |
| New wb5 test and new pb5 test, 300 runs each with `-race` | 0 failures |
| README size, doc size, links `--live` | ok |
| `doc_index.py check` | fails on this branch for this file alone |
| The three proofs that u55 documents, in worktrees at `d6e71f7d`, `edac42d2`, `61b6de26` | all pass |

## nb5: finding

It does what the record says. With the old `manager.go` and `unmount.go`, eight tests fail,
among them the four named "Red first" for `nodemount`; with the old 60 ms wait,
`TestCleanupWaitsForTheSupervisor` fails ("3 processes left"). Of the ten mutants of batch 4
I repeated nine, all but the 5 s pause limit: all nine are killed.

1. **M, blocking: a umount that worked without effect hides a later overrun.** New in nb5.
   `internal/nodemount/unmount.go:292` takes `Last` as the end of the umount when
   `LastWorked` is set. The flag stays set after the driver has *seen* that the mount is
   still there. Seen, killed server:
   1. `umount` exits 0, but the mount is still listed. The call answers `umount-failed`.
   2. Somebody else frees the target 40 s later.
   3. The next `Unmount` records `Done` 1 ns, no `UpperBound`, no `Overrun`, and logs the end
      as INFO.

   Before nb5 this was an upper bound with an unproven overrun (read: the old code had only
   that branch). Now the wait can count as a pass in gate G8. The early report
   (`umount-failed`) is still there, and the trigger is rare, hence M and not H.
   `TestEndOfAnEarlierUmountIsNotReused` covers only a later attempt, which resets the flag.
   **Smallest fix:** in `giveUp`, beside `w.Outcome = why` (`unmount.go:352`), add
   `w.LastWorked = false`. Tried: the probe and all tests of the package then pass. Add the
   steps above as a test.
2. **L: a retry after a clean stop is not marked if the wait ends another way.** Older than
   nb5. Seen: clean stop, the first umount is busy, the call's deadline ends it. Then
   - the server restarts again: the wait becomes `superseded` (`unmount.go:206`), or
   - the guest reboots: it becomes `ended-with-reboot` (`manager.go:242`).

   In both, `Defect` stays empty although the first attempt failed after a clean stop. After
   the reboot nothing is reported at all, because `Unreported` was never set. `attempts` 1 and
   the outcome are on record, so a G8 script that reads records can still see it.
   **Smallest fix:** at both places set `Defect` if `Window`, `Stop` is clean and the attempt
   was seen to be busy; for the reboot also set `Unreported`. The record has no field for
   "seen busy" yet. Or say in CSI.md rule 7 that both outcomes are inconclusive for G8.

Read and found right: an overrun that was proven stays proven; the take-back happens only if
the end, or its upper bound, lies inside the 15 s; a fault is durable before it is reported,
and a crash between the two gives a second report, never none.

## rb5: OK

- With the old `node.go`, `TestNodeFailedRecordsAreNoOutcome` fails in both cases
  (`other-stage`).
- It fails closed: `records-failed` keeps the view in `late` until the incarnation changes,
  also for a store that had failed before this `Stage`.
- The contract sentence holds for the backend that came later (`internal/csihost`, read): one
  step runs at a time and `Stage` starts nothing that outlives it.

## wa5: OK, two small findings

The manifests match the record: no Role or binding, no Secret, no StorageClass, no token, no
privileged flag, no host namespace, all capabilities dropped, read-only root filesystem,
images by digest, opt-in nodes, `Retain`, and an empty storage class. The four host paths are
those of the spec, and the node pod's power (the system bus is root on the guest) is stated
plainly. The test catches a new Secret, a mounted token and `hostNetwork` (seen).

1. **L: the test does not pin who gets the dangerous host paths.** Seen: with all four
   changes below at once, `go test ./deploy/csi` still passes.
   - The third-party registrar mounts `/run/dbus` (root on the guest) and the directory of
     the installed driver binaries.
   - The controller runs with SELinux type `spc_t`.
   - The DaemonSet uses `RollingUpdate`, although `OnDelete` is a stated decision.

   The spec's contract names one user for each path (`"/run/dbus": "node-launch: ..."`), but
   `deploy/csi/manifests_test.go:333` compares only the paths. Today's manifests are right.
   **Smallest fix:** in `TestSpecification` compare each hostPath volume's containers with the
   name before the colon; in `TestPods` allow `seLinuxOptions` only for the DaemonSet, and
   compare `updateStrategy`.
2. **L: `docs/spec/CSI-deployment.md:9` is out of date.** It says that the host API's backend
   does not exist. True at wa5's commit; since sa5 (`ab693365`) it is `internal/csihost`,
   behind `nfs_csi`. The command and the image are still missing. **Smallest fix:** "the
   command `homelabfs-csi` and its image do not exist; the host side is off by default".

## wb5: OK

- **Cause confirmed.** With a 50 ms pause between reading the tail and sending, the old test
  fails 10 of 10 (`Through:5 OwedTail:5`), the new one passes 10 of 10.
- **It still tests its claim.** If the sender never reads the second append, the new test
  fails after 20 s, although the node reports `Converged:true` all that time. An empty lag list
  cannot pass, because `Converged` is false for one. The checks of `Through`, `FramesBehind`
  and the admin lag are unchanged.

## pb5: OK

- **Cause confirmed.** With 50 ms before the goroutine's `Refresh`, the old test fails 5 of 5,
  the new one passes 5 of 5.
- **It still tests its claim.** If the product starts the clock only after it has the lock,
  the new test fails (`refresh wait 312ns`). The limit of 5 ms is unchanged.
- The helper depends on the runtime's text `[sync.Mutex.Lock`. If a Go release changes it, the
  test fails after 30 s; it cannot pass falsely.

## u55: two small findings

Its README statements hold today: `nfs-serve` exists and is off by default, S4 is in, S5 and
S6 are behind switches (read). Later commits updated the date and the NFS7 sentence. The
hard rules of AGENTS.md were not touched by its commits.

1. **L, blocking by the card: `docs/NFS5-result.md` contradicts itself.** `fc30ad6e` changed the status at the top
   (line 13: the kernel-client script passed every step), but line 144 still says "No real
   kernel client ran against `nfs-serve`". **Smallest fix:** replace that sentence with "In
   the container, no real kernel client ran against `nfs-serve`; see the status above".
2. **L: statements that became false after u55**, through va5, sa5 and a55 r8. Not faults of
   u55, listed because the docs were to be checked against today's code:
   - `docs/Code-tour.md:60`, "No command imports any of the four yet": `cmd/homelabfs` links
     `csirecord` and `csihostapi` (seen with `go list`), not `csidriver` or `nodemount`.
   - `docs/Security.md:216`, "not started by any daemon": one with `nfs_csi` does.
   - `docs/Platform-interfaces.md:101`, "not yet run on the lab": README.md reports the lab
     window NFS7 r8.
   - `docs/Canary-volumes.md:21`, the CSI driver does "not exist yet" and the host API is "a
     library that nothing starts": the driver is a library, the host API is behind `nfs_csi`.

   **Smallest fix:** one line each, as above.

## Not run

- `TestRealNFSMount`: it skips here. The requester's pass is not checked.
- `crap-check.sh` (not available in this container) and `golangci-lint`; the full `go test ./...`; anything on FreeBSD.
- The hand check of the manifests with Kubernetes' own validation code, and anything about
  systemd or SELinux on Rocky: the spec itself calls that part a design, not a result.
- The 3000 runs of wb5: I ran 300 and the forced case above.
