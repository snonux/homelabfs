# Review of cw3: slice A2 (`d8fee761`), third look, and slice A3 (`f10df669`)

> **What:** independent review of the conditions of A2, and of `create` and L10 after a clean
> run. **Read it** before the adapter is used on a host, and to measure on FreeBSD.
> **Sections:** verdicts, A2, conditions of A3, non-blocking, the four attacks, what to measure
> on FreeBSD, tests, not checked; then the second look at `e1c170cb`, whose verdict counts.

"Tried" means run by this review, on Linux, with the fake machines of the slice's own tests unless
it says otherwise. "Read" means concluded from the source, FreeBSD's from releng/15.1. Nothing
here ran on FreeBSD.

## Verdicts

| Slice | Verdict |
|---|---|
| A2, `d8fee761` | **PASS.** All conditions are met |
| A3, `f10df669` | **PASS with conditions**: E1 to E3 before the adapter is used on any host, a disposable one included. Nothing blocks the merge: no plan uses the adapter |

I found no way from L10 to production data, to another volume or to another process. What is not
right yet is what it takes away of its own run, and when.

## A2: the conditions of the second look

| | Met | How it was seen |
|---|---|---|
| D1 the walk of the mount table | yes | `leadsTo` agrees with the kernel in 3359 more judgements, with shared and slave copies of a tree, renamed directories and unmounts (tried, as root) |
| D2 digest before the signals | yes | the real daemon starts in 0.017 to 0.021 s, and a `SIGUSR1` after 10 to 200 ms is kept each time, as before the digest came (tried) |
| D3 comment on FreeBSD's path | yes | it says now what is not proven (read) |
| D4 the probe's own claims | yes | both are required (read; the test is turned round) |
| D5 Stage 1 files read twice | yes | the hashed bytes are judged (read) |

One note, not a condition: a read that hangs in the disk is left behind, and `nfs-serve` closes
the volume without it. But a process ends only when all its threads do, and one that waits for a
disk without being interruptible does not. Then the export is closed and the process stays until
the disk answers (read). `stop` would say `no end after 15 s` and L10 would preserve.

## A3: conditions

**E1. Mounts of the export that stay are not seen (medium).** After the unmount, `views` counts
lines with the mount's device and the root `/`. Two kinds pass (both tried):

- a bind mount of a directory of the export: same device, another root;
- a second mount of the same export with other options: another device.

Then `clients-stopped` is claimed, the daemon is stopped and the volume removed under a `hard`
mount, whose users hang. **Fix:** look before the unmount, in all namespaces, and refuse if any
other mount has this device, whatever its root, or this source and port; count the same way
afterwards. `open_connections` of `nfs-status` must then be 0 before the daemon is stopped.

**E2. The removal takes what is there, not what create made (medium).** After the two digests,
`find -delete` takes the whole directory. Tried:

- a file that somebody put beside the volume, for example evidence, goes too;
- the run's directory may be a link: `cd` follows it. A kept copy of the run, with a link to it in
  the run's place, was removed;
- with something mounted inside, that mount is spared, but all else is gone before the script says
  that it could not finish. A doubt that can be seen beforehand must end before the first removal.

**Fix:** a look of its own in the script before anything goes: the run's directory is no link; the
volume's directory holds exactly `run.json`, `config.json`, `daemon.log` and `volume`; nothing is
mounted at or below it or the control directory; the control directory is the login user's. The
control root needs the same look as in `node-init`.

**E3. L10 removes the volume although it knows that it will fail (medium).** `health-unchanged`
is marked as not proven before the first contact, and yet L10 stops the daemon and removes the
volume (tried). The run counts as failed by that, and failed resources are to be preserved. With
several volumes the first is gone and the runner asks for preservation of the others (read). The
runner cannot get there today, because L01 never passes and it then asks for preservation (read).
**Fix:** remove only if no other check of L10 is open, or take `health-unchanged` out of L10 as
`numeric-identities` went out of L01. A test can bring the health.

## A3: non-blocking

- **E4 (low, read).** The daemon's log goes with the volume, and nobody has a copy. Bring its
  digest and its end into the receipt before the removal.
- **E5 (low, read).** `remove` proves that the recorded daemon ended, by its PID file. It does not
  see one that somebody started by hand on the same configuration after `stop`; `inspect` answers
  beside a running daemon too. The `ps` comparison over all processes would show it.
- **E6 (low, tried).** The last words name the script only, not run, volume, step or attempt. See
  attack 4. The plan's hash, step and attempt as one more argument would bind them.

## The four attacks

1. **Remove, unmount, stop.**
   - *Changed record:* 15 changes, none led to a removal. A record names no path; all come from
     the plan (tried).
   - *Links:* a link in place of the volume's or the control directory stops L10. Links inside the
     volume are not followed, and a file with a second name keeps it. Left: E2.
   - *A mount over it:* the count and the walk refuse before anything is sent; the script compares
     ID, device, root and source once more. Between that look and `umount -i` in the same
     script a moment is left that no path-based unmount can close. `umount -i` neither forces nor
     detaches, so a mount in use stays (read). Left: E1.
   - *Reused PID:* no signal, even if record and PID file both name the other process: tried with
     any program, with the daemon of another volume, and with the right words in a longer command
     line. Between `ps` and `kill` a moment is left too (read).
   - *At the same time:* three L10 at once, in 24 rounds: each effect was sent once, one of them
     finished (tried). Another run has other directories; the same run ID again is refused by
     `mkdir` (read), and `node-init` refuses a directory that exists (tried, real binary).
   - *Lost answer:* after `unmount`, `views`, `stop`, `remove` or `mount-point` the end is uncertain
     and no later L10 sends anything, also over a good connection (tried). A lost `views`, which
     changes nothing, does not block by itself; there the missing mount stops the later L10.
2. **`leadsTo` and the digest.** D1 and D2 above. No case found.
3. **`timeout --foreground` and FreeBSD.** By the source: without the option `timeout` reaps, waits
   for every descendant and signals all of them; with it only the shell counts. `daemon -p` always
   stays as the parent, the daemon writes its own PID before `exec`, and the file goes when the
   daemon has ended. `find -xdev -delete` returns a mount point once and tries `rmdir`, which must
   fail as busy; nullfs has its own device number. It also clears a user's immutable flag. If the
   limit comes during `serve`, only the shell ends: the daemon stays, the end is uncertain, and
   nothing takes it away (read). Measure this with the list below.
4. **Last words.** They must be the last whole line and fit the status, and output before them is
   judged where it matters. An answer of an older or another command would have to come through
   this very ssh connection: each command has its own, and sharing is off (read). Another *script*
   is never taken for it. The same script for another volume or attempt would be, if something on
   the machine replayed it, such as a forced command (E6). I found no such way in the slice.

## What to measure on FreeBSD 15.1

In a disposable VM with the candidate as `/usr/local/bin/homelabfs`, as root, in `sh`. The way
below was rehearsed here on Linux with stand-ins for `daemon` and `sha256`. `TestWriteHostScripts`
writes the exact lines that the adapter sends.

```sh
# On the branch cw3-review-a3-tests:
S=$(mktemp -d); HFS_WRITE_SCRIPTS=$S go test -count=1 -run WriteHostScripts ./internal/smokeadapter
# In the VM, with that directory there as $S:
cd "$(mktemp -d)"; ifconfig lo1 create; ifconfig lo1 inet 172.31.254.1/32
install -d -m 700 /var/db/homelabfs-smoke
begin() {   # begin RUN: a served volume, as create makes it
  R=$1 V=hfs-smoke-$1-f0; H=/var/db/homelabfs-smoke/$R/$V
  C=/var/run/homelabfs-smoke/$(printf %s "$R/$V" | sha256 -q | cut -c1-12)
  printf '{"run":"%s"}' "$R" > $R.mark; sh $S/host-dir.sh $R $V "$(sha256 -q $R.mark)" < $R.mark
  sh $S/node-init.sh $C $C.pid | tee $R.node
  N=$(grep -oE '[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}' $R.node | head -1)
  printf '{"format_version":1,"node_id":"%s","volume_id":"22222222-2222-4222-8222-222222222222","control_dir":"%s","volume_dir":"%s/volume","mountpoint":"%s/mountpoint","nfs_listen":"172.31.254.1:32049","nfs_client":"172.31.254.2","nfs_logical_bytes":16777216}' $N $C $H $H > $R.config
  sh $S/config.sh $H "$(sha256 -q $R.config)" < $R.config
  sh $S/volume-init.sh $H/config.json
  sh $S/serve.sh $H/config.json $C.pid $H/daemon.log | tee $R.serve; P=$(head -1 $R.serve)
}
end()    { sh $S/stop.sh $H/config.json $C.pid $P; }
remove() { sh $S/remove.sh $R $V "$(sha256 -q $R.mark)" "$(sha256 -q $R.config)" ${C##*/}; }
```

| | Commands | Expected |
|---|---|---|
| M1 the whole way | `begin m1; ps -ww -o command= -p $P; end; remove; ls /var/db/homelabfs-smoke /var/run/homelabfs-smoke` | each script says `done`; `ps` gives exactly the command with `config.json`, no space at the end; both directories are empty |
| M2 longer than the limit | `begin m2; sleep 60; kill -0 $P && echo alive; end; remove` | `alive`: the limit of 40 s does not reach the daemon |
| M3 without the option | `echo '/usr/sbin/daemon -f -p $1 /bin/sleep 300; sleep 1' > t.sh; time timeout -k 5 8 sh t.sh $PWD/n.pid; echo $?; time timeout --foreground -k 5 8 sh t.sh $PWD/f.pid; echo $?; sleep 10; ps -o pid,ppid,command -p "$(cat f.pid)"` | first: 8 s, 124, its `sleep` is gone; second: 1 s, 0, its `sleep` is alive under `daemon` |
| M4 over ssh, csh | from another machine: `time ssh -T root@VM "timeout --foreground -k 5 8 sh DIR/t.sh DIR/s.pid" \| cat`, with DIR the directory of M3; then in the VM `csh -c "$(sed 's\| "$@"$\| /etc /nope\|' $S/residue.sh)"` | about 1 s, the connection does not wait for the daemon; then `/etc` and `hfs-smoke residue done` |
| M5 PATH | `ssh -T root@VM 'command -v timeout sha256 ps find daemon'` | all five, for the login shell that the host really has |
| M6 a reused PID | `begin m6; sleep 300 & Q=$!; cp $C.pid keep.pid; printf %s $Q > $C.pid; sh $S/stop.sh $H/config.json $C.pid $Q; kill -0 $Q && echo alive; cat keep.pid > $C.pid; end; remove` | `failed: such daemon` and `alive`, then `done` twice |
| M7 a daemon that does not end | `begin m7; kill -STOP $P; end; kill -CONT $P; sleep 3; ls $C.pid; remove` | `failed: end after 15 s`; after `CONT` it ends and the file goes; then `done` |
| M8 `daemon(8)` is killed | `begin m8; kill -9 $(ps -o ppid= -p $P); end; ls $C.pid; remove` | `failed: end after 15 s`, the file stays, `failed: stopped daemon`; the volume is there |
| M9 a mount inside | `begin m9; end; mkdir $H/volume/in keep; touch keep/x; mount -t nullfs $PWD/keep $H/volume/in; remove; ls keep; umount $H/volume/in` | `failed: complete removal`, `Device busy`, `x` is there. Before E2 is cured the volume's data are gone |
| M10 a ZFS dataset inside | as M9, with `zfs create -o mountpoint=$H/volume/in POOL/m10` on a disposable pool, and a file in it | the same; the file is there |
| M11 links and flags | `begin m11; end; mkdir out; touch out/x; ln -s $PWD/out $H/volume/l; ln out/x $H/volume/hard; touch $H/volume/f; chflags uchg $H/volume/f; remove; ls out` | `done`, `x` is there. If `/var/db` is another file system, leave out the second `ln` |
| M12 the connection breaks | `begin m12; kill -STOP $P`, then from another machine `timeout 3 ssh -T root@VM "sh S/stop.sh H/config.json C.pid P"` with the values, and in the VM `sleep 20; pgrep -fl hfs-smoke; kill -CONT $P` | no process of the script is left after 20 s |
| M13 the test of `sh` | `for f in $S/*.sh; do sh -n $f \|\| echo $f; done` | nothing |

## Tests

Branch `cw3-review-a3-tests`, on top of `f10df669`. The names that end in `Today` hold E1, E2, E3
and E6 as they are and are to be turned round with the cure. The tests with real mounts need root
and are skipped without it; here they ran as root.
`python3 tools/quickset.py` with lint passed on `df226da1` (251 s).

## Not checked

- FreeBSD, a real NFS mount, a real guest or host, and `create` over a real ssh.
- The mount options and `umount -i` with the kernel's NFS client; the scripts of the guest ran only
  with the fake `mount` and `umount`.
- The probe's new check `numeric-identities` was read, not attacked.
- The parts of `main` that came with the merges, the full suite, the race detector and the lab.

Host: `vm`.

# Second look at A3: `e1c170cb`

Tests: `cw3-review-a3-tests2`, on top of `e1c170cb`. "Measured" means: on FreeBSD 15.1 with ZFS, by
the author's side with the scripts of this commit, and reported to this review, not run by it.

## Verdict of the second look

**PASS.** E1 to E6 are met, E2 with one gap, F1. F1 is no condition for this slice: a real L10
cannot reach the removal, because nothing proves `health-unchanged` (E3). **It has to be cured
before anything does**, so it belongs into the slice that brings the health at the latest.

## E1 to E6

| | Met | How it was seen |
|---|---|---|
| E1 mounts that stay | yes | tables of all tasks, any root, the server and port, superblocks, then no connection (tests read; the tables tried with real mount namespaces) |
| E2 only what create made | yes, but F1 | the look comes first and refused all that was tried, on Linux here and on FreeBSD with nullfs, a dataset, links and second names (measured) |
| E3 no removal if L10 fails | yes | without a proof of the health, daemon and volume stay (tests read) |
| E4 the log is kept | yes | whole, compared by digest, before the removal (tried up to the limit; measured) |
| E5 a daemon by hand | yes | by its command line, and by the volume's lock (tests read; measured) |
| E6 last words | yes | attack 4 |

## Findings, none a condition of this slice

**F1. A removal that ends in the middle can never be ended by the tool (medium).** Measured: with
`schg` on one file in the volume, everything else in the volume's directory goes, `run.json`
first of all, and a second call says `recorded mark`. Tried here: after a kill following any of
the first 12 names, and after a name that could not go, the script can never be repeated. Nothing
foreign is lost: the log and the record are on the controller. But what is left on the host has
no mark, and a flag is a doubt that can be seen beforehand. The author's two proposals, judged:

- *Look for flags:* yes, but **not for any flag**. ZFS sets the archive flag (`uarch`) on each new
  file (read), so that look would refuse every volume. Only those that forbid to unlink:
  `-flags +schg,sappnd,sunlnk,uchg,uappnd,uunlnk`, for directories too, and also on the run's
  directory and the control root, which `find` does not visit.
- *`run.json` last:* yes, but **it is not enough**. The look asks for the exact contents, the
  configuration, the lock's file and both directories, so a repetition fails at each of them. And
  the control directory goes after the volume's: a kill between them leaves it without a mark.

An order that can be repeated, tried here on Linux in a sketch that turns the red test green and
passes all attack tests of the slice:

1. The whole look, as it is.
2. One `mv run.json run.json.removing`: the look passed, the removal has begun.
3. The control directory; then all in the volume's directory but that file; then the file; then
   the empty directory.
4. With `run.json.removing` and the recorded digest in it, the look no longer asks for what may be
   gone. It still asks for links, owners, flags, mounts, processes and plain files. An empty
   directory of the user's own, or none, with no control directory, is a removal that only has to
   be ended.

The adapter should go on refusing to send `remove` twice. The repetition is for a person with the
written scripts, or for A5.

**F2. The look lets go before the removal (low, tried).** The lock is taken for a moment only, and
the last part of the look reads the whole volume. What comes in that time is not seen: a daemon
started by hand then serves while its volume goes, new evidence goes too, and if the run's
directory becomes a link to a kept copy, the copy goes. It takes root on the host in the same
moment. Cheap: put the lock and the processes last, and remove under `lockf`; step 2 above also
takes the time out of it, if the names are compared once more after it.

**F3. A name of blanks alone is not seen (low, tried).** `$(ls -A)` is split at blanks, so a file
named with one space beside `run.json` passes the exact contents and goes. Count the lines too.

**F4. The log is not compared again (low, tried).** A line that comes after the copy goes with the
file. Give its digest to `remove`, as those of the mark and the configuration.

## The five points

1. **The look.** Each part alone refuses, and nothing goes. I took eight parts out one by one: three
   were held by no test: the owner of the directories, the owner of the files, and the PID file.
   My tests hold them now. After the look: F2.
2. **Copies in other namespaces.** *Can a foreign mount pass as one?* Yes, before the unmount: a
   mount in a private namespace with the same device, root, source and path cannot be told from a
   copy (tried). It does no harm: it stays after the unmount, the second look finds it, and
   daemon and volume stay. That costs a person a look. *Is "none left" enough?* The tables alone
   are not: a mount outside the root directory of every task of its namespace is in none (tried).
   The superblocks fill that gap, and they must have been seen before. That list belongs to one
   network namespace (read, Linux 5.14): a mount made in another one, hidden in that way too, has
   only `open_connections` as a witness, and an idle connection is closed after 5 minutes. I
   call that enough for a guest that the run owns.
3. **The log.** 245760 bytes with NUL, invalid UTF-8, forged last words and control characters
   arrive whole; one byte more keeps the volume (tried). The receipt stays below its limits: the
   check has 12581 of 16384 bytes at the worst. The copy does not count against the plan's
   `artifact_bytes` (read): at most 240 KiB for each volume.
4. **The last words.** An answer to the first attempt, given again to the second, makes the end
   uncertain, and nothing more is sent (tried). The random number is new for each sending. The
   plain reads, such as `nfs-status`, have no such words; a repeated answer there would again need
   something on the machine that replays it.
5. **The tests turned round.** They hold the cure; none became weaker. The removal itself is no
   longer tried with links inside, because the look refuses them first.

## Tests of the second look

- `look_attack_test.go`, `views_kernel_linux_test.go`: green. Names with `Today` hold F2 to F4.
- **Red on purpose**, in a commit of their own: `TestRemovalCanBeRepeated` (F1), and on FreeBSD
  `TestLookSeesFlags`, which was only compiled here. Please run that one in the VM, as root:
  `go test -count=1 -v -run LookSeesFlags ./internal/smokeadapter`. "archive" must pass today and
  after the cure.
- `python3 tools/quickset.py` with lint passed on `0ee895f6` (285 s), the commit before the red
  one. On the red one, `b2b36b5a`, only vet and lint were run, and pass.

To measure with the cure: M11 with `schg`, then `noschg` and the same call again, which must say
`done`; `kill -9` of the script's shell during a removal, and the same call again; and a nullfs
mount whose parent directory was renamed afterwards, `mkdir a a/in; mount -t nullfs KEEP $PWD/a/in;
mv a $H/volume/source/a; mount -p`: if the table still has the old path, the look misses the mount.
`find -xdev` then spares what is in it, but all else goes.

## Not checked in the second look

- FreeBSD and a real NFS mount by this review; the list of superblocks on Rocky's kernel.
- The merges from `main`, the full suite, the race detector and the lab.

Host: `vm`.
