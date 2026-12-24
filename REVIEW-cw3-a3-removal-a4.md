# Review of cw3: the removal that can be repeated, and the probes that write

> **What:** independent review of `cw3-a3-removal` (`3c638196`) and `cw3-a4` (`c695f5cd`), each
> with its own verdict. **When to read:** before the written removal script is used by hand, and
> before a plan sets `live.guest_writes`. **Sections:** verdicts, slice 1, slice 2, tests, not checked.

Tests: branch `cw3-review-a4-tests`, on top of `c695f5cd`. "Tried" means run here on Linux, with
the fake machines of the package; "read" means seen in the code only; "measured" means on
FreeBSD 15.1 with ZFS by the author's side, and reported to this review, not run by it.

## Verdicts

| Slice | Verdict | Condition |
|---|---|---|
| `3c638196` removal | **PASS with conditions** | R1, before a person uses the removal script |
| `c695f5cd` probes | **PASS with conditions** | P1, before any plan sets `guest_writes` |

Neither condition is in the way of a merge: the adapter itself calls the removal with the right
name, and the probes are off.

## Slice 1: the removal, `3c638196`

F1 to F4 of `REVIEW-cw3-a3.md` are cured. The red test of `b2b36b5a` is green against it, and
`TestLookSeesFlags` passes on FreeBSD (measured).

**R1. A removal that has begun takes the control directory's name on trust (medium, condition,
tried).** Before it begins, the exact contents bind `$5` to the volume. With `run.json.removing`
there, both files may be missing, so any directory of the control root passes that has nothing but
a `node.json`. That is what a neighbour has whose `create` stopped after `node-init`. With its name
as `$5` the script removes the neighbour's node identity, leaves the volume's own control directory
without a mark, and says `done`. With a name that does not exist it also says `done` and leaves the
own one. It takes a wrong argument, but the second call is the one that a person types.
Cure: the script can work the name out, as `SmokeControlDir` does: the first 12 digits of the SHA-256 of
`$1/$2`; compare it with `$5` first. This also stops a wrong run or volume, for which nothing is
there, from being called `done`. A sketch turned the red test green and kept all others.

**R2. A link after the mark's new name is followed (low, tried).** The script leaves the directory
that it holds, for the control directory, and then does `cd "$h"` again. If the volume is moved
away in that moment and a link to a copy put there, the copy goes; it has the mark, if it was made
after the rename. The comment says that such a link leads nowhere. It takes root in the same
moment, and the copy is one of the run's own volume. Cure: go to the control root in a subshell, `( cd "$c" && find
... )`, and never leave the held directory. Tried in the same sketch.

**R3. "Its lock is taken" can mean the first try (low, measured by the author's side, and tried).** A `find`
that outlived its killed shell keeps the lock, which is right, but the message lets a person look
for a daemon. Say so in it, for example `free volume, a daemon or an earlier removal has its lock`.

The attacks asked for:

- **A kill between any two steps, also of the second try.** 18 changes: the rename, each name, and
  the empty directories. I killed the shell before each of them in the first try and before each
  in the second, all pairs once. The third call always ended with `done`; what was left always had
  a mark, or was only empty. Neighbours never changed. A sample of the pairs is in the
  quick set; `HFS_ALL_KILLS=1` runs all, in two minutes. Measured: 52 kills of the shell, alone or with its
  `find`, with 335 and 20000 files; the same call always ended with `done`.
- **A second run meanwhile.** A whole second run at each of the changes: as long as `volume.json`
  is there it is locked out (11 times), after that it finishes the work (10 times). The first then
  says `failed` although all is gone. That is the safe direction, and a third call says `done`.
  "Done" was never said while something was left. The same with a first one whose shell is dead
  while its `find` goes on: the `find` keeps the lock.
- **Another directory.** Another run or volume, `.`, `..`, another mark, configuration, UUID or
  log digest: refused, nothing changed, before and after the beginning. Only R1 got through.

Measured on FreeBSD besides: `schg`, `sappnd` and `sunlnk` on a file, `schg` on the volume's directory
and a flag on the control root are refused with nothing gone; for the flags on a file it says `done` once they are cleared.
A nullfs mount whose parent was renamed is refused, and its files stay. A changed log is refused.
`uchg`, `uappnd` and `uunlnk` cannot be set on that ZFS.

## Slice 2: the probes that write, `c695f5cd`

**P1. "Read back" is read from the guest's own memory (medium, condition, tried in part).** So yes: a probe
can report good for a write that the server did not keep. L02 and L05 write, sync, open again and
read, but the guest's kernel still has the pages that it wrote, and an NFS client keeps them over
close and open as long as the file's attributes fit (read; this kernel has no NFS client). Tried
with a FUSE filesystem whose kernel side keeps pages in the same way: it stores zeros and answers
all calls, `fsync` too, with success. L02 then proves `write-fsync-reopen-checksum` and L05
`mmap-flush-sync`, while the server has 4096 zeros. The adapter's comparison with its record does
not help, as the digest comes from the same pages.
Cure, one of them or both:

- In the probe: `os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)` after the `fsync` and before the
  read, in L02, L05 and L09. With it the red test is green, for L02 and L05.
- Better, in the adapter: after the probe, take the digests of the files below the volume's `source`
  on the owner and compare them with `smoke-operation...json`. The record is there already; this
  does not trust the guest at all, and covers L03 and L04 too.

**P2. Not all that is reported good was synced or read (low, by strace and read).**

| Step | Synced | Read back |
|---|---|---|
| L02 | yes | whole, but P1 |
| L03 | never by the probe, only what NFS does at close | before the last close; the final `b` never |
| L04 | never by the probe | whole, by the allowed user |
| L05 | yes | **4 of 4096 bytes**; the record names the digest of all |
| L06 | by SQLite, `FULL` | by SQLite, `integrity_check` and the row; P1 holds here too (read) |
| L09 | yes, each file | whole; P1 (read: a page written in part was read from the server in the FUSE trial) |

The checks of L03 and L04 do not promise a sync, so their names are true. L05 should compare all
4096 bytes. `unlink-open` of L03 unlinks one of two names, so the file never loses its last one:
that a file without a name can still be read is not tested.

**P3. The record does not name what a killed step leaves (low, tried).** After a kill, L03 can leave
`a`, `link` and `directory`, and L06 `-journal`, `-wal` and `-shm` files. Over NFS a `.nfs...` name
can stay from L03 (read). The record is of a step that passed, as the document says; A5 must
not take these names for foreign ones. One sentence in the document is enough.

**P4. The package's tests are at the limit of the quick set (low, measured here).** `c695f5cd` alone, on 4
cores: the package takes 264 s of the 280 s that one step may take, and the whole set 417 s, more than the 5
minutes of the rule. With 20 s more of tests it failed here by the time limit. The next slice
needs a second package or cheaper fake machines first.

The questions asked:

- **What, where, how much.** One new directory, `hfs-smoke-RUN-STEP`, in the export's root, made
  exclusively; all other names are in it, without a `/`. No program and no connection is started
  (tried, with all file calls that Python announces; SQLite's own were seen with strace). Written:
  4 KiB in L02, 11 bytes in L03, 7 in L04, one page in L05, about 50 KiB in L06, 4 KiB in L09. Left: at most 16 KiB for each
  step. All is far below the reserved numbers, and constants bound it, not the plan.
- **Killed.** Tried before each announced call of each step, and for L06 with strace in the middle
  of SQLite: names only in the step's own directory, what was there before unchanged, and a second
  run is refused by the directory. The adapter calls such an end uncertain and sends nothing with
  effects any more, L10 included (the author's test, read). So mount, daemon and data stay for a person, until A5.
- **A wrong configuration.** I found no way (read). The place is fixed by the plan's check: a mount
  below `/mnt/hfs-smoke`, a private address, never port 2049. The adapter wants its own record of
  `create` for this very plan hash, a daemon with that UUID and node, and the recorded mount. The
  probe opens the mount once, compares the inode of the root with the daemon's, and stays in that
  directory by its descriptor. That inode comes from the root's 64-bit allocation number, not from
  a small number that two volumes could share, so it holds even if another server answers at the
  same address.
- **Off by default.** Yes: without the key nothing is sent, no record is written, and the plan's
  hash is the old one (the author's tests, read).

## Tests

- `removal_attack_test.go`, `workload_attack_test.go`: green.
- **Red on purpose**, in the commits after `b687971d`, alone: `TestRemovalOfANeighboursControl` (R1),
  `TestRemovalLinkAfterTheMark` (R2), `TestProbeReadsBackFromTheServer` (P1). Do not merge those commits before the
  cures.
- `python3 tools/quickset.py` with lint passed on `b687971d`, the commit before the red one, in 342 s,
  with 279 s for the package (P4). On the red ones, up to `7781c638`, vet and lint pass.

## Not checked

- FreeBSD by this review; R1 and R2 there.
- A real NFS mount, and so P1 on it. To see it there: the READ count of the mount in
  `/proc/self/mountstats` before and after L02.
- The merges from `main`, the full suite, the race detector and the lab.

Host: `vm`.
