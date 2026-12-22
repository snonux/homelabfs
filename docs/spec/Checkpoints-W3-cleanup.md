# W3 bounds and cleanup (task ib5)

> **What:** the room a trimmed stream holds back so that open grants can finish
> and it can be trimmed, and what is removed after a trim. **When:** before you
> change what an own stream accepts, or what a trim leaves behind.
> **Sections:** Room (classes, what a slot owes, proof, limits, what callers
> get), Resync install at the bounds, Receiver on a trimmed own stream, What is
> removed, Anchor compaction, Superseded resync stages, Default path, Not done. Not normative; the text below decides.

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md), first slice,
2026-12-22: what keeps a trimmed stream inside its bounds, and what is removed
after a trim. Off by default with the rest of retention. Unit tests only: no
lab run, no daemon command starts it.

## Room

A trim must append a `SourceRelease` before it frees anything, and nothing is
trimmed while the checkpoint lists a grant as unresolved. So a trimmed stream
must always have room for two things: the frames that finish what is open, and
the release frame. `OriginSource.ReserveRelease` holds both back.
`startRetention` turns it on for the trimmed stream; it lasts for that lifetime,
across `Reopen`.

### Classes

The class comes from the frame's bytes (kind, and the grant it names), never
from the caller. Only `AppendSpooled`, the trim's own writer, is a class of its
own; it takes nothing but a trim's frames.

| Frame | Accepted when |
|---|---|
| owed by an open slot | always: its room was counted when the slot opened |
| finishes something, but not counted (an acceptance or fragment that begins a slot here; transaction result, install, view barrier, complete; recovery) | everything owed, what it opens itself, and 1 release frame still fit |
| release frame | everything owed still fits; in a stream that is Short, always |
| new work: every other kind, a grant included | everything owed, what it opens itself, and 16 release frames still fit |

A release frame counts 1024 bytes. If an instance holds fewer than 16, it is as
many as one instance holds.

### What an open slot owes

| First frame in this stream | Later frames counted |
|---|---|
| grant, origin is this stream (O = A) | fragment, choice, selection, result |
| grant, remote origin (M = A) | acceptances of PREPARED, CHOICE and RESULT, selection |
| fragment of another node's grant (O) | choice, result |
| PREPARED acceptance of another node's grant (M = B) | acceptances of CHOICE and RESULT |
| CHOICE acceptance without one before it (DECLINE) | acceptance of RESULT |

- Each counts as the size of the first frame plus 4096 bytes. The result, or the
  RESULT acceptance, closes the slot. A DECLINE skips a frame; its room is free
  again when the slot closes.
- `ReserveRelease` reads the retained stream once, so slots that were open when
  retention was turned on count too. A slot whose first frame a trim passed is
  dropped at `Reopen`: the checkpoint had it resolved.
- A remote origin has no frame in its stream when it asks for a grant.
  `ExpectGrants(n)` announces n such operations; each counts 3 frames of the
  largest size (8 MiB, or an instance if smaller). `Origin.Submit` announces the
  operation before it sends it, and its fragment takes the place of the
  announcement. This is the one number a caller supplies. If it is too low, the
  fragment is still only taken with room for its choice and result; if it is too
  high, new work waits.

### Bound and proof

A set of n frames of at most B bytes together and b bytes each needs, behind an
open instance of c frames and u bytes (S frames and L bytes are its limits), no
new instance if it fits it, else at most
`min(n, (c+n-1)/S + (u+B-1)/(L-b))`: an instance is left only when it has S
frames or more than L-b bytes. "Fits" means that this many instances, or as many
as the set needs from a fresh instance on, are left.

1. *It is kept.* Writing a frame of the set takes one off n and its size off B.
   A frame that rolls lowers the bound by at least one instance; one that does
   not leaves c+n and u+B no larger. So the rest still fits.
2. *Nobody else breaks it.* Every other frame is accepted only when the whole
   owed set still fits behind it.
3. *So every open slot finishes*, in any order and mixed with other frames, and
   then nothing is owed.
4. *Then a trim works.* New work left room for 16 release frames and finishing
   frames for one, so a release frame fits. If small new work is refused at that
   point, at least one instance is sealed, and the trim frees it. The start is
   refused with `ErrLimit` for the limits where that would not hold: one
   instance; two when the release room is the whole second one; and instances
   that do not hold two release frames (one frame, or less than 2 KiB), where
   each release seals the one before it and so never gets rid of the last.

`TestDemandFitsIsSoundAndKept` checks 1 against the packing itself.
`TestReserveModelAlwaysFinishesAndTrims` walks 200 random streams with real
frames and trims: as sequencer with a remote and with its own origin, and as
remote origin; retention turned on at a random point, restarts, replicas away.
From the states where new work is refused, and from random others, it finishes
the open slots, trims, and needs an instance back and new work accepted.

The proof assumes that the replicas discharge the release and that the lease
holder's checkpoint covers the finished slots.

### Limits

- **Short.** A stream that was already so full that its open slots do not fit
  cannot be helped by a rule. Retention starts all the same, and `Reserve.Short`
  says so. Remedy: a higher instance bound (hard maximum 1024), or finish the
  slots in a lifetime without retention.
- **TooSmall.** With small limits a grant can be refused however much is
  trimmed. `Reserve.TooSmall` says so for a grant of 4096 bytes; a larger or an
  announced one needs more.
- **The recipient (M = B)** of another node's grants does not choose their
  number. Its first acceptance can be refused when the stream is full, and the
  grant then stays open at A and O. This role is not wired; A must get a promise
  of room from B before it grants.
- **Transactions** are classed but not counted. Nothing writes them to an own
  stream yet; whoever does must add their steps to `classify`.
- An operation that A denies keeps its room until its `Origin` is replaced,
  because denials do not reach the origin yet.
- A lease holder that names a new checkpoint in every pass uses up the 16
  frames: each release is discharged and then not reused. The holder must keep a
  checkpoint for two passes (stated at `RetentionLease`; task fb5).
- **Receiver checkpoints are new work.** If the own streams of several nodes are
  full at once, none can write the checkpoint that would discharge another's
  release, and all stay full, as before the reserve.
- A trim's release frame moves the source on, but `Origin` and `StreamAllocator`
  keep their own next position. Used on a trimmed stream they would encode an
  old one and gate. This predates the reserve and must be solved before roles
  and retention run on the same stream.

### What the caller gets

`segment.ErrNoRoom` (it is also `ErrLimit`) is returned only before a write.
The source is not poisoned and the position stays free. All other errors of an
append stay uncertain. `Admits` and `ExpectGrants` tell the two apart: on a
source or allocator that an earlier append left torn they return that error,
full or not, because no trim helps there. So `Machine` stops with it instead of
waiting.

- `StreamAllocator` returns it and stays open for both roles.
- `Machine` asks before it stages a grant. Without room it reports `Waiting`
  and keeps the request at the head; the next `Step` tries again. It is not
  told when a trim made room. Until then the whole closure waits behind that
  request, also for a grant that is too large ever to fit. A refused selection does not poison it; `Choose`
  can be repeated.
- `Origin` returns `ErrFull`. At `Submit` the operation was not registered or
  sent. Later the operation keeps the state of its durable frames (`Status`
  shows it): not committed, not lost, not finished, nobody gated. The
  redelivered message, or `Cancel`, tries again.
- `SubmitBarrier` asks for room too, for a body with one source per volume and
  admitted origin, and returns `ErrFull` before A hears of the barrier: A holds
  the whole closure until O's frame is durable. The room is asked for, not
  kept. If other new work takes it first, or A's body is much larger,
  `HandleBarrier` returns `ErrFull`, the barrier stays submitted and the
  closure waits for a trim, which can run, since no slot is open then.
- `Origin` asks for room before a fragment is sent to M ahead of its sync. If
  the stream still refuses after the send, that is uncertain and gates, since M
  may hold a frame that the stream does not.

This also holds without retention, at the hard bound of the stream.

### How much is withheld

`RetentionObservation.Reserve`, from the start on and after each pass, holds
the open slots and owed frames, `Full` (new work is refused now), `Short`,
`TooSmall` and `Withheld`: how many frames of the last instance new work can
never use. That is 16, or the whole instance if it holds no more than 16 frames
or 16 KiB. With few small instances this is a large part of the stream.

If the start fails after `ReserveRelease`, or the node closes, the caller's
source keeps the reserve. To use it without retention, open it anew.

### One undischarged release

Trim appends no release frame while the newest one of the stream, whatever
prefix or checkpoint it names, is undischarged; it reports `ErrNotDischarged`
for that frame. A replica that misses it would miss a later one too, so nothing
is delayed. Without this a replica that is away would cost one frame per new
checkpoint.

## Resync install at the bounds

`InstallResync` returns `ErrLimit` before it writes when the copy already holds
the maximum number of anchors, or when its short seal would be one seal more
than the opener accepts. The copy stays usable and opens as before. A copy at
the anchor bound cannot be resynced in place until a release of it was trimmed
and its anchors compacted (Anchor compaction); copies are not trimmed yet.

## Receiver on a trimmed own stream

A cursor below the base of its source returns `segment.ErrReleased`; it no
longer reads a missing file or a lower run. `Receiver` then goes on from the new
base. The frames it skips are other writers' frames. Its own checkpoints are
scanned right after they are appended, and one that was not is still pending,
so nothing is overstated. A `Flush` that reads while a trim is unlinking can still
fail once, unless `Exclusive` also excludes the receiver, which it must for the
receiver's appends anyway.

## What is removed, and when

The loop cleans up at the start of a pass, before any trim of that pass: once
per lifetime, after each pass that called `Trim`, and after a failed cleanup.

| Files | Removed when | Kept |
|---|---|---|
| `reclaim-<lease>` intents | nothing is left below the authoritative RELEASE anchor, and the intent's release frame is older than that anchor's | the intents of the current anchor's release; torn, renamed or foreign files; intents of another stream or origin journal |
| anchors `a<index>.anchor` below the authoritative one | it is a RELEASE anchor and nothing else is left below it (Anchor compaction) | all, while a lower instance or a remnant is left |
| `origin-spool-v3/tmp-<lease>-release` and `-anchor` | always: every earlier trim is settled, because the source was opened or reopened after it | every other name, so also the files of a resync install, which may be running (see below) |

- An intent is evidence and never permission, and nothing reads one to decide.
  Removing one changes no trim.
- An intent that could not be written whole is removed at once, best effort:
  its trim stopped before the anchor. So a full disk does not pile them up. A
  crash can leave a torn one, which stays.
- A cleanup failure is reported in `RetentionObservation.Cleanup.Err`, never in
  `Err`, and does not hold up the trim. A file that cannot be read stays and
  does not hold up the others.
- `RetentionOptions.Intents` must be able to list the directory
  (`segment.Backend`). Otherwise every intent is kept and `Cleanup.Err` says so.
- One trimmer per backend: a second loop on the same spool could lose a file
  in use. `RetentionOptions` states it. Copy trims, when added, must run on the
  same goroutine.

## Anchor compaction

A trim leaves one anchor per release, and the opener accepts at most 4096.
`OriginSource.CompactAnchors`, called by the cleanup above, unlinks those below
the authoritative one, so the bound no longer counts releases.

- **Why they can go.** A lower anchor explains which files may be missing below
  the next one. When no instance and no remnant is left there, the authoritative
  anchor alone explains the whole gap. Nothing else reads a lower anchor of a
  RELEASE-anchored stream: the sender, the receiver and the trim start at the
  authoritative one.
- **Crash.** The opener accepts every subset of them
  (`TestCompactAnchorsEverySubsetOpens`), so the order does not matter and one
  directory sync at the end is enough.
- **Failed sync.** The names are gone but a crash can bring them back. They
  count against the bound until a later sync worked; otherwise the next anchor
  could be number 4097 after a crash, and the stream would not open.
- **RESYNC on top.** Nothing goes. A copy whose install is not published yet
  reports the position before it from the lower anchors, and only the receiver
  knows whether it is published. So 4096 resyncs of a copy without one trim of
  it still end in `ErrLimit`.
- The source stays usable after a failure; the loop reports it in
  `Cleanup.Err` and tries again in the next pass. Only a trim that needs an
  anchor beyond the bound waits for it (`ErrAnchors`).

## Superseded resync stages

`Receiver.RetireResync` removes them. Nothing calls it yet, as nothing in the
daemon runs a resync; whoever wires resync calls it after an install and once
after a start.

A stage goes, together with its install root `root-<D>`, when the root pointer
names another stage and the policy in that stage's `INTENT` has a **higher
serial**. The serial counts per volume and replica and across promotions. E5
allows this from `INSTALLING` on; waiting for the pointer is stricter, because
until then the older stage is the one that a crash comes back to. So the
pointer's directory is synced first: after a failed sync the new pointer can be
visible and still be undone.

| Files | Removed when | Kept |
|---|---|---|
| stage `<D>/` and `root-<D>/` | superseded as above | the installed stage and its root; an equal or higher serial; a stage in `Kept` |
| `tmp-*` in the gated directory | a pointer exists | |
| `tmp-*` in a stage or install root | with the stage; also from a directory without `INTENT`, which is no stage yet | those of a stage that stays |
| `origin-spool-v3/tmp-<32 hex digits>` | always: installs hold the same lock | files of a trim (other names), unknown names |

- **Order:** install root, chunks, tables and `STAGED`, manifest, `INTENT`, with
  a directory sync after each group. After a crash the rest is a stage that
  lacks parts, and the next call finishes it.
- **Kept and reported.** Every file is checked before the first one goes. A
  stage with a damaged file (`STAGING_BLOCKED`), a file no stage writes, or one
  that cannot be checked any more because its table or manifest is missing,
  stays whole and is listed in `Kept` for the operator. This reads the whole
  stage once.
- If the pointer, its manifest or its `INTENT` cannot be read, or they name
  different policies, no stage is removed.
- A stage that is pinned again later is staged from nothing.
- A second receiver that installs on the same backend could lose a spool file;
  its install fails before the pointer and is repeated.
- A backend without `Rmdir` keeps the emptied directories.
- Nothing serves an old checkpoint from its stage or install root today. A
  holder that does must keep it from being retired while D is advertised.

## Default path

With `Retention` nil nothing calls `ReserveRelease` or the cleanup, and nothing
at all calls `RetireResync`. Every append
then checks one boolean more, and every written frame one counter; a cursor compares its position with the base,
which is 1 without an anchor. The changed error handling at the hard bound
("What the caller gets") applies there too.

## Not done

1. A caller for `RetireResync`: it comes with the wiring of resync itself.
2. Compaction of the anchors of a copy with a RESYNC anchor on top.
3. A replica floor in the v1 local trim: one more `storage.FloorHolder`. It
   needs a mapping from v1 journal frames to replicated v3 frames, which does
   not exist yet.
4. Room for receiver checkpoints when several nodes are full at once, and for
   the recipient role (Limits).
5. The next position of `Origin` and `StreamAllocator` after a trim (Limits).
6. **Nothing sends a refused message again** (review round 2, N3).
   `Machine.Resend` has no caller outside the tests, and nothing tells the
   `Machine` when a trim made room. Until then an operation refused after its
   grant stays open, and `Origin.Wait` ends only with its context. Due when
   roles and retention are wired together.
7. **Denials do not reach the origin** (review round 2, N5). Each denied request
   keeps its announced room until the `Origin` is replaced. On an empty stream
   with 64 MiB instances 4 of them fill 2 instances, 9 fill 4 and 37 fill 16;
   then every `Submit` is `ErrFull`. A denial is an everyday answer, so this is
   **required before roles run with retention**. It is not a small change: it
   needs a final state for a denied operation, the reply routed from the carrier
   (`Observe` drops it today) and bound to its session, and a rule for `BUSY`,
   after which A may still grant a repeated request.
