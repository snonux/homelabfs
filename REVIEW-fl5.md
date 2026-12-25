Fourth look, 0469c527: PASS with conditions (at the end), none before the merge with the key off. Third look, b61413ca: PASS with conditions (at the end), none before the merge with the key off. Second look, 849fa1c6: PASS with conditions (at the end). First look, 77c9d83b: PASS with conditions: the removal goes behind a key that is off. On by default, as it is now: BLOCK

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

---

# Second look: 849fa1c6

**Verdict: PASS with conditions.** F1 to F5 are cured, and with the key off nothing is removed. One thing should change before
the merge, because everybody gets it. **Tests:** branch `fl5-review-2-tests`, 8bb97d30: `fl5_review_2_*_test.go` in `internal/oldspace`,
`fl5_review_2_test.go` in `internal/daemoncli`. `TestReviewFl5bG<N>_*` are the findings and red. Linux only; no ZFS, no FreeBSD, no lab.

## Conditions

| | What | Due |
|---|---|---|
| D1 (G1) | A start whose marker cannot be renamed takes the marker away and serves | before the merge |
| D2 (G3) | A damaged index in an old workspace does not end the daemon | before the key is on anywhere |
| D3 | The FreeBSD test below has passed, with a dataset | before the key is on on FreeBSD |
| D4 (G2) | What did not stop cleanly goes before a start only when what was free cannot have been enough, or the text says that ZFS takes longer than 2 s | before the key is on by default |
| D5 | The text says how large the gap of rule 6 is (below) | before the key is on by default |
| D6 | C7 of the first look: ZFS with a snapshot, and one lab window | before the key is on by default |

## Findings

**G1. With the key off, a full disk can refuse a start for a marker that nobody reads.** `Serves` renames `STARTING` to
`WORKSPACE` as the last step of a start, when all is built and the disk is at its fullest. If that fails, the start
fails. With the rename answered by "disk quota exceeded", three starts of three were refused, also with
`--start-with-less-space`, which el5 offers as the way to the data. Each try left one more workspace without a marker: 1 before, 4 after. Before
fl5 this start served. Whether ZFS refuses a rename at the quota I could not try; as I know it, ZFS favours unlinks there and not
renames. The bound of the start makes it unlikely, but the flag is for the case where that bound does not hold.
The cure: if the rename fails, `Unmark` and serve. Without a marker the workspace never goes, which is the safe side, and an
unlink is what a full ZFS still does. Refuse only with the key on, if that fails too. `TestReviewFl5bG1_*`.

**G2. The evidence of a kill can go although the free ones were enough.** After a fifth of the wait, 2 s, the killed ones go
too. ZFS gives space back after a transaction group or two, 5 s and more, so on ZFS 2 s are mostly over before the
space of the free ones can be seen; under a snapshot, always, and then for nothing. The harm is small: the workspace that `LAST` names
stays, and beside the next daemon only the newest killed one would stay anyway. What is really lost is the evidence of a kill when the
daemon after it failed. A cure: add up the bytes that went, and if they cover what is missing, wait the full time and refuse; the next start may take
the rest. `TestReviewFl5bG2_*`.

**G3. A damaged index ends the daemon, again and again.** Rule 6 opens the old index with bbolt, which maps the file. A wrong page
number then points behind the map, and that is a fault, which `recover` does not catch. With 1 to 8 wrong bytes in up to four pages the
process ended within 1,500 tries. With that index in an old workspace the daemon served, looked at it, and died: three starts of
three. The volume is then down until a person removes that workspace. Pages of zeros, stale pages and files cut short did
no harm (1,500 each), so an ordinary power cut is not enough. A block that cannot be read is, I think: a fault on a mapped file is a `SIGBUS`, also on ZFS
with a wrong checksum. Only with the key on. `debug.SetPanicOnFault(true)` around `LastOperation` was enough in a trial: the same
1,500 were refused or read. `TestReviewFl5bG3_*`.

## The questions

**Can a stop that failed write `STOPPED`?** I found no way. A full disk in the last commit, and in a commit that runs as the stop begins:
the stop fails and the marker is gone, 4 of 4. A journal that fails while the stop begins: 10 of 10 without a marker. By reading: every failure
of the store tells the service before the stop returns, and that takes the marker away first. A front end that fails (a lost listener) does write `STOPPED`; that is right, the volume
did stop cleanly.

**What changed with the key off?**

- *The start:* G1. Writing the marker at the beginning can fail as well, but a start without room for that has none for its workspace.
- *The stop:* one measurement with an index of 3 MiB on ext4: 18 ms, and 11 ms before fl5. If the marker cannot be renamed, or the index not
  synced, it is a warning, the stop succeeds, and the next start has all data.
- *The log:* one line for each old workspace at each start, without a limit.

**Builds.** I ran main, 77c9d83b and 849fa1c6 in turn on one volume, eight starts. All of them started. The new build keeps
workspaces with the old marker for good, and does not take the old `LAST` for one of its own, also without room. The one that main left has no marker and stays.
77c9d83b keeps the new `STOPPED` ones. An older build should refuse a configuration that has the new key, as with every new key (by reading): take it out before a downgrade.

**The rule after a second kill.** As the text says: after two kills only the second one's workspace stays beside the next daemon, and a start that never
gets room leaves the one that `LAST` names. A daemon that is killed in a loop keeps the last evidence and not the first, which is often the better one.
I would accept that, as each costs a whole workspace.

**The gap in rule 6.** It is as the author says, and larger than it sounds. The index commits after a minute, or after 8 MiB or 16,384 keys *of index*, and data does not
count. 400 acknowledged writes to one older file, 12 MiB, were unknown to it. So up to a minute of writes of a killed daemon can be missed. For a loss three things must come together: a kill, a journal that
lost just that minute, and a clean stop or a second kill before anybody looks. That is acceptable for a key that is off; the text should
say "up to a minute".

**The mounts.** 41 cases on Linux: a bind mount and a tmpfs over `progress`, `journal`, `data`, `data/objects`, one object and the whole workspace;
before the look, just after it, after the marker, and in the middle. Nothing behind a mount went. Two more have no case, because the place is gone by then.

## FreeBSD

The same cases with nullfs, tmpfs and a child dataset. Built and vetted for FreeBSD here, **not run**. Build it anywhere, then run it as root in the VM:

```text
GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o oldspace.test ./internal/oldspace
zfs create POOL/fl5
HFS_ZFS_MOUNTS=POOL/fl5 ./oldspace.test -test.v -test.run '^TestReviewFl5bMounts$'
```

`POOL/fl5` must have a mount point. Without `HFS_ZFS_MOUNTS` the cases with a child dataset do not run, and the log says so; without root all are skipped. Expected: no `FAIL`, and
`SKIP` only for `data_objects_3/middle`. A skip with "no nullfs here" or "no tmpfs here" means that nothing was tested. It destroys no dataset; the log names
the one to destroy.

## Runs

Quick set on 8bb97d30 against 164e2ad9, 281 s: all passes but the changed tests, where exactly G1, G2 and G3 fail. No full suite.

---

# Third look: b61413ca

**Verdict: PASS with conditions, none of them before the merge.** G1 to G3 are cured. **Tests:** branch `fl5-review-3-tests`, 6f72e053:
`fl5_review_3_test.go` in `internal/daemoncli` and `internal/index`; the two `TestReviewFl5cH<N>_*` are the findings and red. Linux, with an
imitation of ZFS at its quota: every rename and every new file refused, every unlink allowed. It stands only between the daemon and
the markers, `LAST` and the removal; the start's own files are not refused. D3 of the second look is met (63 of 63 on FreeBSD, run by the user).

## Conditions

| | What | Due |
|---|---|---|
| E1 (H1) | The removal works on a dataset that refuses renames | before the key is on by default |
| E2 (H2) | An index that lost a page is not taken for one that knows less, or the text names it beside the gap of question 6 | before the key is on by default |
| D6 | ZFS with a snapshot, and one lab window | before the key is on by default |

## Findings

**H1. With the key, the removal cannot begin on a dataset that is really full.** Its first change is the rename to `REMOVING`, and that is
what ZFS refuses at the quota. The unlinks that would make room are allowed, but never reached: a workspace that was free stayed, and the start was
refused after its whole wait. So the key does not help in the very case that G1 was about. Nothing is lost, and the reserve normally leaves some room; a forced start
or something else in the dataset can take that. A cure: if the rename is refused, first empty `data/objects`, which question 6 has compared by then, and
try the rename again. If a kill comes in between, the index is still there and question 6 can be asked again. `TestReviewFl5cH1_*`.

**H2. The reader can take an index that lost a page for a whole, older one.** Without syncs a power cut can keep the new meta page and lose others; there the
older page lies, with a good number and a good CRC. With a quarter of the last commit's pages lost: 1,616 refused, 1,184 right, and **10 of 2,810
read as whole but knowing less**. Then question 6 compares with an older operation and lets go what it should keep. That needs a power cut on a file system that reorders writes
(not ZFS), a daemon that was running, and a journal that lost its end. bbolt has the same blindness, so this is no step back.
Asking whether a receipt with the next number exists would find 5 of the 10. I would only write it down. `TestReviewFl5cH2_*`.

## G1's cure

With the key off, on a full dataset:

- *Rename refused, unlink allowed:* three starts in a row served, each with all data, and stopped without an error. The workspaces have no marker.
- *Unlink refused as well:* the same.
- *Then a kill:* two kills in each case, and the next start has all data and removes nothing.
- *There is room until the last step:* with the unlink allowed a kill leaves no marker, and the workspace stays for good, with the key later too.
  With the unlink refused `STARTING` stays on a workspace that served. Without the key it stays. With the key it goes beside the next daemon, one life earlier than the
  evidence of a kill should; question 6 still guards it. The text says so. ZFS allows the unlink, so I accept that.
- *There is room again at the stop:* `STOPPED` is written, `LAST` names it, and a later start with the key removes it.

With the key on the starts give the same. By reading: the marker is settled before the first command is served, so a kill in the middle of the cure costs no acknowledged write.

What it costs with the key off: on a dataset that stays full each start leaves a workspace without a marker, which only a person can remove. That is right, but
whoever turns the key on later finds that it does not free them.

## The index reader

- **A good one called damaged? No.** 400 commits with puts, overwrites, deletes and values over several pages: whole after each. So were 1,197 states of a
  kill in the middle of a commit, and each gave the last commit. All keys were compared after every twentieth. An index of an older build has the same layout, as this change does not
  touch it; one in the format before that (HFSIDX 1.0) is an error, so its workspace stays (both by reading).
- **A damaged one called whole? Only as in H2.** For wrong bytes the CRC holds, as the author's tests show.
- **Cost.** 197 MiB: 0.07 ms and 25 KiB of memory, with the file in the page cache; on a disk it is a handful of reads.
- **With the key off nobody opens an old index.** I put a pipe in its place, on which an open would hang: start and stop went through. With the key on the workspace stays, and nothing hangs either.

## The waiting times

- 10 s in all, and 7 s before evidence goes. With a wait of 0.5 s and a removal that takes four times that, the start was refused after 0.51 s, and the evidence
  stayed. Told to stop after 0.2 s, it ended at once. Both waits are fractions of the same limit; I did not run the real 10 s.
- `READY_S=15` leaves 5 s for the start itself, as before.
- By reading: "enough" adds up file lengths. With compression less comes back, so such a start waits its 10 s, is refused, and the next one takes the evidence. That is one start more, and the safe side.

## Runs

Quick set on 6f72e053 against d490007b (the `main` that is merged in), 215 s: all passes but the changed tests and the package `internal/index`, where exactly H1 and H2 fail.
A run against 849fa1c6 was cut off by my own limit of 230 s, because that base also takes in all that came from `main`. No full suite.

---

# Fourth look: 0469c527

**Verdict: PASS with conditions, none of them before the merge.** H1 is cured, and the author's order is better than mine. **Tests:** branch
`fl5-review-4-tests`, 060e9c43: `internal/daemoncli/fl5_review_4_test.go`. `TestReviewFl5dI1_*` is the finding and red. Linux, on a disk that refuses the
rename of a removal. The starts of b61413ca are those of its own test binary, on the same volumes (`HFS_FL5_OLD`; without it the committed tests leave
them out). What ZFS does at 0 bytes free is the user's measurement: rename and new file refused, unlink and `rmdir` allowed, the last-block cases passed, and with a snapshot a refusal with its reason.

## Conditions

| | What | Due |
|---|---|---|
| J1 (I1) | The text says that a copy without its empty directories is not kept as evidence, and how to copy | before the key is on by default |
| J2 | The text says what an older build makes of a half-removed workspace (below), and no longer that this has not run on ZFS | before the key is on by default |
| D6 | One lab window with the key. ZFS with a snapshot is done | before the key is on by default |

E1 and E2 of the third look are met.

## Is their sign better in every case?

**Yes for a removal, no for a copy.** With my order a death after the first objects leaves a workspace that is marked `STOPPED` or `WORKSPACE` and has lost files, and
nothing says so. A person who looks at it takes it for what the daemon left. With theirs, one step that costs no space says it first, and that step is
durable before anything of worth goes. My order also relied on the index to be asked again; theirs does that too, as the objects go before the index. The one
case where mine is better is I1, because there the sign is missing and no removal ever began.

## Finding

**I1. Evidence that is put back without its empty directory is freed at once.** `progress` is always empty, and that is what some copies leave out: `rsync --prune-empty-dirs`, or a
way through an object store or git. The whole workspace of a killed daemon, without `progress`, went beside the next daemon. b61413ca kept it through that daemon's life. Question 6 is still asked, but more mildly: a
missing index or `data` counts as "already removed", where it was an error before. The text covers a person who removes `progress`, not a copy that loses it. It takes a copy under its
own name with its marker, which the text already calls unsafe, so words are enough: keep the evidence outside `workspaces`, or remove its marker. `TestReviewFl5dI1_*`.

## The attacks

**A death at each change, then each kind of start.** A volume with one workspace that may go and one of a killed daemon. 31 deaths left the first one half removed. In none was a part gone
with `progress` still there. The evidence beside it was whole after every death.

- *This build, key on:* the rest goes, the evidence stays, all files are there.
- *Key off:* nothing changes. The key turned on after that: the rest goes.
- *b61413ca, with the key and then without, then this build again:* all files there, no part of the evidence taken, and the rest goes in the end.

**What b61413ca makes of it.** It loses nothing, because the journal has all that went. But it misleads in two ways:

- 8 of the 31 stay there for as long as that build runs, with an ERROR that they "cannot be compared with the journal": the index was gone, or `data`. They take little space by then.
- A half-removed workspace of a killed daemon is **shown as evidence** ("it did not stop cleanly: evidence until ..."), although its objects are gone. Whoever looks into that kill
  could take the missing files for its result.

That is a matter of a downgrade with the key on, so a sentence is enough. This build's own log could help as well: with the key off it says that such a workspace "would go", and not that a part is gone already.

**An `rmdir` that is not durable.** With each sync after it failing, two starts in a row removed `progress` and nothing else; with a disk that works the next one ended it.
If the power takes the `rmdir` back, the workspace is whole and counts as whole; that is by reading, and the author's power cuts cover it.

**`progress` missing for another reason.**

- *Old builds:* each made it, and before fl5 nothing had a marker, so nothing of theirs is freed (by reading).
- *A start that was killed before it made it:* it never served, and was free anyway.
- *A person or a copy:* I1.
- *Something in it:* after 40 files, serving and stopped, it was empty. Only the restart of the controlled runtime writes there, and that sets no marker (by reading). If something is in it, the `rmdir` refuses, and all stays.

**Going on with a journal that has less than before.** The journal was put back to an older state after each death. In 31 cases the index was still there: two more starts took nothing more, and
the workspace stayed as it was. In 8 the index had gone, and the rest went; it held nothing that a person could use. b61413ca did not ask again for `REMOVING`, so this is better than before.
One thing cannot be seen any more, by reading: files that a killed daemon made after the last commit of its index were known by their directories only, and those go first. If the journal loses exactly those after
the removal began, no error says so. The journal had them when the removal was decided, so the removal does not cause the loss.

## Runs

Quick set on 060e9c43 against b61413ca, 179 s: all passes but the changed tests, where exactly I1 fails. No full suite; no ZFS here.
