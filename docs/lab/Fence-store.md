# Fence broker store: installation and incidents (lb5)

> **What:** how the fence broker's store, copy and key are installed on f3, and what to
> do in an incident, with a launch guard that waits, a vmm context that stays or an open
> operation (lb5, mb5).
> **When:** before installing, and when a check or a guest start says so.
> **Sections:** f3 has one device; One window for all of it; Install; Incident; A launch that does not end;
> A vmm context that stays; Close the guests' configurations; Plans while an operation
> is open; What is open; A proof that the first check refuses; Replace the programs. This summary is not normative; the text below decides.

Status: **not run, and not possible at f3**, which [has one device](#f3-has-one-device). Nothing uses the store. For the local orchestrator, as
root on f3. The rules are in [Fence broker store](../spec/Fence-store.md); read
[Lab operations](../Lab-operations.md) first. Never print or copy the private
attestation key.

## f3 has one device

Decided 2026-12-25 by the owner: f3 gets no second storage device. The store and its copy need two pools, and that rule
[is not loosened](../spec/Fence-store.md#a-host-with-one-device). So **do not begin** the window, the installation or the closed configurations below: with
those configurations and no guard, no lab guest starts any more. Do not make a second pool on a partition or in a file of f3's disk, and not two datasets in `zroot`: `store-check` refuses all three.
It has to see the disk of each pool, so make both on plain names (`ada1`, `nda0p2`), not on a label (`gpt/…`), which it refuses too. Two names can still be one device (two paths, volumes of one RAID card, namespaces of one NVMe device): compare `diskinfo -s` of both. Tried on real pools in a VM on 2026-12-31.
The steps stay here for a host that has two devices. The guard stays off, and `vms.sh` starts guests as before.

**When a node must be known to be dead,** a person looks. For the lab guests `hfs-test0` to `hfs-test2` only:

1. Stop it in order: `vms.sh --approved-action stop-lab` for all three. For one, shut it down from inside, with a power-off and not a reboot, which would start it again.
2. As root on f3 look twice, a minute apart, and keep both outputs: `vm list` says `Stopped`; `ps -ax -ww -o pid,args` has no line with the guest's name; `/dev/vmm` has no entry of it.
   All three must hold both times. An entry that stays: [A vmm context that stays](#a-vmm-context-that-stays).
3. Tell everybody that nobody starts it, and look again directly before you rely on it. Nothing on f3 prevents a start.
4. **It hangs or does not stop: then it is not dead.** Never force it. What surely ends every guest is a restart of f3. That is the owner's to decide, with Rocky stopped in order
   first; afterwards a guest that was fenced needs a new grant, f3 starts Rocky by itself, and no lab guest as long as `vm_list` names none (`sysctl -n kern.boottime` shows the restart). Then do step 2.
5. **f3 does not answer: nothing is known.** Silence, a failed ping or a lapsed lease is no death. Somebody has to stand at the machine.

The [fence exercise](Fence-exercise-sheet.md) can stop a guest too and sees the process end, by its own reviewed run sheet. Its result is no proof either.

**What this is good for:** to decide as a person, for example to give a disposable volume up and make a new one. **What it is not:** it is true for the moment of the look, is not signed, and no
takeover takes it; there is no `--force`. Never open the old volume elsewhere because of it: do not change the authority, the promises or etcd by hand. A volume that lost its sequencer waits.

## One window for all of it

**Not done.** The order from nothing to a guard that is on, in one lab window. The
steps themselves are in the sections below; this table has their order, the check
after each, and the way back. Go on only if the check holds. Every state in between is
safe: at worst a guest does not start.

Two checkouts: **OFF** is `main`, **ON** is the commit of `mb5-5c-on`, reviewed and
rebased on exactly that `main`. Do not merge ON before step 11 has passed.

**Before the window,** changing nothing on f3:

- f3 has two pools (step 1 of [Install](#install-once)). With one there is no window, and [it has one](#f3-has-one-device).
- No case of the [fence exercise](Fence-exercise-sheet.md) is still wanted: once the
  store is there, its installer refuses. No [Power-cut](Power-cut.md) `disktype` is open.
- The full suite passed on ON. `fence-window.sh owed` names no run.
- From ON, two builds: `go build -o hfs-fence ./cmd/hfs-fence` for the workstation, and
  the same with `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0` and `-o hfs-fence.f3`. Note
  the SHA-256 of `hfs-fence.f3`, the output of `helper-sha256` and the line `GUARD=` of
  ON's `hfs-fence-host.sh`.
- `config.json` for all three guests, as in [Fence exercise](Fence-exercise.md#configuration).
- Everybody knows of the window: from step 4 until the merge OFF's scripts start no
  guest, and still look successful.

| Step | Do | Must show | If not, or to go back |
|---|---|---|---|
| 1 | OFF `vms.sh --approved-action stop-rocky` | `vm list`: Rocky and all three guests `Stopped`; `/dev/vmm` empty or not there | never force it; end the window with `start-rocky` |
| 2 | [Install](#install-once) 1 to 5 | `store-check`, run with ON's program from a root-only folder: `FAIL` only for `allowlist.bin`, in both places, and for the records that need it | leave what is there; never delete or remake the key. Nothing uses it yet |
| 3 | Install the programs, below | the three digests below | as step 2 |
| 4 | [Close the configurations](#close-the-guests-configurations) 1 to 4 | six lines; the typed start ends with status 4 | put the three old files back |
| 5 | The same section, step 5, with OFF's `start-lab` | three guests `Running`, their ssh answers, **no permit file** | permits away, shut the guests down from inside, old files back |
| 6 | Add the run's key line ([Fence exercise](Fence-exercise.md#install-the-helper-once-as-root-on-f3), step 3). ON's `preflight` for all three guests with `-allowlist`, from the workstation. Remove the key line | `enrolment.json`: `launch_guard` is ON's `GUARD` three times, never `none`; the key line is gone | `none` means an open configuration or another helper: look, change nothing by guess. Else as step 5 |
| 7 | [Install](#install-once) 6 and 7: the allowlist into both places | `store-check`: every line `ok` | as step 5; the allowlist stays |
| 8 | [Close the configurations](#close-the-guests-configurations) 6: reboot inside hfs-test0 | `Stopped`, still so after 2 minutes | the path is open: as step 5 |
| 9 | `vms.sh --approved-action stop-lab` | all three `Stopped`, no entry in `/dev/vmm` | wait; never force. [A context that stays](#a-vmm-context-that-stays) |
| 10 | **ON** `vms.sh --approved-action start-lab` | three lines `NAME runs: pid ...`; `vm list` shows these pids; ssh answers; no permit file | a refusal started nothing: read its reason. `both locks stay held`: [this section](#a-launch-that-does-not-end), and no Rocky |
| 11 | `stop-lab` as in 9, then the typed start of step 4 once more | ends with status 4 again: the guard left nothing open | as step 5 |
| 12 | Merge ON to `main`. Then `vms.sh --approved-action start-rocky` | `main` has `launch_guard=on` in both scripts; Rocky is healthy | not merged: the whole way back |

**Install the programs** (step 3), as root on f3, from ON only. Copy
`hfs-fence-host.sh` and `hfs-fence.f3` into a folder of root's first, and go there:

```sh
(set -eu
r=/var/db/homelabfs-fence
for f in $r/bin $r/launch $r/lock; do
  if [ -e $f ] || [ -L $f ]; then echo "$f is there: stop"; exit 1; fi
done
install -o root -g wheel -m 0700 -d $r/bin $r/launch
install -o root -g wheel -m 0600 /dev/null $r/lock
install -o root -g wheel -m 0500 hfs-fence-host.sh $r/bin/hfs-fence-host
install -o root -g wheel -m 0500 hfs-fence.f3 $r/bin/hfs-fence
sync
sha256 -q $r/bin/hfs-fence-host $r/bin/hfs-fence
$r/bin/hfs-fence helper-sha256)
```

The first and third line must be the noted `helper-sha256`, the second that of
`hfs-fence.f3`. If it stops half way, look at what is there and preserve it.

**The whole way back,** only before the first fence proof; afterwards it is
[forbidden](#close-the-guests-configurations):

1. `stop-lab`; all three `Stopped`; no permit file.
2. Copy each `.conf.before-guard` over its `.conf` and compare them (`cmp`).
3. If ON was merged, revert that one commit on `main`.
4. OFF's `start-lab` must bring up all three guests.
5. Store, copy, key, allowlist and programs stay. Nothing calls them, and with an open
   configuration the helper reports `launch_guard=none`, so no fence is possible.

Steps 2 and 3 in the other order are safe too: until both are done no guest starts.
For a second attempt begin at step 4 and leave out the second half of 6, and 7. The
same two lines give the same file, so the allowlist still fits; if step 10 says
that it does not, stop: a new allowlist needs a new store, [in this order](../spec/Takeover/21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker).

## Install (once)

Only after the [fence exercise](Fence-exercise-sheet.md) (7b5) has run and its
helper is uninstalled: both use `/var/db/homelabfs-fence`.

1. Find the pools and the root dataset: `zpool list -H -o name`, `mount -p`. The
   store and the copy need **two pools**. With only one, stop: the policy stays
   unavailable. Do not put the copy on the store's pool.
2. Create both datasets, never below the root dataset's container
   (`POOL/ROOT`):

   ```sh
   zfs create -o mountpoint=/var/db/homelabfs-fence -o canmount=on -o sync=standard POOL1/homelabfs-fence
   zfs create -o mountpoint=/var/db/homelabfs-fence-copy -o canmount=on -o sync=standard POOL2/homelabfs-fence-copy
   ```

   If the exercise helper is already installed there, the new mount hides its
   `bin`, `launch` and `lock`. `launch` holds exercise evidence: before the first
   command, copy it to the run's evidence folder and compare the copy. Do not
   delete the hidden original. Install the helper again afterwards.
3. Check that **no replication or snapshot job of f3 sends the store's dataset**
   to another host: it holds the attestation key. `store-check` cannot see this.
   Change no job for it; choose another parent dataset instead.
4. Create the directories, root-owned with mode 0700: both roots; `ops`,
   `guard`, `attest`, `audit`, `key` and `permits` in the store; `guard` in the copy. Over `permits` comes a file system in
   memory, so that a power cut leaves no permit; and this machine draws its ID, once, on its own disk and not in the store.
   Never copy that file to another machine. If it is lost, make a new one: the restart of the host then proves nothing about the launches before.

   ```sh
   echo 'tmpfs /var/db/homelabfs-fence/permits tmpfs rw,mode=0700,size=1m,late 0 0' >>/etc/fstab
   mount /var/db/homelabfs-fence/permits
   [ -e /etc/homelabfs-fence-machine ] || (umask 022; uuidgen -r >/etc/homelabfs-fence-machine)
   mount -p | grep fence; cat /etc/homelabfs-fence-machine
   ```
5. Create the key on f3 and print only its public half. This one command stops
   before it writes if a key is there already. If it prints `a key exists`,
   **stop**: the enrolled key must not be replaced.

   ```sh
   /bin/sh -eu <<'END'
   key=/var/db/homelabfs-fence/key/attest.ed25519
   if [ -e "$key" ] || [ -L "$key" ]; then echo "a key exists"; exit 1; fi
   umask 077
   openssl genpkey -algorithm ed25519 -out "$key"
   chmod 0400 "$key"
   openssl pkey -in "$key" -pubout -outform DER | tail -c 32 | od -An -v -tx1 | tr -d ' \n'
   END
   ```

   No code reads this file yet. PKCS#8 PEM is the default until the broker
   process pins its format.
   `bin`, `launch`, `lock` and the two programs come with step 3 of the
   [window](#one-window-for-all-of-it).
6. First [close the guests' configurations](#close-the-guests-configurations). Then
   run the [preflight](Fence-exercise.md#run) with
   `-allowlist FILE -attestation-key HEX`. Put that one file into the store and
   the copy as `allowlist.bin`, root-owned, mode 0400.
7. Run the check. Every line must say `ok`:

   ```sh
   hfs-fence store-check -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy
   ```

Do this once. A directory or record that is missing later is an incident. Never
create it again.

## Incident

Any `ErrIncident` or `ErrCorrupt` of the broker, or a `records:` line with
`FAIL`, is an incident. One damaged record, such as a gap in the audit numbers,
can refuse the launches of all three guests, also of one never fenced. That is
intended. **No incident:** *record written by a newer build*. Nothing is damaged; put the
[newest build](#replace-the-programs) in.

1. Start no guest and send no stop. Leave the guests as they are: one that runs
   keeps running, one that is stopped stays stopped.
2. Stop the broker. Do not restart it to see whether the problem goes away.
3. Preserve both places: `zfs snapshot` of the two datasets, with the incident
   in the name. Never `zfs rollback`, and never edit, remove, rename or
   renumber a record to make a check pass.
4. Run `store-check` and keep its output. Read `zpool status` and the logs. A
   difference reported while the broker ran can be a slow disk; only this run,
   with the broker stopped, counts.
5. Decide by this table:

| `store-check` says | Meaning | Allowed |
|---|---|---|
| `tombstone write interrupted before its copy` | broker killed between store and copy; nothing relied on it | finish the write, below |
| copy unreadable, `no such file` at its root, not its own dataset | copy not mounted or its pool is missing | import or mount it, check again |
| `the store is older` | the store was put back, for example by a boot environment | nothing: store is damaged |
| `the copy is older`, `differ at revision` | the copy was put back or replaced | nothing: copy is damaged |
| `the bytes of the proof attest/… are damaged` | that file was changed; nothing was recorded. If one guest alone says so, the proof is of its completed stop, and the others start | put back that one file from a snapshot, only if its SHA-256 is its name; else nothing: store is damaged |
| audit gap, missing request, state, tombstone or attestation, ordinal behind, corrupt record | a record was lost or changed | nothing: store is damaged |

**Finish an interrupted write.** Only with the first line, for exactly one VM,
every other `records:` line `ok`, and the broker stopped. VM is the file name
below `guard`.

```sh
cp /var/db/homelabfs-fence/guard/VM /var/db/homelabfs-fence-copy/.put.tmp
chmod 0600 /var/db/homelabfs-fence-copy/.put.tmp
fsync /var/db/homelabfs-fence-copy/.put.tmp
mv /var/db/homelabfs-fence-copy/.put.tmp /var/db/homelabfs-fence-copy/guard/VM
sync
```

Run `store-check` again: every line must say `ok`. Then start the broker and send
the same request again. An interrupted grant: give `hfs-fence grant` again with the
same approval. It draws new identities and grants [those](#a-proof-that-the-first-check-refuses).

**Damaged store or copy.** There is no repair. A new store beside the old
guests would not know which launches were revoked. So:

- keep both datasets and their snapshots;
- start none of the three guests again. One that still runs may keep running; if
  it must go down, shut it down from inside. That is no fence proof;
- the three enrolled guests stay unavailable for this policy;
- a way back is an own slice ([the order for a store that is whole](../spec/Takeover/21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker) is not enough). The safe direction is new guests with new VM
  UUIDs, a new key, allowlist, store and copy, so that no old launch or
  attestation can match.

## A launch that does not end

`hfs-fence launch` (off, see [Launch guard](../spec/Fence-store.md#launch-guard))
ends only when it sees the new bhyve. It says `both locks stay held` after 60
looks: a minute, or up to 11 if f3 answers badly.

**Do not start Rocky meanwhile**, by no tool and not by hand. `vms.sh start-rocky`
takes none of the locks and asks only that the guests are `Stopped`. Beside a
running Rocky the helper refuses every look, so the guard never sees its guest
and waits for good. If Rocky runs already, leave both and stop Rocky cleanly first.

1. Leave the guard running. Read the guest's `vm-bhyve.log`, `vm list` and the
   process table.
2. If the guest comes up, the guard ends by itself.
3. If it does not: only when no process but the guard names the guest
   (`ps -ax -ww -o pid,args`), `/dev/vmm` has no entry of it and `vm list` says
   `Stopped`, in two looks a minute apart, end **the guard**, and nothing else,
   with `kill -9`. That is the way out: it catches every signal of a terminal.
   If an entry in `/dev/vmm` is all that is left, make the looks of
   [the next section](#a-vmm-context-that-stays) first; if they show no user, end
   the guard and then go on there. Until the entry is gone it blocks every start.
4. In any other case leave it and preserve the state. The guests stay
   unavailable for the policy until then.

After a `kill -9` the guest's permit file can be left. It lets anyone start the
guest, so look (`ls /var/db/homelabfs-fence/permits/permit-*`) and, with no guard running,
remove it with `rm`. The next `hfs-fence launch` of that guest removes it too. A restart of f3 removes it as well, if `mount -p` shows a tmpfs at
`permits`; the guard starts nothing without one. **After a power cut look at both before anybody starts a guest.**

**`the host does not show that the guest is gone`** (`ErrStanding`), from a broker that is asked whether a launch of an earlier boot is over: the reason
names a permit, an open configuration, a guest that is there and that the guard did not start in this boot, or no answer.
Take the permit away as above, or put the enrolled configuration back. Shut such a guest down from inside, never by force. Then ask again.

**A refusal because a process names the guest** is most often an open
`vm console NAME`, or an `ssh` or `doas` command with the name in it. Close it and
try again. Never end a process that you do not know.

## A vmm context that stays

`/dev/vmm/NAME` without a guest: `bhyveload` made it, and neither bhyve nor
vm-bhyve destroyed it. The guard, the proof and vm-bhyve itself then refuse the
guest. That is safe and does not end by itself. The context still holds the
guest's memory. **Do not start Rocky beside it:** `vms.sh start-rocky`
refuses (since 2026-12-26), `vm start` by hand does not.

`bhyvectl --destroy` on a context **in use kills that guest**. So look first, as
root on f3, for one of hfs-test0 to hfs-test2 and never for another VM:

```sh
g=hfs-test0
vm list; ls -l /dev/vmm; ls /var/db/homelabfs-fence/permits/permit-*
ps -ax -ww -o pid,ppid,lstart,args
fstat /dev/vmm/$g
tail -n 30 /zroot/bhyve/homelabfs-lab/$g/vm-bhyve.log
```

Nothing uses it only if **all** of this is true, in two looks a minute apart:

| Look | Must show |
|---|---|
| `vm list` | the guest is `Stopped`; not `Bootloader`, `Locked` or `Running` |
| `ps` | no line with the guest's name, no `hfs-fence launch`, and no `vm` command that starts or runs anything. A start under way always has such a process, and later one with the guest's name |
| `fstat` | only its header line. A bhyve keeps its context open. If another VM runs, `fstat /dev/vmm/THAT-VM` must show its bhyve: else `fstat` does not answer this question here, so stop |
| `permit-*` | no file of this guest |
| `vm-bhyve.log` | the last run has ended, and no new line between the two looks |

If one is not true, or you are not sure, leave the context and preserve the
state. Otherwise keep the output of both looks with the run's evidence and destroy
exactly this one, under the helper's lock, so that no guard and no helper call
runs meanwhile:

```sh
lockf -kn -t 0 /var/db/homelabfs-fence/lock bhyvectl --destroy --vm=$g
ls /dev/vmm
```

If `lockf` says that the lock is taken, somebody works: stop. If there is no lock
file, nothing is installed yet: then run `bhyvectl` alone. The entry must be gone;
if not, leave it, and the guest stays unavailable until f3 is restarted. `fstat` on
`/dev/vmm` was tried on FreeBSD 15.1 in a VM, not on f3: it names a bhyve that holds the
context, and shows only its header for a context that bhyve left behind.

## Close the guests' configurations

**Not done; a step for a person, once,** as root on f3, in a window with Rocky
stopped. Why: [Closing the open paths](../spec/Fence-store.md#closing-the-open-paths).

**When:** in the installation above, after step 5 and before step 6, because the
enrolment pins the digest of these files. Not before the change that turns the guard
on (slice 5c) is reviewed and ready: from here until it is merged **no lab guest
starts by the scripts.** An enrolment or allowlist from before no longer matches.

1. `fence-window.sh owed` names no run and all three guests are `Stopped`.
   Only their three files change, never Rocky's or f3's `rc.conf`.
2. Look. The `grep` must print nothing, for otherwise a guest has such a line already;
   `vm_list` must name no `hfs-test`. Else stop and ask.

   ```sh
   cd /zroot/bhyve/homelabfs-lab
   grep -E 'on_restart|on_fault|bhyve_options' hfs-test?/hfs-test?.conf
   sysrc -n vm_list
   ```

3. Keep the old files and add the two lines. It stops at the first error and can be
   run again: a backup that is there is never written again. The last `grep` must
   print six lines, two for each guest. After a stop repeat this step, not step 2:

   ```sh
   (set -eu
   cd /zroot/bhyve/homelabfs-lab
   for g in hfs-test0 hfs-test1 hfs-test2; do
     c=$g/$g.conf
     if [ ! -e $c.before-guard ]; then
       if grep -E 'on_restart|on_fault|bhyve_options' $c; then echo "$c: changed, and no backup: stop"; exit 1; fi
       cp -p $c $c.new
       mv $c.new $c.before-guard
     fi
     sysrc -f $c on_restart="shutdown" bhyve_options="-k /var/db/homelabfs-fence/permits/permit-$g"
   done
   grep -E 'on_restart|on_fault|bhyve_options' hfs-test?/hfs-test?.conf)
   ```

   From here `vms.sh` still **looks successful** for a guest that does not come up:
   `vm start` returns before bhyve ends. Only `vm list` and the guest's ssh count.

4. **Show that a typed start ends without a guest.** `ls
   /var/db/homelabfs-fence/permits/permit-*` finds nothing. Then:

   ```sh
   vm start hfs-test0
   ```

   Within a minute `vm-bhyve.log` must say `bhyve exited with status 4` and `vm list`
   `Stopped`, and the guest must not have answered. **If it comes up, the paths are
   open:** shut it down from inside, put the old files back and stop.
5. **The one start with a permit made by hand,** because the enrolment needs running
   guests and the guard needs the enrolment. No fence exists yet that it could break;
   never do it again later:

   ```sh
   touch /var/db/homelabfs-fence/permits/permit-hfs-test0 /var/db/homelabfs-fence/permits/permit-hfs-test1 /var/db/homelabfs-fence/permits/permit-hfs-test2
   ```

   Run `vms.sh --approved-action start-lab` from the workstation and wait until `vm
   list` shows all three as `Running`, at most 5 minutes. **Then remove the three
   files in every case,** also if `start-lab` refused, a guest did not come up or you
   break off here, and look: `ls` must find none.

   ```sh
   rm -f /var/db/homelabfs-fence/permits/permit-hfs-test0 /var/db/homelabfs-fence/permits/permit-hfs-test1 /var/db/homelabfs-fence/permits/permit-hfs-test2
   ls /var/db/homelabfs-fence/permits/permit-*
   ```

   If not all three run: shut down from inside those that do, look for
   [a context that stays](#a-vmm-context-that-stays), find the cause and begin step 5
   again. If all run, go on with step 6 of the installation. A permit that was
   forgotten all the same makes the helper refuse `arm` and `stop`, so no guest is
   stopped for it.
6. **Show that a reboot ends the guest:** after the enrolment run `shutdown -r now`
   inside hfs-test0. It must become `Stopped` and stay so.

From then on nobody types a `bhyve` command for a guest, makes a permit file or
edits these three files: nothing on f3 stops root from it.

The `disktype` step of [Power-cut](Power-cut.md) changes `hfs-test0.conf` too. Once the
allowlist is installed the guard refuses that guest until the step is undone.

**Way back:** with all three guests `Stopped`, copy each `.conf.before-guard` over its
`.conf`. Only before the first fence. **Once any fence proof exists it is forbidden,**
also together with turning the guard off: the proof says that the old launch cannot
come back, and with the old file `vm start` brings the guest back. `observe` denies
a proof while the file is changed, but it cannot take back one that was given.

## Plans while an operation is open

An open operation blocks every launch of its VM, also of one never guarded. In its
120 s only the same request can finish it, and only while its plan is configured. After
them the broker process ends it
[by itself](../spec/Fence-store.md#looks-and-ends), so start that process if none runs; or
send the same request once more. **Keep a plan configured until its operations are COMPLETED or
UNKNOWN**: an exit that is recorded but not proven waits for it. After a start of f3 you have 120 s from
the start of the broker process to put a refused inventory or authorization right for such an exit. If it was removed, put
the same plan back and send the same request.

**After an UNKNOWN, first the proof, then the recovery launch.** The broker refuses that launch
([`ErrUnproven`](../spec/Fence-store.md#looks-and-ends)) while there is no proof that the launch before
ended. The way depends on the reason in the result:

1. *the guest ended, but the look before the proof refused*: put the inventory or the authorization
   right and send a **new** request about the old launch, before f3 starts again. The guest is
   down already; the helper still shows its exit.
2. *the 120 s budget ended without a positive completion*: see why the guest did not end, then the same. If f3 has
   started again since, no request can bring the proof any more.
   *the clock of the host went back*: nothing is wrong with the guest. See that the clock is right, then the same.
3. Only if no proof can come, or nobody needs one: the owner gives it up by name, and the audit keeps
   that name. **A takeover that waits for this proof then waits** until the guard has started another launch, so look for open attempts first.
   Then authorize the recovery launch. Its start [proves the launch before over](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest).

**A launch is granted once.** After an error, or after another launch, draw new identities, a new launch UUID **and** a new
incarnation, and authorize those. If the broker says that the launch *has the standing grant already and may start*, the first
try worked: start it. In any other refusal of a repeat nothing was granted.
**A fenced guest that ran and ended, also by a panic,** gets new identities and a grant for them too, before `hfs-fence launch` starts it again. The guard would take the
old ones and say *was started before*: nothing then proves that the run before is over, and a takeover waits.
The order, with no takeover open: **first shut the guest down, then grant the new identities, then start it at once.** A grant ends what a stop of the guest that still runs would prove: a takeover that
stops it between the grant and that start waits until the guest was started as granted.

No command does step 3 or the authorization yet; they come with the broker process. Never help
yourself by changing the store.

Install no new allowlist while a takeover attempt is open: it ends the
[recorded stop](../spec/Fence-store.md#recorded-stop) of the launches before, and no command here brings it back.

**Replace neither the helper `hfs-fence-host` nor the broker's `hfs-fence` build
meanwhile.** Each enrolment pins the helper's digest and refuses every other one, so
the open operation could not be finished with it. Look for open operations first. If
it was replaced, put back exactly the old helper and build, whose digest the
enrolment names, and send the same request.

## What is open

`hfs-fence broker-show -store DIR -copy DIR`, as root on f3, shows the open operations and what a run of `broker-end`
would do, and the launches of each guest. It takes no lock, writes nothing and opens no key. It says *not looked at* for the inventory, the Authorizer
and the kernel's word on the clock.

| Exit | Meaning |
|---|---|
| 0 | nothing is open and nothing is wrong |
| 1 | not looked: wrong call, store unreadable, or it changed during each try |
| 3 | an operation is open, or this clock is behind the records |
| 4 | records damaged, contradictory or of a newer build |
| 5 | store and copy differ: only the incident is shown |

*Accepted under ANOTHER allowlist* means that somebody replaced the allowlist, which needs a new store: only the old one, in both
places, lets a recorded exit be completed. *ANOTHER policy* means that this program is not the build that accepted the operation: end it with that build.
*The proof is stored* means that only the plan of the named run is needed.

**Before `takeover-start --stops-recorded`** read `launches`, on the host of the guests. It says for each guest whether each listed launch before the last is over. Then the flag is true only if no other one ever ran: an older guard recorded no start.
Of each launch that was started or stopped it says whether it is *over*, by its stop or by the later start in the named audit record, as the broker would find it now. The last launch need not be over. If the command refused with
`no-recorded-stop`, look for the launch that it named: one that is not in the list is not proven. *Over only for a cold start* means that this host started again since: a later start
proves nothing then, and only `--cold` takes it. The broker still asks the inventory and the host, so it can refuse what is *over* here.

**To end it:** `hfs-fence broker-end -store DIR -copy DIR -plans FILE -apply`, as root on f3. **Not run yet, and not without a reviewed run sheet.**
It stops no guest and allows none. It ends what is over, waits up to 120 s for the rest and completes an exit whose proof is stored; meanwhile every start of the three guests is refused.
Run `broker-show` first: where that says *would refuse to start*, this refuses too and changes nothing. An obstacle of one guest is named, and the others are ended. It prints each operation that ended, also beside an error:
if the clock goes back in the wrong moment, one can end UNKNOWN before its 120 s. It exits with 0 if nothing is open and nothing is wrong, else with 1 and the reason. If it says that the clock *may be wrong by* more than the limit, look at `ntpd`: if it runs and has its servers, try again after its next sample, at most some 20 to 40 minutes. No path may
contain the name of a guest. The [plans file](../spec/Takeover/11-broker-process.md#the-broker-process-before-it-is-built) must hold the plan of each recorded exit, and one plan in any case.

`broker-show` can be run at any time, also beside the broker. 4 and 5 are an [incident](#incident) only if `store-check` says so too, [with the broker stopped](../spec/Fence-store.md#reading-beside-the-broker).

## A proof that the first check refuses

The check of a new proof says *the attested tombstone … holds a grant for the later launch …*, or *the end of launch …
was seen at guard revision …, after … grants, and not all from its own on were for it …*. Nothing is
damaged and it is no incident. The proof is about an older launch L, but when L's end was seen, a
later launch M was already allowed, and may have run. That happens when the proof about L was given up, or when a
build from before that rule granted M, and somebody asked about L again.

**No new request and no recorded stop brings a proof about L any more.** The grant of M stands. What proves L over is the
[start of M by the launch guard](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#a-later-start-of-the-guest), if the guard recorded the starts of both in this boot of f3. Else a takeover that needs L's end waits, and what is left is a restart of f3 and `COLD` with
[`host-boot-succession`](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot), which is
built and off; at f3 the owner decides about the volume.

**Do not** stop M to ask about L once more. That brings a signed proof too, but it is refused in the same
way, because M may have run before. If M itself has to be closed, ask for a stop of M: that
proof is good. **To avoid it,** look for open takeovers before you give a proof up.

## Replace the programs

Needed when the helper or a package below `hfs-fence` has changed since the
installation, also before a second attempt with a rebased ON.

Replace every installed copy of `hfs-fence` in this one window. An older one beside a newer broker does not
know its newer records: it calls the store corrupt and refuses all three guests. Before a store is given up as
[damaged](#incident), run `store-check` with the newest build.

As root on f3:

1. No operation is [open](#plans-while-an-operation-is-open), no broker and no
   `hfs-fence launch` runs, all three guests are `Stopped`, no permit file is left.
2. Run the installed `hfs-fence store-check` and keep its output: every line `ok`. Its two
   `program` lines are the old digests; compare them with the noted ones.
3. Keep the old files, and put the new ones beside them before they take the place:

   ```sh
   (set -eu
   b=/var/db/homelabfs-fence/bin
   for f in hfs-fence-host hfs-fence; do
     if [ -e $b/$f.old ] || [ -e $b/$f.new ]; then echo "$b/$f: a replacement began already: stop"; exit 1; fi
   done
   install -o root -g wheel -m 0500 hfs-fence-host.sh $b/hfs-fence-host.new
   install -o root -g wheel -m 0500 hfs-fence.f3 $b/hfs-fence.new
   for f in hfs-fence-host hfs-fence; do cp -p $b/$f $b/$f.old; done
   sync
   for f in hfs-fence-host hfs-fence; do mv $b/$f.new $b/$f; done
   sync)
   ```

4. `store-check` with the new program: both digests are the new ones, every line `ok`.
   If only `hfs-fence.new` is left, step 3 stopped between its two `mv`: the pair does not
   fit, and everything refuses. Do the second one. If `hfs-fence-host.new` is there too, it
   [stopped before the first](#a-replacement-that-stopped-before-its-first-mv).
5. A new helper needs a new `preflight` of all three guests: older enrolments no longer
   match. The allowlist does not name the helper and stays.

**The way back closes** as soon as a broker of the new build wrote a record that the old one does not know, for
example *proof given up*, or an UNKNOWN of a launch that was never revoked. If you do not know whether one
did, run `store-check` directly after the way back: if the old program then says that the store is corrupt or that a
record is of a newer build, nothing is lost. Move the `.old` files to the evidence folder and put the **new** programs in again, from step 1 on. Only `store-check` of
the newest build decides whether a store is damaged.

**Way back,** only if at least one `mv` of step 3 ran; before that the old programs still
stand. Step 1 holds here too. Compare `sha256 -q` of both `.old` files with the digests of
step 2: a copy that was cut short must not be installed. Then, as root on f3:

```sh
(set -eu
o=/var/db/homelabfs-fence/bin
for f in hfs-fence-host hfs-fence; do
  if [ ! -f $o/$f.old ] || [ -L $o/$f.old ]; then echo "$o/$f.old is missing: stop"; exit 1; fi
done
for f in hfs-fence-host hfs-fence; do cp -p $o/$f.old $o/$f.new; cmp $o/$f.old $o/$f.new; done
sync
for f in hfs-fence-host hfs-fence; do mv $o/$f.new $o/$f; done
sync)
```

It may be run again after a break. `store-check` then shows the two old digests and every
line `ok`, unless the way back was closed already (above). Enrolments made with the new helper no longer match. Older ones do, unless f3
or the guest has started again since: then a new `preflight` of all three guests.

After either way move the `.old` files to the run's evidence folder before the next
replacement.

### A replacement that stopped before its first mv

The old programs still stand, but its `.new` files, and `.old` ones if it came that far,
block the next try. They may be cut short, so none of them is used again. First compare
`sha256 -q` of both installed programs with the digests of step 2; if one differs, stop:
this is another case. Set `e` to the run's evidence folder. Then, as root on f3:

```sh
(set -eu
n=/var/db/homelabfs-fence/bin
if [ ! -d "${e:?is the evidence folder}" ]; then echo "$e is no folder: stop"; exit 1; fi
if [ ! -e $n/hfs-fence-host.new ]; then echo "the first mv ran, or nothing began: stop"; exit 1; fi
for f in hfs-fence-host.new hfs-fence.new hfs-fence-host.old hfs-fence.old; do
  if [ -e "$e/$f" ]; then echo "$e/$f is there: stop"; exit 1; fi
done
for f in hfs-fence.new hfs-fence-host.old hfs-fence.old hfs-fence-host.new; do
  if [ -e $n/$f ]; then mv $n/$f "$e/$f"; fi
done
sync)
```

If this script is interrupted, run it again with `e` set to **another, new evidence folder**,
because it stops at what the first run has moved there. Then begin again with step 1.
