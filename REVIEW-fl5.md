PASS with conditions: the removal goes behind a key that is off. On by default, as it is now: BLOCK

# Independent review of fl5-old-workspaces 77c9d83b

**What:** `nfs-serve` without `trim` removes the workspaces of earlier starts
(`docs/spec/Durability/06-old-workspaces.md`), against 164e2ad9. No product code was changed. **Tests:** branch
`fl5-review-tests`, 1529a59f: `fl5_review_linux_test.go` in `internal/oldspace`, `fl5_review_test.go` in
`internal/daemoncli`. `TestReviewFl5F<N>_*` are the findings and red, the others are guards and green. Linux, ext4
and tmpfs; no ZFS, no FreeBSD, no lab.

The design is careful: a marker as the permission, the journal as what counts, the marker last. In normal use I found no
way to lose anything a start needs. The findings are about what is not normal, and that is when an old
workspace is worth something.

## Conditions

| | What | Due |
|---|---|---|
| C1 | A key turns the removal on, and it is off without it. The marker and `LAST` are always written, and the log says what would go | before the merge |
| C2 (F1) | The removal asks for the file system again at each directory it empties, and sees a bind mount on Linux (the mount's number, or a refusal to cross) | before the key is on anywhere |
| C3 (F2) | Without a durable `LAST` for the last workspace that served, nothing is removed before a start | before the key is on anywhere |
| C4 (F3) | A workspace that knows a later frame than the journal has stays, and the log says it as an error | before the key is on anywhere |
| C5 (F4) | What did not end with a clean stop stays for longer (below), or the text says that a crash and a hang leave no evidence | before the key is on by default |
| C6 (F5) | The wait before a start fits the time that the lab's tool gives it | before a lab window with the key |
| C7 | Run on ZFS, with a snapshot too, and one lab window | before the key is on by default |

## Findings

**F1. It can delete files outside the workspace, through a mount.** The look before the removal compares device
numbers. A bind mount of the same file system has the same number on Linux. With the volume's `source` bound to
`progress` in an old workspace, the removal emptied `source`: the journal was gone, and only the
`rmdir` of the mount point failed. The device is also asked in the look only, so whatever is mounted between it and the
removal is emptied, also from another file system. Somebody has to make such a mount as root, so it is
unlikely, but nothing worse can happen here, and the cure is small. On FreeBSD `nullfs` has, as I know it, a number of its own, so there only the
second case counts; not tried. `TestReviewFl5F1_*`.

**F2. An old `LAST` costs the newer workspace.** If a start cannot write `LAST`, it warns and serves. `LAST` then names the
workspace before. When the next start has no room, it removes the one that served last and keeps the older one. The
text promises the opposite ("the last workspace from which a start could serve always stays"). Both come together
on a full disk: no room for `LAST`, and no room for the next start. `TestReviewFl5F2_*`.

**F3. If the journal has lost its end, the removal takes the last copy.** A journal that ends early but reads well starts
without a word: after a disk that lied about a sync, or when an older `source` was put back. The files that are missing in it
were still in the old workspace. Before fl5 they stayed there. Now they are gone moments after the start, before anybody has missed them.
I put an older journal back: the acknowledged file was `NOT_FOUND`, and no file under `workspaces` held its bytes.
The old index can say that it is ahead, so the start can see it. The same holds after `repair-tail`: without
`trim` it looks at no store, and the next start removes what could prove it wrong (by reading). `TestReviewFl5F3_*`.

**F4. A crash and a hang leave no evidence.** Only a failure that the service itself notices takes the marker away.
A panic, the kernel's memory killer, and a hang that ends in `SIGUSR1` or `SIGKILL` look like an ordinary kill, so the
next start removes that workspace. These are the failures one wants to look into most.

**F5. The wait of up to 20 s is longer than the lab's tool waits.** `nfs7-serve.sh` calls a start failed after
`READY_S=15` (the gate has 100). A start that waits for space is then "not ready", and may still come up later. The supervisor
has 2 minutes, but `nfs_ready_timeout_ms` may be 1 s. A start that is killed in the wait has removed already; the next one finds nothing to
remove and is refused at once, although the space may come a second later. Each question, five a second, also reads the whole journal again.

## The questions

**Anything that is not an old workspace of this volume?** By a mount, yes (F1). Otherwise no:

- *Symlinks:* swapped in after the look for `data`, `data/objects`, `journal` and `progress`, to the present workspace and
  to a foreign directory. The removal stopped each time and touched nothing behind them.
- *Hard links:* the other name keeps its bytes.
- *A renamed copy* stays. *A copy under its own name* with its marker goes: whoever puts the workspace of a failure back
  from a snapshot taken before the failure loses it at the next start. The text should say: copy evidence out of the volume.
- *Two daemons:* the lock is on `volume.json` in the volume itself, so another control directory does not get around it.
  Two volumes have two names in their markers. Names are random and not used again.

**The one that serves, or one needed later?** The one that serves: no; beside the commands `LAST` must name it.
An older build without `trim` reads no workspace, and one that `trim` made has no marker. With `REUSE` there, also
a damaged one, nothing goes. I found no change of key or build that needs a removed one.

**A failure, then a kill before the marker is gone.** Measured on ext4: durably gone 0.7 ms after the client had its error,
0.9 ms at the most in 10 failures. So it is very unlikely for a failure that the service notices. If the disk is what fails, the marker
may not go durably either; the log then says it. **An order that closes it** is the other way round: a clean stop writes that it was
clean, and only that makes a workspace free to go. The newest one without such a note stays until a later one has
stopped cleanly, and goes earlier only if a start has no room. That closes F4 too. The price is one workspace more on the disk
after a kill.

**The removal before a start, and then the journal is damaged.** Only its first frame is asked for before. The workspace that `LAST`
names stays, so there is one to look into, but for F2. What goes are parts of killed starts and older workspaces.
I would read the journal in full first: `StartDisk` does that anyway to ask for the room.

**`LAST` after a power cut.** Empty, half, zeros, too long, of another volume, or missing: nothing was removed before a start, and
the next start that served wrote it anew and cleaned up. Old: F2.

**A kill at each step.** The author's tests end it at every change, and I did not repeat them. By reading, the order is right: all
else durably gone, then the marker. Going on is the same path as a first removal, with all questions asked again.

**Commands beside it.** 1,000 files: the removal took 1.8 s, and 835 synced writes beside it took 1.8 ms in the middle and
8.9 ms at the most; without it 2.0 and 7.4 ms. 3,000 files: 5.9 s, 2.7 and 21 ms. The stop took 7 ms at the most. No stall there. On ZFS the
unlink of a large file can take longer, and the pause is counted in names, not in time.

**Room under the reserve, and a snapshot.** The reserve has no part for this removal. On ext4 and tmpfs it needs none. Under a
snapshot on ZFS nothing comes back and changed metadata takes new space, out of the part for the stop and the start. How much is
not known; the next start is refused there anyway. `TestZFSFullDatasets` with a snapshot should print the free space before
and after the removal.

## On by default?

No, not yet. I would merge it with a key that is off, for four reasons:

1. It deletes, and nothing undoes that. Without it a full volume stays closed until it gets more quota: a nuisance, no loss.
2. `docs/Direction.md` has new wiring off by default. This one has never run on ZFS, the only file system that it is for.
3. What it deletes is of no use to a start, but of use to a person after a fault that nobody foresaw (F3, F4).
4. There is no way to turn it off today, not even while looking into a fault.

With the key off the markers and `LAST` are written all the same, so that no volume has unmarked workspaces when it is turned
on, and the log names what would go. Then C2 to C4 and C6, ZFS, one lab window with the key on, C5, and then on by
default, with the key left as the way to turn it off. Until then condition C4 of the el5 review stands: a tight dataset uses `trim`,
or the key.

## Runs

Quick set on 1529a59f against 164e2ad9, 143 s: everything passes but the changed tests, where exactly the four red tests of F1 to F3
fail. F4 and F5 are by reading. No full suite.

**What a reviewer should attack first:** the cure of F1 on FreeBSD, with a `nullfs` mount and with a child dataset; and with the
note of a clean stop, whether a stop that failed can ever write it.
