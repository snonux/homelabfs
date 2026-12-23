# REPORT yb5: provisioning a claim, and IO for a claim that passed on

Branch `yb5-claim-command`, code commit `4f253315`, from `origin/main`. This file is a
separate last commit, to be dropped at merge. Worked on `uname -n`: `vm`.

## What changed

1. **Command** `homelabfs nfs-csi-claim --config FILE --confirm "first claim of <volume_id>"`.
   It asks the running daemon over the admin socket (`csi-claim-provision`).
   - Refuses by default: without the exact text it says what to write and asks nothing.
     The daemon checks text, node, volume and generation again.
   - Control level (daemon UID only). Audited: `denied`, or `requested` and then
     `applied`, `unchanged`, `rejected` or `uncertain`.
   - Idempotent. The write needs the key to be absent, so a free or held claim is never
     overwritten; the answer is then `exists`.
   - Refuses if this host's records ever allocated a stage: that claim is lost, not missing.
   - Without `nfs_csi` the daemon does not know the operation: denied and audited.
2. **JUKEBOX or IO** for a complete stage `s`, after the host looked at the claim:

   | The claim | Answer |
   |---|---|
   | Names `s` | Served |
   | Store unreachable | A serving export goes on; not checked yet: JUKEBOX |
   | Missing, corrupt, or free with `Highest` below `s` | JUKEBOX |
   | Free with `Highest` of `s` or more | IO |
   | Another worker's, or this one's with other fields | IO |
   | Any failing look after one that gave IO | IO |

3. **M1**: a first `Publish` reads the claim before it records anything.
4. **M2**: `internal/csihost/link_test.go` names each command that links the host side.
5. **M4**: tests for `SetReferences` under `nfs_csi`, and for the backend being awaited at
   the stop. M3 needed no change: `Configuration.md` already asks for regular files.

Docs: `CSI-records.md` (table and command), `CSI.md`, `CSI-host-api.md`,
`Administration.md`, `Configuration.md`, `Coordination.md`.

## Proof

Red first, before the fix, `go test ./internal/csihost -run "TestClaimPassedOn|TestClaimSeenHeld|TestLowFreeClaimWaits|TestFirstPublishReadsTheClaim"`:

```
TestClaimPassedOn: passed on: ready false, reason "stage-unverified", answer "waiting"; want "stage-unverified", "refusing"
TestClaimSeenHeld: released: ... answer "waiting"; want ... "refusing"
TestFirstPublishReadsTheClaim: store down: <nil>, want coordination unavailable
```

M4, with the two lines of `nfscsi.go` taken out, then restored:

```
--- FAIL: TestCSIHeldObjectIsNotRetired: a held file may be retired: <nil>
--- FAIL: TestCSIStopWaitsForTheBackend: ended before the backend: <nil>
```

The command itself had no separate red run: its code and tests were written together.
`TestLowFreeClaimWaits` passed before the fix too and pins that case.

Green:

| Command | Result |
|---|---|
| `go build ./...`, linux and freebsd | clean |
| `go vet` of the four changed trees, linux and freebsd | clean |
| `golangci-lint run` of the same | 0 issues |
| `go test -race` of admin, csihost, csirecord, csidriver, csihostapi, daemoncli | ok |
| `go test ./...` | ok, no failure |
| `tools/docs`: links, sizes, index, README, unittest | OK |

`TestCSIClaimCommand` runs over the real admin socket, host API and export;
`TestCSIClaimCommandEtcd` does it with a real embedded etcd.
`TestCSIKeyAbsentChangesNothing` is unchanged and passes: the default path is the same.

## Decisions

- Control, not Recovery: a first claim moves and frees nothing, and admin1.0 denies
  Recovery to everybody.
- The confirmation is the operator's word that no host ever staged the volume. One host
  cannot see another's records.
- A claim that names `s` again, because an operator restored it, is served again.

## Open

- The memory of "IO stays" is the daemon's. After a restart, a claim that was another's
  and was then lost gives JUKEBOX. It never gives service.
- No tool restores a lost claim. A record directory that was made anew no longer shows
  that its claim is lost.
- The usage line in `cli.go` does not name the command, because `ta5` edits that line.
  Expect a small conflict there: one new `if` next to `nfs-csi-init`.
- `sb5`'s future `homelabfs-csi` command needs a line in `link_test.go`.
- Not run on the lab. The security and exclusivity review follows.
