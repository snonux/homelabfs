# Second look at cw3-a4: `810e961d`

> **What:** independent look at the cures of P1 to P4 of `REVIEW-cw3-a3-removal-a4.md`, the
> replay of the owner's journal first. **When to read:** before the next change of
> `internal/smokeadapter`, and before a plan sets `guest_writes`. **Sections:** verdict, P1 to P4,
> findings, attacks, tests, not checked.

Tests: branch `cw3-review-a4b-tests`, on top of `810e961d`. "Tried" is on Linux here, "read" is
from the code only, "measured" was done on FreeBSD 15.1 by the author's side and reported to this review.

## Verdict: PASS with conditions

| Condition | Due |
|---|---|
| S1: put `.nfs*` into `only_if_cut` of L06 | with slice A5, the first that reads the list |
| S2: run eight named cases in every quick set | before the next change of this package is merged |

I found no way to a false "good". Nothing is in the way of this merge.

## P1 to P4

| | Met | Why |
|---|---|---|
| P1 | yes | The replay is better than the digests of files that I asked for: the volume has no files by name. Neither guest nor daemon says anything about the content, only the daemon about its positions |
| P2 | yes | L03 and L04 sync, L05 compares all 4096 bytes. `unlink-open` still removes one of two names; no condition |
| P3 | but S1 | |
| P4 | but S2 | The package took 170 s alone here, 236 s before |

## Findings

**S1. L06 can leave a `.nfs*` name (low, condition for A5).** With strace: SQLite unlinks
`database-WAL-shm` while it has it open, in each of the two WAL sessions. An NFS client renames such a file
(read), so a kill there leaves `.nfs...` in L06's directory. The record has `.nfs*` for L03 only,
and the document says that A5 goes by this list. The two extra tries do cover L06, as they look only
at the name.

**S2. The samples leave out guards that nothing else holds (medium, condition).** I took 15 guards out of the code, one
at a time. 7 were caught by the sample. These 8 only with `HFS_ALL_KILLS=1`:

| Guard taken out | Case that holds it |
|---|---|
| `stop` signals only the daemon with this configuration | "the daemon of another volume" |
| without a health of the host, L10 keeps the volume | "nobody can say" |
| two marks in a begun removal | "two marks" |
| something mounted in the control directory | "mounted in the control" |
| a flag on the run's directory | `db/run` |
| the mount's device after the probe | "another device" |
| the owner that the probe read back | "another owner" |
| the probe's number of operations | "no operations", "too many operations" |

The first two matter most: one keeps the adapter from signalling another volume's daemon, the
other is what a real L10 rests on today. A slip there would stay unseen for up to ten merges. The sample
goes by the alphabet, so nobody chose these. Cure: give `sample` the names that always
run. The last three need no machines: they judge a report, and can be plain table tests.

**S3. A change outside the step's directory passes (low, tried).** The replay sees every name that
the step's frames change, but looks only at the one directory. A probe that also makes
`elsewhere` in the root passes L03. The directory is also taken wherever it was made, not only in
the export's root. As the frames are there anyway: refuse a changed name whose parent
is neither the step's directory, nor made in it, nor the root with that one name. The
root's allocation gives `root_file_id`, so this would also tie the journal to the mounted root.

**S4. An open mutation at the end is not refused, as the document says it is (low, tried).** If the
position after the step names a mutation, `replay` leaves it out and says nothing. I saw no way to a wrong
"good": the state shown is the one before it, and the service publishes its position only after a mutation and its commit
(read). One line, `len(r.pending) != 0`, makes the document true.

**S5. A segment that goes or gets its closed name between the list and `wc` ends the script without its last words (low, tried).** The
arithmetic of an empty text ends the shell with status 2, so a mere read is `uncertain`
instead of refused, and there is no other try. FreeBSD's `sh` ends in the same way (read: "expecting
primary"). Cure: `s=$(wc -c <"$f") || no whole segment`, then the arithmetic.

## The attacks asked for

- **More than three segments.** Tried with one to six: up to three pass, more are refused, "has frame
  N where M is due". It cannot pass with a part, as the first frame after the old position must
  be there. The steps write far less than 3 MiB (about 50 KiB in L06).
- **A segment that grows.** Before or after its size is taken: whole, and what is after the
  daemon's position is not read, not even if it is garbage (tried). Measured: 352 of 352 copies whole.
- **A segment that is trimmed, or renamed, meanwhile.** Judged by reading, and tried on Linux with the real script.
  Gone between `find` and `wc`: S5. Gone between `wc` and `head`: `failed: whole segment`. Gone after its `head`:
  the copy is whole. A segment cut shorter: refused. Never a part taken for the whole. Besides,
  the adapter's configuration does not switch `trim` on, so nothing trims a smoke volume (read), and a new
  name comes only with a later write, when the probe has already ended.
- **A frame without its commit.** I ended the replay at each frame of L03, and took each frame away.
  Without any one of them it is refused. The record is met only by the last commits, and by an open mutation
  between two of them: S4.
- **The two extra tries for `.nfs`.** Only a name that begins with `.nfs` starts them, all else fails at once; they ask the daemon
  again, with the same checks of its life, and replay all from the old position. So they can only get a
  later true state (read). The receipt keeps the position of the first answer beside the
  content of the last; name the last one too.
- **`only_if_cut`.** S1. The other names are those that I saw with kills in the last review.

## Tests

- `kept_attack_test.go`: green.
- **Red on purpose**, in the last commit, alone: `TestDatabasesCanLeaveAnNFSName` (S1) and
  `TestStepThatWritesElsewhere` (S3).
- `python3 tools/quickset.py` with lint passed on `fa0bf8ce`, the commit before the red one: 356 s in all,
  so still over the 5 minutes of the rule, and 216 s of 280 s for this package. The red commit, `464c8d08`, was only vetted.

## Not checked

- FreeBSD and a real NFS mount by this review. Of a real daemon's journal under NFS load, whether it has frames of a
  kind that the replay does not know; that would fail the step, not pass it.
- That the journal is on stable storage: the copy is read through the owner's cache.
- `docs` only read where it speaks of this slice. The merge with `main`, the full suite, the race detector, the lab.

Host: `vm`.
