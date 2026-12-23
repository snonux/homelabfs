# Review of zb5: round 1 PASS, round 2 (the merge) PASS

> **What:** independent security review of `origin/zb5-views` (`b0db6888`) against main `772ac14a`:
> read-only views under CSI, and the design of subtree views. Report only. **When:** before the
> merge with `mc5`, and before subtree views are built. **Sections:** Verdict; Findings; Answers
> 1 to 7; Mutants; What ran; Not checked; Round 2, the merge and N1 to N7.

## Verdict

**PASS.** No blocking finding. I found no way for a guest to change a file through a read-only
view, no order that changes the kind of a recorded stage, and no reader beside a writer.

- N1 to N7 do not block. N1 is the one I would fix first: it costs availability, never data.
- D1 to D4 are about the subtree **design**. They block building it as written, not this merge.
- "Tried" means that a test of mine ran. "Read" means only that I read the code or the text.

## Findings

### N1. A supervisor started with the wrong key cannot be repaired or stopped (tried)

`internal/daemoncli/supervise.go:529`, `docs/spec/CSI-views.md:67-71`.

1. A writer's stage is recorded. Supervisor and daemon end, as in a crash of the host.
2. `read_only: true` is in the `nfs_csi` file, changed too early. The supervisor starts.
3. The daemon refuses the kind and exits. The supervisor refuses, the guest gets IO. Right so far.
   The host API does not run either (`csihost.New` refuses the same kind): the node cannot unstage.
4. Restore the file, SIGHUP: "names another export than the one supervised". The supervisor
   compares with the wrong kind that it was started with.
5. SIGTERM: "stop refused: a stage is recorded".

Only `kill -9` of the supervisor and a new start helped; then the same stage was served again. The
document says that the supervisor "has to be started again too", but the stop is refused and the
service file has `SendSIGKILL=no`. The same happens if the `nfs_csi` file was unreadable at the start
and is then repaired with the wrong kind (`attach`, line 478). A wrong `view` takes the same path in
the code (read), so the trap is older, but this key is meant to be switched.

**Fix:** `check` already reads the stages (line 549) and drops the result. Compare their `ReadOnly` with
the file there, name the cause, and accept a kind that equals the recorded stage's even if the
supervisor was started with the other one. Until then, write the `kill -9` into the document.

### N2. The kind can change between the supervisor's look and the daemon's (tried)

`supervise.go:701`. The ready line protects the records' directory against a file that changes in
that gap, but not the kind. With the file exchanged in the gap and no stage recorded, the daemon served
read-only while the supervisor believed read-write. After a reader's stage and a kill: no host API,
SIGHUP refused, stop refused, as in N1. The export stayed honest all the time. **Fix:** write
`read_only` into the ready line only if set, and compare it in `checkReady`; or the fix of N1.

### N3. The reason that the operator sees does not name the cause (tried)

State and log say "the daemon exited: exit status 1". The sentence about the kind is only in the daemon's
own output and in the host API's error. The fix of N1 cures it.

### N4. An older driver cannot end a reader's stage (tried at the decoder)

The older node service takes `Status` with `ReadOnly` for malformed. So it mounts nothing, which is right,
but it also cannot unpublish or unstage what a newer one has staged. "Going back" (`CSI-views.md:76`)
names only the daemon. **Fix:** say it for the driver too: unstage first.

### N5. The bind trusts the stage's record, not the pod's mode (read)

`internal/csidriver/node.go:443`: `readonly || s.ReadOnly`. If a host contradicted itself, a reader's PV
could be bound read-write in the guest. The real host refuses that `Publish` twice (tried), and the
server refuses writes. **Fix:** add `|| p.Mode.ReadOnly()`; it costs nothing.

### N6. Three second barriers have no test (mutants)

`kind` in the backend's `Publish`, and the second `readyAs` in `stage` and in `publish`
(`node.go:266`, `:430`). Without each the next barrier still refuses, so nothing is open.

### N7. "Changes nothing" is about files, not about the disk (tried)

A reader's LOOKUP takes a reference, which the service journals, and Reap can free an object that
was already unlinked. Attributes, times and content did not change. One sentence in
`CSI-views.md` would do.

## Answers

### 1. Can a guest with a read-only view change anything? No

Tried over the wire, with handles from an earlier read-write server on the same volume, reopened:

| Tried | Result |
|---|---|
| Unstable WRITE before, COMMIT after; WRITE in all three modes, also empty | `ROFS` |
| SETATTR of times, size, mode, owner and nothing, with and without a guard | `ROFS` |
| CREATE unchecked, guarded, and exclusive repeated with the same verifier; MKNOD of every type | `ROFS` |
| RENAME (also onto itself, or of a missing name), LINK, REMOVE, RMDIR | `ROFS` |
| The same CREATE with the same transaction ID, answered by the writer's server before | `ROFS`: the cache belongs to one server, and one server has one kind |
| 6000 random calls: cut, damaged, too long | Every changing procedure `ROFS`; no changing command reached the service |
| NFS versions 2 and 4, unknown procedures, lock manager, status monitor, ACL program | Not served, so there are no locks |
| Attributes of ten objects with atime, mtime, ctime, before and after | Equal |

**Every start.** Tried: daemon, restart, supervisor, SIGHUP, refuse-all after a kill (IO for
everything, and the host API says read-only), and a changed key without a stage. The backend takes the
kind from the front end itself, and the default mount flag of the guest plays no part.

### 2. Programs that are wrong, old, or disagree

| Pair | Result |
|---|---|
| Writer's PV at a read-only view, or a reader's at a writer's | Refused by controller, node, host API, backend and store, each alone (mutants) |
| Host whose export and record disagree | The host API gives an error; the driver alone mounts nothing (tried) |
| Older program, new record of a reader (claiming, staged, with a pod) | Refused as not canonical or invalid (tried with the code of `772ac14a`) |
| Older driver, new `Status` of a reader | Malformed (tried), see N4 |
| Older daemon or supervisor, key `read_only` | Unknown field, no start (read) |
| Newer program, old records and `Status` | A writer's, same bytes (tried) |
| `views.json` and the daemon's file disagree | The controller only validates; the node asks the host, which decides (read) |

### 3. The kind never changes under a stage: held

Tried: a kill at every write step of Stage, Publish and Unstage, before and after the step, for both
kinds. The other kind started exactly when nothing was recorded; states seen: claiming, staged,
closing, releasing. An interrupted Stage cannot be resumed as the other kind. SIGHUP with the other key
leaves the daemon alone. N1 and N2 are about getting out again, not about a changed kind.

### 4. The claim stays exclusive: held

The claim has no kind. Tried: two workers, 400 random runs with readers and writers, lost replies, late
transactions and restarts: 1063 stages of readers, 972 of writers, never two complete at once.

### 5. Default without the key: same bytes

Tried with the same test in both programs: ready line, `Status` and record file are equal once IDs,
ports and sums are taken out. The one visible change is a field `read_only` in a **log** line.

### 6. Merge with mc5 and gb5

I resolved a trial merge of `mc5-slice1` (`392bb4a0`) with this branch. It built, and 93 tests and
subtests of supervisor, CSI and verdict passed, with those of `csihost`, `csirecord` and `csidriver`.

| Where | What to keep |
|---|---|
| `nfscsi.go`, `newBackend` (conflict) | mc5 builds a `csihost.Config` first. **Keep `ReadOnly: server.ReadOnly()` in it.** Without it every read-only daemon reports read-write |
| `nfscsi.go`, `announce` (conflict) | mc5's `tell.ready`, with zb5's `read_only` in the log line |
| `backend.go`, `doubt` and `withhold` (conflict of mc5 with **main**, not with zb5) | `refusing(claimLost)` before the revocation, and inside `if mark`, before the mark. Otherwise an ending stage is marked untold |
| `csirecord/file.go`, `CheckClaim` (**no conflict shown, does not build**) | `verify` returns the claim too since `432106b0`: `_, err = s.verify(...)` |
| `supervise.go` (merges) | `csiExport` with five fields. mc5's verdict uses it through `check` |

In meaning, tried on the merged tree: a killed reader's daemon gets "would restart"; with the key changed
under the stage "would not, another export". So **a key changed too early costs the automatic restart of
slice 2**: the guest gets IO at once. mc5's table should name it. With N2, slice 2 must compare the kind
of the daemon that got ready. A refused kind ends the daemon before it is ready, so mc5's list of
reasons needs no new line.

`gb5` (`gb5-f7`, `266f8e31`) touches no file of the CSI host or the supervisor. Its one conflict,
`snapshotserve_test.go`, is with main. I see none in meaning.

### 7. The subtree design (read, except where noted)

**Does it keep the guest inside?** Yes, as far as I can see, on its own condition that every change
of the volume passes one `ViewSet`. I found no missing way out in the table. The cost bound does not hold:

- **D1. The guest itself resets the bound** (`CSI-views.md:123`). A proven "outside" holds while the count
  of RENAME and LINK is the same. The guest may rename inside its view, so RENAME and a bad handle in
  turn cost a full search each time. **Fix:** do not count calls through the confined view: both
  directories were checked, so nothing enters. With one view per daemon nothing can enter under a
  stage at all, and the proof holds until its end.
- **D2. "STALE no longer waits for the subtree to be quiet" is wrong for a large directory** (tried). A
  directory of several pages that changes between two pages starts the search again. With only CREATE
  running, each of three calls gave JUKEBOX after 8 READDIRs, never STALE. (Set up sharply: pages of two
  names, and one CREATE before each page; real pages are larger.) The proposal locks out RENAME
  and LINK only. **Fix:** go on after the last name instead of starting again, or lock CREATE out for one directory.
- **D3. What is remembered needs a limit.** A guest from an earlier whole-volume stage has as many
  outside handles as objects. Over the limit each costs a search again. "One search at a time"
  still holds the lock against every RENAME for the whole search.
- **D4. The path under a stage is not decided.** A repeated or resumed `Stage` must return the recorded
  object and not resolve again. A changed path must be refused as a changed kind is, also in
  `csiExport`; `Status` compares only "confined". The refusing host API has no front end to ask.

**The list of tests is not complete.** Add:

1. RENAME inside the view and a bad handle in turn; more outside handles than are remembered.
2. A directory of several pages under steady CREATE.
3. Read-only **and** subtree together.
4. `Stage` repeated and resumed after the path names something else; path changed, then SIGHUP, kill, start.
5. Refuse-all with a subtree's stage: `Status`, Unpublish, Unstage.
6. Older daemon and driver with the new record field and `Status`, and the way back.
7. A file with names on both sides: each name removed, also during a call; LINK during a search.
8. A repeated call with the same transaction ID after the view's object has changed.
9. A volume restored from a snapshot in which the recorded object is missing.
10. READDIRPLUS, FSINFO, PATHCONF and ACCESS with outside handles; an object unlinked but in use.

## Mutants

39 changes, each alone or as the named pair, against the branch's own tests: **35 killed, 4 survived.**
Three are N6. The fourth takes the backend's kind from the file instead of the front end, which is the
same value today; together with a front end that is not told, it is killed.

## What ran

- With the race detector: `csirecord`, `csihost`, `csihostapi`, `csidriver`, `csicommand`, `nodemount`,
  `nfsfront`. Without it: the CSI, supervisor and read-only tests of `daemoncli`. All passed.
- `go vet` for FreeBSD on five host packages, the document size check and the link check: clean.

## Not checked

- `TestK05ReadOnlyView` and every other real mount: this machine has no NFS client. I read the test.
- FreeBSD at run time, and any lab host.
- The whole `daemoncli` suite, `gb5` beyond its list of files, and mc5's slice 1 as such.

## Round 2, the merge and N1 to N7

**PASS** for the merge `0b863513` and `0b863513..6e432670`. N1 to N7 are done; nothing blocks.

- **Merge:** right. `ReadOnly: server.ReadOnly()` is in the new `csihost.Config`; `backend.go` tells
  `refusing` before the revocation and before every mark, and keeps the check of the kind.
- **Another kind or view than the stage's: never served** (tried). 270 random steps with real processes: key
  right, wrong kind, other view, unreadable; SIGHUP; daemon, supervisor or both killed; start, stop, Stage,
  Unstage. Restoring the key and SIGHUP served the same stage every time. The daemon still decides by itself.
- **Host API beside refuse-all** (tried in the same steps): it refused every Stage and Publish, of both kinds and
  both views, and an Unstage with another generation, epoch or view. The records stayed as they were. A right
  Unstage freed the claim. It opens only under the records' lock, after the daemon was reaped, and its
  `Drop` still fails while refuse-all does not listen (read), so no claim goes with an open domain.
- **Ready line** (tried): without `read_only` it counts as read-write, so an older daemon passes only for a
  writer's view. `tells_no_restart` is taken as before. mc5's verdict: "would restart" for a reader's
  stage, also after a wrong start; "would not", with the key's name, while the key is wrong.
- **Without the key** (tried): ready line, `Status` and record have the same bytes as main `8203bd29`.
- **Not blocking, tests only:** 17 mutants, 12 killed. No test needs the comparison **without** a stage (three
  mutants), the recorded **view** in the host API (only the kind), or the pod's mode in the bind (N5).
  Each fails closed or has another barrier behind it.
- **Ran:** CSI, supervisor and verdict tests of `daemoncli`, and `csihost`, `csirecord`, `csihostapi`,
  `csidriver`: passed. `go vet` for FreeBSD and the document checks: clean. No real mount, no FreeBSD run.

**PASS**
