# Ownership, fencing and takeover, part 19: what a successor begins with

> **What:** what the authority after a takeover begins with (task `ad5`), split from [part 18](18-building-the-controller.md) on 2026-12-30: the survey, the rule for a sequencer whose disk is lost, T7, which is the view that is built from the survey, and the setting that an authority carries. The steps `S1` to `S5` that find it, `L1` to `M4`, in which both nodes choose from it, `I1` to `I4`, which store and activate the authority, `I5` and `V1`, which have both nodes keep the activation and serve, and how a node serves it. A daemon calls it only with [two keys](#the-keys-of-a-whole-takeover), off by default.
> **When:** before building or reviewing T7, T8b, T11 or T12.
> **Sections:** The survey, with one digest at `S5`; The choice at both nodes; The authority, its manifest and the activation; `I5` and `V1`; The kept activation; What serves behind the activation; The keys of a whole takeover; Without the disk of A; T7, the view of a successor; The setting in the authority. This summary is not normative; the text below decides.

## The survey

`S1` to `S5` of the controller, **built** 2026-12-30 (T8b: `internal/recovery/takeover/survey*.go`, `report_ask.go`) behind the option `CloseConfig.Survey`, which a daemon sets only with [its keys](#the-keys-of-a-whole-takeover): without it an attempt ends behind `C4` as before. *Decided under the owner's delegation; the owner may override.*

- **`S1`, each node of the pair:** its report, over the [messages](13-building-the-messages.md#the-messages-of-s1-and-s2). **`S2`, each:** it keeps the report of the other one, and has every frame that the other has: the journals of that node up to its report, and each copy of anybody else's. So both have the longest copy of A's journal. The evidence is the frames themselves. Before a frame is brought it looks for two things: a copy or a checkpoint that has **more** of a journal than its own node reports is a conflict, since that node confirmed the frame once and its disk was set back; and what both nodes have together, of each journal the longer copy, has to fit a report, or no later attempt could report.
- **`S3`:** every launch that a report tells of is closed by `C4`. A fence stands for no report.
- **`S4`:** each old launch without a report needs an equivalent, which an interface proves. For a lost A the rule is [below](#without-the-disk-of-a) (`takeover.WithoutSequencer`). It has to be handed in; without it the attempt waits. The evidence is each launch that was given up, with the class of the word about its own clients.
- **`S5`:** `S4` once more, both reports are where `S2` put them, and **both nodes make the same survey**: each makes it from its own disk and answers with [one digest](#one-digest-at-s5). Then comes [the choice](#the-choice-at-both-nodes).
- **An origin that came back** goes on in the journal of the launch before it ([Again](../../design/Lab-mount.md)). So one journal can have the work of several launches, each behind its report about the one right before it. The survey, the cut, both reports and T7 take that, also without A. A journal in which another launch goes on without that report, or an earlier one comes back, has two writers: no report is made of it and none with it, and the error names the journal and both launches. A person has to look.
- **An ask that takes longer than a try of the controller** (about 3.5 minutes) is not made twice (`takeover_choice_kept.go`). The node goes on, and keeps what it made for the next ask of the same controller about the same promise, survey, successor and base. Before that counts, the node reads its disk again and holds it against the digest of `S5`: so here too no ask is answered with what was only true for an earlier one. Another question, or another attempt, drops it. [What it costs](13-building-the-messages.md#what-a-report-takes).
- **Repeat and crash:** every step can be done again and writes nothing twice. A failed write of the controller goes on with the same attempt. A controller or a node that is started again ends it, and the next attempt seals both disks anew.

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(other-launch:<node>)` | the node was started again: a new attempt |
| `NEEDS_OPERATOR(report-unknown:<node>)` | its disk has a mark, so it can have lost a write |
| `NEEDS_OPERATOR(report-too-large:<launch>)`, `(report-invalid:<node>)`, `(refused-by:<node>)` | what the node said; the first also if both nodes together have too much, and then nothing was brought |
| `NEEDS_OPERATOR(surveys-differ)` | the two disks do not make the same survey. Give the command again: the next attempt brings a frame of A that came late to one node. If it ends so again, a journal has two histories in the middle: keep both disks, a person has to look |
| `QUARANTINED(conflict:<journal>)` | the two nodes have different last frames of one journal, or one has more of it than its own node: that disk was set back, and a write that a client was told of can be missing there. Keep both disks. A difference found while frames move is `refused-by` |
| `QUARANTINED(own-writes:<launch>)` | A is said to have had no clients, and B, which lives, says that it accepted a write of one: the word is wrong |
| `WAITING(report:<launch>)` | no report and no equivalent, or the node cannot say it now |
| `WAITING(own-writes:<launch>)` | A is lost, and its own clients can have been told of a write that only its disk has |
| `WAITING(frames:<node>)`, `(exclusion:<launch>)`, `(discovery)`, no answer | goes on by itself once that is there |

**What each node has then:** `survey.Pair` makes the disks of both nodes out of the disk of either. It leaves out an empty copy of A's journals, which a node can have before any frame. It seals both reports again, so for the journals of B and C a copy that is not what the other node reported is an error and never a shorter history. T7 begins with it. **For A's journals that shows nothing:** no report has their ends, and none has a frame in the middle of any journal. For these there is the digest.

### One digest at `S5`

- **What it names** (`survey.Digest`): the authority; the launch, the lifetimes and the RAM of each node; the frames of both reports; what each node says beside its report: its checkpoint (the slot, and how far it covers which journal), and where its copies of the other one's journals end; what `S4` proved, which is the launches that are given up and the word about A's own clients; and of each journal in the survey every frame in its order. One that is kept by its name alone counts as if it were whole.
- **Ask 6** of the [messages](13-building-the-messages.md#the-messages-of-s1-and-s2) brings a node what the other one says beside its report, asked again behind `S2`, and what `S4` proved (`record.ReportSaid`). The node holds the second against the reports. Then it makes the survey, writes that word beside its seals (`<attempt>/<launch>.said`), and then answers with the digest. So a later launch comes to the same one. Another word for the same attempt is refused. Each has a new name (`Look`), kept while only BUSY came: an answer can be of its first ask.
- **The controller goes on only if both digests are there and equal.** It keeps the digest once, for both, in the evidence of `S5` (class `ACKNOWLEDGE`, with the first launch of the pair).
- **`Node.SurveyedPair` gives nothing without that digest,** and compares first (`ErrOtherSurvey`), and so does each ask of [the choice](#the-choice-at-both-nodes). So a frame that comes in behind `S5` stops the node that got it, and the two never choose from two surveys.
- **Nobody decides by a word of his own:** `SurveyedPair` gives the basis of `S4` with the disks, and `survey.Both.Attempt` is what T7 and `T11` decide by. So one node cannot have a view while the other waits.
- **What it does not show:** that the survey is right. A frame that both nodes lack is in neither digest.

**`SurveyedPair` goes through the door of the node** (T11), for a caller in the same process: only the controller of the reserved attempt gets it, it takes the place of a report, and the end of the daemon waits for it. A test lists who calls it, which is nobody but tests.

## The choice at both nodes

`L1` to `M4` of the controller, **built** 2026-12-30 (T11: `internal/recovery/takeover/choice.go`, `normalnode/takeover_choice.go`, `internal/recovery/resolved`), behind the same option `CloseConfig.Survey`. Nothing here serves, gives a right or writes to etcd. *Decided under the owner's delegation; the owner may override.*

**No frame travels.** Both nodes have every frame since `S2`, so each one chooses from its own disk and answers with digests, and the controller only compares them. It has three [asks](13-building-the-messages.md#the-messages-of-s1-and-s2), 7 to 9. For each one the node reads its whole disk again, holds it against the digest of `S5` (`ErrOtherSurvey`), decides by `survey.Both.Attempt`, and makes the recovery and the view from slot 1.

| Step | What happens | Evidence |
| --- | --- | --- |
| `L1`, `L2` | Ask 7 at both, which writes nothing: the last slot, the digest of the cut, of the `NormalRecovery`, of the files and of the ledger. All five have to be equal | one digest each of what both said, bound to the survey (class `ACKNOWLEDGE`, first launch of the pair) |
| `M1` | The look at both nodes that comes before every step here: the launches of `D1` live, and nothing else changed. It writes nothing | both launches |
| `M2`, `M3` | Ask 8, first at the next sequencer, then at the next partner, with what both agreed on. The node makes it once more, and only if it is the same it writes the `NormalRecovery` (kind 10) behind its report into its own journal, syncs it and reads it back | the exact frame, from the exact launch |
| `M4` | Ask 9 at both: the recovery is still there, and the view is built again | the digest of the view |

- **What both get:** the digest of `S5`, the base, and the authority of the successor (`resolved.Successor`: the pair of `D1`, the epoch and term of the promise, the configuration that `D2` reserved, the fences of `C3`). A node checks that authority against its promise. **The launches given up and the word about A's own clients are not sent again:** each node has them beside its seals since `S5`, and the digest of `S5` names them. So no second word can come.
- **What the recovery says:** the successor and its predecessor, the last slot that was issued, the highest certificate on the disks, for each journal how far it is read, the grants without a choice, the result of the last slot (it binds those before it), and one equivalent for each launch given up. Its payload is byte for byte the same at both nodes. It names at most 4,096 frames and has at most 1 MiB. **Each frame that it names was on that disk with the right bytes when it was written** (N5): another byte in a copy changes the digest of the survey or is damage, and the node ends the attempt by name. The graph is not closed, though the disks have what is missing: `Graph` names only the ends of each journal and what decides, as a chain from slot 1 has several frames for each slot and the list takes 4,096. So `VerifyNormalGraph` refuses it, and T12 may not ask for that. **What T12 holds it against instead** is what the node makes again from its own disk: the digest of the survey, the cut, and the payload byte for byte.
- **The base is always slot 1,** also if a node has a checkpoint: each journal has to be there from its first frame anyway. So both views have the same IDs, and nobody has to bring a checkpoint to the other node. Another base is refused.
- **The certificate that the promise names** has to be in the survey. So `Node.TakeoverSelected` takes that of the highest slot from the copies of A's journals at the node of the controller, synced; another one ends the attempt with `recovery-lacks-frames`. A copy that cannot be read is a wait, never "none".
- **What a node needs for a view:** `all_origin_client_io` (else only A knew the root of the empty volume) and `all_origin_retirement` (a permanent ledger). The configuration makes the first one certain: `all_origin_takeover` needs the second, and that needs the first by way of `all_origin_checkpoints`, or the daemon does not start (`TestReviewNoTakeoverWithoutClientIO`). A node built in another way without one of them ends the attempt with `no-view` before anything is written.
- **Repeat and crash:** a repeat finds the recovery of its attempt by the epoch, which was reserved for that attempt alone, and writes nothing. A frame that no sync covers is no receipt. A node that is started again ends the attempt. The next one passes over what is left: recovery frames behind a report are no work, change no survey, and count only for the names that a report keeps in memory.
- **Behind `M4`** comes [the install](#the-authority-its-manifest-and-the-activation). The view is not kept: `I4` builds it again, and `V1` has to.

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(frontier)` | a slot below the last one is on no disk. No wait: this attempt has only the survey of `S5`, and the next one brings a frame that came late |
| `NEEDS_OPERATOR(not-selected:<reason>)` | another reason of the selection against a cut |
| `NEEDS_OPERATOR(survey-changed:<node>)` | behind `S5` a journal there got or lost a frame. Give the command again |
| `NEEDS_OPERATOR(disk-damaged:<node>)` | a frame there cannot be read, or has another byte. Keep that disk, a person has to look |
| `NEEDS_OPERATOR(no-view:<node>)` | a key is missing (above), or the view cannot be built |
| `NEEDS_OPERATOR(recovery-lacks-frames:<node>)`, `(recovery-invalid:<node>)`, `(recovery-too-large)` | the recovery would name a frame that is not there, is refused by its own rules, or is above its limit |
| `NEEDS_OPERATOR(cuts-differ)`, `(recoveries-differ)`, `(ledgers-differ)` | the two nodes made something else of one survey: two builds or two settings. Nothing was written |
| `NEEDS_OPERATOR(choice-changed:<node>)`, `(recovery-differs:<node>)`, `(no-recovery:<node>)` | behind `L2` the node makes something else, or the recovery of this attempt is another one, or is gone |
| `NEEDS_OPERATOR(base)`, `(successor-authority)`, `(choice-invalid:<node>)` | a fault of the controller or of the node: what it said is refused |
| `QUARANTINED(contradiction:<slot>)` | two frames say different things of one slot |
| `QUARANTINED(view-mismatch)` | one cut, and different files at the two nodes |
| `WAITING(choice:<node>)`, no answer | the node is busy or cannot say it now. Goes on by itself |

`other-launch`, `refused-by` and `report-too-large` are as in [the survey](#the-survey).

**A second takeover** has another base than the empty volume: [what the authority before began with](21-a-node-that-comes-back.md#the-base). A node without it is a reason against the takeover before anything is closed ([`NO_BASE`](15-the-status-of-a-takeover.md#the-plan-of-a-takeover)), and behind `S5` the end `no-base`.

**Open:** the union of two ledgers is not built, so `ledgers-differ` is an end. It cannot come of two honest nodes with one base. Each ask reads the whole disk and has all frames in memory, as the [reports](13-building-the-messages.md#what-a-report-takes) do.

## The authority, its manifest and the activation

`I1` to `I4` of the controller, **built** 2026-12-30 (T12, first part: `internal/recovery/takeover/install.go` and `activate.go`, `normalnode/takeover_install.go`), behind the same option `CloseConfig.Survey`. *Decided under the owner's delegation; the owner may override.*

> **From `I4` on there is no way back.** The old authority is history. So who sets `CloseConfig.Survey` has every node [serve the successor](#what-serves-behind-the-activation): else the volume would stay closed for good.

| Step | What happens | Evidence |
| --- | --- | --- |
| `I1` | The controller makes the authority again from what is recorded, by the rules of `transition.CheckSuccessor`. It has to be the one of `L2`, whose digest binds what both recoveries say | the authority |
| `I2` | [Ask 10](13-building-the-messages.md#the-messages-of-s1-and-s2), at both, the lower ID first: the node holds the manifest against its own recovery, promise and reports, writes it (kind 18) into its own journal, syncs it and reads it back | the exact frame, from the exact launch |
| `I3` | Ask 11, in the same order: the node stores the authority [beside the old one](06-rc02-steps-and-partner-trigger.md#the-successor-authority-on-a-nodes-disk-t18). **It takes it from the recovery on its own disk,** never from the message | the digest of the installation (`transition.InstallationDigest`), from the exact launch |
| `I4` | Everything is looked at again (below). Then one transaction in etcd writes `activations/<volume>` and the grant, both for B's launch. **The commit point** | a read of the activation with a quorum, behind the transaction |

- **`I3` stores and [prepares](21-a-node-that-comes-back.md#before-the-commit).** No right, role or installed authority changes, and a node answers as the stopped one that it is.
- **The manifest has readers:** the activation names the SHA-256 of its payload, and `V1` holds the frames at both nodes against that. It names the two reports by their last frames, as the recovery does. `VerifyTransitionManifest` holds for it.
- **Only B and C get `I3`.** To lose A for good is the main case, so nothing waits for A's node: it gave no promise, its launch is excluded, and it is neither asked nor waited for, also if it answers again. It stays in the set of the authority. When it comes back, [the choice at its start](06-rc02-steps-and-partner-trigger.md#the-successor-authority-on-a-nodes-disk-t18) reads etcd, finds a successor that its disk lacks (`ErrSuccessorAbsent`), and waits until T14 brings it. *Instead of:* every node of the new S, as the step table once had it.
- **Before the transaction** `I4` looks at all of it once more: the emergency, both launches, etcd and the promises as at `D5`; every close (`C4`); both recoveries, with each view built again; the manifest and the stored authority at both nodes. What comes between that look and the transaction and is not in etcd (a B that dies) does not stop it; then `V1` has to find it.
- **Exactly once.** The transaction compares the policy, the reservation of this attempt, the grant that `D1` saw and the activation that `D1` saw. So of two controllers, two attempts, or two tries of one, at most one is ever made, also if one lands late. **That holds only while etcd forgets nothing;** against an old copy of it stands [what the nodes keep](#the-kept-activation). A try that lands within the look of the next one is no other attempt: the controller reads once more before it says so. Before each try and behind it the controller reads grant and activation at one revision, and only that decides, whatever the answer was. An activation of this attempt with another content is `activated-otherwise`.
- **A crash between `I3` and `I4`** leaves a manifest and a stored successor that etcd never names. The attempt is over, as after every restart. The next one leaves its own beside them, up to 16 files. The room that `I3` takes is no reason against its own `I4`.
- **A crash right behind `I4`.** If the controller lives and only its log failed, it asks etcd first. If the activation is there, nothing before it is checked again, so a node that was started again meanwhile ends nothing. If the process is gone, the log shows `NEEDS_OPERATOR(activation-unknown)` at `I4`. The next command, at B or C and also if the other one does not answer, is refused by `SUCCESSOR_ACTIVE`, which names attempt and authority. Nobody takes the old authority over again. What goes on, and what does not, is [below](#i5-and-v1).
- **An end in between.** If an attempt ends while the answer to its transaction is open (an emergency, `takeover-end`), the transaction can still land. That is safe: the next command either sees it or, by its own `D2`, keeps it out. The status says that it is open, and the log of the asks does not say that the attempt ended. If it landed, the same command goes on with the same attempt.
- **Behind `I4`** come [`I5` and `V1`](#i5-and-v1).

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(manifest-invalid:<node>)`, `(install-invalid:<node>)` | a fault of the controller or of the node: what it said is refused |
| `NEEDS_OPERATOR(manifest-differs:<node>)`, `(no-manifest:<node>)`, `(no-successor:<node>)` | what the node wrote for this attempt is another one, or is gone |
| `NEEDS_OPERATOR(successor-room:<node>)`, `(successor-refused:<node>)`, `(successor-file:<node>)`, `(successor-unsynced:<node>)`, `(no-authority-file:<node>)` | the [store of successors](06-rc02-steps-and-partner-trigger.md#the-successor-authority-on-a-nodes-disk-t18) says so |
| `NEEDS_OPERATOR(activated-otherwise)` | etcd has this attempt with another authority, manifest or grant |
| `NEEDS_OPERATOR(etcd-restored)` | etcd took the transaction and does not have it, or another one than `I4` read |
| `NEEDS_OPERATOR(authority-file:<node>)` | the installed authority file there cannot be read, or is none that the successor follows |
| `NEEDS_OPERATOR(activation-unknown)` | the process ended in `I4`: give the command again, it reads etcd |
| `WAITING(install:<node>)`, `(ETCD_NO_ANSWER)`, no answer | goes on by itself |

`survey-changed`, `recovery-differs`, `no-recovery` and `disk-damaged` are as in [the choice](#the-choice-at-both-nodes).

## `I5` and `V1`

**Built** 2026-12-30 (T12: `internal/recovery/takeover/serve.go`, `exclusion/again.go`, `normalnode/takeover_activated.go`), behind the same option. **What serves is a seam:** `normalnode.SuccessorServer`, which a daemon has only with [its keys](#the-keys-of-a-whole-takeover). A node without it says `CANNOT_SERVE` in its facts, so the looks of `D1`, `D5` and before `I4` refuse it. At `V1` it would be `WAITING(serve-not-built)`. *Decided under the owner's delegation; the owner may override.*

| Step | What happens | Evidence |
| --- | --- | --- |
| `I5`, at both | Etcd still has the activation that `I4` read. Every old launch's close is verified again from what is recorded, as at `C4`. **The broker is asked once more** about each stop that `C3` used, with a new nonce, against the floor of both nodes (duty 7). Then [ask 12](13-building-the-messages.md#the-messages-of-s1-and-s2): the node keeps the activation | the broker's new answers; the digest of what the node keeps |
| `V1`, at C and **then** at B | Ask 13: the node serves the successor, C as the next partner first, so that B finds it. It answers with the authority, its own launch, the last slot and the digest of the view. Behind B's answer C is asked once more, as it can have been started again meanwhile | what it serves, bound to the manifest there |

- **The question of `I5` orders nothing.** There is one confirmed answer for each attempt and guest; a repeat takes it from the log. A broker that does not know the stop any more has lost what it signed: `WAITING(close:<node>)`, and nobody serves.
- **At the node** both asks hold all of it against its own disk, as the look of `I4` does (recovery, manifest, stored authority), and keep the activation before the server is called, whichever ask comes first. The node has the activation from the controller; it does not read etcd here. **Whoever builds the server reads the grant and the activation itself before it serves,** and compares the view that it built with the digest in the ask, which is the controller's word from `M4`.
- **A lost answer.** Once the server was asked, the node can run under the successor, and its disk goes on. So a repeat of ask 12 or 13 is answered from what this launch was given, only for the same attempt and promise. Any other ask of the attempt is refused.
- **`ServeSuccessor` is called while the node's place for a report is taken.** So it must not go through the door of the node to install: that would find the place taken.
- **The end:** `FINISHED`; the status says `WAITING(session)` until both nodes were READY for each other. The volume has no attempt then.
- **Who goes on.** The same launch of the controller does: `takeover-start` in it, while etcd has the activation of its attempt, goes on with that attempt at `I5` or `V1`, also after an emergency or `takeover-end`. Not after `serve-not-built`, which only another build cures. Any other command is refused by `SUCCESSOR_ACTIVE`, and one more name says what to do:

| Beside `SUCCESSOR_ACTIVE` | Why |
| --- | --- |
| `SUCCESSOR_OF_ANOTHER_NODE` | both launches live, and the controller of the attempt is at the other node. Give the command there: only its log has the evidence of `C3` |
| `SUCCESSOR_LAUNCH_OVER` | B or C was started again. **The activation and the grant name exactly the launch before,** and nobody may serve under another one. A new attempt over the old authority would be a second successor. So only a takeover *of the successor* helps, and that is T14. Until then the volume stays closed |

| End or wait | Why |
| --- | --- |
| `NEEDS_OPERATOR(successor-launch-over:<node>)` | the same, seen by an attempt that runs |
| `NEEDS_OPERATOR(successor-not-served)` | the process ended behind `I4`: the command says which of the two it is |
| `NEEDS_OPERATOR(activation-other:<node>)`, `(activation-file:<node>)`, `(successor-other:<node>)` | the node keeps [another activation](#the-kept-activation), or reads another one in etcd before it serves; it cannot read what it keeps; or it serves another successor already |
| `NEEDS_OPERATOR(serve-differs:<node>)`, `(serve-invalid:<node>)` | it serves something else than it was asked for; what it said is refused |
| `WAITING(serve:<node>)`, `(close:<node>)`, `(floor-unknown:<node>)`, `(discovery)`, no answer | goes on by itself. A launch of A that comes up behind `C1` gets [no right](11-broker-process.md#the-join-record-at-the-nodes) and is no wait |
| `WAITING(serve-not-built)` | nothing serves there. `CANNOT_SERVE` comes before it |

**Open:** which authority a node starts with; a launch of the activation that is over, a second takeover (T14); `authority-register` over a successor (T14); [the conditions from T18](../../design/Takeover-in-the-daemon.md#conditions-of-t9-and-t12-from-t18) that are about the server.

## The kept activation

Etcd can come back from a copy that was made before `I4`. The old authority looks active in it, and a takeover of that would make a second successor, without what the first one served (finding F1 of the [review](../../reviews/REVIEW-ad5-t12.md)). So **both B and C keep the activation that they saw, synced, before anything serves** (`SuccessorFiles.KeepActivation`): attempt, authority, manifest, revision, both launches, and the lineage back to the installed authority.

- **One file** beside the authority file, `<file>.activation`, with a checksum, replaced as a whole. A damaged one is `KEPT_ACTIVATION_UNREADABLE` or `activation-file`, **never "none"**. Nothing removes it.
- **It is replaced only by one behind it:** a higher revision, and a lineage that has the kept one. The same again changes nothing. Any other is `ErrOtherActivation`. One that is several takeovers ahead is refused too, as etcd's lineage names only the nearest (T14).
- **Who reads it:** the facts of a node, so the looks of `D1` and `D5` at both nodes; and [the choice at a start](06-rc02-steps-and-partner-trigger.md#the-successor-authority-on-a-nodes-disk-t18).
- **The rule at the look:** an activation that a node keeps, or that the attempt log of the controller has as made at `I4`, and that etcd lacks or has otherwise, is `NEEDS_OPERATOR(etcd-restored)`. No attempt begins. An activation of a later takeover, with the kept one in its lineage, is right.
- **The gap:** between `I4` and `I5` only the log of the controller knows. Nobody serves then, so a second successor would lose no write.

## What serves behind the activation

The serving side of `V1`, **built** 2026-12-30 (T12, second part: `normalnode/successor_serve.go` and `successor_roles.go`). `Node.SuccessorServer` gives it, and one place in the daemon calls that, behind [the keys](#the-keys-of-a-whole-takeover): a list test holds it to that one. *Decided under the owner's delegation; the owner may override.*

**One ask, `ServeSuccessor`,** first at C and then at B, in the process that stopped for the attempt. It names the attempt, the authority, the activation, the recovery and manifest of that node, the survey and the view. The node takes nothing of it on trust, in this order:

1. The parts belong together, this very launch is the sequencer or the partner, it ran under the predecessor, and its last promise is of this attempt.
2. **etcd,** read with a quorum, has exactly this activation at this revision, and the stored successor is the one that it names.
3. Its rights are stopped, and what they began is over. Its disk still makes the survey of `S5`. The recovery and the manifest are where the ask says, and both the recovery and the view, made once more, are the agreed ones.
4. Then the install: etcd is read again, and the grant after it. A grant of a later attempt ends it. The sessions and roles of the old authority go, and the node has those of the new one: B grants slot 1 of the new epoch over the view, C is its partner, both in new journals. The node reports SERVING under the new hash.

- **Only this way is open.** An authority over a disk with earlier data is refused as before ([duty 6a](../../design/Core-client-io.md#never-an-empty-volume-over-earlier-data-6a-built)). The exception is bound to this one hash, and holds because the disk was read whole and all of it is in the view. So the node says that it looked, and B grants nothing before C said the same.
- **C serves** once it has the successor and says SERVING; its session with B is `READY` only after B. Clients get answers behind [the etcd gate](08-rc01-close-and-notes.md) alone, which opens by its own look for the new hash and never again for the old one.
- **An ask that stands in the way of its own work** gets a wait (`ErrServeWaits`): the ask of the controller has the door, and the install needs it. The work goes on, and the next ask gets the result. The same ask of a node that serves gets the same answer; another one is refused.
- **Nobody waits for A.** A write needs the disks of B and C. One place waited for all three: the first write waits for the word of each admitted node about its disk. The nodes that `S4` gave up are left out there, only under this successor. [Checkpoints](21-a-node-that-comes-back.md#checkpoints-behind-a-takeover) go on without A too; the journals only grow.
- **Nothing is done twice.** B's ledger has every ID and object that the old authority gave out, so a request with one is `STALE`. `Node.EarlierAnswer` gives what the call with an ID was told, or that no slot had it. No client asks it yet: whether it is the same request, only the bytes of the grant show. A call that was open at C when it stopped ended in doubt (`EIO`); if its `COMMIT` was durable, its effect is in the view.
- **No old read.** The newest cut that a client saw counts for its authority only, and sessions end at the install. A read that got its data before the stop began before any write of the new authority.
- **Reads begin with the first write, and C makes that one.** A reply has to name a certificate, and a new authority has none (`ErrNoPublishedCut`), as the first one of a volume. So C sets the access time of the root to what it is, by the way of any client's call, until a slot of the new authority is there, of whomever (`successor_first_write.go`). When its turn comes C looks once more, and drops it if a client wrote meanwhile. Only the ctime of the root moves. *Instead of:* a reply that names the last certificate of the predecessor, which every check of a reply would have to take.
- **A volume without room for a write is not read either.** Below the [write floor](../Checkpoints-W3-daemon-wiring.md#the-write-floor) of B or C the first write is refused, C tries again every 200 ms, and until it has its slot every read is `UNAVAILABLE`, though the old authority served them. No write is lost, and it passes with room on that disk, which only a person can make, as nothing is trimmed until T14. So see to the free space of B and C before `takeover-start`. A cure is due before a real use (H4 of the [review of T12](../../reviews/REVIEW-ad5-t12.md#h4-reads-need-room-for-a-write)). *Not done:* to let this one write below the floor. Two nodes refuse it, and B cannot tell it from a client's.
- **B takes no calls of clients,** as every sequencer today (`9d5`): they go to C.
- **A start behind the activation serves nothing.** The authority names launches, so a new launch of B or C is not in it (`ErrSuccessorLaunch`), and the floor keeps the old authority out. It waits for [another takeover](21-a-node-that-comes-back.md#the-cold-start-of-a-successor). *Instead of:* a view from the disk for the new launch, which would need an authority that names it.
- **Transactions are not taken over.** `SuccessorServer` refuses a node that has them. `origintxn` wants a higher registry revision of a successor, and a takeover may keep it, as the registry did not change. That rule stays: it guards the recovery of transactions, which nobody runs here, and to weaken it would help nobody. For the same reason no `origintxn.Takeover` is written: its check goes through that rule, only the recovery of transactions reads it, and what this one rests on is on both disks already (the frames, the seals, and the word of `S4`).

**Shown by** `TestProofServe`: three daemons and a real etcd; clients of B and C write, A is stopped, `S1` to `I4`; then C and B serve, C writes, and has every write that a client was told of.

## The keys of a whole takeover

**Built** 2026-12-30 (T12, last part: `internal/daemoncli/takeoverfence.go`, `exclusion/approvals`). With both keys one `takeover-start` goes from `D1` to `FINISHED`. Without them nothing changes, and it stays `TAKEOVER_NOT_BUILT`. *Decided under the owner's delegation; the owner may override.*

| Key | What it names |
| --- | --- |
| `all_origin_takeover_fence_dir` | a directory of the daemon's user alone (0700), outside of `control_dir`: `allowlist`, the exact bytes of `codec.EncodeAllowlist`; `ask/` and `answer/`, the calls to the broker [as files](11-broker-process.md#c3-at-the-node), which its host carries; `approval/` |
| `all_origin_takeover_guest_launch` | the file with the [launch of this guest](11-broker-process.md#how-a-guest-learns-its-launch), made anew at each boot of the guest, in a memory file system |

- **Both or neither, on every node, from its first start on.** Who ran in which guest is written before a launch has a right, so a later start cannot bring it. They need `all_origin_takeover` with both controller files and `all_origin_etcd_gate`, and exclude the lab NFS keys but [with](../../design/Lab-mount.md#over-a-takeover) `all_origin_nfs_lab_takeover`. All is read at the start, and a fault stops it by the name of the key.
- **What cannot be fenced is refused before a node is stopped.** The look of `D1` and `D5` goes through `C3` up to its first question: `CANNOT_FENCE` for a guest without a record, a lost floor, or an earlier launch in the guest of the pair that its node does not call over; `WAITING(discovery)` while a node does not say it. **Only until `D2`,** as from there on the volume is closed anyway: `CANNOT_FENCE` (`no-recorded-stop`) if A has two open launches of its guest, or B or C one in an earlier launch of its guest, and `WAITING(discovery)` for a launch that a node or a log knows and no join record names. Behind it those are waits of `C3` and `C4`. The look asks no broker: that it is away shows only at `C3`. The plan has it in `not_known`. A stop only the broker knows of, or a later start, is refused too, unless the operator says that it has that record ([`--stops-recorded`](21-a-node-that-comes-back.md#the-return)).
- **`takeover-floors`, once at each node while all three run.** It writes the first [floor](11-broker-process.md#the-join-record-at-the-nodes) of each guest; in a new cluster with `--new-guests`, a person's word that no broker ever stopped one. Both other nodes have to answer; [with one gone a person says so](21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker). Each `takeover-plan` of a node without one is blocked by `NO_FLOOR`. It is audited, and changes no floor that is there.
- **The approval.** When `C3` needs a person, the attempt is `WAITING(approval:<node>)`, and `replication-lag` has `takeover.controller.approval`: the file, the guest launch, whether it is for a stop, and why the last file did not count. A person writes `approval/<attempt>-<number>` under another name and renames it:
  `{"version":1,"attempt":UUID,"number":N,"run":UUID,"plan_sha256":HEX,"target":{"vm":UUID,"node":UUID,"incarnation":UUID,"launch":UUID}}`.
  `run` and `plan_sha256` are of the plan that the broker was started with. It is strict JSON, a regular file of the daemon's user that nobody else can write.
- **It counts for exactly that attempt, run and launch, and once.** The number is in the file too, so a copy under the next name approves nothing. The SHA-256 of the file is the authorization in the request, and its number is in the authorization's ID: so the log of the asks says which numbers are used, also if a file was removed or written anew. A stop after `UNKNOWN` needs the next number. **The first one is needed before the first question too,** though that stops nothing: the broker answers only about a run that it has.
- **Who can write in the directory is trusted** for what the broker does not sign ([duties](../../design/Takeover-in-the-daemon.md#what-the-node-owes-the-brokers-answers)), and for the approval.
- **Memory:** the daemon sets Go a soft limit of five eighths of the memory of its system, 1.25 GiB of 2, unless `GOMEMLIMIT` is set.

**Shown by** `TestOneCommandRunsAWholeTakeover` and `TestAWholeTakeoverWaitsForThePersonAndTheBroker`: three daemons and a real etcd, clients of B and C, A gone; no approval, one for another launch and no broker are waits in which nobody serves and no guest is stopped; then `FINISHED`, new writes, and every one that a client was told of; also with the guest and the daemon of A started again at `I5`, which stay without a right. The join records and floors are the real ones; only the clock of `C3` is quicker. The broker is the real state machine behind files, over a host that only pretends to have guests. **Not shown:** a real broker process, host or guest.

## Without the disk of A

To lose A for good is the main case of a takeover. **Built** 2026-12-30 as a library (`survey.LostSequencer`, `selection.FrontierLostSequencer`); no daemon calls it. *Decided under the owner's delegation; the owner may override.*

**The rule.** A's disk is not needed if all of this holds. The survey is then selected as always, and the highest grant on the disks that are there is the last one.

1. Every launch of A's node that has no report is excluded for good (`C3`, `S3`), and no disk of that node is in the survey.
2. Every other admitted node has a whole report without a mark, under this promise.
3. For A's own clients one of these: **B's launch in the authority still lives and says that it never accepted a step of a write of A's own**, or **it is proven that A never had clients of its own** under this authority (`Attempt.NoOwnWrites`, off by default): no client at A, and no transaction, whose phase slots have A as origin also if the client is elsewhere. A B that lives and says that it accepted one is stronger than that word: a contradiction.
4. **Neither node has more of the other's journal than that one reports.** Else that disk was set back, and a write that a client was told of can be missing there. In the pair of the node that lost it nothing else shows that. `S2` looks for it, and with the ends of the copies beside the reports each pair says it by itself. `S4` cannot know it. So **its yes counts only behind `S5`**, where *both* nodes have to give the digest: an error of one is never "no digest yet, go on with the other". T7 and `T11` compare the digest again before they use their pair.

**Why no acknowledged write is lost, for the clients of B and C.** Take a grant to origin O, which is not A.

- O tells its client only after its fragment, its `COMMIT` and its result are synced in O's own journal. The fragment has the exact grant in it. O's disk is in the survey, so the grant and the `COMMIT` are both there, and the write is adopted.
- A selects and publishes a slot only from O's durable choice. So whatever anybody read was on O's disk too.
- A grant that no disk has was therefore never staged by its origin, so never chosen, answered or read. Behind the promises it never will be. There is at most one, the last: each grant names the certificate of the slot before it. To leave it out is the same as `NO_EFFECT`, and a client that repeats its call gets it done once.
- **A grant that is there and has no choice** has no effect, by the whole report of its origin. A's disk could only have said that O once had a choice which O's disk lost. For that two things have to go wrong: A is lost, and O was set back with no trace on O, B or C. The same loss one frame earlier would hide the grant itself, and nobody can notice that either. *Before:* such a grant blocked the cut for good, in 5 of 28 real runs. For an equivalent of any other kind it still does.
- A gap below the last grant is `unknown-frontier`, and a slot that a disk names as selected without a choice is a contradiction, as before.

**The clients of A itself: not provable from the disks of B and C.** A answers one behind its own sync and B's two acceptances (`COMMIT_ACCEPT`, `RESULT_ACCEPT`), and those are in B's RAM only. C has nothing, and the copies of A's journal come later. So after a restart of B the disks look the same with and without an acknowledged write of A's own. While B lives, it knows whether it ever accepted one. If it did not, none was selected and none answered; an own grant of A that a disk has can only be the last slot, and has no effect. If it did, the attempt waits: what B keeps is not in its report.

| Case | End |
| --- | --- |
| A never had clients (today: its client path refuses every call) | a cut, also if B was started again |
| B lives and accepted no own write of A | a cut |
| B was started again, or accepted one, and nothing proves that A had no clients | `own-writes-unknown`: `WAITING(own-writes:<launch>)`. A's disk ends it, or a person by [accept-loss](04-rc14-rc15-rc04-accept-loss.md#accept-loss-command) |
| an own write of A against B's word or that proof, on a disk or in the word of a B that lives | `QUARANTINED`: the word is wrong, so another one can be missing |
| B accepted none, reported so, was started again, and the attempt is a new one | as *started again*: the word ends with its attempt. The report of the first attempt stays true and may count one day; today a node that was started again ends `D1` anyway |
| B or C has no whole report | as before: the attempt waits for it |
| A's disk is there, but with a mark | a mark stops the cut. Whoever leaves that disk out gives A up |

**A `DECLINE` by the next launch of an origin** counts here without A's `LifetimeSeal`, if that is on no disk: without a `COMMIT` on the whole disk of the origin the grant has no effect either way.

**What has to change before A takes its own clients** (`9d5`, not built, and the write path is as it was). One of these is enough:

- the report of a living B has the frames that its roles kept (`KeptPartners.Seal`). That covers the loss of A alone, not one with a restart of B;
- B syncs a short note before it accepts the first own write of A under an authority. No note on a disk without a mark then proves that there was none, also after a restart. It costs one sync for each authority, and helps only as long as A has no clients;
- B, or C, has fragment and choice **synced** before A answers. Then A is an origin like the others, and rule 3 goes. It costs one sync of another node for each own write;
- the authority itself says that A has no clients, and A holds itself to it.

**Whoever sets `NoOwnWrites`** (only a [cold start](21-a-node-that-comes-back.md#the-cold-start); `S4` hands it to both nodes) may do it only as long as no build of A under that authority served a client. From the day that A's client path opens it has to come from the authority or from B's note.

**Shown by** a seeded model with A's disk gone behind each step of a write through each node, with and without a restart of B, against the list of what clients were told (`survey/lost_test.go`): with rule 3 no history loses an answered write, and none waits that the table does not name. A wrong word in rule 3 loses a write. The same over real frames and over real daemons without clients at A.

## T7, the view of a successor

A library that no daemon calls (`internal/recovery/nextview`, `logicalview.Fold` and `Succeed`), built 2026-12-29. *Decided under the owner's delegation, the safest default each time; the owner may override.*

- **In:** the old authority, the survey of the sealed disks, the exact grants (also those inside fragments), and either the empty volume or a verified checkpoint with ranges. It selects the cut itself, so nobody can hand in one whose blocks they did not look at. With any block there is no view, nor from a survey that names another authority: over the same disks that one looks like an empty history.
- **Each grant** has to be of this authority and slot, on the same baseline, and behind the certificate that the slot before it has. Only the last slot can be without one. A checkpoint has to know the ID and the objects of each grant up to it that a disk still has. If another launch of the origin's node vouches for one of its claims, a seal of A on these disks has to name that launch: the view itself takes any, and leaves the proof to its verifier.
- **A checkpoint saves no journal:** each has to be there from its first frame. Without A's disk there is a view only by the rule [above](#without-the-disk-of-a).
- **A `DECLINE` by the next launch of an origin that came back** counts if A's `LifetimeSeal` leaves that grant to it and its report is before it ([R02](02-r17-streams-reconciliation.md)). Else it is a contradiction.
- **Out:** the files, all IDs (every one retired) and objects, the receipt floor at the last slot, and the answer of each earlier call. The floor goes up with each repeated slot. One version is in memory, whatever the number of slots.
- **The digest** has two parts. One names the old authority, the last slot with its grant (which binds all before it) and outcome, the setting and the files: the same from slot 1 and from a checkpoint. The other names the ledger. If only that differs (A's checkpoint also has the IDs of writes that A dropped before it granted them), both nodes take the union, which is always safe; an object with two makers is refused.
- **The next view** begins at slot 1 of its authority, in a later epoch. The sequence of the files goes on. Its verifier is asked about the whole of it; that of the daemon refuses this, but for what a node [made itself](#what-serves-behind-the-activation).
- **It needs a permanent ledger,** so `all_origin_retirement` at B and C. A node without it says so in its plan and in its facts for `D1` and `D5`: `MISSING(all_origin_retirement)`, before anything is closed.
- **Not in it:** a third authority from the view of the second (T14); a client that asks for an earlier answer, and whether it is the same request, which only the grant's bytes show (T12); a base that only one node has: [both begin at slot 1](#the-choice-at-both-nodes).

### The setting in the authority

`all_origin_nameless_end` stands in `NormalAuthority.ManifestSHA256`, which was zero: one fixed digest for off, one for on (`record.SettingsManifest`), and two more with [transactions](../Transactions/22-removed-files.md). No byte of an authority that exists changes, and every slot binds it. Any other value, also zero or the digest of an emergency exit, is *not known*, never "off".

- **Who writes it:** `authority-first`, from the key that all three nodes have; [identity files](../Static-cluster.md#the-first-authority-of-an-ordered-formation) carry it. Whoever makes an authority in another way has to put it in, or its takeover needs a checkpoint.
- **Who checks it:** `authority-install`, `-register` and `-replace` against the key of the node; A before it makes its view, so what the authority says is what A does; a stored or replaced successor, which has to keep it. An older build at A does not look.
- **With a checkpoint** both have to say the same. Either is enough alone, but a checkpoint that is there and cannot be read blocks.
