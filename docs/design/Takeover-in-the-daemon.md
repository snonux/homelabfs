# Takeover in the real daemon (task ad5)

> **What:** how `replication-serve` gets a new sequencer after A is gone: what exists, one takeover step by step,
> why it loses no acknowledged write, what is refused at first, slices, decisions. Design only; nothing here is built.
> **When:** before work on a transition, a fence request, a restart of A or of all nodes, or slice 6e of `9d5`.
> **Sections:** The short version; What exists; One takeover; Crashes and lost messages; Why it is safe; Restarts;
> Scope of the first version; Slices (with the broker process, step 8 of mb5); Where the specs do not fit together; Open decisions; What was run. This
> summary is not normative; the text below, and above it the safety specs, decide.

2026-12-24, read on main `fd984a34`; corrected after its safety review (PASS with conditions, `REVIEW-ad5-design.md`; F1 to F12 below are its findings). Roles: **A** sequencer, **B** owner partner, **C** the third node, **O** the node
whose client writes. **S** is the set of admitted nodes, all three. A' and B' are the pair of the next authority. Step names
(`D2`, `C3`, …) are those of the [step list](../spec/Takeover/06-rc02-steps-and-partner-trigger.md#transition-step-list-r10).
"Seen" means a test showed it (last section); everything else about the code was read, not run.

## The short version

An operator gives a command on B or C. That daemon reserves the volume in etcd, B and C stop taking anything
under the old authority, and the fence broker on f3 stops A's guest and signs that it did. A's guest then boots once more, only to
read its disk and report. From all three reports the next history follows; B and C both write it to disk, etcd names
the new authority, and B serves. **Without the signed proof, without A's report, or without etcd it waits, with no time limit.**
So the first version survives a crash of A's daemon, and a crash of A's guest only if the guard or the broker recorded that the guest
ended. Otherwise it waits, as it does when A's disk is lost.

## What exists

`replication-serve` links most of these packages. That does not mean that it calls them.

| Part | Where | State |
|---|---|---|
| Steps, log, crash rule of an attempt | `internal/recovery/transition`: `Store.Create/Load`, `Controller.Step/Run`, `StepsFor` | library; the daemon only shows recorded attempts (`Node.AttachTransition`, `AdminTransitions`) |
| `D1` to `D5` | `transition.Discover` (pure). `Discoverer` is an interface | nobody reads the facts |
| `C1` to `C4`, `S1` to `S5`, `L1`, `L2` | interfaces `Closer`, `Surveyor`, `Selector` | only stand-ins of the simulation |
| `M1` to `M4`, `I1` to `I5`, `V1` | `transition.Materialize`, `transition.Install`, `InstallLocal` | library, against interfaces |
| A node's answers | `normalnode.TransitionParticipant` | answers `I3` and `V1`, from RAM; refuses `I2`, `I5`; no daemon path builds it |
| Close machine, serving gate | `internal/recovery/fence`: `Closer`, `Participant`, `ServingGate` | library; its records have no form on disk |
| Promise floor | `internal/recovery/promise.Store` | **wired** with `all_origin_promises`, as a floor when an authority is installed |
| Which history wins | `selection.Select` (pure) | used by simulations, `origintxn`, `emergency/activation`; not for a normal transition |
| Pair, tail, fetch plan | `internal/recovery/promotion`: `Choose`, `PlanTail`, `PlanFetch`, `Serve` | not linked by the daemon |
| All nodes restarted | `internal/recovery/fullrestart.Coordinator` | not linked by the daemon |
| Old A comes back | `internal/recovery/rejoin` | not linked by the daemon |
| Reservation, activation | `coord.Client.Reserve`, `Activate`, `GetActivation` | implemented on etcd; the daemon connects as `coord.Daemon`, which may not write them (`coord.Permissions`) |
| Stop of a guest, with proof | `internal/fencebroker` and `codec`, `filestore`, `sshexec`, `launchguard` | no command runs the broker, `sshexec.New` refuses, the guard is `GUARD=none`; so no proof exists today |
| Restart pass | `normalnode.RunRestart`, `daemoncli/w1restart.go` | wired behind `--restart`: a restarted A or B only reports that it waits; every collaborator refuses |
| Client path, checkpoints, retirement | `9d5` slices 1, 2a, 6a to 6c | wired, off by default |

What is missing, beyond the interfaces above:

1. **No daemon notices that etcd is gone.** Grants are read once, in `promiseStartup`, when an authority is installed.
   Seen: three daemons with `all_origin_client_io` and a real etcd acknowledged 54 writes, each with its read, in the 15 s after etcd
   stopped. No log line, all `Ready`. The rule in force is [P7](../spec/Takeover/08-rc01-close-and-notes.md#detected-versus-fence-completed-records-p7): a node
   gates "at once" on a failed read; [part 09](../spec/Takeover/09-v1-authority-and-fence.md#explicit-serving-authority-no-clock-lease-assumption) too says
   "Stop voluntary serving rather than continue through an etcd outage". **This is a known deviation from P7. It is allowed only until a daemon can reserve
   an attempt (T9).** Until then no second authority can exist, so it loses nothing.
2. **No second authority over data.** `Replication.installChanging` asks `earlier` (6a), also for a transition. Seen: `I3` at C, sent
   to its `TransitionParticipant` over C's own data, is refused ("not installed over what the disk already holds"). And a node
   that a transition installed does not tell A that it looked at its disk (`selfChecked`), so A would grant nothing.
3. **No view for it.** `serveRoles` starts from `EmptyBaseline`; `logicalview.Restore` wants the same authority hash; no function
   takes A's [ledger](Core-client-ledger.md#what-must-stay-and-for-whom) of IDs and objects to another authority.
4. **No messages.** The carrier has no kinds for the steps, and a close reply has no encoding (P6 leaves it to later work).
5. **No sealed report** is made from real journals (`OriginCloseReport`), and no start of a daemon that only reports.
6. **Nobody runs the broker, and no way brings its result to a node** (`mb5`, steps 3, 4 and 5 of its
   [order](../spec/Takeover/09-v1-authority-and-fence.md#broker-state-machine-sn19)).
7. **The first authority is not in etcd** (F3). `authority-install` writes a file; no daemon and no command writes a policy, grant or activation for it. And
   `Reserve` takes its epoch from etcd alone: seen in the review, with policy epoch 1 and an authority file at epoch 7 it gave 2, which the promise refused at `C1`.
8. **Nothing puts a second authority on disk** (F7). `InstallAuthorityFile` refuses to replace, so after a takeover each restart would read the old
   authority. The promise floor refuses that one: safe, but no node would serve again.
9. **Nothing joins the launch that the guard names to the daemon's incarnation** (F4). `hfs-fence launch` prints a random or typed one, the daemon draws its own at
   each start, and the verifier compares the two. So a real proof does not cover the authority's A unless a person typed the right UUID.

## One takeover

The case: one volume, A gone, B and C alive, the operator gives the command on B. B is A', C is B' (B is
[preferred](../spec/Takeover/03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b) if its RAM lasted). The controller is a role of
B's daemon. Before each effect it syncs an INTENT to its own log, after verified evidence a COMPLETE. The key of a request is (attempt,
step, node), so a repeat is the same request.

| # | Steps | Who decides, on what | Written, in this order | What each node may still do |
|---|---|---|---|---|
| 0 | none | B and C lose the session with A. **Nothing follows from it** but that calls fail. A person decides that A is gone | nothing | A, if it lives, goes on with whoever it reaches |
| 1 | `D1`, `D2` | B: authority file, etcd's grant and activation agree; no other live attempt. If etcd has neither grant nor activation, the authority must be the first one, and the policy must be there. The epoch that will be reserved must be above the installed one; else refuse, before `D2` | attempt header and INTENT at B; one etcd transaction: attempt, reservation, reserved epoch and term; COMPLETE after a linearizable read | as before; no node was asked anything |
| 2 | `D3`, `D4`, `D5` | B and C answer | their gate; pending grant and acceptance frames synced; then the answer | B, C: no new request, choice or acceptance is begun. A: as before |
| 3 | `C1`, `C2` | B and C answer `CLOSED(P)` | the exact bytes of P in B's log, before the first send; a repeat sends those bytes (F2). Then the promise P synced at each node, running appends ended, then the answer; close record at B | B, C: refuse every frame of the old authority for good, also after a restart. **From here no write of the old authority can be completed by B or C** |
| 4 | `C3`, `C4` | the broker, on its own observation | request with fixed nonce in the INTENT. One nonce is one operation: after `UNKNOWN` the same attempt may record a new request with a new nonce, then send it (F6). On f3: request, tombstone and its outside copy, ACPI stop, observed exit, signed attestation; close record `FENCED` at B | A: until its guest has ended it may still answer reads from its RAM. So nobody else serves |
| 5 | none in the list; between `C4` and `S1` | operator: a separate authorization for one recovery-only launch | at B: the close record **first**; then the guard's new revision with that launch | A's new launch: reads its disk, writes its report. No role, no client |
| 6 | `S1`, `S2` | each node seals its own journals; A by its new launch, after it synced P | the report in the node's own stream; then every report as forwarded frame at B and C | nothing is served |
| 7 | `S3` to `S5`, `L1`, `L2` | `selection.Select`, a pure function of the reports | the digest of the cut at B | nothing is served |
| 8 | `M1`, `M2`, `M3`, `M4` | `promotion.Choose`; receipts of the exact launches | graph, bytes, results, `NormalRecovery` synced at B, then at C; both build the view and compare digests | nothing is served |
| 9 | `I1`, `I2`, `I3` | B builds the authority with the reserved epoch and term | manifest at B and C; authority and P at every node of S, A's new launch included, on disk, beside the old authority; a restart uses it only if etcd's activation names it (F7), and waits while etcd cannot say | the installed authority gives no right yet |
| 10 | `I4` | etcd, in one transaction against the reservation | `activations/<volume>` and the grant, both naming B's launch. **The commit point** | the old authority is history; nobody serves |
| 11 | `I5`, `V1` | B: every close record, the same manifest, the guard still holds | new front-end generation; `SERVING` | B grants and reads; C's clients are served |
| 12 | the first write | the ordinary rule: grant of B, COMMIT on C's disk, accepted in B's RAM | as in [Core client I/O](Core-client-io.md#a-write-from-the-call-to-the-acknowledgement) | O is C, or A's new launch once it caught up |

**Who writes first.** O = A is not built (`9d5` slice 3), so B, now the sequencer, takes no client calls. The first acknowledged
write comes from C. Until slice 3 the clients of B's guest have to use another node.

**A call that was open when A went away.** Its write is in doubt at the client. It is decided at `L2`: a synced COMMIT at O means it happened,
and its result goes into the new table of answers; an O that sealed without one means it did not, **if**
the seal ends at or above everything that any other node durably knows of O's stream. Otherwise the step waits. A repeat with the same ID then gets that answer.

**What the new view takes over** (this binds slice 6e of `9d5`). The checkpoint at K if one can be read whole, then each frame after K by its own
replay. Before the first new grant, the ID and object of *every* grant after K from every stream and copy, those inside the origins'
fragments (`GrantBytes`) included: reserved if undecided or still to be applied, retired if without effect. If one stream cannot be read to its end, no
grant follows. How far a copy goes is asked with `CatchUp.CopyExtent`: "unknown" makes the step wait, and a number alone never says that a slot was
not written. A's checkpoints are on A's disk only, so without one that B and C hold the replay starts at slot 1. That works while nothing is trimmed, and only up to 4,096
slots, the most that one `NormalRecovery` lists as results.

**The setting of `all_origin_nameless_end`** (C1 of [`tg5`](Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5), `REVIEW-tg5-orphans-build.md`). With this key a file ends with its last name, so the same
claims give other files with and without it. Only a checkpoint (version 4) and a view's own state say which it was; frames, claims, the authority and the promise do not. So before
the first checkpoint, 16 slots or more, no disk says it. Seen: claims made with the key and done again without it gave other files and no error, or `STALE`; made without it and done again
with it, an acknowledged write was refused. `M4` does not notice: B and C with the same wrong key get the same digest. The rule:

- **A takeover is told the setting by something that the old A's side wrote,** never by the key of the node that replays, nor by a default. B and C know it before `C1`.
- **Unknown is a refusal by name,** also where the own key is off: silence is not "off". So is a setting that differs from the key of B or C, or from the checkpoint at K, or two sources that differ.
- **The next authority keeps it.** A takeover never changes it, and the manifest of `I1` carries it.
- It is due before any slice does claims again. Where it is written is decision 15.

**A seal that ends too early** (F1). O's word alone is not enough: a disk that was set back, or lost its synced end, seals less than it once held, in good faith.
Seen in the review: `selection.Select` then answered `NO_EFFECT` for an acknowledged write, even with an input that showed O's stream further on at another node.
So `Select`, with what the adapter (T4) hands it, holds each seal against every durable statement about that stream elsewhere: receiver checkpoints, copies,
`DurableThrough` in choices and results, the slots that A released. If the seal ends below one of them: `QUARANTINED`; if one answers "unknown" or LOST: wait.
If every such trace is gone as well, nobody can notice.

Open after the review of T4 (`REVIEW-ad5-t4.md`; its own numbers, not those above):

| T4 review | What is missing | Due |
|---|---|---|
| F1 | `survey.Seal` takes a journal that the reader did not hand in for one that is empty. The reader must name every own journal, also an empty one; `Seal` then waits if a grant names an own journal that is not listed. An end that the reader leaves out as torn must come as a mark | before the first code that reads a disk for `Seal` (T8) |
| F2 | `origintxn.Recover` leaves out each grant without a choice before `Select`, so an answered commit can be lost without an error. Such a grant must go through `Select` | before anything outside of tests calls `RecoverTransactions`; branch `ad5-origintxn` |
| F3 | After a trim, a frame below the first one left that another disk names makes every restart wait. The last released frame must be handed in and compared there | before the first trim under an authority that may be recovered with this code |

## Crashes and lost messages

The rules for all rows, so that the table only has what differs:

- **A message that is lost or comes twice.** The controller repeats the identical request; the node answers from its stored answer and does nothing twice.
  No reply is uncertainty, never a no. This needs answers *on disk*: today's participant has them in RAM (slice T5).
- **The controller's node (B) crashes.** The log is read again, completed steps are verified again, the open one is asked for by its key. If B was already
  named in the pair (`M1` on), its launch is another now: the attempt cannot go on, and a new attempt supersedes it with a higher epoch. It takes over
  all that is written, except the proof of the stop, which names the old attempt (point 7 below): it waits until the guard's own record of that stop can be used.
- **Etcd is gone.** Steps 1 and 10 wait. The steps between them need no etcd and may go on under the existing reservation. Nothing opens, since `V1` comes after `I4`.
- **Two operators, on B and on C.** `D2` is one transaction: one wins, the other has sent nothing and ends. C may supersede B's attempt only if the
  operator names that attempt and says that B is gone; an attempt is never replaced silently.
- **Etcd was restored from an old copy** (F12). An attempt may then get counters that were used before. Every later step must refuse it: the promise answers `CONFLICT` for equal
  counters with other bytes, `Activate` compares revisions. This was read, not tested; the test is part of T9. A refusal waits for a person.

| # | A crashes | B or C crashes | Etcd gone or its answer lost | Broker gone or its answer unknown |
|---|---|---|---|---|
| 1 | no difference | before the INTENT: nothing happened. After it: read `transitions/<attempt>` | answer lost: read it; ours means done, absent means repeat the same transaction, and after a conflict read the attempt again: each `Reserve` makes fresh configuration UUIDs | not used |
| 2 | no difference | the gate is lost with the RAM, but a restarted node serves nothing. RAM frames that were not flushed are reported as lost, not as absent | not needed | not used |
| 3 | no difference | before P is synced: no close; the old launch then needs its own proof of the stop. After it: P binds the next launch too, but is no close of the old one. If its `CLOSED(P)` did not reach B's log, the old launch needs its own proof (F8) | not needed | not used |
| 4 | a crash that nobody watched is **no** proof. The broker must have seen the exit, and it watches a guest only during an operation of its own (F9). Way out today: a restart of the host (`COLD`) | C: no difference. B: the same nonce only asks for the state of that operation | not needed | `WAITING(close:A)`. The same nonce only asks for the state of that operation. `UNKNOWN` stays `UNKNOWN`; a new nonce is a new stop. A timeout, silence, a failed ping or `vm list` closes nothing. f3 gone: waits |
| 5 | the recovery launch died: another authorization, another launch | B: is the close record on disk? If not, no launch may be authorized | not needed | the launch is not permitted; waits |
| 6 | before its report is at B and C: again as 5. After it: the report counts | its new launch reads its own disk and reports; RAM is reported as lost | not needed | not used |
| 7 | no difference | computed again from the same frames, same result | not needed | not used |
| 8 | no difference | B or C: new launch, so a new attempt. Synced frames stay and are found again | not needed | not used |
| 9 | `I3` waits for A's launch: today's rule wants every node of S (decision 4) | as 8 | not needed | not used |
| 10 | no difference | B: read the activation. Ours: B's old launch was the sequencer, so this is row 11: a new loss of A, with a proof for B's guest. Until T14 it waits (F10) | answer lost: read it, never assume. Not ours: repeat; another's: ours is over | not used |
| 11 | no difference | B: it is A now, so this is a new loss of A and the next takeover, which is T14; until then the volume waits. C: loss of the partner, or of an origin | with the etcd gate on, B gates itself | guard cannot be read: `V1` waits |
| 12 | no difference | O's COMMIT decides, as in every write | as 11 | not needed |

A second failure while A is still gone (B or C lost for good) leaves no pair: `WAITING(partner-unavailable)`. There is no mode with one node here; that is
[emergency mode](../Emergency-mode.md), a separate thing.

## Why it is safe

**No acknowledged write is lost.** A client got its answer only after O had synced COMMIT, fragment and result. O is in S. Selection needs the sealed
report of every node of S, made after that node refuses the old authority, so no COMMIT is added after it. `Select` adopts each durable COMMIT. "No effect" is allowed only
where O itself sealed that there is none **and** that seal ends at or above everything that any other node durably knows of O's stream; otherwise the step waits.
A synced frame that its own disk lost is noticed only if another node still holds a trace of it. The result is on two disks before anyone may serve it.
A write of A's own clients would also need what B holds in RAM (`D4`, `PlanTail`); as long as slice 3 of `9d5` is open there is none.

**Never two authorities.** Three locks, each enough against a different mistake:
etcd lets one attempt activate; B and C hold P, so A finds no partner for a write even when it lives; the attested stop ends A's reads, which
nothing else ends. The first two do not replace the third.

**No stale read.** A read is served by A alone, or for another node on a cut that A grants. A's guest has ended, with its kernel caches, before `V1`; B serves only
the view that includes the whole selected cut.

| Invariant | Kept by | Shown by a simulation or model | Not shown |
|---|---|---|---|
| N1 No node is asked anything before the reservation | `D2` before `D3` | R10: crash at each of the 104 controller points | with real etcd |
| N2 A promise is on disk before its `CLOSED` | `promise.Store`, `fence.Participant` | F01 `ack-without-persist`, F02 | over the carrier |
| N3 A close is a positive answer or a verified proof, never time | `Closer`, broker | F01, F02 (`skip-fence`, `resume-without-fence` fail as they must), TLA `NegativeFence` | the real broker: the stop is simulated in all of them |
| N4 A fence gives no data and no frontier | `S1`, `Select` | R09, unit tests of `selection` | reports from real journals: the simulation reads the disks itself |
| N5 A durable COMMIT is never dropped | the check of each seal against the other nodes (T4), then `Select` | R10 and R01 over six states of the last slot; TLA `AllOriginRecovery*` | wrong bytes at `M2`: R10 says that it would not notice a wrong digest there. A disk that lost its synced end (F1) |
| N6 Two disks before activation | `M2`, `M3` before `I4` | R01, R04 (negative: lagging A') | through receiver and segments |
| N7 One activation, on the reservation | `coord.Activate` | R10 (blind repeat is caught), memory backend | etcd killed around the transaction |
| N8 Nobody serves before `I4` and all close records | `ServingGate`, readiness gate | F01, F04, R10 | in the daemon: nothing reports `SERVING` today |
| N9 No ID or object is given twice | ledger entered before the first grant | nothing: the simulation has no ledger | all of it |
| N10 An old launch never comes back with rights | guard, P, incarnations | R07, F02 `revive-incarnation` | a real second boot under the guard |

So the simulations carry the order of the steps and the choice of history. They carry nothing about bytes, messages, the view, the ledger, or a real stop. They have no writes after a takeover
beyond the harness's own, and R07 says so. The TLA runs of 2026-12-12 used an unpinned TLC and are
[development evidence](../../spec/tla/AllOrigin-results.md).

## Restarts

A restart of A is no special case. It is the same takeover, only the disk is there at once. All three nodes: the same again, with the trigger `COLD`.

| What restarts | Path | Fence |
|---|---|---|
| C, while A runs on | no takeover: A confirms that the old launch is revoked, C catches up ([R17](../spec/Takeover/01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12)) | none; needs the four facts of `lifetime-exclusion` |
| B, while A runs on | `PARTNER`, 23 steps. A goes on serving C | none: A itself revokes the old B |
| A's daemon alone, its guest runs on | `SEQUENCER`. A is not A' again; it may become B' | **needed.** The new daemon's word is no proof, and `lifetime-exclusion` needs a revocation by the sequencer; the promises of B and C may serve as that revocation; until T2 has settled it, the stop is needed |
| A's guest | the same | the guard's record that the old launch ended (`guard-recorded-stop`) will do; no further stop. It exists only for a stop that the broker itself saw (F9); else wait, or `COLD` |
| All three guests, or f3 | `COLD`, 26 steps. Pair by the longest verified copy | no stop, but a proof for all three old launches: `guard-recorded-stop` or `host-boot-succession` |
| All three daemons, guests run on | `COLD` | no route fits. The operator stops the guests in order under the guard; then the row above |

**Without a fence** can be done: refuse, report and show the evidence; reserve in etcd; close B and C; seal and gather the reports of living nodes; replace B; take back C.
Seen: a restarted C or B installs the *same* authority over its own data while A runs on, and B wrote on while C was away
(`TestSameAuthorityAfterARestart`). The restarted node itself then waits for a transition.

**Never without it:** activate a successor for a lost A; open its reads; boot A's guest again outside the guard; install a new authority over data; take
"A does not answer", an elapsed time, an etcd lease or the operator's word for the stop. There is no `--force`.

## Scope of the first version

In it: one volume, three nodes that are all in S and hold copies, the enrolled guests `hfs-test0` to `hfs-test2`, disposable data, trigger `SEQUENCER`, then `COLD`; started by
`homelabfs takeover-start` over the admin socket of B or C, behind the key `all_origin_takeover` (needs client I/O, checkpoints, retirement, promises, readiness, admin, and
its own etcd certificate with the controller's rights).

Refused, each by name and before anything is written if it can be known then:

- the command on A, on a node outside S, or without the operator naming volume, lost node and the hash of the old authority;
- more than one volume in the closure, an unknown dependency, a transaction, a snapshot holder, an emergency or a `loss_hold`;
- a mounted front end (FUSE or NFS) in the closure: its close is slice 5 and 7 of `9d5`;
- no broker, no enrolled guest, or a proof that does not verify;
- A's disk gone: `WAITING(report:A)`, for good. The way out is a separate [accept-loss](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md#accept-loss-command), which the daemon refuses today;
- an authority that is not the first one while etcd has no grant or activation for it, or an epoch in etcd that is not above the installed one (F3);
- the setting of `all_origin_nameless_end` is unknown, or another than the key of B or C: `REFUSED(all_origin_nameless_end)`, before `C1`;
- more than 4,096 slots after the last checkpoint that can be used;
- a preferred A', a changed set of nodes, a way back to the old A. A comes back as a replica only.

What only A's journals show (a transaction, too many slots) is found at `S1`, when the volume is already closed. Then it waits for good. So everything that B and C can know, the
broker and the guard included, is checked before `C1`: also the slots that B and C themselves know.

Later: `PARTNER`, more volumes, then the **automatic** start. It is the same attempt with another caller. It may decide only *when to ask*, never what
counts as proof, and it needs lab evidence of the operator's version first.

## Slices

Each is one branch and one review, off by default. "Now" means that it can start beside the open work on `9d5`, `hb5`, `mb5` and `r15`.

| # | Content | Depends on | Start | Proof |
|---|---|---|---|---|
| T1 | The daemon reads its grant and activation regularly; a failure or another authority goes to log and status. **It gates nothing yet** | nothing | built on `ad5-etcd-watch`, in review | loopback: etcd stopped, slow, back; a higher epoch |
| T2 | Spec text for the ten points of the next section, F4 and F5 among them, and the rules of F2 (bytes of P first) and F6 (one nonce, one operation), with an independent safety review | nothing | now | review; simulation of F01 step 8 with the real `fencebroker` guard |
| T3 | `takeover-plan`, read only: `Discoverer` for `D1`, and a list of what would block, the check of F3 and the slots that B and C know included | nothing | now | loopback, with each refusal; no file and no key changes |
| T4 | Pure adapter: frames of real journals to sealed reports and `selection.Input`; `L1`, `L2`; **the check of F1, without which it is not done** | T2 for the report's promise and F1; `hb5` for a torn or lost end | now, as a library, the parts that need neither | O's synced end cut off, with a trace at each kind of place: waits; journals of three loopback daemons, killed in the six states of R10; same cut as the simulation. **Built as a library** (`recovery/survey`, 2026-12-24): reports, `L1`, `L2`, the check of F1. Open: reading a real disk and its marks (`hb5`), a journal that was trimmed, the loopback daemons |
| T5 | Stored answers of a participant; `D3`, `D4`, `C1`, `C2` over `fence.Participant`; the record codecs | T2 | now for store and codecs | crash before and after each sync; F01, F02 with this code |
| T6 | The messages on the carrier, offered by nobody without the key, and the recovery-only session | T5; after `r15`'s new kinds | after r15 | lost, doubled, late; mixed versions |
| T7 | A view for another authority: baseline or slot 1, replay, ledger, answers, floor (`6e`, first half); **the setting of `all_origin_nameless_end` from the old authority, without which it is not done** | [conditions](Core-client-release.md#before-6e-before-a-recovery-that-asks-or-before-a-trim) 2, 3, 6 (built) and 7 | now, as a library | seeded model: kill at every step, then no ID twice and every acknowledged write there; claims of each setting with the other, and with none: refused, before and after the first checkpoint |
| T8 | Start for a report only: seal and append at A, forward at B and C (`S1`, `S2`) | T4 to T6; `hb5` for torn ends | then | loopback; FreeBSD VM: power cut below the stream |
| T17 | The first authority in etcd: an operator's command writes policy, grant and activation for exactly the installed file (F3); refuses if etcd has other ones | T2 | before T9 | a lost answer, a repeat, two different files; then `Reserve` gives an epoch above the file's |
| T9 | `takeover-start` up to `D2` and `D5`, with its own etcd rights | T3, T17; outside a test T13 | then | etcd restored from an old copy: refused before anything opens (F12); two commands at once; etcd killed around the transaction |
| T10 | `C3`: ask for the stop, fetch and verify the proof, keep the close record; [duties 1 to 6](#what-the-node-owes-the-brokers-answers) | `mb5` steps 3 to 5; T2 for F4 to F6 | after them | fake broker: a second attempt after the stop, unknown, late, wrong launch, old revision; FreeBSD VM for the exit |
| T11 | `M1` to `M4` through receiver and segments | T4, T7, T8 | then | kill at each sync; another byte in one copy is found (N5) |
| T18 | The successor authority on disk (F7): written beside the old one and synced at `I3`; a start uses it only if etcd's activation names it, else it keeps the old one, which the promise floor refuses, and waits | T2 | before T12, as a library | kill before and after each sync, and between `I3` and `I4`; etcd gone at the restart; the activation names a third one |
| T12 | `I1` to `I5`, `V1` in one piece: 6a lets exactly the attempt's successor through, the node says that it looked, B starts from the view (`6e`, second half); [duties 1 to 7](#what-the-node-owes-the-brokers-answers) | T10, T11, T18 | last | **three daemons: write, kill A, take over, read all, write.** R10 with the real participants |
| T13 | The etcd gate closes at once (P7), and opens again by its three conditions; **the controller that records the withdrawal in normal operation** (F11), without which a short etcd outage closes the volume for good | T1 | before a daemon that can reserve an attempt runs outside a test | F04 with real daemons; a short outage ends open again |
| T14 | A returns as replica; writes after a takeover; a second takeover | T12, `internal/recovery/rejoin` | then | the open part of R07 |
| T15 | `COLD` | T12 | then | R09, all orders of restart |
| T16 | Lab: stop of A's guest, of all guests; a hung guest must block | T14, T15; `mb5` step 6, a lab window | last | rows F01, F02, F04, R01, R09 of the [test matrix](../Integration-tests.md) |

T12 may only be merged with a fake broker that a test build alone can choose. In a daemon the missing proof is a wait, whatever the keys say.
T1 to T5 and T7 change no running path; T7 touches `logicalview` and needs to be agreed with whoever works on `9d5`.

### What the node owes the broker's answers

For T10 and T12. The broker can show that a launch ended, but some of the safety lies with the node that asks, and **no code enforces it yet**.
What the answer means is in [Recorded stop](../spec/Fence-store.md#recorded-stop); the check is `codec.VerifyRecordedStop`, the question `codec.StopQuestion`.

1. **A nonce is used once.** 32 bytes from the system's random source, new for every question, also after a restart, a timeout or a refusal. Never derived from the attempt, a counter or a clock.
2. **The question comes first on disk.** Run, attempt, digest of its promise, launch, views, floor and nonce are synced before the question is sent. An answer without such an open record is dropped.
3. **One answer to a question.** That it is answered is synced together with the answer, before anything relies on it. The same answer again proves nothing new.
4. **The floor is kept** for each guest: the **one** last thing accepted about it, as a whole. Of an answer that is its guard and its history, of a first proof its guard and no history; `Floor` of either makes it, and parts of two are never put together. It is replaced only by something of a higher revision, or by an answer of the same revision with a longer history. Synced before anything relies on it, kept across attempts, and sent with the next question. Without it a broker whose store *and* copy were both put back goes unseen.
5. **A lost floor is said.** A node that cannot read its floor, or has a new disk, waits and says why; it does not begin again at zero. Zero is right only for a guest of which no node ever accepted a proof. How it may take the floor from the others is open, and T10's to settle.
6. **What it asks is its own:** allowlist, guest launch and the views it means to close come from its own configuration, inventory and log, never from the answer or from whoever brought it. It takes over no attestation of an earlier attempt. For a daemon launch it needs the join record too. A refusal, silence or an old answer is a wait, not a proof.
7. **Asked again at the end** (T12). Between `I4` and `V1` a new question with a new nonce, checked against the floor: the answer from `C3` only says how it was then. This is the re-check of `I5` for a guest that had a recovery launch; the strict proof does not verify any more ([point 1](#where-the-specs-do-not-fit-together)).

A test for each belongs to the slice: the same nonce twice, a kill before and after each sync, an answer kept from another attempt, a lower revision, the same revision with another digest, a longer history without the floor, a view too many or too few, a first proof after an answer, a lost floor.

### The broker process, before it is built

Step 8 of [mb5](../spec/Takeover/09-v1-authority-and-fence.md#broker-state-machine-sn19). **Proposal of 2026-12-24, its three open points decided below; nothing of it is built.**
While it holds the store no guest starts ([limits](../spec/Fence-store.md#limits)). So it is a command that ends, not a service: one operation per run.

**At its start,** in this order. Until step 4 it takes no lock, reads no key and writes nothing, so a wait costs nothing: guests start,
and the [120 s of a recorded exit](../spec/Fence-store.md#looks-and-ends) do not run yet, because they count from `New`.

1. **Clock.** It must be synchronized by the kernel's own word, and not be earlier than the newest time in the records. Else it refuses.
   A clock that is behind makes one refusal final (`TestAClockThatIsBehindMakesOneRefusalFinal`). If the
   records are ahead because the clock was wrong when they were written, a flag says so; the operations begun then end at once. *To be shown on f3:* that FreeBSD's kernel says it reliably.
2. **Store,** read without a lock by `filestore.Read` and `CheckRecords`, never through a `Broker`, which would write an incident. Damage or a newer build's record: it refuses
   and names it. Damage counts only if it is still there [with the broker stopped](../spec/Fence-store.md#reading-beside-the-broker). Required are the plans of the **recorded exits** only: every other operation ends
   without its plan. `New` wants one plan at least, so the plans file must hold one, of any approved run.
3. **Inventory and Authorizer,** only if a recorded exit is open or a request is to be submitted: both must answer, and the inventory must be of that run.
   It waits, says for what, and ends when the operator ends it. A readable document can still refuse the request; the 120 s are for that.
   To end an exit whose documents never come back, the operator says so with a flag of its own; it then ends UNKNOWN after its 120 s.
   The flag does not help if the exit's **plan** is lost: nothing ends that exit, and its guest stays blocked until the same plan is back.
4. **Lock,** then step 2 again under it, because the store may have changed, and **once more the look for a recorded exit**. If there is one that step 3 did not
   wait for, it gives the lock back and begins again at step 3 (the first slice refuses): `New` would start its 120 s. Only then key, `New` and `EndExpired`, before anything else.

After that it submits its one request, if it has one, and calls `EndExpired` every 10 s while an operation is open that it can end. On `ErrOpen` it sends the same bytes again, at the same pace.
It ends when nothing is open **that it can end**, releases the lock and names what stays: records that contradict each other never close, and holding the store beside them would keep all three guests down. If it is killed, the next run goes on; until then every launch of that guest stays refused.

**Who may call it:** root on f3, by hand, on the command line. No socket, no network, no node, no daemon in a guest, no timer and no start script of f3. The
request, the plan and the enrolment are files that the operator names; how they travel from the controller is step 7 and open. The command line must not name a
guest: the helper would count the process as that guest, and no exit could be proven. A second run is refused by the lock.

**What it refuses,** besides what the broker refuses already:

- any start that fails step 1, 2 or 4;
- a new request while an operation of any guest is open: that one is ended first;
- a new request while the [launch guard](../spec/Fence-store.md#closing-the-open-paths) is not closed for every enrolled guest. Without 5c it can only refuse;
- a plan or request with a role, view or guest that the inventory does not show, and an Authorizer that is missing. Today there is none, so it can submit nothing;
- to print or copy the key, to repair the store, to retry with other bytes, and to stop by any way but the graceful one.

Recovery grants, `GiveUpProof` and `RecordedStop` are commands of their own, later; each needs a review.

**First slice, without any power action:** `hfs-fence broker-end -store DIR -copy DIR -plans FILE [-apply]`, off by default like every command here.

- Without `-apply` it only shows: it looks at the points of steps 1 to 3 once, **never waits and never refuses for the clock**, and prints each open operation, its step, the time left, what
  a run would do and what it would wait for or refuse. It takes no lock, makes no `Broker` and never opens the key.
- With `-apply` it does steps 1, 2 and 4 and calls `EndExpired` until nothing is open that it can end. It ends what is over without a recorded exit. **At a recorded
  exit it refuses to start**, before step 3 and again under the lock, because no Authorizer exists that could say yes, and a run would lose its proof. So it never waits.
- That refusal is a dead end on purpose: the exit stays, and what is over for the other guests is not ended either. Nothing is lost, and without `Submit` no exit can arise.
  **So the Authorizer and the flag of step 3 must be built before `Submit`.**
- Its `Executor` answers an error to `Stop` and `Observe`, and the command never makes the one of the local helper. It has no `Submit`, no grant and no request file.
- Tests, with fakes and real files: no call reaches the executor at any step of any operation; without `-apply` not one byte or time of the store changes, the access time apart; a clock not
  synchronized, behind the records, or set back during the run; a kill at each write; two runs at once; a guard that waits meanwhile; a recorded exit, also one that
  comes between step 2 and the lock, is still there afterwards; a lost plan; records that contradict each other.
- It proves the start, the lock and the end of a run. It proves nothing about a stop. Next come the Authorizer and the flag, then `Submit` over a fake helper; a real stop only after 5c, in a lab window.

**Decided 2026-12-24 by the owner:** (a) no service and no start at boot, so after a reboot of f3 a person has to run it before a guest with an
open operation starts; (b) how long to wait in step 3: without limit; (c) a clock that the kernel does not call synchronized: refuse, with no flag for that. The price:
without a time source on f3 a guest with an open operation stays down.

## Where the specs do not fit together

Ten points. None is resolved here. Until T2 is reviewed the strict reading holds, and with it the takeover waits.

1. **The guard after A's recovery launch.** [`I5`](../spec/Takeover/06-rc02-steps-and-partner-trigger.md#transition-step-list-r10) wants a "Current attestation re-check", and a restarted controller verifies `C3` again.
   But `S1` needs A's recovery launch, and [part 09, "Rejoin inhibition"](../spec/Takeover/09-v1-authority-and-fence.md#broker-state-machine-sn19) says that it "increments the revision, so attestations bound to the earlier revision stop
   verifying". The broker's own test shows exactly that (`codec.ErrGuard`). So a takeover with a report from A could never reach `V1`. Simulations miss it, as they do not use `fencebroker`.
2. **What the promise lists at `C1`.** `TransitionPromise.Exclusions` has at least one entry, but `C1` comes before any close. [Part 06, "Open after RC02"](../spec/Takeover/06-rc02-steps-and-partner-trigger.md#open-after-rc02)
   leaves it to RC01, and RC01 ([part 07](../spec/Takeover/07-rc09-rc12-rc01-promise-store.md), [part 08](../spec/Takeover/08-rc01-close-and-notes.md)) does not say.
3. **Exclusion of nodes that live on.** `S3` wants attestations "for every old launch". B and C closed by an answer and have none; `C4`, one phase earlier, takes "a `C2` or `C3` completion".
4. **When A never comes back.** [Part 01](../spec/Takeover/01-recovery-unit-and-restart.md#all-origin-transition-state-machine) "does not require waiting for a redundant dead node forever". [P6](../spec/Takeover/08-rc01-close-and-notes.md#per-domain-close-handshake-p6)
   wants A's report or "complete sealed reports of all S", and A is in S. The first sentence is conditional; the proof of A's issued
   grants that it asks for does not exist for a lost A today.
5. **Two headers are out of date.** [Takeover](../spec/Takeover.md) names packages `internal/takeover` and `internal/fence`, which do not exist, and calls all of it unimplemented.
   [Coordination](../spec/Coordination.md) says that no backend is connected to a node's start; `all_origin_etcd_endpoints` does that for reading grants.
6. **The pair in the request for the stop.** The broker's request (`C3`) carries the successor authorities, `record.Authority` with owner and partner. [Part 03](../spec/Takeover/03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b)
   chooses the pair "at `DISCOVERED`"; [part 06](../spec/Takeover/06-rc02-steps-and-partner-trigger.md#closure-wide-coordination-key-codec) says that A' "is not known until `M1`", which is after `C3`.
7. **The proof after a second attempt.** An attempt that supersedes another [adopts its effects](../spec/Takeover/05-rc04-generations-rc02-entry.md#entry-into-the-transition), but the
   [verifier](../spec/Takeover/09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18) is "pinned to one run, recovery, plan", and P6 wants each close record bound to the attempt's own promise. A guest that is
   already stopped cannot be stopped again for a new proof.
8. **How fast the gate closes.** [P7](../spec/Takeover/08-rc01-close-and-notes.md#detected-versus-fence-completed-records-p7) says "at once"; no text says what one failed read is. Default 6 of the first
   version of this design waited 10 s, against it.
9. **Whose incarnation the stop names** (F4). The verifier wants that of the close record's launch, which is the daemon's; the guard has its own, and `hfs-fence launch` only prints it.
   [Fence store](../spec/Fence-store.md) says that nothing tells the daemon. A rule must join a guest launch to all daemon lifetimes inside it.
10. **The length of the nonce** (F5). The transition log takes FENCE evidence only with 16 bytes (`transition/codec.go`), the broker's nonce is a hash of 32 (`fencebroker/codec`).

## Open decisions

The safety review kept all but 6, which is changed here. Each is the safest that still works.

| # | Question | Default | The other choice, and its cost |
|---|---|---|---|
| 1 | Who starts a takeover | an operator, by command | automatic: faster, but a wrong guess stops a healthy guest and everything in it |
| 2 | Guard after the recovery launch (point 1) | accept the later revision only if the same guard's tombstone still revokes A's old launch and all that was added is recovery launches. Until reviewed: wait | record the close and never look again: simpler, but a guard that was lost or restored in between goes unseen |
| 3 | `Exclusions` at `C1` (point 2) | the certificate of the last selected slot that the asker holds, as [`EM21`](../spec/Takeover/03-fr3-promotion-and-admission.md#em21-implementation-decisions) does; never read as proof of a stop. No slot: refuse. One set of bytes for each predecessor, stored before it is sent (F2): built again with a newer certificate, equal counters with other bytes give `CONFLICT` and `QUARANTINED` for good | a second promise after `C4`: exact, but one more sync and round per node, and a changed step list |
| 4 | Must A's new launch stay until `I3` | yes, every node of S, as written | only A' and B', as for `PARTNER`: A may go after its report, but the text for `SEQUENCER` must change |
| 5 | A's disk is gone | wait, then accept-loss | prove it from B's side: an owner write is acknowledged only with B's RESULT_ACCEPT, so a B that sealed with unbroken RAM and none shows that A acknowledged none of its own. Saves the volume; needs a new rule in point 4, a model, and B's RAM intact |
| 6 | Etcd gone, with the key on | gate at the first failed or timed-out read, as P7 says. A delay needs a change of P7 in T2. Reopen only by the [three conditions of P7](../spec/Takeover/08-rc01-close-and-notes.md#detected-versus-fence-completed-records-p7) | serve on, as today: more available, against P7 and part 09 |
| 7 | The gate before there is a controller | T1 only reports, until T9 is used outside a test; then T13 with its controller must be there (F11) | gate at once now: nobody could record the withdrawal, and a restart meets 6a, so a short outage of etcd would close the volume for good |
| 8 | Where the controller runs | in the daemon that got the command, with a second etcd certificate | a program of its own: fewer rights in the daemon, but the spec says "a role of a node daemon" and its log has to live on a node of S |
| 9 | `lifetime-exclusion` for a restarted A, without a stop | no | saves the stop of a healthy guest; without mounts neither a new proof for the reads that A had granted nor a changed format seems needed (review, question 7); with mounts both are. The default stays "no" until part 01 is changed for it, with a review of its own |
| 10 | `PARTNER` before `SEQUENCER`, as it needs no fence | no: today C goes on writing without B, so it brings little | would give an earlier end-to-end run without `mb5`; but A keeps its view, so it proves nothing of T7 |
| 11 | Base of the first replay | slot 1, or A's checkpoint through its recovery launch; at most 4,096 slots. The slots that B and C know are counted before `C1` | copy each checkpoint to B and C first: no such limit, but one more thing to keep whole on three nodes |
| 12 | A living C whose copy is behind | C must catch up from B or A's launch before `M3` | serve with B alone: against the rule of two disks |
| 13 | The pair in the request for the stop (point 6) | the pair that is intended at `D1`, recorded there. If `M1` finds another: a new attempt. B's launch in it must still be the living one at `C3` | choose at `M1` and leave the request without a pair: a new request format |
| 14 | A's stop, for a later attempt (point 7) | `guard-recorded-stop`: the guard's record that exactly this launch ended, read and verified again for the new promise. Until `mb5` hands it out: wait. It works only for a stop that the broker itself saw (F9) | take the first attempt's proof: simplest, but it binds another recovery and other successors |
| 15 | Where the setting of `all_origin_nameless_end` stands | in the authority: B and C have it on disk before the first write, its hash is in every slot, and a lost disk of A does not matter. A new field, so an authority without it is "unknown" | in the promise or in the first frame of A: no change of the authority, but known only from a message or from A's journal |

## What was run

In a cloud container, Go 1.27.5, main `fd984a34`; two throwaway tests, not committed, and existing ones:

- *Etcd stopped under three daemons.* Client I/O, promises and an embedded etcd over TLS. After the stop each daemon's grant client answers
  "coordination unavailable"; 54 writes with a read each were acknowledged in 15.1 s, by B and C in turn. `Ready` stayed nil and the logs had no new line.
- *`I3` over data.* Three daemons, an acknowledged write, new lifetimes on the same disks, a well-formed installation naming B as A' and C as B', sent to C's participant. Refused by 6a, nothing installed.
- `TestRejoinInhibition` (`internal/fencebroker`): passes, with the old proof refused after a recovery launch.
- `TestNewAuthorityOverDataOnAllThree`, `TestSameAuthorityAfterARestart`, `TestClientIOWithoutA`, `TestClientIOWithoutB`: pass.

Not run: any simulation or TLA model, anything on FreeBSD or the lab. The state of `mb5`, `hb5` and `r15` is that of main; their branches were not read.
