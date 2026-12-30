# Review of ad5: a restart of the host as the proof of an end

Independent safety review of 2026-12-30 of `host-boot-succession`: commits 6ff1b4630, 22a519d59, 9ca7e07c6, 731b75589, 8bbcdc1d0, b26459c8a and
37543745c, on `ad5-r2` at 3a7d94dac. Report and tests only. Spec: [the host boot route as built](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#the-host-boot-route-as-built).
Tests: `review_ad5_hostboot_test.go` in `internal/fencebroker`, `internal/fencebroker/launchguard` and `internal/recovery/exclusion`. One with `Shows` in
its name passed while its finding was there; the cures below turned them round.

**Verdict: PASS with conditions.** It may merge: no daemon, guard or host uses it, and no broker is given a `Kernel` outside tests. The text of finding 1
is due before the merge. **Its cure is due before the guard or a broker with a `Kernel` runs on a real host:** until then the broker can sign that a guest is over that runs.

## Cures

2026-12-30, on `ad5-wire`; reviewed in [part 2](#part-2-the-cures).

- **1:** both parts. The broker asks the host last, before it signs (`fencebroker.Looker`, `ErrStanding`); a host without that word gets no answer. The permits lie in a tmpfs, and the guard starts
  nothing without one. The walk now has a permit that stays and a start past the guard: with the host's word no lie, with a host that says *all clear* it finds this one. The limit of two stores put back is gone with it.
- **2:** the random ID, `/etc/homelabfs-fence-machine`. **3:** text in part 11; the refusal of `--cold` is open, with finding 7 of T15. **4:** text.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High** (two authorities) | A permit file that the power cut leaves lets the guest start with no guard and no record. The broker then signs that it is over | text: before the merge; cure: before a real host | below |
| 2 | Medium | On FreeBSD the second UUID of the machine is as a rule a copy of the first | text: before the merge; cure: before a second host has this route | below |
| 3 | Low | A node that goes back to an older build calls such a floor lost, not newer | before two builds run beside each other | below |
| 4 | Low, text | "A restart of the kernel ends every guest. That holds for bhyve and KVM" is too short | with 1 | below |

### 1: the permit outlives the power cut

`Guard.Launch` syncs the record, then the permit `permit-NAME`, in the store's directory on the disk, then starts the guest, and takes the permit away once bhyve is
visible. If the host loses its power in between, the permit is there in the next boot. `Fence-store.md` says so itself (*a permit that stays*): the paths are open
again for that guest. A plain `vm start NAME`, with no permit made by hand, brings it up. No start is recorded.

For a recorded stop this is closed: `arm`, `stop` and `observe` of the helper refuse beside a permit. The new route asks no host and looks at no permit. The
newest start in the records is that of the boot before, so all five conditions hold, and the broker signs. The case is not far off: it is the power cut that this route is made for,
at the moment when guests start.

What follows: the guest finds the file with its launch as the last guarded start left it, unless something makes that file anew at a start beside the guard. So its new daemon joins
with the old launch. `C3` takes the answer for every daemon of that launch, the living one too, and orders no stop. With A's guest that is an old sequencer that runs beside a successor.

- `TestReviewHostBootShowsAPermitThatOutlivesThePowerCut`: the real guard, cut at the start. The permit is there, and the broker signs in the next boot.
- `TestReviewHostBootShowsALivingDaemonThatC3CallsOver`: `C3` and `Proofs` have a fence attestation for the daemon that runs. No stop was sent.

The spec lists *the guard is the only way to start a guest: root by hand can start one with old identities*. That reads as if somebody has to forge something. Here nobody does.

**Cure, both parts:**

1. The broker asks the host before it signs a succession, as it does before a stop: no permit of the guest, its configuration closed, and **no process and no vmm context of the guest unless
   its newest recorded start is of the present boot**. The last part is needed: a later `rm` or the next guard takes the permit away while the guest runs on. It also covers a guest whose
   configuration was opened again.
2. The permit goes to a place that is empty after each boot (a memory file system). Alone this is not enough for the opened configuration.

**Text now:** name the permit in the list of what nothing checks, and in the [runbook](../lab/Fence-store.md): after a power cut remove `permit-*` before anybody starts a guest. Today it says so only for `kill -9`.

### 2: the machine

The hash is over `smbios.system.uuid` and `kern.hostuuid`, because *some boards share the first, a disk takes the second along*. But `rc.d/hostid` of FreeBSD (read in `releng/15.0`) **takes
the first for the second**, unless `/etc/hostid` has one already or the first is one of 13 patterns that it knows to be shared. So two boards with one UUID that is not on that list
are one machine here, with no cloned system. If the store is then taken along to the other one, its broker sees *the same machine, another boot* and signs for a guest that runs on the first.
The limit in the spec asks for a cloned system too, so it says too little. `TestReviewHostBootShowsTwoBoardsWithOneFirmwareUUID` shows only that the hash is equal.

One machine with one store, as in the lab, is not touched. The usual shared values are on the list, and then the second UUID is random and does its work.

**Cure:** a random ID of the machine that the installation makes once, on the host's own disk and outside the store, its copy and all that is replicated, as a third part of the hash. **Text now:** drop *to a cloned system*.

### 3: an older build and a floor of form 1

The store is right: kind 11 gives `ErrNewer`. A node's floor is not. A build from before form 1 cannot open the answer (`ErrUnknownVersion` at `OpenRecordedStop`), and `loadGuest` makes that `Damaged`, so
`floor-lost`. That holds the next takeover, which is safe. But the way out of a lost floor is that a person moves the file away and settles, and nothing here is lost. The same build at the other node of
the pair refuses to keep the floor in `C3`, behind the close. By reading; I ran no old build.

**Cure:** say in part 11, at *a lost floor*, that a floor of form 1 needs a build that knows it; and refuse `--cold` for a node that does not say it knows it, with finding 7 of [T15](REVIEW-ad5-t15.md).

### 4: guests that are saved

A guest whose memory is saved to a disk and loaded again in the next boot goes on with its RAM and its old launch. KVM hosts can do that at an orderly shutdown (libvirt's `managedsave`; from
memory, not looked up). bhyve can with a kernel built for snapshots. The permit stops it at f3, and a power cut never saves. The spec names only hosts that *hand running guests over*. Add: *or save them and load them again*.

## The questions

- **A boot ID that is wrong.** *Empty, zero, short, no source:* an error, and the guard starts nothing. *Cached:* no, both sides ask at each call, and the broker refuses if it was started for another boot.
  *Suspend, live migration of the host:* the same ID, so no proof. *A snapshot of a host VM that is loaded:* the ID of its memory comes back, and with it the guests of that boot; a launch of a later boot is then truly over.
  *kexec:* a new kernel, a new ID, and the guests are gone. *Jail:* `kern.hostuuid` can be the jail's own; then it is another machine and no proof. *Container on Linux:* a `boot_id` that is not on procfs is refused; the machine ID is the container's, which matters for tests only.
- **A store that was put back.** random walks of 16 steps, 500 in the test and 6,000 once by hand (starts, starts that fail behind the record, unseen ends, restarts, stops, grants, launches that share an identity), with no floor and an honest inventory.
  With one put back: 27,100 answers, none about a launch that ran. With two: 77 false ones of 27,479, as the spec says. The shortest is a mistake that somebody takes back: put back to before a start, the same launch
  started by its name after a restart, and then the newer store put in again. *Stale copy, lost tail:* no start is known, so no proof. *On another host:* finding 2.
- **The record and the start.** The record is synced first. A crash between them leaves a launch that never ran, and it may start again in the same boot only. An unrecorded start by an older guard: `ErrNotFound`. The one start past the guard that needs no forgery is finding 1.
- **A stop that the power cut** at each of its writes, before and after: behind the restart the operation ends UNKNOWN, and then the restart is the proof. Nothing holds it for good.
- **Older records and builds** never count as an earlier boot: without kind 11 there is no answer. From the first start by a new guard on, every older `hfs-fence` refuses that store (`broker-end`, guard, `broker-show`), stops too, until the new one is installed. The runbook has the way for a newer record.
- **Replay.** The signature covers run, attempt, promise, nonce, launch, views, floor and the form. The node compares with the bytes that it stored. The launch cannot start again in the present boot through the guard.
- **Floor and revision.** A guard of zeros is below every tombstone and never above one; a tombstone that is gone from store and copy is refused by the floor and by the audit. An attestation after such an answer replaces it without its history, as at every rise of the revision before.
- **Without `--cold`** `C3` neither asks for it nor takes it; another trigger for the same attempt is refused by the logs.
- **What was there before.** No golden vector changed, one is new. The bytes of a question, of its log entry and of form 0 are the same, and so is the order of the checks. **One rule did change for everybody with the guard:** behind a restart of the host a standing grant starts nothing, and a fenced guest needs a new one. The spec says so.
- **The two changed tests** are not weaker. `before_run_attack_test.go` still writes the first kind that this build does not know. `paths_test.go` counts nine sources, the five of before and the four `kernel*.go`, and all are in the digest.

## Not checked

The FreeBSD reader on FreeBSD (the author's run is the only one), a real guard, broker, bhyve or power cut, an old build beside a new one, the three-daemon test of the author, and the T14 and T15 code below these commits.

## Part 2: the cures

Second independent review of 2026-12-30: commit 3138909c9, on `ad5-r2` at 5e605ab37. Report and tests only (`review_ad5_hostboot2_test.go` in `internal/fencebroker` and
`internal/fencebroker/sshexec`).

**Verdict: PASS with conditions.** Findings 1 to 4 are cured. I found no way in which the look itself says *nothing runs* or *no permit* where it does not know. One rule beside it is too weak: finding 5.
No broker with a `Kernel` is made outside tests, so nothing of it can act today.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 5 | Low (two authorities, but it needs three things together) | *Unless the guard's last start was in this boot* trusts a record, and a record is no start | text: with the next change of part 4; cure: with the slice that hands the launch to the guest | below |

### 5: a record that no start followed

The guard records first, then makes the permit, then starts. If the newest record is of this boot, `checkGone` lets any process and any context pass (`ours`), as *the guest that is there is the recorded one*. The guard can die
between the record and the permit. Then nothing was started, and the guest still has its old launch. If somebody now opens the configuration, starts it and closes the file again, the guest runs in the launch of the boot
before, and the broker calls that one over. The spec's condition does not cover it: the launch is handed over *before the guard makes the permit*, which is after the record. `hfs-fence launch` without
identities even draws them itself and says them only behind the record, so then nobody can hand them over earlier.

What still stops it: an inventory that says in which launch the guest really is (`ErrCollateral`), and a daemon that finds no launch file, if that file is in memory as the spec wants.
`TestReviewHostBoot2ShowsARecordThatNoStartFollowed` shows both sides.

**Cure:** the host hands the launch over **before the guard records it**, and a guest of a takeover is started with given identities only. *Or:* the guard records a second word once it saw the bhyve, and
only that one makes a guest that is there *ours*. **Text:** say *before the record* in place of *before the guard makes the permit*.

### What I attacked

- **Errors that are swallowed.** Each of the 12 programs that the helper calls failed, at each of its calls in turn, with an unrecorded guest there: an error, or the guest is shown. A missing, double or strange line is an error too.
- **A start within the look.** Permit or open configuration gone again at `vm list`, at `ps` and at `ls /dev/vmm`: seen each time, as `inspect` now has the order of `observe`. That was tested for `observe` only.
- **Other names and states.** *Locked*, *Suspended*, *Bootloader*, the loop of vm-bhyve, `bhyveload`, a start from a descriptor, only a context: none is clear. A guest that root starts under another name with the same disks is not seen; the spec has it, *root by hand*.
- **A start behind the look.** With no permit and a closed file only the guard can start, it needs the store that the broker holds, and it refuses the old launch in this boot. So the age of the signature does not matter.
- **A permit of this boot that is made late, or stays:** it refuses also beside a recorded start. The next guard or a person takes it away.
- **A tmpfs that is not one.** The guard asks the kernel for the type at each start, a nullfs over one is refused, and so is a place that is missing. A permit on the disk *below* the tmpfs is not seen by the look, and counts before the late mount of the
  next boot. The guest that it lets up is seen by its process.
- **The drawn UUID.** Empty, zero, a copy of another one, too long, a link, writable by others: an error, and the guard starts nothing. A lost file stops every start until there is a new one, and then no earlier launch has a proof. The runbook says so.
- **A healthy host that is refused.** After a power cut with nothing up, and beside a guest that the guard started: signed. The old enrolment is enough, since `Look` takes only its identities. Refused, and right: a console or `ssh` that names the guest, Rocky up,
  another helper or guard than the enrolled one. `C3` waits and asks again. No refusal is stored.
- **The changed tests** are not weaker. The two with `Shows` hold the cure now, and the walk still finds the lie if the host is blind.

**Not checked:** all on Linux with stand-ins for the tools of FreeBSD. No real `inspect`, tmpfs, `fstab` line or power cut on FreeBSD; the words about nullfs and the late mount are by reading and from memory. The Go side was vetted for FreeBSD only.
