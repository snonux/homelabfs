# W3 daemon retention GC (task 105)

> **Summary (not normative; the text below decides).** What: the loop in
> `internal/normalnode` that trims a node's own origin stream, off by default;
> how the daemon uses it for all its streams:
> [daemon wiring](Checkpoints-W3-daemon-wiring.md); part of
> [Checkpoints](Checkpoints.md) (retention, E4, E5). When: before changing
> `internal/normalnode/retention.go`, `retention.GrantFor`,
> `delivery.Sender.Maintain`, `segment.PublishOriginFile`,
> `segment.OriginSource.Reopen` or `Replication.Install`, or before wiring the
> loop into the daemon.
> Sections: one pass, the authority lease, a promise and a pass, own-stream
> evidence, files a trim writes, a torn earlier journal (with the mark of a short own journal, what the emergency tools leave, and the status), what retains, decisions, failures, default path, what a delivery
> pass costs, tests, not done.

2026-12-22. First slice of W3 (recovery split), changed after durability review
rounds 1 and 2 (`REVIEW-105.md`, B1-B4; `REVIEW-105-2.md`, B5, M1-M5). It has only run in unit tests with fake
evidence: no lab run, and no daemon has the lease holder it needs. The authority lease and
the own-stream evidence were added by task fb5 (first slice of W3 slice 2).

## One pass

`ReplicationConfig.Retention` (nil by default) needs `Enabled`, `Delivery` and
`Promises`, and the delivery loop must hold the same stream. The loop shares
that `OriginSource`; nobody may open a second one. Every `Interval` (default
one minute) it:

1. holds the installed authority ("The authority lease"), reads it and its
   install generation, and takes a fresh all-category lease
   (`RetentionLeaser`). The lease carries the evidence gathered under it;
2. verifies the exact closure checkpoint object with `closure.VerifyObject`
   (RC22) against that authority;
3. enters `Sender.Maintain`, which excludes delivery passes, and gets the
   `delivery.Input` that the passes themselves derive from;
4. requires a current launch of every other node of R(v), and that the
   checkpoint names the frame really held at its cut;
5. runs `retention.Calculate`, and `retention.GrantFor` turns the report into
   the eleven E4 floors and the highest sequence that may go: never beyond a
   floor, the safety window, the checkpoint cut or its contiguous archive;
6. has the lease holder verify the archived bytes (`VerifyArchive`);
7. inside `Exclusive` (no other append) runs `retention.Trim` (RC20), then
   `OriginSource.Reopen` if the trim changed anything; the sender rescans from
   the new base.

Trim appends a `SourceRelease` frame and unlinks only once every replica's
durable checkpoint reaches that frame. So the first pass that finds a
releasable prefix normally ends `ErrNotDischarged` and a later one unlinks.
The generation is checked again after the release frame and before the anchor
and the first unlink: a reinstalled authority refuses the pass. Since every
install now waits for the pass, that check is a second guard.

## The authority lease

`authorityLease` (`internal/normalnode/authority_lease.go`) is this node's part
of the E4 lease. A pass holds it from before it reads the authority until after
its last unlink, the reopen and the release of the `RetentionLease`.

- **Who takes it.** `Replication.Install`, so also `Node.InstallAuthority` and
  the startup install; the transition participant's I3, as one change from
  before the install until the replaced A's roles are seeded and INSTALLING is
  reported; and `AttachReads`, which uninstalls the authority when it fails.
- **A change has priority.** It cancels the pass, which stops between two steps
  as on `Close`, and waits until the pass has ended. No pass starts while a
  change waits or runs. The canceled pass reports that the authority is
  changing. A later pass finishes the trim if the installed history still
  allows it; otherwise the partly trimmed journal stays as it is, and it opens.
- **How long a change waits.** For up to **two** delivery passes (`PassTimeout`
  each): the canceled GC pass may be waiting for the sender's lock, and the
  delivery loop can take that lock once more before the GC gets it. Then for the
  file operation or publication in progress, the reopen, which reads every
  retained byte, and `RetentionLease.Release`, at most `ReleaseTimeout`
  (default 10 s) if it honors its context.
- **What has no bound:** a write, sync or read that hangs in the disk, in the
  reopen too, and a call that ignores its context (`Acquire`, `VerifyArchive`,
  `Release`, `Exclusive`). `Install` has no timeout: it waits rather than change
  the authority under a trim. `RetentionObservation.ChangesWaiting` counts the
  changes that wait; one that stays shows the hang.
- **Fencing does not wait.** A promise closes the old authority at once. That
  is why `Retention` without `Promises` refuses the start: without the floor
  only an `Install` ends the old authority, and it would stay permitted for the
  whole wait. A hung pass still delays I3 at this node, and I3 goes to every
  admitted node, so it can hold up a promotion. That costs availability, not
  safety.
- **A canceled wait changes nothing.** I3 ends the wait with its caller's
  context. This holds for the wait only: when a step after the install fails,
  such as seeding the roles, I3 returns an error and keeps no answer, but the
  successor stays installed. A retry repeats the whole I3.
- **No order among waiting changes.** Two that wait for the same pass run in any
  order, whichever was called first. A caller that needs an order must wait for
  the first call to return.
- **A canceled I3 never installs.** I3 waits for the participant's other
  requests, for the pass and for Replication's lock, and looks at its context
  again after each. `Answer` and V1 wait for a running I3, and so for its pass,
  only until their own deadline.
- **A promise ends the authority too, and never waits.** See the next section.
- **Deadlock rule.** A lease holder, `Exclusive` and the archive check run
  inside the pass. They must not install an authority and must honor their
  context.
- **Not covered.** `ExpectIncarnation` outside I3 and the first-seen pin of an
  origin do not change the authority or R(v). `SetDeliveryReplicas` waits for
  the pass through `Maintain`. A transition is in progress elsewhere before I3
  and until V1; that is the RECOVERY category's survey, which nobody supplies.

## A promise and a pass

A node also ends its authority when it accepts a promise: the promise floor
(RC07) then closes it, although it stays installed. Persisting the promise is
the fence, so it must not wait for a pass, for a disk of the pass or for a
leaser. It therefore does not take the lease as an `Install` does. Instead:

- `promise.Store` runs a hook (`OnChange`) after each durable change of a floor
  and before it answers. The hook cancels the running pass and waits for
  nothing. A change that leaves the installed authority open (a promise of
  another closure, a completed startup floor) costs that pass a retry.
- Every pass asks the floor after it took the lease and before it takes any
  evidence, and again in the check before the anchor and the first unlink. A
  closed authority is refused (`authz.Authorizer.Closed`).

So a promise that is answered, hence durable, finds at most one pass, already
canceled. **What that pass may still do:**

1. finish the one file operation it is in: one unlink, one write or one sync;
2. finish the publication it is in: the release frame with the seal of the
   instance that this frame rolls, or the anchor. Cutting it would poison the
   source;
3. remove its own spool file if that publication failed;
4. reopen the source, which reads and syncs but removes nothing, and release
   the `RetentionLease`.

It starts no further unlink and no further publication, and no later pass
starts. A call it already waits in (`Acquire`, `VerifyArchive`, `Exclusive`)
may take its time; nothing is written after it.

**Why that is safe:**

- An unlink in progress removes a frame below a durable RELEASE anchor. The
  stream already starts above it for every reader. All conditions for the
  release held while the authority was open: every replica of R(v) had durably
  discharged it, the archive was verified and every floor allowed it. A promise
  makes none of them untrue; it only ends the right to begin.
- An anchor in progress has passed the same conditions, and removes no file.
- A release frame in progress removes nothing and permits nothing by itself: a
  later trim needs its own lease, authority, floors and discharge.
- What is left half trimmed opens, as after a crash. It is finished only under
  an authority that is open and lists the stream's history.

One consequence is for the close handshake, which no daemon runs yet: that
release frame can become durable after the promise. The frontier in a `CLOSED`
answer must cover it, so whoever wires `fence.Participant` must admit a pass as
one of its operations (`Admit`). Then the answer waits for the pass; the promise
still does not.

## Own-stream evidence

A node reads some frames back only from its own stream, so an archive does not
replace them. The loop pins them there itself, as RECOVERY
(`ownEvidencePins`):

- per foreign stream, the checkpoint that a restarting receiver takes as its
  latest. Without it, a copy that lost frames opens as merely short instead of
  LOST, although their creator may have released them on that checkpoint;
- every retained `ReplicaPolicy` frame, from the first: a chain is verified
  from its first frame, and a checkpoint cannot name a policy yet (RC22);
- the retained snapshot records (kinds 24 to 26, bb5), from the first one on that
  A's record book does not hold durably (qb5). The book saves them after the append
  and keeps a failed save in memory only, so the stream may hold the only durable
  copy. The loop asks the book (`RetentionOptions.Records`, `book.Durable`). The
  book tries a failed save again first, and counts only synced records that are the
  same byte for byte. Without a book to ask, every record stays.

  **A lost book is noticed** (qb5 review, Q1). Before `book.Durable` lets a record go
  it writes the record's hash, synced, into `snapshot-let-go-<volume>.log`. That file
  lies in the storage root beside `origin-v3/`, not in `control_dir` with the book.
  If that write fails, the record stays. A later start finds there what the book must
  hold. A book that is gone, lost its last entry or is an older one then gives
  `book.ErrMissing`: no barrier service opens until the other node of the pair gave the
  record back. As B, such a node answers a fetch or a decision with LOST, because A
  sees only a number of items, and it lets nothing go. A then sends all it has and
  fetches again (hb5 review, F1). B takes that, and says OK only once its book has
  every record of the file. If some are on neither node, both say so and **admission
  of the volume stays closed**. The way out then is the right book file, or a pair with a node
  that has them. Both nodes must know LOST: an older A closes the session on it.

  **The file itself is mended** (F3). A start compares it with the book and the
  streams. A record of this node that the book holds and no stream does was let go, so
  it is noted again if the file lacks it, and the log says so. That is safe: the book has
  it durably. If the write fails, nothing more is let go until it succeeds. A file with
  damage before its last entry refuses the start; with a sound book it may be
  moved away, and the next start writes it again.

  **Not noticed:** both files lost before a start could mend one, or set back together (a
  rollback of a pool with both). And what no file of hashes names: decisions, the pair
  last served, and records of *other* nodes' streams. When a lost book is whole again by
  A's items, one of those that A does not have either is still gone, and nobody says
  which; B's log says only that it may be so.

A quiet foreign stream, or one whose origin left S, would hold the journal from
its last checkpoint on, until appends stop. So the receiver writes such a
checkpoint again near the tail
([rules](Checkpoints-W3-cleanup.md#room-for-receiver-checkpoints)). In the stream of
an earlier lifetime it goes once the present one has a checkpoint as high. For an
origin in S the first `Flush` writes that one. For an origin that left S the receiver
verifies the copy in full and writes it if everything claimed is there (qb5). If the
copy is shorter, damaged or gone, the old checkpoint stays and holds its stream: it is
the only proof of the loss. In the stream of this lifetime, that ends in appends that
stop. `Status` reports LOST or FAILED with Blocked; a human or a resync must settle it. Policy
frames still hold it; see "Not done" 10.

## Files a trim writes

A trim never writes a file in place in the stream directory. The release
frame, the seal of an instance that this frame rolls, and the anchor are each
written to `origin-spool-v3/tmp-<lease uuid>-release` or `-anchor`, synced and
renamed into the stream directory under their usual name without replacing.
Then the stream directory and the spool are both synced
(`segment.PublishOriginFile`). This replaces the RC20 decision "Anchor writes"
(written in place).

- **One fixed spool.** `segment.OriginSpool` (`origin-spool-v3/`) lies beside
  `origin-v3/` and `replica-v3/`, is created by the first publication and is
  not configurable, so it cannot lie inside a stream. Its own name is synced
  before each publication.
- **Every open syncs both.** A rename across directories is durable only once
  both parents are synced; until then a crash may undo it, also after a process
  restart that shows the file. So `OpenRollingOriginSource`, and with it every
  reopen, syncs the stream directory and the spool before it exposes a frame,
  seal or anchor. It fails if either sync fails; a missing spool means that
  nothing was ever renamed. This holds in every lifetime, with `Retention` nil
  too, and before delivery starts, since delivery gets an opened source. No
  ordering property of ZFS is relied on.
- **RC21 amended.** The install-time seal and anchor of a resync
  (`InstallResync`) use this spool instead of the stage directory, which an
  opener cannot know. They had the same gap. A replica copy opens by the same
  code and shares the node's spool; temp names are fresh UUIDs.
- **Names and opener acceptance do not change** in the stream directory. The
  opener still refuses `tmp-*` there, and an empty, short or damaged anchor,
  seal or frame is still `ErrCorrupt`: nothing repairs or ignores one.
- Before the rename a failure (full disk, short write, failed sync) leaves that
  name absent (`segment.ErrNotPublished`): the source stays usable, the spool
  file is removed when possible and the pass is retried. If only the release
  frame failed, the instance it rolled may already be sealed.
- From the rename on, the name holds its complete bytes. A failure there, also
  a rename whose outcome is unknown, poisons the source for the release frame,
  or is settled by the reopen for the anchor. An existing file that differs is
  `ErrCorrupt` and never replaced.
- A crash leaves at most one spool file per publication; nothing reads it, and
  the loop removes a trim's ([W3 cleanup](Checkpoints-W3-cleanup.md)).
- `InspectOriginSource` stays read-only and syncs nothing. What it reports is
  not yet durable evidence, for in-place appends as before.
- The creator's own appends still write in place, so a crash there can leave a
  torn tail, which R17 releases, or an operator ([next section](#a-torn-earlier-journal)).

## A torn earlier journal

Every daemon lifetime writes a journal of its own. A kill or a power cut within its last
write leaves half a frame, or half a seal, at its end. The next lifetime does not open
such a journal for work, so it does not know all of its streams: no trim runs and no cut copy is
set aside, for good. It only [sends](#what-is-whole-is-sent) what is whole. The way out is a command, and nothing does it by itself
(`daemoncli/repair_journal.go`, `journal_witness.go`, `journal_control.go`, `internal/recovery/tornwitness`,
`segment/origin_source_cut_own.go`):

1. Stop replication on **every** node, and leave it stopped until step 4 is done. Never copy files into
   `normal-journal`, from a snapshot either: a frame that was put back by hand hides that the disk lost it.
2. On the node with the torn journal: `homelabfs journal-repair-tail --config FILE
   --disposable-validation`. It names the cut end and prints the exact
   `journal-witness` command. Run that on each other node and bring its output back.
3. The first command again, with `--witness FILE` for each of them. It prints the plan,
   what no check can rule out, and a digest. It has changed nothing.
4. The same with `--confirm DIGEST`. It looks again, and moves the bytes unchanged into
   `origin-v3/torn-evidence/`, with the plan in a `.json` file beside them. If it was
   killed, or the power went, begin again at step 2; that is always safe.

**Why others are asked.** `Append` returns after file and directory are synced, so this
node never took the cut frame n for durable. But the origin sends a frame while its sync
still runs, so another node can have it whole and can have accepted it. And a disk that
lost synced bytes looks the same as a cut write. In both cases n can be acknowledged.

**The rule.** The end is moved only if nothing on any node's disk names frame n of this
journal or a later one. That is wider than R17's rule for a torn tail, which asks for
durable assertions only ([R17](Takeover/02-r17-streams-reconciliation.md)). It counts as
a name: the frame, or any part of it, in a copy or set aside; a reference, a frontier, a
coverage, an acceptance, a floor, a release or a loss record in any whole frame; the
manifests, baselines, claims and archives of closure checkpoints; the snapshot record
book; the promise store; the installed authority; a copy whose anchor starts behind n.
Bytes of an unknown form that have the journal's ID in a place that is not understood count too, and so does a record type that the scan does not know.

**Who is asked.** Every other node of the cluster file, whatever its admission, and of the
installed authority; every origin of a journal that lies, or is named beside this journal,
on this disk or on that of a witness; every node that such a disk shows to have confirmed
the journal; every node that an earlier repair asked, by its note. So a node that was replaced in the cluster file is asked too. The plan says
if no authority is installed.

**What an answer is bound to.** The question has the length and the hash of the cut end
and the *starts* of the origin: the number and the hash of the incarnations in
`control_dir`, one for each start. (They have no order that shows the latest.) After
another cut, or a start of the origin, every older witness is out of date. A witness has the starts of its own node and the time, and the
plan prints both.

**Refused**, always with nothing changed: a finding, which is printed with node, file and
kind; a node that has to be asked without a witness; a witness to another question, out
of date, of another node, cut or changed; a witness that has less of the journal than some
disk shows its node to have confirmed, unless the copy was trimmed; a witness that has less of a journal of
its own node than another disk (a copy is made of synced frames only, so that node lost data), and the same for the origin itself, unless that journal is [marked](#an-own-journal-that-is-short); a
running replication, here or where the witness is made; a file on any of the disks that
cannot be read, decoded or placed, a last frame that is itself cut excepted; a disk, the origin's too, that has
less of *any* journal than its own node confirmed or than its closure checkpoints cover, whether a daemon has seen that or not; a
disk that once lost confirmed frames of any journal while it had this one ([the note](#what-is-whole-is-sent)); a name in
`control_dir` that is on no list of the command; a checkpoint store without the manifest
that `CURRENT` names, or without `CURRENT`; a trimmed
journal whose frames are in no archive on the same disk; a node without the journal
directory; several torn journals at once without `--journal`; every damage that is more
than a cut end, as for a copy
([rules](../design/Core-client-release.md#a-copy-whose-last-frame-was-cut-off)). There
is no option that skips one of these.

### An own journal that is short

(Task cl5, C7; changed after `REVIEW-cl5.md`, K1 to K5.) No node sends an origin its own frames. So a node that lost a frame of an *old* journal of its own stays short of the copies,
and until they let that journal go, perhaps for good, the rule refuses every repair of that node's journals and every repair that asks it
as a witness (`TestRway1cShortForGood`). For the node's *own later* journals the way out is a mark, which the refusal prints. On that node, with replication stopped: `homelabfs journal-repair-tail --config FILE --disposable-validation --mark-lost JOURNAL --ends-at N`.

- **What it does.** It refuses unless the journal is this node's own and its last whole frame is N. Half a frame behind N stays where it is, for good (K2).
  A journal that is gone whole is marked with `--ends-at 0 --stream NAME`, the name as the refusal prints it (K3). It writes [the note of a loss](#what-is-whole-is-sent)
  for *every* journal on the disk, as a daemon does when a copy lost frames, and then, last, `replica-lost-v3/<stream>/short`: N, the time and
  the node's starts. Without that file nothing counts as marked, so a mark that was cut off is made again. **It asks first** (`REVIEW-cl5.md`, L2): without `--no-longer-a-witness` the command checks all of this, writes nothing, and says what the mark ends for good; no disk can see whether the journal is short, so the flag is the operator's word. **A mark that cannot be read** (L3) makes the disk unreadable for every command; the refusal says to move that file out of the journal root, keep it, and make the mark again, which the notes beside it allow; the command that it prints has `--stream NAME`, which the mark takes with any end, so that it also holds for a journal that is gone whole (M3).
- **What a marked disk still proves.** Only this: an *own* journal of that node without a note began after the mark, since a note was written for every journal
  then and only this node makes its own journals, each under a new name. Such a journal can be repaired, with the other nodes as witnesses.
- **What it cannot prove, so does not witness (K1).** The loss can have taken whole copies with their directories, of which nothing is left to note, and replication makes
  them again without a note. So a copy without a note on a marked disk need not be of a journal that began after the mark, and nothing on that disk tells the two apart.
  A disk with a mark, whatever its journals hold now (K5), is therefore **no witness for any journal of another node**, with or without a copy: those repairs
  refuse, and the refusal says that there is no way out. *Not built:* a mark that carries what every other disk held when it was made could prove which journals are younger.
- **A journal that is shorter than its mark** lost more and refuses, until it is marked again. Every journal with a note stays as it is for good.

**Defaults taken** (2026-12-25): the mark is made by hand; a daemon that marks at its open is not built. Two marked nodes are no witnesses for each other, so then no journal of theirs is repaired. Tests: `TestCl5*`, `TestRcl5*`, and all orders of loss, mark, start, catching up, second mark and repair in `TestCl5K1AllOrders`.

### A disk that noted a loss proves, or is no witness

(`REVIEW-cl5.md`, L1 and M1; task cl5-l1, decided 2026-12-25; **OPEN until the cures of M1 and N1 are reviewed**.) The loss that a note stands for can have taken a whole copy with its directory, of which no note could be written: the copy of another node's journal whose last frame this node had synced. Replication makes it again, without a note, and before this rule the repair then set that frame aside. Nothing on the disk tells such a copy from one that was never lost, so the copy has to prove it:

- **The proof.** A whole frame m of the copy, before the cut frame, names a journal of this disk's own node that is on this disk and has no note, and the noting is whole (next point). Such a journal began after every loss that this disk noted (a whole noting has a note for every own journal on the disk, and only this node makes its own journals, each under a new name), and nobody can name it before it began. So frame m and all behind it were written after the loss, and the loss cannot have taken them from this disk. `journal-witness` gives the proof as `younger` and what is wrong with the noting as `incomplete` (format 7), the plan prints the proof. A disk without a note has nothing to prove and is given no proof (M2).
- **The noting is whole** (`REVIEW-cl5.md`, M1, N1 to N3; decided 2026-12-25, not reviewed). Notes are written one by one, so a note that is missing, cut off or lost later, made an old own journal look like a young one. `replica-lost-v3/noted-own` therefore names every own journal of this node that has a note. The order of syncs of one noting, a daemon's or the mark's: (1) the note of each own journal on the disk, first of those that the list does not name and then of those that it names (N1: a listed journal whose note is gone is the only sign of a later loss, and it stays until every journal that could prove falsely has its note), each through a synced temporary file, a rename and the sync of its directory; (2) the same for every copy; (3) `noted-own` with the names it had and every own journal that has a note now, the same way; (4) only then a copy takes a frame, or the mark `short` is written. There is no proof unless that file is whole, each name in it has its note, and each own journal with a note, or with only the directory of one, is in it. Own is every journal in the own tree or of the configured node, for the scan, a start and the mark alike (N3). While a doubt stands, each copy that is opened later repeats the whole noting before it takes a frame, and takes none if that fails (N2). A power cut from the first change of (1) to the end of (3) leaves a noted own journal that the file lacks, or no file: no proof. Before the first change the disk is as it was, and the loss is not noted: after a loss that a checkpoint shows the next start finds it again, after one that only a doubt showed it is a loss without a trace. A noting that fails at its first write without a power cut, as on a full disk, is the second way to the same state: the next start, which can read the store, has forgotten the doubt (`TestRcl5dTheGapThatStays`). This gap stays.
- **A start finishes it.** `receiver.Open` first looks at the notes. Notes without the file (every data directory of a build before this one), a noted own journal that the file lacks, or a name whose note is gone: it notes every journal on the disk and those names, then writes the file. If that fails, or the file cannot be read, the open fails by that name (`ErrNotingUnfinished`, with what to do: move the file out of the journal root, keep it, start again) and this node opens no copy. An unreadable closure store notes all in doubt as before, which ends with the file too. The offline commands write nothing: they refuse such a disk as a witness by name and say to start this build's daemon on that node once and to ask again. No flag takes that. A build before the list does not know the file and gives no witness of a disk that has it, by the file's name.
- **Without a proof** a disk with a note of any journal, a daemon's or the mark's own, is **no witness for a journal of another node**: with a copy or without, and whichever build wrote the notes. The refusal says that there is no way out for this cut end, and that journals written from now on can prove themselves once they name a journal that the noted node begins later. [A marked disk](#an-own-journal-that-is-short) is no witness even with a proof.
- **The price.** Also a note of doubt, after a closure store that could not be read and with nothing lost, ends that node's word for every journal of the others that cannot prove itself (`TestRway1bCostOfOneFailedRead`). Daemons do write the naming frame (a `NormalFrontier` of the other node's new journal; `TestRcl5cRightRepairs`), after some frames, and not always.
- **Not covered,** as for a disk without a note: a loss that left no trace, or that no daemon has seen yet and none of the repair's own checks sees. Tests: `TestCl5L1*`, `TestRcl5bL1_*`, `TestRcl5cM*`, `TestCl5M1*`, `TestNotedOwn*`, `TestRcl5d*`.

### What the emergency tools leave

(Task cl5, C8; decided 2026-12-25, not reviewed.) Two emergency tools change what a disk says about a journal. No command runs them yet;
the rule is here before one does.

- **A resynced copy** begins at an anchor that a checkpoint made, not its origin's frames. It never had the frames before the anchor, so it
  cannot answer for them, and a count of them would call an honest origin short.
- **Whole frames that were set aside** (`origin-v3/divergent-evidence`) were synced on their origin and perhaps sent, and the origin went on
  with other frames under the same numbers. Which of the two a copy or a record names cannot be told by the number.

The repair cannot judge either safely. A disk, the origin's or a witness's, that has one of them for *any* journal is refused, and the refusal
names the journal and the file (a resynced copy of another journal than the one in question makes the disk unreadable, with that reason:
nothing on it has the frames that could have named the cut one). What was set aside stays for good. A resynced copy reads as a trimmed one once a later trim removed its anchor (`CompactAnchors`; by reading): it then counts frames that it never had, which can only refuse more. A rule that takes them needs the tool's own record of what it did. The witness format is 5 since cl5, so that the silence of an older binary, which looks for neither, is not read as "found nothing" (K6).

**A cut last frame of another journal** is no finding, since it was never durable, but for
what its bytes name. Two torn nodes would else refuse each other for good. The witness and the plan list each
with its journal, sequence and record kind.

**Defaults taken** (2026-12-24, reviewed once, the cures of F1 to F9 not yet): both commands need `all_origin_retention`,
so a default configuration knows neither. A finding is final: the command does not fetch
frame n from the node that has it. It does not go through `ReleaseOriginTornTail`, whose
caller must hold a sealed lifetime report; the place of the evidence is the same, so a
restart driver finds it.

**Limits.**

- What was only in the memory of a daemon that has ended is on no disk. If all nodes fail
  at once, a write that was acknowledged from memory alone can be the cut frame. The plan
  prints the frame's operation, if the bytes reach that far, and says so.
- Nothing signs a witness. A disk that was replaced or set back knows nothing and looks
  clean, unless another disk has that node's word on more; the plan prints how far each copy reaches.
- **A peer that ran alone after its witness is not seen.** It can get frame n only from a
  node that has it, and that node's own witness finds it if it is on the disk. The plan
  prints when and after how many starts each was asked.
- **A cut frame says less once it was set aside**, by a repair or by the next open of a copy: it is
  no longer listed, and a coverage whose holder is the origin no longer refuses. It was never durable.
- **If a node ever lost a confirmed frame of any journal while it had this one, this one stays torn for good**, also once
  the frame is back. The same if a node could not read its closure store when its copies were opened. That stops the trims of its own node, not the writes. The other ways out are
  [designed](../design/Core-client-release.md#how-a-loss-ends-way-1-is-built-2-to-4-are-a-proposal), not built.
- The directories of an emergency binding (`all_origin_emergency_control`) are not read. The daemon writes nothing there.
- A node that is gone for good cannot answer, so the torn journals of the others stay
  refused. One that only an earlier authority named, and of which no disk has anything, is not known.
- **A witness needs the archives of what was trimmed.** A node whose own or copied journals
  were trimmed, and that has no archives of them, gives none. Once trims run, that can be most nodes.
- What a checkpoint left unpublished refuses if it has the journal's ID, but for a whole
  manifest, which is read. One start and stop of replication with `all_origin_checkpoints` clears it.
- A file moved within `control_dir`, an old authority for example, refuses until it is
  moved out. Files that the configuration names there are never opened: they can be keys.
- A cut frame of a memory acceptance that names the journal counts as a finding, though
  it may be about an older frame: the part that says which is missing.
- With `all_origin_checkpoints` a baseline that no manifest names, left by a publication
  that was cut off, refuses if it has the journal's ID.
- `journal-repair-tail` refuses bytes of full length that are wrong, zeros among them, on purpose
  (decided 2026-12-25; r15-4d4, Z1), and says in that refusal that the rule to take them is not built (`TestCl5ZerosStayRefused`). On ZFS a power cut does not make a tail of zeros. The new length of a
  file and its bytes change in the same transaction, a transaction group is on the disk whole
  or not at all, and an fsync that was cut off replays a beginning of the intent log. So what
  is left is no file, an empty one, the beginning of the frame, or all of it. This is by
  reasoning, not measured. Zeros at full length mean that the pool did not keep its word: a
  device that lies about a flush, a rewound import, or a copy of a dataset in use. Then
  confirmed frames may be gone too, so a cut would hide a loss.

### What is whole is sent

(Task 9d5, way 1.) A replica that lost confirmed frames can get them back from their origin alone, so the daemon opens a torn earlier journal for reading, up to its last whole frame, and delivers it like
the others (`SharedJournals.Torn`, `segment.OpenCutOwn`). It writes nothing to it, the cut frame or seal stays in its place, and no frame can be appended. The node also reads its own receiver checkpoints
there, to see its own losses. For all else the journal stays unknown: no trim, no release, no cut copy set aside. Any other damage keeps it closed.

**The note of a loss.** The disk that lost frame 5 of one journal can have lost frame 6 of another in the same
moment, and no checkpoint names that one yet. So before a copy that lost confirmed frames takes one again, the receiver writes
`replica-lost-v3/<stream>/lost`, durably, for *every* journal on the disk, its own ones too; if it cannot, the copy takes none until the next round. A start that dies between two notes has no lost frame back, so the
next one finds the loss again. It also does so for frames that only a closure checkpoint covers. If the closure store cannot be read at the open, the read is repeated: five in all, one second apart. If the last one
fails too, a loss is possible and not known, and all journals are noted the same way, with those whose copy is made later in that round. Nothing removes a note. `journal-witness` reports it as `lost` (format 4; one
of an older format, which did not look for all of this, is refused), and the repair of that journal refuses.

**All nodes need this program before one of them sends.** A node with an older one takes the frames back and notes nothing,
and after its update its witness looks clean. No node checks the version of another. So replication stands still on all nodes until each of them has the new program. Nothing runs that way today.

**Defaults taken** (2026-12-24; reviewed twice, the cures of the second look not yet): no key of its own, since a replica takes no frame that it
did not take before and all of it needs `all_origin_retention`, which is off by default. A note counts for its journal, whatever the frame, and has no way to be cleared. An *own* journal that begins after the loss
has none and can be repaired; of another node's journal [the noted disk has to prove](#a-disk-that-noted-a-loss-proves-or-is-no-witness) that the frames in question are younger than its loss.

**Limits.** A frame that somebody puts back into a stopped node's copy by hand, before a daemon saw the loss, leaves no note. A copy that is gone with its
directory, and of which nothing was confirmed, gets none: the node has no word of it. [The rule above](#a-disk-that-noted-a-loss-proves-or-is-no-witness) (L1, M1) is meant to close that; it counts as **OPEN** until the cures of M1 and N1 are reviewed, and the plan says so. A replica with more
than the torn origin has never counts as current, and gets the whole frames once in each session.
*Still open:* if the store cannot be read and the notes cannot be written either, a copy that is made after that writes its own note
alone (four faults at once, `TestRway1bFailedDoubtAndANewCopy`). **The status** (task cl5) says what is marked: `marked_journals` of `replication-lag` has each journal with a note or a [mark](#an-own-journal-that-is-short), the marks first, then the newest, with when (a mark's own time; of a note, when its file was last written) and why (its text, cut). It is read from the disk at each request, and the list is bounded: each journal once for its notes, the other lists of the reply give way before the marks do, and what could not be read is said in `marked_journals_unread` (`TestCl5TheStatusSaysWhatIsMarked`, `TestCl5MarkedLag`, `TestRcl5K4_*`, `TestRcl5K7_*`). *Open, due before an operator or a monitor relies on the list:* without an installed authority `replication-lag` fails and says nothing of the marks.

Tests: `daemoncli/lost_way1_test.go`, `daemoncli/rway1_test.go`, `daemoncli/rway1b_test.go`, `normalnode/rway1_test.go`, `receiver/lostnote_test.go` (a kill at each step, a second loss
during the first), `segment/origin_source_cut_own_test.go`.

## What retains

Each of these keeps every byte, is reported and is retried: no installed authority; no lease; a checkpoint that does not verify; a stream it does not
list; another frame at its cut; a replica of R(v) without a known launch; an offline or lagging replica; a torn earlier journal; any `PinCategories` category, or Checkpoint,
Membership or Replica (removed replicas), not surveyed; a pin or recovery hold; an unresolved grant or an open transaction in the checkpoint; an archive that
starts after the first retained frame, or does not verify; the own-stream evidence above; an authority that is changing; a stream that
already holds 4096 anchors (`retention.ErrAnchors`, before the release frame).

"Current launch" means the launch the delivery loop was given. If a replica
relaunches before `SetDeliveryReplicas`, the old launch's evidence still
counts; the old launch must have discharged the release frame. A relaunch
after that check and before the unlink is not noticed: such a replica needs
the archive or a resync, as it would a moment later.

An offline replica therefore holds the journal without bound. That is the
INCREMENTAL rule; the escape (BASELINE_REQUIRED) comes with resync.

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **No configuration key for `Retention` itself.** `all_origin_retention` turns
  the [daemon wiring](Checkpoints-W3-daemon-wiring.md) on, which trims only with a
  lease holder, and no daemon has one.
- **Every replica is INCREMENTAL**, also under a BASELINE_REQUIRED policy.
- **Any unresolved grant or open transaction blocks the whole stream**, until
  the frames each one needs are derived.
- **No age window.** Instance files carry no time; only `WindowFrames` applies.
- **Own current stream only, with `Retention`.** The catch-up service also trims
  earlier own streams and copies. `Retention` refuses a stream of
  another origin journal than `RetentionOptions.Journal`, which must match
  `RoleConfig.Journal` when role state is on. Without role state the node has
  no second source for that ID and relies on the caller's value.
- **Deviation from E1.** E1 wants the baseline to archive frames 1..N. The loop
  checks the manifest's archive from the first retained frame only (lower ones
  went under an earlier release) and leaves the rest of the chain to
  `VerifyArchive`. The frames left of a partly unlinked instance lie below that
  first frame, so only `VerifyArchive` covers them.
- **A lease must not expire while held.** `RetentionLease` has no expiry or
  loss signal, and the lease is taken before `Maintain` waits for a delivery
  pass. A holder whose lease can lapse must not implement it as it is.
- **`Exclusive` is mandatory.** The release frame takes the next sequence of
  the stream, which an unaware appender would also take.
- **The archive check sits with the lease holder**, which knows where the
  archives are; the loop never assumes that a listed archive is readable.

- **`Install` waits; it is not refused** while a pass runs. A refusal would
  need every caller to retry, and the pass can be stopped at any step.
- **Own-stream evidence is pinned as RECOVERY**, the only calculator category
  besides the surveyed ones that takes a pin.

## Failures

- `Close` stops a trim between two steps, never inside a write. A trim cut by
  `Close`, a failed step or a crash is finished by a later pass or the next
  lifetime, under a fresh lease and all floors (`OriginSource.Remnant` names
  the partly unlinked instance).
- The seal of a partly unlinked instance counts against the instance bound, so
  an append can be refused with `ErrLimit` until the trim is finished, but it
  never pushes the stream past what the opener accepts.
- `Reopen` verifies every retained byte and requires an unchanged tail. If it
  fails (one failed sync is enough), or the release frame's write is
  uncertain, the source refuses all further appends and the loop stops
  (`RetentionObservation.Stopped`). The files still open: a restart goes on
  once it has synced the stream directory and the spool. Until then a frame
  seen in the directory may still vanish in a crash, so nothing delivers it
  earlier; if that sync fails, the source does not open.
- `Close` waits for a reopen in progress. A canceled one would poison a sound
  source.
- Delivery waits during a trim; a pass may hit its deadline once and is
  retried. This replaces the RC20 note that a trim needs a new sender: with
  `Maintain`, sessions and reported checkpoints stay.

## Default path

With `Retention` nil nothing is built, `Node.RetentionObservation` reports
false and no goroutine starts. `Retention` without `Enabled`, without
`Promises`, or without a delivery loop holding the stream, refuses the start.
Default-visible code: a boolean and the anchor bound set when an
`OriginSource` is opened, an uncontended mutex and counter in `Install`,
`AttachReads` and I3, with `Promises` set a hook per floor change that finds no
pass, one attempt to sync `origin-spool-v3/` per open (it
does not exist unless something was published), `Append` calling the same write through a parameter,
the remnant's seal counted before a roll, and `Sender.derive` split in two
(`input`, then `Derive`).

## What a delivery pass costs

A pass derives twice, and each time it once copied every held frame into maps. With
a used-up checkpoint loan (150,000 frames) that took a pass at rest 0.65 s and 636 MB
of allocations, every second (review of sc5, F1). Now the sender keeps each held
stream as a `delivery.Run`: the frames without a gap, about 44 bytes each, with
running sums. `Derive` asks it for single positions only, so a pass at rest costs
the same for any length: 0.05 ms and 11 KB, and the memory that the process takes
after a pass fell from 213 to 11 MB (150,000 frames, both measured side by side on a
busy machine). The loan stays as large as it was.

- **The result is that of the single frames.** `TestRunDerivesAsItsFrames` compares
  the two on random evidence with bases, gaps, conflicts and unknown kinds.
- **Still by single frames, at the old cost:** a stream of which frames come from
  elsewhere too (a peer's checkpoint in a stream that this sender holds), and one with
  a frame that `Derive` rejects. The daemon's sender holds only this node's own streams,
  so neither happens there. `Maintain` also hands over single frames, once per trim.
- **Not cured:** the first pass after a start still reads every frame (16 s for one
  used-up loan; cut after `PassTimeout`, and the next pass goes on), and so do the
  open of the stream and `receiver.Open`.

## Tests

- `internal/normalnode/retention_test.go`: `TestRetention*`, with real
  journals, senders and receivers and a fake lease holder.
- `internal/normalnode/retention_fault_test.go`: one failed step and one `Close`
  at every step of a trim and its reopen, live and with a crash; the anchor and
  instance bounds; each guard on its own.
- `internal/normalnode/retention_authority_test.go`: an `Install` at every step
  of a trim and its reopen, live and with a crash; a successor between two
  unlinks; I3, `Install` and `AttachReads` against the lease.
- `internal/normalnode/authority_wait_test.go`: canceled and late callers, the
  waiting change in the observation, and a `Release` that hangs.
- `internal/normalnode/retention_promise_test.go`: a promise accepted inside
  every step of a trim and its reopen, live and with a crash, and while the
  evidence is gathered; the check before the first unlink on its own.
- `internal/normalnode/retention_own_test.go`: the own-stream evidence, also
  against a real `Receiver`.
- `internal/retention/trim_fault_test.go`: the same for `Trim` alone, for three
  data-loss modes; `TestTrimExposedFilesSurviveCrash` (a restart at every step,
  then a crash) and `TestTrimRenameWithUnknownOutcome`. `TestTrimCrashAtEveryBoundary` crashes at every step.
- `TestRetentionDeliveredReleaseSurvivesCrash` (normalnode): B5 end to end, the
  second lifetime without retention.
  `TestInstallResyncExposedFilesSurviveCrash` and
  `origin_source_publish_test.go` (segment): resync, spool and refusals.
- `internal/retention/grant_test.go`: `TestGrantFor*`.
- `internal/journal/segment/origin_source_reopen_test.go`:
  `TestOriginSourceReopen`.

## Not done

1. Checkpoint producer. The archive with `VerifyArchive`, the baseline artifact
   and capture and publication at A exist, off by default:
   [Checkpoints-W3-producer](Checkpoints-W3-producer.md), and so does a
   `RetentionLeaser` for A's own stream ("The survey" there). Missing are real
   sources for some categories, without which it releases nothing; see "Not
   done" there, also for the limits on the snapshot barrier's pins.
2. Done, except for the lease holder (task gb5): the `replication-serve`
   [wiring](Checkpoints-W3-daemon-wiring.md), with what must come before a lease
   holder and its limits.
3. Resync: a StageRequest/StageChunk transport,
   the `AdvanceResync` driver and the `ReplicaPolicy` chain with its floors.
4. `fsservice` bootstrap from an installed baseline plus suffix.
5. A replica floor in the v1 local trim (`internal/fsservice/trim.go`).
6. Retiring superseded stages, old reclaim intents and spool files: done
   ([W3 cleanup](Checkpoints-W3-cleanup.md)), but nothing in the daemon calls
   the stage part before resync itself is wired.
7. Anchor compaction: done ([rules](Checkpoints-W3-cleanup.md#anchor-compaction)).
   `InstallResync` checks its bounds before it writes (W3 cleanup).
8. Done: room for the release frame, and for receiver checkpoints when several
   own streams are full at once (W3 cleanup).
9. Done: a `Receiver` on a trimmed own stream (W3 cleanup).
10. A checkpoint that names the latest `ReplicaPolicy` frames. Until then
    "Own-stream evidence" keeps them all. Quiet streams' checkpoints are done
    (W3 cleanup).
11. Done (task hc5): N9, N10 and N12 of [W3 cleanup](Checkpoints-W3-cleanup.md), and
    room for a snapshot set.
