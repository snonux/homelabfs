# Runbook 07: take a set, keep it apart, and get the files back without the hosts

> **What:** the backup drill of the canary (`nv3`): a snapshot set of a three-node volume with its recovery bundle, kept on another machine; the daemon forgets it; a machine without anything of the volume brings the files back.
> **When:** once three nodes run on real hosts, before `ov3`, `sr3` and `pv3`; for an agent that has only this repository.
> **Sections:** State; What it shows; What you need; Stop rules for these runs; A, take and keep a set; B, the restore without the hosts; C, back to the set; When it fails, and the way back; Evidence and report.
> This summary is not normative; the text below decides, and for the commands [the bundle's page](../../spec/Backup-policy/07-recovery-bundle.md) decides.

Read [01, before every run](01-before-every-run.md) first. It is not repeated here.

## State

**Nothing of it ran on a real host.** In VMs: `TestLabRecoveryBundleVMs` does A and B with three FreeBSD VMs, a Linux client, real ZFS and a fifth VM that knows nothing of the volume. `TestLabRollbackThreeVMs` does C.
Run both first on a machine with KVM, as in [runbook 02, stage 1](02-three-nodes.md#stage-1-the-suites-with-kvm); the head of `tools/cloud/takeover.sh` says how the first one is called.

| Block | What removes it |
|---|---|
| Three nodes on real hosts | Runbook 02, stage 2, is blocked itself. A and B need no more than its three guests with a volume |
| A store apart from the hosts, with an owner and room | Paul names it. A second directory on a host of the volume does not count, and never the received sink of the lab's replication |

## What it shows

That a person with two short texts (`signer` and `sums_sha256`) and two directories gets every file back, by programs of the bundle alone. It does **not** show how old a set may
be, that sets are made on time (nothing makes them by itself), or a set of several volumes, which cannot be packed.

## What you need

- A volume that was formed with these keys, on all three nodes from the first start on: `all_origin_snapshot_holder`, `all_origin_checkpoints` (or `all_origin_transactions` in its place, [the same steps](../../spec/Transactions/24-a-set-with-transactions.md)), `all_origin_admin_policy`, `all_origin_admin_recovery_dir`, and what they need
  ([configuration](../../spec/Configuration.md), [the hold tool](../../spec/Backup-policy/05-hold-tool.md)). The policy names a user for Recovery who is not the daemon's.
- `control_dir`, its `normal-journal` and `volume_dir` each on a dataset of its own, below `POOL/ROLE/hfs-run-K/`. A user other than root needs `zfs allow -u USER snapshot,hold,userprop DATASET`.
- The allowlist of these nine datasets, written by you as [canonical JSON](../../spec/Backup-policy/02-restore-plan-and-barrier.md#dataset-allowlist-schema). No command writes it. `zfs get -Hp -o value guid,encryptionroot DATASET` gives two of the fields.
- The authority's hash: `authority_hash`, as `authority-install`, `authority-first` or, behind a rollback, `rollback-run` printed it last; behind a takeover, that of the successor. A wrong one is refused as `authority-changed`, and nothing happens.
- Room: twice the size of the files where `seal` runs, not on the pool of a daemon; once on the store.
- The package from `deploy/freebsd/build.py`, built from the commit of the daemons that run: `sha256` of its `/usr/local/bin/homelabfs` equals that of the running file.
- Private directories: every `--out` is a new absolute path in a directory of mode 0700 that belongs to who calls. `/root` of FreeBSD may be open to its group, so make one.
- A machine for B: FreeBSD 15, amd64, that never was a host of the volume and has no route to one.

## Stop rules for these runs

Beside those of part 1:

- Synthetic data only. **A set has the files in clear, without the encryption of ZFS.**
- `KEY`, the private file of the signer, is on no host of the volume and in no evidence. `bundle` refuses only the usual forms of keys, and only in text files: look yourself that no key is in the configurations.
- Send no `REPLACE`: it frees nothing and nothing undoes it ([why](../../spec/Backup-policy/07-recovery-bundle.md#let-the-daemon-forget-a-set)).
- Send the `DISCARD` only after `bundle-check --set-dir` passed **on the store**, not on the host.
- `zfs release` and `zfs destroy` only for snapshots with the name `hfs_canary_K_S` of this run, typed out, never `-r`, and only after part B passed.
- If a barrier does not end, do not restart the daemon: `homelabfs snapshot release --config FILE --set SETID --abort` on A, and see that clients write again.

## A. Take and keep a set

1. **The oracle.** On a client: write synthetic files, call `sync`, and write down for each name kind, mode, owner, size, time, link and `sha256sum`. Nobody writes from here until step 3 says `HELD`. A list made while others write is no oracle.
2. **The barrier.** On A: `homelabfs snapshot barrier --config FILE --set SETID --closure UUID --allowlist FILE --plan-sha256 HASH --expected-authority-sha256 HASH`, with a new random UUID as `SETID`.
   Clients wait while it holds. A lets go by itself at the limit (`hold_ms`), and the set is then lost and can be made again under another `SETID`. So prepare step 3 before.
3. **Hold and acknowledge:** the [four steps of the hold tool](../../spec/Backup-policy/05-hold-tool.md#use), on each host, then `hold-ack` on A. `snapshot status` says `RELEASED` and `CAPTURED`. Write down how long clients waited.
4. **Go on writing** on the client. These files must not be in the set.
5. **Pack and seal:** the [four steps](../../spec/Backup-policy/06-pack-and-seal.md#use). `seal` runs best on the store. Remove `PACKS` afterwards.
6. **The bundle:** [keep a set](../../spec/Backup-policy/07-recovery-bundle.md#keep-a-set), steps 1 to 3. `runbook` is that page and this one, `oracle` the list of step 1. Give a true reason for each `--without`; "not needed" is none on a real host.
7. **To the store,** and there `bundle-check` with `--set-dir`. Only now there is a backup.
8. **Let the daemon forget it:** [three steps](../../spec/Backup-policy/07-recovery-bundle.md#let-the-daemon-forget-a-set). `snapshot status` then says `"pinned": false`. Clients must not notice.

## B. The restore without the hosts

For a real answer, somebody does it who did not do A, with the two texts and the two directories and without this repository.

1. Take the set and the bundle from the store to the machine. The daemons may run: what matters is that the machine cannot reach them. If the run allows it, stop them.
2. The [five steps](../../spec/Backup-policy/07-recovery-bundle.md#all-hosts-are-lost), as root with `--owners`. Take the time from the first step to the last.
3. Compare `OUT/files` with the oracle by tools of the system (`find`, `stat`, `sha256`), not by `files.jsonl` alone. Every name is there, and none more. The mode of the top directory differs: it is 0700. If the command said that names differ, look at each `differs` in `files.jsonl`.
4. One wrong try each: another signer, and a copy of the bundle whose package has one byte more. The first is refused by `bundle-check`, the second already by step 2 of that list.

## C. Back to the set

Only if a run wants the volume itself back: the [commands of the rollback](../../design/Rollback-in-the-daemon.md#the-commands-in-order), with `SET` from the store. It gives up what was written since the set, by design; a person types how much. It works after step 8 of A too.
With transactions, each later `homelabfs transaction` needs [`--generation`](../../spec/Transactions/21-the-command.md), and its numbers begin again at 1.

## When it fails, and the way back

| Sign | What to do |
|---|---|
| The barrier ends `ABORTED` or `INCOMPLETE` | Clients write on. Copy `snapshot status`. Only if it says `"pinned": true`, free the set by `release-request --mode DISCARD --outcome INCOMPLETE`, else that is refused as `not-pinned`; the snapshots stay held until you release them. Then again with a new `SETID` |
| A new barrier is refused as over the limit | Two sets are pinned. Step 8 for one that is kept |
| `pack` or `seal` refuses | [Again after a failure](../../spec/Backup-policy/06-pack-and-seal.md#again-after-a-failure). The held snapshots are still there |
| `bundle-check` refuses on the store, or `files` leaves only `OUT.part` | That copy is no good backup. Fetch it again from the host, if the holds are still there. Do not send the `DISCARD`. If it is the only copy: `files` needs less of a set than `bundle-check`, so try it |
| `files` ends with "names could not be made" | `OUT` is complete. Look at `differs` in `files.jsonl` |
| The answer to the `DISCARD` is `release-pending` | Send the same request again |

At the end the snapshots of the set are still held on nine datasets. They cost what changes since. Release them by name after B passed, or say in the report that they stay.

## Evidence and report

As in part 1. Beside it: the outputs of `seal`, `bundle`, `bundle-check` and `files` (they have no secret, but host names in the inventory), how long clients waited in A, the time of B, the sizes, and the two refusals of B 4. **Not** the set, the bundle, or any configuration.
One line in `docs/todo-notes/nv3.md`, one in the table of [the runbooks](../Runbooks.md).
