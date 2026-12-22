# Review round 3 for va5

Independent review of the fix `c73df3fa` and of the two merges of main
(`333d10d1`, `931c9d9e`). Round 2 is `REVIEW-va5-2.md` on `va5-review-2`. Report
only: no code was changed; probes ran through `go test -overlay` from a scratch
directory. Drop this file at the merge.

## Checks

| Check | Result |
|---|---|
| `go test -race` of csidriver, csihostapi, csirecord, nodemount, and metrics | ok, all |
| csi-sanity v5.6.0 with `-race` | 29 passed, 0 failed, 73 skipped, 1 pending |
| `CGO_ENABLED=0 go build ./...` and `go vet ./...`, linux and freebsd | ok, clean |
| `golangci-lint run` on the four packages | 0 issues |
| README size, doc size (`--base origin/main`), index, links `--live`, 63 unit tests | ok on `931c9d9e`. With this file tracked the index check fails, because it is not listed |
| Round 2's B2a steps over the real client, server and records, with and without a driver restart after the `Stage` ended | fixed |
| **Held `Stage`**, 384 orders over the real client, server and record store: held at the claim read, before or after the claim write; 0 to 3 epoch changes; with or without a second `Stage`, an unstage, and driver restarts before the second `Stage`, before the end and after it | no claim left; the intent never said `Answered` while the `Stage` ran |
| Own walk, 16,000 of 45 steps, now with `Running` faults and 1 to 3 epoch changes at a time | no violation |
| Crash enumeration, 68,897 runs: death at each intent sync, host request and library call, or a failed sync instead; each fault including `Running`; with or without two epoch changes | no violation |
| Round-1 walks and steps; round-1 walks over the real mount library with nb5 | no violation |
| An answered `Stage`, then an unanswered one, 0, 1 or 3 epoch changes, driver restart, then delivery | the claim is ended |
| Planted faults: `Answered` despite an earlier unanswered `Stage`; any other authority ends the look (B2a); the note not taken back before the next `Stage` | each caught by the walk; the first two also by the held `Stage`, the third by the directed test |
| `TestClientSourcePortRange` and its neighbour, `-count=20` | ok (round 2's N1) |

A daemon restart during a held `Stage` was tested only with the stand-in host, which
drops the request then. **Not run:** `go test ./...` of the whole repository;
`crap-check.sh` (not on this machine); the comparison of the command binaries (not
asked this time); a real kubelet, NFS server, Rocky kernel or lab host.

## BLOCKING

None.

## NON-BLOCKING

- **N1. `records-failed` counts as an answer, but the host does not know the outcome.**
  `csirecord` returns it when a write of its record file failed, perhaps after it took
  effect. Steps, seen with the stand-in host: the first record write of `Stage(A)`
  fails after its rename; `UNAVAILABLE`; the unstage succeeds, because the
  failed store still shows no stage; the daemon restarts and now reads the stage as
  `claiming`. Nobody looks for A any more. **The claim is free, so other workers are
  not blocked**, but on r0 every other view of the volume gets `other-stage` until
  A is used there or the driver restarts once more. It needs a disk fault and a daemon
  restart. It is not new for a driver that keeps running; since N4 a driver restart
  before the daemon's no longer helps. Tried in scratch: `Answered` false for
  `records-failed` cures it.
- **N2. State the assumption in the `Backend` contract.** `Answered` relies on this: when
  `Stage` returns, nothing of it can still create a stage later. The contract says that
  a call must "first finish a durable step it has begun", which implies it. As the
  driver now stores that conclusion, `sa5` should find it as a rule.

## What holds

1. **B2a.** `late` ends only with another incarnation. Epoch changes, any number of
   them, keep it, and a restarted driver takes it from the intent.
2. **`Answered` is never true too early.**
   - *An earlier unanswered `Stage`:* `late` is set, so a later answer changes neither the
     file nor memory. This matters: a second `Stage` does get the answer `busy` while
     the first one runs.
   - *An answered one, then an unanswered one:* the new intent has `Answered` false and
     so differs from the stored one, and is durable before the request is sent.
   - *Epoch change:* the intent is written with the new authority and `Answered` false,
     while `late` still blocks the note.
   - *Restart:* an unanswered intent sets `late` again.
   - *Crash or failed write:* before the request, nothing is asked. After the answer, the
     file says either; both are safe, and the next `Stage` writes `false` first.
   - *Two calls, or a look:* only the holder of the volume's turn asks or notes. The
     mount library's lock keeps a second driver process out.
3. **What counts as answered.** Success, a refusal in a complete frame, or a complete frame
   that cannot be read. The server writes a frame only after the backend call returned, also
   at its 30 s limit, so none comes from a request that still runs. Refusals before
   the backend (`request-expired`, `request-size`, `certificate-expired`) mean that it
   never runs. No answer: a cancelled or timed-out caller, a cut-off frame, a length
   outside the bounds, and a full server, which closes without a reply.
4. **N3 and N5.** Only an error of the host's client can set `silent`, and a missing answer
   always is one. `foreign` drops a mark only without an intent of this boot, without
   `late` and without a live record. Without an intent this driver asked for nothing;
   only a lost state directory could hide something, and the host refuses to end
   it anyway.
5. **No deadlock.** A turn is only tried, never waited for. The node's lock is not held
   when the turn is given back. Under it only the mount library's lock is taken, and
   the library never calls back into the node.
6. **The merges.** Both are what git makes without a manual resolution. In `nodemount` the
   change since round 2 is exactly main's, and va5's own change is as it was. nb5's
   new write after an ended umount can fail; the call then fails too and its repeat
   succeeds, because the record is already retired. `WaitMetrics.Observe` does not
   use the Manager, as nb5 now demands of a hook that `Open` calls.

## Verdict

PASS
