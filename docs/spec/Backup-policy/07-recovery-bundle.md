# The recovery bundle, and the files without a volume (nv3)

> **What:** what is kept beside a sealed set, so that a person gets the files back when every host of the volume is lost; and how the daemon forgets a set
> that is kept. Commands `homelabfs snapshot bundle`, `bundle-check`, `files`, `release-request`. **When:** before a set counts as a backup, after a loss
> of all hosts, or when `internal/snapshot/bundle`, `internal/snapshot/writeout` or `internal/daemoncli/snapshotkeep.go` changes. **Sections:** Which way
> back; Keep a set; All hosts are lost; What is checked; Let the daemon forget a set; Decisions; Limits; Where the failures are tested.

Status: implemented 2026-12-31. The commands start no daemon, ask none, and change no set and no volume: `release-request` only writes a file. Shown in VMs with real ZFS, a stock Linux client and a real package: the machine that restored had never known the volume. *Decided under the owner's
standing rule (fail closed, smallest scope); the owner may override.*

## Which way back

| What is left | Way |
|---|---|
| The hosts, a directory of each launch that the active authority names (sequencer and partner), and its content is wrong | [Rollback](../../design/Rollback-in-the-daemon.md#the-commands-in-order) to the set: the volume serves again |
| No host, or no directory of the volume, or the one of the sequencer or the partner is gone and no takeover without that node is possible ([when](../Takeover/24-a-new-disk.md#what-it-does-not-cover)) | `snapshot files`, below: the files in a plain directory. No daemon takes that for a replica. Copy them into a new volume through its mount |

A rollback needs a statement of each old directory that nothing serves from it any more. When all of them are gone nobody can give that, and a volume with
the old name would have no proof. So there is no way from a set alone to the same volume.

## Keep a set

The set is sealed ([06](06-pack-and-seal.md#use)): the directory `SET`, its public key `SIGNER`, the private file `KEY`.
Each `--out` here and below is an absolute path to something that is not there yet, in a directory of mode 0700 that belongs to you: `mkdir -m 700 /somewhere/kept` first.
A refusal of another directory says "owned by daemon uid", also where there is no daemon.

1. Collect the files of each role. `homelabfs snapshot bundle --help` lists them.

   | Role | What |
   |---|---|
   | `package`, `config`, `trust`, `keys`, `runbook` | Always. The package that made the set, with its dependencies; the configuration of each node of each set; CA certificates, public keys and policies; a text on where each private key is and who can get it; this page and what else a person needs who knows nothing |
   | `previous`, `source`, `hosts`, `etcd`, `fence`, `client`, `images`, `oracle` | A file, or a reason why there is none |

   Two files of one role need different names, so copy each node's configuration under the node's name. **Compare the package yourself with the program that runs**: nothing here knows whether it is the right one.

2. `homelabfs snapshot bundle --set-dir SET --file ROLE=PATH ... --without ROLE=REASON ... --key KEY --out BUNDLE`. It prints `sums_sha256`. Several sets may share one bundle.
3. Write down `signer` and `sums_sha256` where neither the volume nor the shelf is, for example on paper.
4. Carry `SET` and `BUNDLE` to a store that lives without the hosts, their pools and this volume. **`SET` has the files in clear.** `KEY` does not go there: who has both can sign another set.
5. There, and again from time to time: `homelabfs snapshot bundle-check --bundle BUNDLE --signer SIGNER --set-dir SET`. It reads every byte of both, also of the parts of a set that no restore needs, and compares them with what arrived when it was sealed.

## All hosts are lost

On any machine that the package runs on (FreeBSD 15, amd64), with room for the files in memory and on disk:

1. Fetch `SET` and `BUNDLE`, and the two texts of step 3.
2. In `BUNDLE`, without any tool of ours: compare the SHA-256 of `SHA256SUMS` with `sums_sha256`, then `sha256sum -c SHA256SUMS`. Both have to pass before the package is installed: the second alone proves nothing, as whoever changed a file could change that list too.
3. `pkg add files/package/NAME.pkg`.
4. `homelabfs snapshot bundle-check --bundle BUNDLE --signer SIGNER --set-dir SET`. If it refuses the set as damaged and there is no other copy, do step 5 all the same: that one needs less of the set, and refuses what it cannot trust.
5. `homelabfs snapshot files --set-dir SET --signer SIGNER --out OUT`. As root also `--owners`, else every file belongs to you and has no special bits.

`OUT` has `files/`; `files.jsonl`, one line for each name with kind, mode, owners, time, size, SHA-256 and links as the volume had them, also where the directory could not
take them; and `about.json`: which set, volume, generation and slot it is. `OUT` and `OUT/files` have mode 0700. With `--owners`, `OUT/files` belongs to the owner of the volume's top directory: before you move it out of `OUT`, look who that is.

**A name that this machine cannot have** ends nothing. FreeBSD takes no link with a text of 1,024 bytes or more, and Linux made them. A file or directory gets another name beside it, `hfs-other-name-N`; such a link is only in the listing, and so is
a further name of a file where hard links are not possible;
the owner 4294967295 is left out, with the special bits. Each such line has `differs` with the reason and, if there is one, `written_as`. If this machine cannot set an owner at all, `--owners` ends with `OUT.part`: all contents and `files.jsonl` are there; do it again without `--owners`.
The command says how many there are and ends with an error, although `OUT` is there and complete.

What clients wrote after the barrier of the set is not in it. Nothing here can say how much that was.

## What is checked

| Claim | How it is known |
|---|---|
| The bundle is the one that was made | The manifest names each file with length and SHA-256; `seal.json` signs its digest with the key of the sets, under a format name of its own. `SIGNER` has to come from your records: the bundle has it too, and that proves nothing |
| Nothing was added | A name in `BUNDLE` that the manifest does not have, a link or a device is refused. A link that leads to `BUNDLE` itself is followed |
| It is whole | Each role has a file or a reason; for each node of each set there is a configuration of that node and volume. `bundle` checks its own result in this way before the directory gets its name |
| It has no private key | Text files with a private key in PEM, of PGP, of age or of `snapshot key` are refused. A program, an archive, or a key in another form is not looked into: **that no secret is in it stays with the person** |
| It belongs to the set | `--set-dir` compares identity and digest of the set |
| The set is a good copy | The volume comes back out of it, as in `rollback-check --content`; and each component is packed again, to nowhere, and compared with the length and SHA-256 in the inventory. The inventory is not signed: the second half finds damage, and not a person who changes a part that no restore reads. `bundle`, `bundle-check` and `release-request` all do both |
| The files are those of the volume | `files` does the first half, compares each content with the digest that the volume had, and reads back what it wrote. Names cannot leave the directory. A run that failed leaves `OUT.part` |

## Let the daemon forget a set

Until somebody sends `backup-release`, the daemon keeps its journals behind the set, and two such sets block every new barrier.

1. Where `SET` is kept: `homelabfs snapshot release-request --mode DISCARD --closure UUID --set UUID --expected-authority-sha256 HASH --set-dir SET --signer SIGNER --out REQUEST`.
   It checks the kept set first, every byte. Without a copy it wants the word `--no-copy`; an `INCOMPLETE` set takes `--outcome INCOMPLETE` and has none.
2. Carry `REQUEST` to the sequencer and give it to the recovery administrator of the [policy](../Administration.md), who is never the daemon's user: `install -o ADMIN -m 600 REQUEST DIRECTORY_OF_ADMIN/`. It has no secret, but else that user cannot read it.
3. There, as that user:
   `homelabfs recovery --socket DIR/recovery.sock --daemon-uid N --request REQUEST`. This needs `all_origin_admin_policy` and `all_origin_admin_recovery_dir`.

**DISCARD, although the set is sealed.** `REPLACE` is the word for a set that is kept: it turns the pins of the capture into pins of a backup, at the same
places. Those can end only by `RETIRE`, which today's daemon always refuses. So a REPLACE frees nothing and cannot be undone. The files need none of these
pins: the archives have them, and a rollback to a kept set works after its DISCARD (`TestASetIsKeptAndTheDaemonForgetsIt`). `--mode REPLACE` can be written and warns in its help.

The holds of ZFS are the operator's and stay until that person lifts them (`zfs release`), after the copy was checked at its place.

## Decisions

| Question | Decision |
|---|---|
| Restore into a directory or a volume? | A directory. A volume needs a formation, and the files go in through its mount as from any client; so nothing new writes into a daemon's directories |
| One key or two? | The key of the sets signs the bundle too: a person has to know one public key. The format names keep the signatures apart |
| Is a role that is missing an error? | Yes, or a reason that is signed too. What a set can do nothing without has no reason |
| Does the bundle hold the set? | No. It names it. They may lie in one place, and one bundle serves several |
| Who may forget a set? | As before: the recovery administrator, by a typed confirmation. The writer puts it into the request, after it read the copy |

## Limits

- What a set can be: one volume, without transactions ([06](06-pack-and-seal.md#limits)). All files go through memory.
- Whether the shelf is a second place, who owns it and how much room it has is not measured. That is a step of [the runbook](../../lab/Runbooks/07-backup-and-restore.md).
- A volume has no special files; access lists and extended attributes are not kept, as the volume has none.
- A name that a file system refuses for reasons of its own, such as `utf8only` of ZFS or letters that it takes for the same, was tried on Linux by its length only.
- `files` sets the time of the last change of the content, no other one. The mode of a link is what the system makes it; the listing has the true one. Files that someone had open and that had no name any more are counted (`open_without_a_name`) and left out.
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
| A key, a package or a configuration is missing; a foreign key; a changed, added or lost file | `TestABundleIsWholeOrNone`, `TestAChangedBundleIsRefused`, `TestWhatMakesNoBundle`, `TestALinkToABundleHidesNothing` (`snapshot/bundle`) |
| A byte of a kept set changed, or a file of it lost, in every component | `TestASetIsKeptAndTheDaemonForgetsIt` |
| Names that lead out of the directory, contents that differ; names that the file system refuses | `TestWhatIsNoVolumeIsRefused`, `TestARefusedNameEndsNothing` (`snapshot/writeout`) |
| All three hosts and etcd are lost; a machine that never knew the volume restores it | `TestLabRecoveryBundleVMs` (`daemoncli`, five VMs) |
