# Review 2 of yb5: security and exclusivity

> **What:** the independent second review of `yb5-claim-command` at `ae031470` (drop at
> the merge). **When:** before merging yb5, ta5 or the task for a durable mark.
> **Sections:** blocking, non-blocking, answers, N1 to N6, merges, what held, not
> checked, verdict.

Reviewed: `45be86cb` (the fixes) and the merge commit `ae031470`. Report only; no reviewed
file was changed. "Tried" means: run in a test of this review. The accepted scope is that
the memory of IO ends with the daemon, with a task filed for a durable mark. That gap is
described here, not counted as a fault.

## BLOCKING

None. B1 and B2 of review 1 are fixed within that scope.

- **B2.** `readopt` refuses a stage that got IO before it reads the claim
  (`internal/csihost/settle.go:133-138`). Tried: the old claim comes back while the other
  worker still has its stage. The answer stays IO, also with a real daemon and a real etcd
  (3 s of repeated looks, NFS status 5 each time).
- **B1.** Such a stage does not serve again, so no later doubt can turn its pages into IO.
  Without that history an outage or a lost key gives JUKEBOX.

## NON-BLOCKING

**M1. The merge with today's `main` turns a test red.** The branch holds an older `main`.
`main` has since gained `cmd/homelabfs-csi` (`sb5`), which links `csihostapi` and
`csirecord`. Text merges cleanly, but `TestWhichCommandsLinkTheHostSide` then fails:
`linux cgo 0: homelabfs-csi links [csihostapi csirecord], want []`, and the same with cgo.
The test does its job. **Fix before the merge to `main`:** a line for that command
(`internal/csihost/link_test.go:20`). The command exists only on Linux, and the count in
line 53 expects every named command on both systems, so the list must depend on the system.

**M2. ta5: one SIGHUP forgets the IO, and ta5's own page does not say so.** Tried with a
real supervisor, daemon and etcd: the stage got IO, the old claim came back, the export
stayed at IO. After SIGHUP it served the same stage while the other worker's stage was
still `staged`. `CSI-records.md:99-105` says this plainly ("also one by a supervisor or a
host reboot"). `CSI-supervisor.md` does not, and there it matters most:

- SIGHUP is also the way to load new certificates, so the reason may have nothing to do
  with the claim.
- The kernel sends SIGHUP too, when a terminal is lost.
- The supervisor reports `serving` while the daemon answers IO, and its checks before a
  restart do not look at the claim.
- SIGTERM is refused while a stage is recorded, and after IO no tool ends the stage (N4).
  So SIGHUP is the only signal left that does anything, and an operator will try it.

**Fix (in ta5, or at its merge):** a line in the SIGHUP rows of its table with a link to
`CSI-records.md#lost-claim-answers`: before SIGHUP, look whether the export answers IO
because of its claim, and if so check every other host first.

**M3. "For good" of SIGUSR1 ends with the daemon as well.** `CSI-records.md:62-63` advises
SIGUSR1 if in doubt about a lost claim: it "fails the volume for good". Tried: after SIGUSR1
and a restart the volume served the same stage, because the claim still named it. The new
limit in lines 99-105 speaks only of IO that came from a look. **Fix:** say there that a
restart undoes SIGUSR1 too, so the claim must not be restored afterwards either.

**M4. The log does not warn of the restart.** The line that the operator sees is "the stage
got IO; it is not served again by this daemon" (`settle.go:137`), written as a warning when
it changes. It invites a restart. **Fix:** add "a restart serves it if the claim names it;
check every other host first".

**M5. A stage whose end broke off can go from IO to JUKEBOX.** The memory covers only a
`staged` record. Tried: after IO, an `Unstage` under the recorded authority stops because
the export does not close; the record is `closing`; the claim is missing. The next pass
answers JUKEBOX (`settle.go:142`, `backend.go:277`), though `CSI.md` says that a stage that
is ending answers IO. It never serves. No tool sends that `Unstage`, and the guest has
already unmounted by then. The code of round 1 did the same. **Fix:** in `readopt`, a
record that is not `staged` always gets IO.

**M6. After IO a guest reboot does not end the stage, even if the claim is back.** `settle`
returns before it looks at the guest's process (`settle.go:97-102`), so a new guest boot gets `stage-unverified`
until the daemon restarts. That is the safe side. The daemon has no observer of the guest
yet (`nfscsi.go`, `Launches`), so nothing changes today. It belongs in the task for the
durable mark.

**M7. The tables' first rows have no exception.** `CSI.md:189` and `CSI-records.md:88` say
that a stage whose claim holds is served. After IO that is no longer true; only the text
below the second table says so. **Fix:** "unless it got IO in this daemon's life".

## Answers

### Does another way than `readopt` lead back to serving?

Not for the same stage in the same daemon. The authority is granted in one place, `serve`
(`backend.go:229`), with three callers:

| Caller | Why it is closed after IO |
|---|---|
| `settle` | Only after `readopt` |
| `Stage` | `ready` needs `adopted`, which every IO clears; only `readopt` sets it again for a recorded stage |
| `Publish` | The same |

Tried: 400 random walks of 80 steps each, over `Stage`, `Publish`, `Unpublish`,
`ClaimStatus`, the loop, five states of the claim, outages, a store that changes between two
reads, cancelled calls, an unhealthy volume and unknown guest processes. 343 walks got IO.
In 17467 steps after it the answer was always IO and the authority was never granted. Also
eight callers at once beside the daemon's loop, with `-race`.

Two ways exist outside that rule:

1. **A new stage.** `Unstage` under the authority in the record, then `Stage`. Tried: the
   new stage served while the other worker still had its own, because the restored claim
   named this host and was then released normally. The old guest's pages are gone by then,
   but both hosts can write. No tool sends that `Unstage`. The cause is the wrongly restored
   claim, and the spec makes that the operator's duty. The durable mark should cover it.
2. **A restart**, below. An operator who removes `nfs_csi` from the configuration also gets
   an export without any claim (`nfsserve.go:133-152`, read, not tried); that was so before yb5.

### What a restart makes of it

The same for an operator's restart, SIGHUP to the supervisor, a new supervisor and a host
reboot. Tried for each claim, after IO:

| The claim at the restart | Answer |
|---|---|
| Names the stage (restored) | **Served**, also while the other worker has its stage |
| The other worker's | IO |
| Missing | JUKEBOX |
| Store unreachable | JUKEBOX |

- **Operator:** a restart is the only way to serve a rightly restored claim again, and also
  the way to do it wrongly. The spec says both sides.
- **Host reboot:** the guest on that host is gone with its unwritten pages. What remains is
  an export that serves beside another writer; the new guest boot cannot stage.
- **Supervisor:** a daemon that dies by itself gives refuse-all, so IO, until SIGHUP or a
  new supervisor. The danger is SIGHUP (M2).

**Does the spec say it plainly? Yes** in `CSI-records.md:99-105`: the memory is not in the
record file, any restart forgets it, a restored claim is served, what the operator must know
first, and that the daemon does not prevent it. Missing are M2, M3 and M7.

## N1 to N6 of review 1

| | State |
|---|---|
| N1 abandoned stage gives IO | Done as text (`CSI-records.md:92`, `types.go`): "may have passed on, treated as if it had". The behaviour is the same, and is now final until a restart |
| N2 older copy gives IO | Done for this record store: JUKEBOX (`store.go:243`). Another worker's older claim stays IO, which is right: it looks like a new holder |
| N3 blind spots in the confirmation | Done: the command names them when it refuses without the confirmation, and the spec does too |
| N4 no clean-up after IO | Text only: `CSI.md` and `CSI-records.md` no longer promise it. The volume stays blocked for this worker |
| N5 link test without cgo | Done: it lists both systems with and without cgo. Tried: it now finds an import behind `//go:build cgo` in `hfs-lab`, which it missed before. See M1 |
| N6 small points | Done: a panic after the write is `uncertain`, one before it is not; a hint for a reused record directory; 1.5 s in the spec |

## The merges

**In the branch (p15 metrics, q15 placement).** Both sides are complete:

- `admin/server.go`: the claim is answered before the older request format is read;
  `metrics` and `placement` are Read level only with their hook. Metrics replies use their
  own writer, claims the 16 KiB frame.
- `admin/types.go`: both fields and both hooks are there. The metrics bytes are not
  exported, so they cannot appear in another reply.
- `daemoncli/admin.go`: the claim hook is set before the sampler starts, and the sampler is
  closed after the server and before the audit file.
- `daemoncli/nfscsi.go`: the metrics call the volume serving only while the claim is
  current. So a stage that got IO is not ready.
- Tried on one server with the hooks for claim, metrics and NFS: a claim that is being made
  delays neither a 1 MiB metrics reply nor `status`; `placement` without its hook is denied
  and audited; a foreign UID gets neither claim nor metrics. On the real daemon with
  `metrics` and `nfs_csi`: the claim command, a stage and `health` work together.

**With `origin/ta5-export-supervisor` (`60f5ec8`).** Clashes in `internal/daemoncli/cli.go`
(usage text), `internal/daemoncli/config.go` (two places), `docs/Index.md` and
`docs/spec/Configuration.md`. Keep both sides in each. With the code so resolved, the tests
of `csihost`, `csirecord`, `admin` and `daemoncli` pass, ta5's own included.

**With `origin/main` (`3f0da1a`).** No text clash, but M1.

## What held

- `go test -race` of `csihost`, `csirecord`, `admin`, `csihostapi`, `csidriver`,
  `nodemount` and `nfsfront`: pass.
- `go vet` for FreeBSD without cgo of `admin`, `csihost`, `csirecord` and `daemoncli`:
  clean.
- The checks of document size, index and links on the branch: pass.
- The three tests that changed still prove their first point, and the commit says what they
  no longer prove.
- A later stage is not marked by the IO of an earlier one: generations never repeat.

## Not checked

- The end of the full `go test ./...` on the branch: still running when this was first
  pushed. Every package up to `internal/storage` passed.
- `TestCSIRepeatsUnderAPod` failed once in the trial merge with `main` (connection refused
  on the host API's port for 30 s), while other test runs used the machine. Alone it passed
  three times. A port taken by another test is likely, not proved.
- The linter; any lab host; a run on FreeBSD; a kernel NFS client; a real etcd restore or
  more than one etcd member.
- That the task for the durable mark exists: it is taken from the request.
- The three branches yb5, ta5 and today's `main` merged together.
- ta5 itself, beyond what it does to the memory of IO.

PASS
