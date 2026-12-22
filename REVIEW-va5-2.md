# Review round 2 for va5

> **What:** Independent review of the round-1 fixes: `c0e908fc`, code fix
> `9e6a52d4`. Round 1 is `REVIEW-va5.md` on `va5-review-1`. **When:** Before
> merging va5; drop this file at the merge. **Sections:** Checks; BLOCKING;
> NON-BLOCKING; What holds; Verdict.

Report only: no code was changed. My probes ran through `go test -overlay` from a
scratch directory. B1 and B3 are fixed. B2 is fixed except for one order (B2a).

## Checks

| Check | Result |
|---|---|
| `go test -race` of csidriver, csihostapi, csirecord, nodemount, metrics (the first four are imported only by each other and by csidriver's test packages) | ok, all |
| csi-sanity v5.6.0 with `-race` | 29 passed, 0 failed, 73 skipped, 1 pending |
| `CGO_ENABLED=0 go build ./...`, linux and freebsd | ok |
| `go vet ./...`, linux and freebsd | clean, both (N7 is gone) |
| `golangci-lint run` on the four packages | 0 issues |
| `go mod verify`, `go mod tidy -diff` | clean |
| README size, doc size, index, links `--live`, 62 unit tests | ok on `c0e908fc`. `--base` was the merge-base with main. With this file tracked, `doc_index.py check` fails, because it is not listed; the same holds for round 1's file. Both are dropped at the merge |
| 9 `cmd/` binaries, linux and freebsd, against the merge-base `6540ad9d` | byte-identical, all 18. main (`fc30ad6e`) is ahead by changes without any Go file, and merges without conflict |
| Round-1 steps for B1, B2, B3, N2 | all fixed |
| Round-1 walks: lost and lost-reply only; late `Stage`; plus late `Publish`; all four late kinds; 4,000 each | no violation (round 1 failed the late ones) |
| Round-1 walks over the real `nodemount.Manager`, 1,500 without and 1,500 with late requests | no violation |
| New own walk, 16,000 of 45 steps: 3 views on 2 volumes, 2 workers, all four late kinds delivered singly in any order, driver and daemon restarts, guest reboots, guest faults, failing revocation | no violation |
| New crash enumeration, 11,880 runs: the driver dies at every `fsync` of an intent, before and after every host request, and after every call of the mount library, combined with each fault of one request; then restart, retry or pod end, late requests before or after | no violation |
| First record's write fails at either sync, its removal fails or not, driver restart or not | right in all 8 |
| Sensitivity: 3 planted faults (unrecorded stage used; intents not read; final codes) | each caught by my walk or crash run |
| `Stage` running inside the real server across an authority change | **claim stays (B2a)** |
| 42 mutants | 37 killed, 5 survived (N2) |

**Not run:** `go test ./...` of the whole repository; `crap-check.sh` (not on this
machine); a real kubelet, NFS server, Rocky kernel or lab host.

## BLOCKING

### B2a. A late `Stage` that outlives an authority change keeps the claim

`internal/csidriver/node.go`, `status`: `if ... st.Authority != a { delete(n.late, v) }`.

The driver stops looking for a late `Stage` when `Status` reports any other
authority. `CSI-host-api.md` justifies it: "from then on the host refuses the old
request". That is true for a request that has not started. It is false for one
that already passed the check: `csirecord.Store.Stage` compares the authority
once, at its start, and then reads the claim, before anything is recorded. The
`Backend` contract (`internal/csihostapi/api.go`, "The export authority") allows
exactly this: a `Stage` may run across a transition if the backend then compares
again and **readopts** the stage under the new authority. The package's own test
backend does so.

Steps, with the real client, server and records (`recordBackend.during` holds the
`Stage` after it read the installed authority):

1. `NodeStageVolume(A)` on r0. The host is inside `Stage`; the client gives up:
   `DEADLINE_EXCEEDED`. The intent and `late[A]` name epoch 1.
2. The export authority changes to epoch 2, in the same daemon.
3. The pod goes: `NodeUnstageVolume(A)`. `Status` says epoch 2 and no stage:
   `late[A]` is dropped, the call succeeds.
4. Any next contact: the look finds nothing and drops `look[A]`.
5. The held `Stage` goes on, records the stage, takes the claim, and the backend
   readopts it under epoch 2.

Seen: the claim names r0 after ten more contacts for another view. Without step 2
the same run ends it at the next contact. Nothing ends it until this view is used
on r0 again, the driver restarts, or the guest reboots; other workers get
`claim-held`. No data is at risk, and no mount exists.

The window is small: the change, the unstage and one contact must fall into the
time that one `Stage` still runs (the server allows 30 s). It blocks because the
result is that of round 1's B2, the host contract permits the order, and the spec
now states a rule that the host does not give.

Suggested: drop `late` only when the **incarnation** differs. The old daemon is
then dead, and what it had recorded is visible to `Status`. Tried in scratch as
`st.Authority.Incarnation != a.Incarnation`: the steps above, the tests of the
three packages (source-port tests left out, see N1) and my 16,000 walks pass.
The sentence in `CSI-host-api.md` and the comment at `late` need the same change.
Alternatively forbid the order in the `Backend` contract, but then the
second choice there must go.

## NON-BLOCKING

- **N1. `TestClientSourcePortRange` uses up the ports.** It closes 20 connections
  normally, so each run leaves 20 ports of 512-664 in `TIME_WAIT` for a minute.
  `-count=10` fails with "no reserved source port is free", and
  `TestClientReservedSourcePort` then fails too. The client itself is right: 600
  calls left no socket. Reset the connections in the test (`SetLinger(0)`).
- **N2. Surviving mutants:** an intent saved without the file's sync, or without the
  directory's; `late` never dropped (so no test pins that rule, the one that is
  wrong in B2a); `mayBeStaged` without the mount records; no second `ready` after an
  unrecorded stage was ended (harmless: `Stage` refuses the older authority).
- **N3. A look that fails inside the guest counts as silence of the host.**
  `Answered` is false for every error that is no `csihostapi.Error`, so a refused
  `Clear` sets `silent`, stops the loop, and the next contact does not look. The
  order is random, so other views are reached later. Seen with one leaked mount.
- **N4. Cost of the looks.** After a driver restart every view of this boot counts
  as late, also one that was staged and unstaged cleanly. Each contact then sends
  one `Status` per such view, until the daemon restarts. It is bounded by the
  allowlist and by 5 s per contact. B2a's fix makes it last a little longer. Removing
  the mark after a clean, answered `Stage` durably would avoid it.
- **N5.** A view that the host refuses (`view-not-allowed`) stays in `look` for the
  life of the driver once `NodeUnstageVolume` named it, with one request and one
  warning per contact.

## What holds

1. **B1.** Only a stage or publication with a live own record is mounted or bound;
   any other is ended first. `Unstage` and `Unpublish` name only generations without a
   live record, so a late one is a no-op. Ending one cannot hit another live call:
   the volume's turn is held, also by the look. Nor a mount whose record write
   failed: the first record is written before the mount command starts, so a
   failed first write means no mount, and later writes keep the live record.
2. **Unknown outcome of a first write.** The record's file is removed before `Clear`
   or `Unmount` answers, so before any `Unstage` is sent. If the removal fails, both
   refuse, for every view. If the driver dies in between, the next one finds a live
   record of a stage that nobody ended, which is right. The removal need not be
   durable: only a reboot can undo it, and that retires the record.
3. **The intent.** A crash before its rename means nothing was asked; after it, at most a
   needless look. It does not change what may be staged, so it cannot block a view.
   One small file per view, never more. A lost one costs only the look after a
   restart; the next call for the view itself still finds the stage. A damaged one, also
   of an earlier boot, stops the driver for all views until somebody repairs it:
   documented, and the safe side. A late `Stage` that has not started is refused under
   a new authority; one under the new authority is marked again.
4. **B3.** I found no final code from `NodeStageVolume` with a stage or mount left, over
   the walks and by reading, except after B2a, which drops the mark. A first
   refusal with nothing left stays final (fields, unknown view, missing filter or
   enforcement). `UNAVAILABLE` instead of a final code adds no retry, since
   kubelet repeats after both. The stated limit of `NodePublishVolume` after a driver
   restart is real and harmless: the unstage ends that publication.
5. **Round 1's N1 to N6** are fixed, apart from the test gaps in N2 above. The wait for a
   running `statfs` comes before `Unmount` begins, so nothing is retired and nothing
   sent if it gives up.
6. **Earlier guarantees.** `Clear` keeps its second read and refuses behind `Retiring`,
   also after a driver restart. Source ports are 512-664, each connection is reset.
   Own boot ID only. The storage daemon and every other command are unchanged.

## Verdict

BLOCKED (B2a)
