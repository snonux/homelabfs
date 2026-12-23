PASS for the merge (round 2, `a7b5c7ef`, B1 only)

# Review of task 7d5: setup files are never seen unfinished

## Round 2: B1 is fixed

Only B1 was looked at, by reading `internal/initleft` and its three callers and
by own probes; no suite was run, and N2 was not judged.

| State | Removal advised |
|---|---|
| both ways of B1: foreign file; real volume without `workspaces` and `volume.json` | no |
| empty `source` beside a short `volume.json`; `source` a dangling link or a file | no |
| journal elsewhere, absent or empty (daemon layout) | no |
| `control_dir` with `cluster.json`, `incarnations`, `normal-journal` or a foreign file | no |
| unreadable entries (read, not run: the probes run as root) | no, each read error is a doubt |
| empty `control_dir` | yes, only "if the node never ran" |
| empty mount point: the whole volume, or `source` with no `volume.json` | yes |

- **N6, NON-BLOCKING:** the last row cannot be told from an interrupted init.
  Removing it loses nothing, because the data is on the file system that is not
  mounted. But the new init then makes a second volume at that path, and a later
  mount hides it. Add "if nothing is to be mounted here" to the advice.

The rest of this file is round 1 (`c7f9d8e7`), whose verdict was BLOCKED on B1.

Reviewed: `c7f9d8e7` against `8203bd29`. Report only: no file of the author
was changed. One blocking finding, in the advice of an error message. The
publishing itself is right everywhere; no cut, race or mutant broke it.

## Blocking

### B1: "it holds no data; then remove the directory" is said about directories that hold data

`nfsdev.unfinished` and `daemoncli.unfinishedVolume` look only at `workspaces`
and `reservations` (`volumePaths(c)[1:]`). They look neither at `source`, the
only copy of the acknowledged data, nor for entries that no init makes. The
code deletes nothing, but an operator who follows the text loses data. Before
this change the text was only "file exists (existing resources preserved)" or
"no such file".

Steps, wrong path (both commands):

1. Make a directory with one file in it that is not of HomelabFS.
2. `hfs-nfs1-dev init --dir THAT`, or `volume-init` with `volume_dir` set to it.
3. The refusal ends: "... is unfinished or missing ... the volume has no
   workspace, as after an interrupted init: if it was never opened it holds no
   data; then remove the directory THAT and run init again". It was never
   opened as a volume, so the condition is true, and the directory holds data.

Steps, real volume (run on the trial merge, nfsdev):

1. `Init`, open, write a file, close. `reservations` is empty.
2. Take a copy without the contents of `workspaces` (each open makes a new
   workspace) and without `volume.json`.
3. Open: the same advice. With `volume.json` put back the volume opens and the
   last write is there.

Proposed: advise removal only if the directory has no entry but those that
init makes (`source`, `reservations`, `workspaces`, `volume.json`, its `.tmp`)
and `source` holds no more than the genesis. Otherwise say "do not remove
anything". A test for each of the two cases.

## Answers

### 1. `vfs.PublishFile`

- **Order:** exclusive create, write, fsync, close, rename, fsync of the
  directory. I made each step fail (short write, ENOSPC, EIO on fsync, rename
  and directory fsync): each error is returned, the old file stays until the
  rename, and a retry over the leftover works.
- **Leftover:** removed and made again. A symlink, FIFO or directory under the
  temporary name is refused; a hard link is unlinked, its other name keeps
  its bytes.
- **Two at once:** the function does not protect against this. With a second
  writer on the same temporary name the first one got success and an empty
  file. Its users exclude it: flock on `node.json` (`cluster.json`), exclusive
  mkdir (`node.json`, `volume.json`), the lock and one-process rule elsewhere.
  Eight first starts at once, half for another cluster, 40 rounds: always one
  winner, and `cluster.json` names its cluster. Eight inits at once: one winner.
- **Failed directory fsync:** the new name is visible but perhaps not durable.
  `bindCluster` syncs again at the next start. Init reports the error.
- **FreeBSD/ZFS:** fsync before rename, then fsync of the directory, which
  commits the intent log. Old or new file, never a part. This is reasoning,
  not a test on a pool; the FreeBSD build passes `go vet`.
- **Receiver:** same steps, order and step names as before; the random
  temporary name stays. An existing final file is accepted only when equal
  and is never replaced (own test). `preserve` now also syncs the directory
  when the file is already there, which is stronger than before.

### 2. Can an identity change silently, or a needed file be replaced?

- `node.json`, `volume.json`: no. Nothing replaces them.
- `cluster.json`: not after a power cut. An unfinished one is replaced only if
  it is a beginning of what this start writes, there is no `incarnations`, and
  no other directory has an entry. One gap needs removal by hand; see N1.
- Handoff record, reservation, progress image, quarantine: an existing one is
  never replaced by the single writer.

### 3. Volumes and nodes of older versions

The bytes of the files did not change. A volume made by a binary of `8203bd29`
opens twice with the new code. With its `volume.json` cut to 100 bytes, both
versions refuse and change nothing; the new one names the file. Damaged files
that are not merely short are refused as before.

### 4. Cuts, twice in a row

Every pair of steps was cut, then a third run had to succeed:

| Writer | Pairs | Result |
|---|---|---|
| first start (`cluster.json`, `incarnations`), from nothing and from four old unfinished files | 11,760 | ok |
| receiver `preserve` | 1,296 | ok, a kept frame stays |
| `Allocate` | 1,296 | ok, a confirmed ID stays |
| handoff record | 729 | ok, a confirmed record stays |

`Init` works on the real file system, so I built what a cut leaves there
instead: directory only, no workspaces, no genesis, empty and whole temporary
file. Each is refused by `Open` and `Init`, twice in a row, and a new `Init`
works once the directory is gone. The daemon's `volume-init` and `node-init`
were read, not cut. The progress image has only the author's single cut.

## NON-BLOCKING

- **N1:** a *missing* `cluster.json` is judged only by `incarnations`. With both
  gone but a filled `normal-journal`, a start for another cluster binds
  without a word; with an *empty* `cluster.json` the same directory is refused.
  The old code did it too, and no cut leads there. Use `usedDirectory` for both.
- **N2:** a flipped bit in the length field of a whole, confirmed last handoff
  record gives "a power cut stopped it before it was confirmed; move that
  file out". Following that drops a confirmed record. No production code opens
  these logs, and ZFS checksums make it unlikely. Say "unfinished or damaged".
- **N3:** two processes on one handoff log could now replace each other's
  record (check, then rename); the exclusive create refused that before. The
  one-process rule forbids it; a line at `write` should say so.
- **N4:** going back to an older version with a leftover
  `allocation.json.tmp` or `record.tmp` is refused by that version (read, not
  tested).
- **N5, tests that are missing:** see the survivors below.

## Mutants

27, each with the author's tests: 22 fail, 5 survive.

| Survivor | Meaning |
|---|---|
| short write ignored in `PublishFile` | gap; my test fails it |
| empty `incarnations` not counted as use | gap; my test fails it |
| receiver accepts a differing final file | gap; my test fails it |
| receiver replaces an existing final file | gap; my test fails it |
| no fsync of an existing `cluster.json` | no test, also none of mine; the code is right |

## Runs

| Tree | Result |
|---|---|
| `c7f9d8e7`, `-race`, the eight changed packages | ok |
| merged with main `bc809382`, `-race`, the same and `nfsfront` | ok |
| the merge, without `-race`: `fsservice`, `normalnode`, `powercut`, `compat` | ok |

The merge has **one conflict**, in `nfsdev.Init`: keep `PublishFile`, then
main's `syncDir(dir)` and `syncDir(filepath.Dir(dir))`. The second one is needed
for the volume's own entry, and main's order test expects both. With that,
build, `go vet` and the document checks pass. The trial merge and my tests are
not pushed. No lab host was used.
