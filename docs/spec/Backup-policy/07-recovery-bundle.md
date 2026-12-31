# The recovery bundle, and the files without a volume (nv3)

> **What:** what is kept beside a sealed set, so that a person gets the files back when every host of the volume is lost; and how the daemon forgets a set
> that is kept. Commands `homelabfs snapshot bundle`, `bundle-check`, `files`, `release-request`. **When:** before a set counts as a backup, after a loss
> of all hosts, or when `internal/snapshot/bundle`, `internal/snapshot/writeout` or `internal/daemoncli/snapshotkeep.go` changes. **Sections:** Which way
> back; Keep a set; All hosts are lost; What is checked; Let the daemon forget a set; Decisions; Limits; Where the failures are tested.

Status: implemented 2026-12-31. The commands start no daemon, ask none, and change no set and no volume: `release-request` only writes a file. *Decided under the owner's
standing rule (fail closed, smallest scope); the owner may override.*

## Which way back

| What is left | Way |
|---|---|
| The hosts and at least two of the volume's directories, and its content is wrong | [Rollback](../../design/Rollback-in-the-daemon.md#the-commands-in-order) to the set: the volume serves again |
| No host, or no directory of the volume | `snapshot files`, below: the files in a plain directory. No daemon takes that for a replica. Copy them into a new volume through its mount |

A rollback needs a statement of each old directory that nothing serves from it any more. When all of them are gone nobody can give that, and a volume with
the old name would have no proof. So there is no way from a set alone to the same volume.

## Keep a set

The set is sealed ([06](06-pack-and-seal.md#use)): the directory `SET`, its public key `SIGNER`, the private file `KEY`.

1. Collect the files of each role. `homelabfs snapshot bundle --help` lists them.

   | Role | What |
   |---|---|
   | `package`, `config`, `trust`, `keys`, `runbook` | Always. The package that made the set, with its dependencies; the configuration of each node of each set; CA certificates, public keys and policies; a text on where each private key is and who can get it; this page and what else a person needs who knows nothing |
   | `previous`, `source`, `hosts`, `etcd`, `fence`, `client`, `images`, `oracle` | A file, or a reason why there is none |

2. `homelabfs snapshot bundle --set-dir SET --file ROLE=PATH ... --without ROLE=REASON ... --key KEY --out BUNDLE`. It prints `bundle_sha256`. Several sets may share one bundle.
3. Write down `signer` and `bundle_sha256` where neither the volume nor the shelf is, for example on paper.
4. Carry `SET` and `BUNDLE` to a store that lives without the hosts, their pools and this volume. **`SET` has the files in clear.** `KEY` goes elsewhere.
5. There, and again from time to time: `homelabfs snapshot bundle-check --bundle BUNDLE --signer SIGNER --set-dir SET`. It reads every byte of both.

## All hosts are lost

On any machine that the package runs on (FreeBSD 15, amd64), with room for the files in memory and on disk:

1. Fetch `SET` and `BUNDLE`, and the two texts of step 3.
2. In `BUNDLE`, without any tool of ours: compare the SHA-256 of `manifest.json` with `bundle_sha256`, then `sha256sum -c SHA256SUMS`. Only now is there a reason to trust the package.
3. `pkg add files/package/NAME.pkg`.
4. `homelabfs snapshot bundle-check --bundle BUNDLE --signer SIGNER --set-dir SET`.
5. `homelabfs snapshot files --set-dir SET --signer SIGNER --out OUT`. As root also `--owners`, else every file belongs to you and has no special bits.

`OUT` has `files/`; `files.jsonl`, one line for each name with kind, mode, owners, time, size, SHA-256 and links as the volume had them, also where the directory could not
take them; and `about.json`: which set, volume, generation and slot it is. `OUT` and `OUT/files` are open to the caller alone.

What clients wrote after the barrier of the set is not in it. Nothing here can say how much that was.

## What is checked

| Claim | How it is known |
|---|---|
| The bundle is the one that was made | The manifest names each file with length and SHA-256; `seal.json` signs its digest with the key of the sets, under a format name of its own. `SIGNER` has to come from your records: the bundle has it too, and that proves nothing |
| Nothing was added | A name in `BUNDLE` that the manifest does not have, a link or a device is refused |
| It is whole | Each role has a file or a reason; for each node of each set there is a configuration of that node and volume. `bundle` checks its own result in this way before the directory gets its name |
| It has no private key | Text files with a private key in PEM, of PGP, of age or of `snapshot key` are refused. A program, an archive, or a key in another form is not looked into: **that no secret is in it stays with the person** |
| It belongs to the set | `--set-dir` reads the set whole, as `rollback-check --content` does, and compares its identity and digest |
| The files are those of the volume | `files` reads the set in the same way, compares each content with the digest that the volume had, and reads back what it wrote. Names cannot leave the directory. A directory of a run that failed is called `OUT.part` |

## Let the daemon forget a set

Until somebody sends `backup-release`, the daemon keeps its journals behind the set, and two such sets block every new barrier.

1. `homelabfs snapshot release-request --mode DISCARD --closure UUID --set UUID --expected-authority-sha256 HASH --set-dir SET --signer SIGNER --out REQUEST`.
   It reads the kept set whole first. Without a copy it wants the word `--no-copy`; an `INCOMPLETE` set takes `--outcome INCOMPLETE` and has none.
2. On the sequencer, as the recovery administrator of the [policy](../Administration.md), who is never the daemon's user:
   `homelabfs recovery --socket DIR/recovery.sock --daemon-uid N --request REQUEST`. This needs `all_origin_admin_policy` and `all_origin_admin_recovery_dir`.

**DISCARD, although the set is sealed.** `REPLACE` is the word for a set that is kept: it turns the pins of the capture into pins of a backup, at the same
places. Those can end only by `RETIRE`, which today's daemon always refuses. So a REPLACE frees nothing and cannot be undone. The files need none of these
pins: the archives have them, and a rollback to a kept set works after its DISCARD (`TestASetIsKeptAndTheDaemonForgetsIt`). `--mode REPLACE` can be written and warns in its help.

The holds of ZFS are the operator's and stay until he or she lifts them (`zfs release`), after the copy was checked at its place.

## Decisions

| Question | Decision |
|---|---|
| Restore into a directory or a volume? | A directory. A volume needs a formation, and the files go in through its mount as from any client; so nothing new writes into a daemon's directories |
| One key or two? | The key of the sets signs the bundle too: a person has to keep one text. The format names keep the signatures apart |
| Is a role that is missing an error? | Yes, or a reason that is signed too. What a set can do nothing without has no reason |
| Does the bundle hold the set? | No. It names it. They may lie in one place, and one bundle serves several |
| Who may forget a set? | As before: the recovery administrator, by a typed confirmation. The writer puts it into the request, after it read the copy |

## Limits

- What a set can be: one volume, without transactions ([06](06-pack-and-seal.md#limits)). All files go through memory.
- Whether the shelf is a second place, who owns it and how much room it has is not measured. That is a step of [the runbook](../../lab/Runbooks/07-backup-and-restore.md).
- Special files are none in a volume; access lists and extended attributes are not kept, as the volume has none.
- `files` gives the time of the last change of the content only. Files that someone had open and that had no name any more are counted (`open_without_a_name`) and left out.
- On Linux `files` works too, but the bundle has the package of FreeBSD. A program for Linux can lie beside it as a second `package`.
- Received streams of ZFS, an outer copy of a VM and the lab's replication are other layers. Nothing here reads or writes them.
- The [table of a complete manifest](01-policy.md#manifest-completeness-and-trust) asks for more than a set of this kind has; those sections still say `"covered": false`. The bundle has the artifacts and the trust.

## Where the failures are tested

All without a live host: models of ZFS and etcd, or damaged copies.

| Failure | Test |
|---|---|
| A barrier cut at every step, or its daemon stops | `TestCrashAtEveryStepBoundary`, `TestCrashDuringRecovery` (`snapshot/barrier`), `TestSnapshotDaemonStopsDuringABarrier` (`daemoncli`) |
| The hold tool fails between two steps, or two run at once | `TestHoldAgainAfterEveryFailure`, `TestReviewStoreTwoRunsAtOnce` (`snapshot/zfshold`) |
| A dataset or snapshot of somebody else | `TestHoldChecksEveryDatasetFirst`, `TestHoldRefusesAForeignSnapshot` (`snapshot/zfshold`) |
| A transfer that failed or brought other bytes | `TestNoSetIsSealedThatIsNotWhole` (`daemoncli`), `TestOnlyWholePapersAndSlips`, `TestAnArchiveStaysInItsDirectory` (`snapshot/setpack`) |
| Pins stay until a release, and go with it | `TestAbortAfterPinnerErrorInstallsPins`, `TestReleaseCrashes` (`snapshot/barrier`), `TestASetIsKeptAndTheDaemonForgetsIt` (`daemoncli`) |
| A key, a package or a configuration is missing; a foreign key; a changed, added or lost file | `TestABundleIsWholeOrNone`, `TestAChangedBundleIsRefused`, `TestWhatMakesNoBundle` (`snapshot/bundle`) |
| Names that lead out of the directory, contents that differ | `TestWhatIsNoVolumeIsRefused` (`snapshot/writeout`) |
| All three hosts and etcd are lost; a machine that never knew the volume restores it | `TestLabRecoveryBundleVMs` (`daemoncli`, five VMs) |
