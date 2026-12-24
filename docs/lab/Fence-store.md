# Fence broker store: installation and incidents (lb5)

Status: **not run**; nothing uses the store yet. For the local orchestrator, as
root on f3. The rules are in [Fence broker store](../spec/Fence-store.md); read
[Lab operations](../Lab-operations.md) first. Never print or copy the private
attestation key.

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
   `guard`, `attest`, `audit` and `key` in the store; `guard` in the copy.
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
6. Run the [preflight](Fence-exercise.md#run) with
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
intended.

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
the same request again, or authorize the same recovery launch again.

**Damaged store or copy.** There is no repair. A new store beside the old
guests would not know which launches were revoked. So:

- keep both datasets and their snapshots;
- start none of the three guests again. One that still runs may keep running; if
  it must go down, shut it down from inside. That is no fence proof;
- the three enrolled guests stay unavailable for this policy;
- a way back is an own slice. The safe direction is new guests with new VM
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
4. In any other case leave it and preserve the state. The guests stay
   unavailable for the policy until then.

## Plans while an operation is open

An open operation blocks every launch of its VM, also of one never guarded. Only
the same request can finish it, and only while its plan is configured. **Keep a
plan configured until its operations are COMPLETED or UNKNOWN.** If it was
removed, put the same plan back and send the same request; nothing else unblocks
the VM.
