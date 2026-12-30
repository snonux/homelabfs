# Ownership, fencing and takeover, part 2 of 10: R17: stream continuation, reconciliation and RC17

> **What:** part 2 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 485-913 of the old single file (task v55), and since 2026-12-29 the
> stage-then-DECLINE route for a grant that O's disk never had. **When:** for
> old journal stream continuation and torn tails, ledger persistence,
> origin-only and replica-only reconciliation, stage-then-DECLINE and the RC17
> decisions. **Sections:** Old journal stream continuation and torn tails
> (G-04, stream route); Ledger persistence for reconciliation (G-10); Codec
> dependency for R02; Origin-only and replica-only reconciliation; A
> finished slot in the replay of a replica; 7r3
> clause-to-mechanism check; RC17 implementation decisions; and 1 more. This
> summary is not normative; the text below decides.

### Old journal stream continuation and torn tails (G-04, stream route)

**Route (redone after review).** After positive exclusion and A's seal, the
successor **continues the old journal stream** for every volume. The
`OriginStream` identity (including its journal incarnation) stays the same;
only the frame creator `Launch` changes to the successor's daemon incarnation.
This is the route that [Normal format](../Normal-format.md) already describes
("writing under a later daemon lifetime requires external reconciliation and
does not change old refs", `Normal-format.md:76-77`), and the `OriginStream`
doc comment states it too (`normal_types.go:10-11`). The external
reconciliation is `RECONCILING` plus the `LifetimeSeal`. Continuing the stream
keeps the existing graph rules for results (`normal_graph.go:165`) and fragments
(stream equals the grant's origin stream) valid. The new incarnation is carried
at the session level and by the frame creator, not by a new stream.

Old frames are never rewritten. The first frame the successor appends to each
continued stream is its `LifetimeReport` for that stream.

Options considered for a crash during an append (`segment.OriginSource` writes
one exclusive file per frame and syncs the file and its directory before
`Append` returns, so the last file can be complete but unacknowledged, or
partial):

1. **Fail closed forever (status quo).** Safe, but every crash during an append
   would need an operator. That contradicts automatic recovery of ordinary
   failures ([Recovery](../../Recovery.md)).
2. **The origin truncates or repairs on reopen by itself** (like the v1
   `Repair` callback). Rejected. It contradicts `Normal-format.md:202-205` and
   `Filesystem-service.md:44-46`, and the origin alone cannot know whether its
   bytes were asserted durable to M.
3. **A fresh journal incarnation per lifetime** (round-1 choice). Rejected: a
   successor DECLINE or result in a new stream breaks `normal_graph.go:105` and
   `:165`.
4. **Chosen: an evidence-preserving tail release that A authorizes.** It is the
   all-origin form of the v1 rule ([Journal format](../Journal-format.md#torn-tails-corruption-and-recovery)):
   ignore an incomplete tail only after authority proves that no protected or
   accepted record is discarded, keeping the original as evidence.

The rules:

- A **complete, decodable, creator-matching** final frame counts as present. Its
  file and directory are resynced, and the stream continues after it. A COMMIT
  in it is a durable COMMIT that may have been synced, and is adopted (boundary
  class `pending`).
- A **partial** final frame (sequence n) is not a durable choice. `LOCAL_VERIFY`
  records it as torn-tail evidence (stream, n, length, SHA-256) in the
  successor's report, and leaves it in place. A classifies it against its
  continuous ledger:
  - The test is on **what O asserted durable, not on which frame an acceptance
    targets.** An acceptance may target an earlier frame and still carry
    `DurableThrough >= n` (`normal_validate.go:37,40` require only
    `DurableThrough >= Target.Sequence`). So A checks **every retained
    acceptance for that stream, in every phase that carries `DurableThrough`**:
    CHOICE (2) and RESULT (3). PREPARED (1) always carries 0. The same test
    applies to any other durable-prefix assertion A holds from O for that
    stream: the R01 `Durable.Through` control body
    ([Replication protocol](../Replication-protocol.md), R01 message-schema
    addendum), `NormalFrontier.Durable`, the `Sources` of a `NormalRecovery`,
    and the `SourceCoverage.Through` of a retained barrier or frontier. The list
    is not exhaustive: any durable-prefix assertion counts.
  - If every such value is below n, nothing at or past n was ever asserted
    durable. A lists the evidence in the `LifetimeSeal`'s `Torn` field. Only
    after the seal is durable does the successor **release** the tail
    ([path and order below](#torn-evidence-release)). The stream then continues
    at sequence n.
  - If any value is n or more, bytes that were asserted durable are missing.
    That is corruption, not a torn write. The closure goes to `QUARANTINED`,
    M's retained bytes are preserved as evidence, and only `er3` or explicit
    loss recovery may proceed.
- A missing or bad frame **before** a later frame is corruption, as in
  [Journal format](../Journal-format.md#torn-tails-corruption-and-recovery).
- When A is not continuous (`er3`/`gr3`), the same classification uses the
  sealed survey's acceptance evidence in place of A's ledger.

#### Torn-evidence release

The released evidence lives **outside the stream directory**, so
`OpenOriginSource` stays truly unchanged. Its `discover` (with the R13 rolling
source, together with the frame-size check in `readFile`) rejects any entry in
`OriginDirectory(stream)` that is not a mode-0600, single-link frame or seal
file, so a subdirectory or foreign name there would break every later reopen. The
evidence path is a sibling tree under the same `origin-v3` root:

```text
origin-v3/torn-evidence/<cluster>/<volume>/<generation>/<configuration>/e<epoch20>/<origin>/<journal-incarnation>/s<sequence20>.<sha256-hex>.partial
```

It mirrors `OriginDirectory(stream)` after the `torn-evidence` component.
`torn-evidence` cannot collide with a cluster UUID, and no code scans the
`origin-v3` root. The tree is on the same filesystem as the stream, so the
rename is atomic.

Permissions: every evidence directory is mode 0700, owned by the daemon UID,
with no symlink component (the same private-parent rule as the stream
directories). The evidence file keeps the frame file's own inode: mode 0600,
link count 1, bytes unchanged.

Order (R18 implements it; any failure stops and keeps state for retry):

1. Verify the partial file's length and SHA-256 against the sealed `Torn`
   entry. On a mismatch, refuse and go to `QUARANTINED`.
2. Create each missing evidence directory with mode 0700, fsyncing its parent
   after each creation.
3. fsync the partial file, so its bytes are durable as they are.
4. If the target name already exists: if its bytes match the sealed hash and
   the stream file is gone, the release is already done (continue at step 6).
   Otherwise refuse and go to `QUARANTINED`. The target name includes the
   hash, so a match proves identity.
5. `rename` the stream file to the target name.
6. fsync the evidence directory, then fsync the stream directory.
7. `OpenOriginSource` the stream. It now sees a contiguous prefix through n-1
   and resyncs it.

After a crash, the file is in exactly one of the two places, because the rename
is atomic. Retry repeats from step 1 for whichever copy exists, and steps 6 and
7 are idempotent. The bytes are never modified or deleted.

R18 adds the read-only inspection (verified prefix plus torn evidence) and this
sealed release operation. Neither is an automatic repair: each release needs a
matching durable `LifetimeSeal`. `origin_source_test.go:97` stays valid, and
`fsservice` v1 behaviour is untouched.

### Ledger persistence for reconciliation (G-10)

**A's grant ledger.** Options considered:

1. RAM only. Enough while A is continuous, but nothing durable is left for a
   later survey.
2. Durable before every send. That is G-13; R01 decided A appends grant frames
   asynchronously and O's synced fragment is the first durable copy.
3. **Chosen:** keep the RAM ledger, plus one **durable per-lifetime seal**
   written at reconciliation: the new kind `LifetimeSeal`
   ([R02 dependency](#codec-dependency-for-r02)).

Before A installs the successor of node O for a closure, A appends and syncs
one `LifetimeSeal` to its own origin stream for the closure member with the
lowest volume UUID. Every ref in it must resolve to durable bytes, so A first
flushes its pending asynchronous grant and acceptance frames for O's old
lifetime. The seal is the "continuously retained and now durably sealed grant
ledger" that `Takeover.md:88-93` accepts as frontier evidence. It is not a
transition promise and carries none: a restart under continuous A allocates no
epoch or term, so the rule that a new proposal exceeds every validated promise
is untouched.

**M's acceptance ledger.** Options considered:

1. RAM only.
2. Synchronous persistence before emitting. Rejected: it adds a disk wait to
   every normal acceptance, against "initially RAM"
   (`Replication-protocol.md:206-210`).
3. A separate side store or format. Rejected: new format and storage, for no
   gain.
4. **Chosen:** M persists each acceptance it emitted **asynchronously, as the
   exact existing `MemoryAcceptance` frame (creator M), in M's own origin
   stream** for that volume, under `origin-v3/.../<M node>/<M journal
   incarnation>/`. The creator equals the stream origin (G-03). The existing
   3.0 codec accepts this; nothing new is needed.

A durable acceptance records that it was emitted. It is evidence for seals and
surveys. It never proves current retention, never satisfies a protocol phase
and never releases retention. B does the same, for use as evidence by
`er3`/`fr3`. The 4096-frame source cap applies, and rotation is R13/R15 work.

### Codec dependency for R02

**This is a dependency for R02 (the implementation of the R01 format
additions), not something the existing codec carries.** R17 asks R02 (or the
task the orchestrator assigns it to) to add the following as **normal 3.1
`HFSNREC` record kinds** (minor 1). Existing 3.0 kinds, bytes and goldens stay
unchanged. A 3.0-only reader rejects a minor-1 frame, as the strict
version rules already require, and upgrade order is `rr3` work. Kind numbers 14
and 15 are provisional. If R12 or R13 claims them first, R02 assigns the next
free numbers. `NormalRef.Kind` widens from `enum=1:13` to cover them.

`TornTail = Stream:OriginStream || Sequence:u64 min=1 || Length:u64 ||
SHA256:Hash`.

| Kind | Fields (declaration order is byte order) | Validation (`validateNormal`) |
| ---: | --- | --- |
| 14 `LifetimeReport` | `Authority Hash`; `Old, Successor Launch`; `Attempt uuid`; `VerifiedThrough u64` (last verified frame of this stream; 0 if none); `Last *NormalRef` (exact ref at `VerifiedThrough`); `Torn *TornTail`; `Fragments, Choices, Results []NormalRef` (frames of the `Old` launch in this stream; a grant appears here as its `OriginFragment`, since `NormalGrant` frames live in A's stream; max 4096, sort); `Exclusion Hash` | Creator == `Successor`; `Successor.Node == Old.Node == Stream.Origin`; `Successor != Old`; record `Sequence == VerifiedThrough+1`; `Last` present iff `VerifiedThrough > 0`, with `Last.Stream == Stream` and `Last.Sequence == VerifiedThrough`; if `Torn` is present, `Torn.Stream == Stream` and `Torn.Sequence == VerifiedThrough+1`; ref kinds are fragment / choice / result, each with `Stream == ` this stream and creator `Old`. |
| 15 `LifetimeSeal` | `Authority Hash`; `Old, Successor Launch`; `Attempt uuid`; `State u8 enum=1:2` (EMPTY=1, COMPLETE=2); `IssuedThrough u64`; `Grants, Unresolved []NormalRef` (grant refs; max 4096, sort); `Retained []NormalRef` (acceptances A emitted to `Old`; max 4096, sort); `Reports []NormalRef` (one `LifetimeReport` per continued stream; max 4096, sort); `Torn []TornTail` (max 4096, sort); `Exclusion Hash` | `Successor.Node == Old.Node != ` creator node; `Successor != Old`; `Unresolved ⊆ Grants`; EMPTY means `Grants`, `Unresolved` and `Retained` are empty (`Reports` and `Torn` may be non-empty); every `Torn` entry equals the `Torn` of one listed report; ref kinds as named. |

Graph rules (`VerifyNormalGraph`):

- **`LifetimeSeal`:** its creator equals the `Sequencer` of the `NormalAuthority`
  whose hash is `Authority`. The verifier gets those authority bytes as an
  **explicit input**, not from the graph: the exact `HFSNOBJ` authority object
  (object kind 1) of the installed authority. The node holds it in its control
  root, verified in `DISCOVERING` (G-06). This matters for an EMPTY seal, whose
  graph may hold no record that embeds the authority. If the input is missing
  or its hash differs, verification fails as missing evidence. Every listed ref resolves to actual bytes. Every
  listed report has the same `Old`, `Successor`, `Attempt`, `Authority` and
  `Exclusion`.
- **Narrow change to the `OriginChoice` rule at `normal_graph.go:105`.** Today
  it requires `r.Creator == g.OriginLaunch`. Also accept `r.Creator !=
  g.OriginLaunch` when **all** of these hold:
  - `p.Choice == DECLINE` (which already implies `p.Prepared == nil`,
    `normal_validate.go:27`);
  - the graph contains a `LifetimeSeal` S with `S.Old == g.OriginLaunch`,
    `S.Successor == r.Creator`, `S.Authority == NormalAuthorityHash(g.Authority)`,
    and `p.Grant ∈ S.Unresolved`;
  - S lists a `LifetimeReport` in stream `r.Stream` whose sequence is below the
    choice's sequence.

  `r.Stream == g.Origin` stays as it is. A successor COMMIT of an old-lifetime
  grant stays rejected.
- <a id="successor-fragment-rule"></a>**Narrow change to the `OriginFragment` creator
  rule** (2026-12-29, for [stage-then-DECLINE](#stage-then-decline)). *Before:* the
  check of a single frame (`originFragmentContext`) required
  `r.Creator == g.OriginLaunch`. It becomes `r.Creator.Node == g.OriginLaunch.Node`,
  and a fragment by another launch of that node must enclose an ordinary grant
  (kind 3). That a frame decodes gives it no right. Who **acts** on such a fragment
  (retains it, answers it, counts it as staged, builds a choice or a selection on it)
  needs the seal that permits it:
  - with a graph: a `LifetimeSeal` S with `S.Old == g.OriginLaunch`,
    `S.Successor == r.Creator`, `S.Authority == NormalAuthorityHash(g.Authority)` and
    the grant's ref in `S.Unresolved`. S lists a report in `r.Stream` whose sequence
    is below the fragment's;
  - without a graph: the node's own record of the installed seal, which names exactly
    this grant and this launch (`record.Adoption`).

  Without it the fragment is refused, so the ordinary path goes on refusing a grant of
  another launch. Older readers cannot decode such a frame: every admitted node needs
  the new reader before a node writes one (`rr3`).
- **No change** for `NormalResult` (`:165` checks only the stream, which is
  continued) or `MemoryAcceptance`: a result written by the successor in the
  continued stream already passes.

**Owners.** The codec, validation and graph work is R02's (`ny4`'s
implementation task), or the task the orchestrator assigns. The sealed tail
release, the read-only inspection, the exclusion attestation and the restart
runtime are R18's. R02b (`9z4`) implemented kinds 14 and 15, so `7r3` can
encode the `staged` and torn-tail classes; the `WAITING(codec-3.1)` hold no
longer applies.

### Origin-only and replica-only reconciliation

These phase rules cover the restart of node O under a continuous A.

**Report and seal (`RECONCILING`).** For each continued stream, the successor
acts as a recovery-only reporter on its intact disk (`Takeover.md:83-85`). It
builds the exact `LifetimeReport` frame for the next sequence of that stream,
which is n when a tail will be released. It sends the bytes to A as a normal3
record over the recovery-only session, without appending them yet. A checks
every report against its ledger. Any difference between grants, choices or
bytes sends the closure to `QUARANTINED`, with both versions kept. A then
appends the `LifetimeSeal`, which names the reports by their exact refs. In
`INSTALLING` the successor releases sealed tails and appends the identical
report bytes. Appending the same bytes again is a no-op, so a retry after a
crash is safe. Between the seal and that append, the seal's report refs have
no bytes yet. Graph verification then reports them missing, as it does for any
absent ref, and the reports count as not yet durable. If the successor crashes
in that window, the next lifetime starts again at `STARTING`. A writes new
seals with a new `Attempt`: one per earlier launch that still has unresolved
grants or frames in the stream, each naming the new `Successor`, each with its
own report. The old seal stays as evidence. A seal whose report refs never
come to exist is void: the DECLINE rule needs a listed report that is actually
present. While O is unreconciled, A issues no grant to O. The closure's
single outstanding grant still blocks other origins while an O grant is
unresolved, as normal operation does (`Replication-protocol.md:159-160`).

**Worked example: re-seal after a successor crash.** Node O, one stream S.

1. `launch0` holds grant g1, staged as an `OriginFragment` at S:5, with no
   choice. Its last frame is S:6 (complete). `launch0` crashes.
2. `launch1` restarts. It builds report R1 at S:7 (`Old=launch0`,
   `Successor=launch1`, `VerifiedThrough=6`, `Fragments=[S:5]`). A writes seal
   Σ1 (`Old=launch0`, `Successor=launch1`, COMPLETE, `Unresolved=[g1]`,
   `Reports=[R1]`). `launch1` appends R1 at S:7, then crashes before it
   appends the DECLINE.
3. `launch2` restarts and verifies S through S:7. Two earlier launches now need
   seals, so `launch2` builds two reports, each at the next sequence:
   - R2a at S:8: `Old=launch1`, `VerifiedThrough=7`, `Fragments=[]`. It covers
     R1, the only frame `launch1` wrote.
   - R2b at S:9: `Old=launch0`, `VerifiedThrough=8`, `Fragments=[S:5]`.

   If S had ended in a torn file, only the first report (R2a, at the torn
   sequence) would carry `Torn`.
4. A writes Σ2a (`Old=launch1`, `Successor=launch2`, EMPTY, because `launch1`
   had no grants; `Reports=[R2a]`) and Σ2b (`Old=launch0`, `Successor=launch2`,
   COMPLETE, `Unresolved=[g1]`, `Reports=[R2b]`), both with the new `Attempt`.
   Σ1 stays as evidence.
5. `launch2` appends R2a and R2b, then the DECLINE for g1 at S:10. The graph
   rule accepts it through Σ2b: `Old == g1.OriginLaunch == launch0`, creator
   `launch2 == Successor`, g1 is in `Unresolved`, and R2b (S:9) is below S:10.

Variant: if `launch1` had crashed **before** appending R1, S ends at S:6.
`launch1` wrote no frames and held no grants, so only `launch0` needs a seal.
R2 goes at S:7 with creator `launch2`, and Σ1 is void because R1 never exists.
A still records `launch1` as revoked.

**Incoming boundary classes** ([table above](01-recovery-unit-and-restart.md#loss-restart-and-composition-boundaries))
under an origin-only restart:

| Class (seed) | Origin-only restart treatment |
| --- | --- |
| Grant, candidate or PREPARED_ACCEPT; no durable choice (`staged`) | That no durable choice exists is proved by the seal ([only if the seal does not end too early](01-recovery-unit-and-restart.md#t2-short-seal)). If the grant is durably staged in the old stream: after `INSTALLING`, the successor appends a DECLINE for it in the continued stream (allowed only by the R02 graph rule above), and A resolves NO_EFFECT by the ordinary rule. The successor never COMMITs an old-lifetime grant, and acceptances sent to the old incarnation are void. If the grant is **not** durably staged at O, the successor stages it and then DECLINEs it, but only if every earlier return of O was completed, and under the other conditions of the [stage-then-DECLINE route](#stage-then-decline) below. Otherwise it stays `WAITING(origin-grant-not-durable)`. |
| Partial final frame (torn tail) | Classified by G-04. If no retained acceptance (or other durable-prefix assertion) for the stream has `DurableThrough >= n`, the tail is released under the seal to the `torn-evidence` tree, and the grant is then treated as `staged`. Otherwise `QUARANTINED`. |
| Durable DECLINE; NO_EFFECT/result incomplete (`decline`) | A completes the NO_EFFECT selection. The successor appends the result to the continued stream, and M retains it. |
| Durable COMMIT; COMMIT_ACCEPT, selection or result unknown (`pending`) | The successor resends the exact commit fragment from its verified disk. M accepts again over the successor's session. No `MemoryAcceptance` field names the origin incarnation, so the new incarnation is bound at the session level, not in the acceptance bytes. A selects, if it has not yet. RESULT_PROTECTED continues with the result appended to the continued stream. No re-execution. |
| Selected and result protected; publication barrier incomplete (`result`) | A finishes publication. The old frontend domains count as excluded through `EXCLUDING`; their acknowledgement is never assumed. |
| Published with lost or unobserved reply (`published`) | Nothing changes at A. The result stays the stable answer for the claim, and the old frames stay pinned. |
| External reply completed (`replied`) | Preserved. The old frames stay pinned until a verified replacement and protected release exist. |

<a id="stage-then-decline"></a>**Stage-then-DECLINE: a grant that never reached
O's disk** (decided 2026-12-29 under the owner's delegation, after the
[model check](#consistency-with-the-dz3-model); the owner may override). A issued
grant g to `launch0`, and O's stream holds neither a fragment nor a choice for it.
A may hold a fragment F0 of `launch0` and a PREPARED acceptance for g: O sends F0
before its own sync, and the acceptance carries `DurableThrough` 0. Neither states
anything about O's disk. O's DURABLE does, also one for F0 or for a frame that A never got. *Before:* always `WAITING(origin-grant-not-durable)`.
*Code:* only the lab restart of node C (`all_origin_nfs_lab_restart`, off by
default). Everything else waits as before.

**Conditions.** All must hold:

1. **Nothing older is open.** `launch0` is O's last launch under this authority. If O had
   others before it, each return between them was **completed**: A admitted that launch,
   and every slot of the launches before it is published (2026-12-30; *before:* only O's
   first return). A knows it by its own seals and reports of those returns, and O's
   stream has one report for each, by the launch that came, about the one right before it.
   No node but A can hold frames of O's stream (no copies elsewhere; A's own and its
   checkpoints: [part 20](20-return-above-a-floor.md)). Otherwise the closure is `WAITING(origin-grant-not-durable)`.
2. A is continuous. It has the exact grant frame, of kind 3, durable in its own
   stream below the seal. g is not selected. If A is not continuous, this is `er3`.
3. A holds no CHOICE or RESULT acceptance for g. One of them with a report that
   lacks the fragment is `QUARANTINED`. So is a fragment or a choice of O for a
   grant that A does not know. A PREPARED acceptance is no obstacle: it names the
   grant and not the fragment, so the seal lists it in `Retained` as it is.
4. All `EXCLUDING` facts hold for `launch0` **before** the successor reads the
   stream. From then on A refuses every message of `launch0`, also one that was sent
   long before and arrives after the seal.
5. The report comes from a complete scan. **No report of this attempt**, of whatever
   launch, lists a fragment or a choice for g. It does not
   [end too early](01-recovery-unit-and-restart.md#t2-short-seal); by (1) the only
   statements to compare with are A's: every DURABLE of `launch0` that it took, also
   on a session that ended.

**At A.** The `LifetimeSeal` lists g in `Grants` and in `Unresolved`. A makes it
durable and installs it. The answer to the successor carries the seal's bytes and the
exact bytes of the one grant frame. Only under the installed seal, and only while A
holds no choice for g, A forgets F0 in its memory role and in its frame store. It
keeps the PREPARED receipt. It forgets by creator `launch0`, so a repeated request
never removes the successor's fragment. Before the seal, F0 in A's memory is no
difference from the report. If A had no PREPARED acceptance yet, F1 gets it by the
ordinary rule; it entitles nobody to a COMMIT.

**At the successor.** It checks the seal: made by A's sequencer launch; this
successor, attempt, authority and exclusion; g in `Grants` and in `Unresolved`. It
checks the grant bytes: their ref is that of g, the kind is 3, `OriginLaunch` is
`launch0`, the stream is this one. Then it writes, in this order, each step durable
before the next:

1. the release of a torn tail that the seal names (G-04);
2. the report;
3. the fragment F1: creator `Successor`, `GrantBytes` exactly the bytes from A;
4. the DECLINE of g, whose `Fragment` names F1. The R02 graph rule for it needs no
   change.

A repeated step writes identical bytes or finds them. The successor never COMMITs g,
whatever acceptances exist for it. A takes F1 and the DECLINE only by the seal
([fragment rule](#successor-fragment-rule)) and resolves NO_EFFECT by the ordinary
rule. **The slot stays reserved** until NO_EFFECT is selected and its result
protected; no other grant passes it before.

**A loss on the way.** A torn tail that was released under a durable seal is no mark
of a loss: the seal names its length and hash, and G-04 has compared it with every
statement. If the successor stops before A has admitted it, its return is not
completed and condition 1 refuses every later one: g stays unresolved and its slot
reserved. So nobody has to prove from O's disk that F1 was permitted. After a completed
return F1 is a frame of the successor for a published slot, which A has too.

**What a wider rule would need**, and this one leaves out:

- A return after one that was not completed: exclusion facts, a report and a seal for **each** earlier
  launch, also one that never got a report; no install while an unresolved grant is
  in no seal; and the seal's exact bytes durable at O before F1, so that a later
  launch can prove its right.
- Copies on other nodes: who collects the statements of every admitted node about
  O's stream, and when (after each has refused `launch0`, before the seal). A node
  that is down means `WAITING`.

A's committed view does not change during any of this. A restarted non-owner
never serves its local applied tree; its reads route to A. Unknown results are
rebuilt from the immutable grant and selected evidence, never by re-execution.
Old frames stay pinned as sources (`pin`) until `8r3` replaces them.

**Replica-only restart.** This is an R member whose old lifetime had no
unresolved grants: the seal is EMPTY, or COMPLETE with an empty `Unresolved`.
It goes through the same phases and then `CATCHING_UP`. Catch-up replays exact
source frames, or installs a pinned verified checkpoint plus suffix, into gated
private roots, by `5r3` delivery and the receiver checkpoint record of R12. A
trimmed-history start without that checkpoint path is
`WAITING(checkpoint-bootstrap)`. Current genesis-only replay is not
checkpoint-aware startup.

### A finished slot in the replay of a replica

Added 2026-12-29 (`hb5`). A replica that rebuilds a view from frames
(`fsservice.CheckReplicaPublications`, `CheckGenesisPublications`) accepts a
slot whose grant names launch `Old` of origin O, and that another launch `S` of
O finished, in these forms (`replication/verify/successor.go`):

- `staged`: the DECLINE and the result are of S.
- `pending`, `decline`: the COMMIT or DECLINE is of `Old`, the result of S.
- `staged` without the grant on O's disk: the fragment, the DECLINE and the
  result are of S. A checkpoint takes such a slot only with A's seal between grant and selection (`closure.stagedByRight`).

O is neither A's nor B's node. All of the following must hold, or the slot is refused:

1. A's stream of the grant is held without a gap from the grant to A's receipt
   for the frame of S: CHOICE for a DECLINE, RESULT for a result. Between the
   two lies exactly one `LifetimeSeal` for a launch of O, and before the
   receipt for the DECLINE if S declined. It may lie behind the certificate of
   an old COMMIT, which A can have selected before `Old` ended.
2. The seal is A's, of this authority, with `Old` and `Successor` = S,
   `IssuedThrough` at or past the slot, and the grant in `Grants`. The grant is
   in `Unresolved` if and only if S declined it.
3. The report that the seal lists for O's stream is held and agrees with the seal. It lists the
   fragment, and behind it as `Choices` exactly the selected choice of `Old`, or none if S declined, and
   no result. If the fragment is of S, the report lists none without a result instead. A write frame that
   it names as `Last` is listed. It lies before every frame of S for this slot.
4. The result is the grant's fixed value for the certificate's outcome.

Decisions (fail closed): a second seal for O within one slot is refused, so also the re-seal of the
[worked example](#origin-only-and-replica-only-reconciliation), until a daemon can write one. So is a
seal in another stream than the grant's (several volumes). The evidence of such a slot names one source
of O's stream, as A's own does: S through the result, also for the frames of `Old`. A view takes any launch of
O's node there; the verifier has the proof. `verify.Config.Journals` is nil at A's sequencer, which takes none of this.

**Own writes of S** go on in this journal, at each return again (a new one is taken too). A slot granted here to
another launch than the last writer W, whoever ends it, needs the change proved (`verify.CheckHandover`). From the
certificate of the journal's last slot (or, if not held, A's last frame in the cut) to the grant, A's seals for O must
lead from W to that launch without a break. Each has `Unresolved` empty and `IssuedThrough` below the slot; its report
lies behind W's frames, in order, `Last` is of the launch that ended, and no write is unpublished. A cut that ends in
S's report or lists its slot here is A's word for the change. Any other writer within a journal is refused. Behind a
return the held journal, from its last slot to this one's result, has no write frame but this slot's (`CheckJournal`).
**Limit:** a node without A's frames between that certificate and the cut's end calls a missing first seal `UNAVAILABLE`. It
cannot see a seal there for a launch that never came, which a node with them refuses; that launch wrote nothing here.

A journal belongs to the launches that A's grants name in it, not to who wrote its last frame.
A checkpoint shows that by its slots, and for older slots by its claim artifacts.

### 7r3 clause-to-mechanism check

| 7r3 clause (reconciliation table) | Mechanism |
| --- | --- |
| Restart under installed multi-origin authority | Scope table plus authority discovery (G-06). |
| Reconcile origin journals | `EXCLUDING` before any read, `LOCAL_VERIFY` read-only verification, `LifetimeReport` against A's ledger, `LifetimeSeal` (G-10), sealed tail release and continuation of the old stream (G-04). |
| Unknown slots | The boundary-class table: DECLINE by the successor under the R02 rule, adopted COMMIT, or WAITING/QUARANTINED. |
| Unknown results | Rebuilt from the immutable grant and selected evidence, and reprotected through RESULT_PROTECTED in the continued stream. |
| Committed logical cut | A's continuous view is unchanged. Non-owner reads route to A. Replica backing catches up through `CATCHING_UP`. |
| Preserve incarnation fencing | Fresh lifetime, revocation in the recovery-only handshake, `EXCLUDING`, the seal's `Successor` binding and the explicit `INSTALLING`. |
| Checkpoint-aware trimmed startup | `CATCHING_UP` through a pinned checkpoint plus suffix. Otherwise `WAITING(checkpoint-bootstrap)`. |

### RC17 implementation decisions

Status: implemented by task `yz4` (RC17), 2026-12-12, pre-zq3, in
`internal/recovery/loss` (plan, approval, `L0`–`L7` machine, step store,
namespace set and rejection mapping, `Command` with the audit outcomes),
`internal/journal/record/normal_loss*.go` (kind 19 codec and graph rules) and
`internal/admin/loss_codec.go` (operation names, request type, canonical plan
and approval documents, `LossEvent` audit record). `fullrestart.Coordinator`
gains `OfferLoss`, which puts RC17's computed offer into the report. Sim R08
is defined in [Simulation](../Simulation.md#accept-loss-scenario-r08-rc17).
Nothing is wired into the admin server, the daemon or the serving path (W1,
W2), and loss activation stays gated until grants carry typed request
identities (W2). Each decision below is **decided 2026-12-12 under the owner's
delegation; the owner may override**.

- **Numbering.** Kind 19 shares HFSNREC minor 2 with the RC05 kinds 32/33;
  `NormalRef.Kind` stays `enum=1:33` and 16 and 20..31 stay holes. A
  `LossSuffix` set sorts and is unique by stream (one suffix per stream); a
  `PreservedCopy` set by (holder, stream). `NormalRequestID` is a Go value
  (`loss.RequestID`) only: its wire codec belongs to the W2 request-document
  version.
- **Graph rules.** `record.VerifyNormalLoss(open, frame, successor,
  predecessors)` takes the stream's first `OriginOpen` frame as well, so
  "directly after the first open" is checked on bytes (same stream, same
  creator, sequence 1 then 2). Each volume's new epoch must exceed the one of
  every predecessor (bb5). `record.VerifyLossLineage` refuses any ref
  inside an excluded suffix.
- **Registry.** `internal/coord` has neither `loss_hold` nor the namespace
  serial counter. `L2` runs against the `loss.Registry` interface, implemented
  in the simulator by `MemRegistry`; adding both to coord is W2. `Reserve` is
  idempotent by transition. The emergency registry is the `loss.Emergency`
  interface (`MemEmergency` in the simulator).
- **Plan and approval wire.** The plan keys are `evidence_sha256`, `cluster`,
  `closure`, `transition`, `expected_registry_revision`,
  `expected_policy_revision`, `emergency` (`revision`, `intents`, `active`;
  both arrays must be empty), `predecessors`, `cuts` (`volume`, `authority`,
  `sequencer`, `serial`, `certificate`), `baselines`, `suffixes`,
  `uncertain`, `preserve` (`holder`, `stream`, `through`, `last`), `former`
  (`launch`, `route`, `attestation`; never route `none`), `prospective`
  (`a`, `b` on distinct nodes) and `observed_max_serial`, encoded like the
  evidence report. The approval's `approver.pid` is `null` when unknown and
  `acknowledged.excluded_slots` is copied from the report's offer.
- **Audit record.** `LossEvent` is a separate record type (the admin event
  fields plus `closure`, `plan_sha256`, `approval_sha256`, `transition`,
  `step`). `AuditLog` still validates only admin1.0 `Event` lines, so W2 must
  extend it before writing loss events to that file. An unknown operation's
  single `denied` event uses the admin1.0 `Event` spelling. A refusal before
  `L1` completes has `step` `null`; a hold names the step it stopped before or
  in.
- **Step boundaries.** `L2` completes once the reservation passes the
  rollback check; the spec's "last, re-read the emergency registry" is the
  recheck before `L3`, at the same boundary. An unreadable emergency registry
  is a machine hold (`emergency-unreadable`, a wait), not a new report wait
  reason; how holds are reported beyond `loss-status` is W2. Holds write no
  completion. A `registry-rollback`, `exclusion-unproven` or
  `emergency-unreadable` hold is retried: a resume reruns the held step under
  the same plan digest. A stored attempt bound to another plan refuses.
- **Emergency-active is terminal.** (Review round 1.) An `emergency-active`
  hold appends a durable hold entry (`Entry.Hold`, no completion) to the step
  store. From then on `New` refuses the transition and `Run` refuses on the
  same machine, also after the emergency workflow ends: the old plan's
  predecessors and cut are stale once successor authorities carry the
  emergency generation. Only a superseding plan and approval under a new
  transition continue the closure, as "Emergency recheck" requires. The
  reservation and `loss_hold` stay; releasing or superseding them is W2.
- **Approval on every run.** (Review round 1.) `L1` verifies the token against
  the exact plan bytes, the current evidence digest, the registry and policy
  revisions and the emergency state, and persists the token's digest. Every
  later run (`loss-resume`, or `accept-loss` over a stored attempt) requires
  the presented token's digest to equal that stored digest; anything else,
  including a fresh approval of the same plan, is rejected with no effect.
  The evidence digest and the registry and policy revisions are checked at
  `L1` only, because `L2` itself moves them; the emergency state is rechecked
  before each of `L3`–`L7`.
- **`L4` inventory.** For each predecessor, every former launch's
  origin-choice domain, the old A's sequencer gate and the old B's partner
  memory, closed by the RC08 `Closer` with the re-verified exclusion
  attestations. The promises come from the `Lineage` input (the RC09
  controller's derivation: one per predecessor, one transition, the
  reservation revision), persisted through the RC07 store interface at A and
  B.
- **Kind-19 frames.** New A's stream is the `Lineage` input; the open's and
  record's operation and segment UUIDs are derived from the transition and
  `Observed` is zero, so a resumed attempt writes byte-identical frames.
- **R08 wait reason.** Old A's report is `MISSING` and no equivalent exists
  because no source holds K3. Under the RC16 priority the report's
  `wait_reason` is therefore `missing-report`; the `missing-source` of R08
  step 5 names why no equivalent is possible. R08 asserts `missing-report`.
  Nobody holds K3's grant, so the offer's `excluded_slots` is 0 and K3 is
  reported through the excluded suffix and `unknown_outcomes`.

### Consistency with the dz3 model

[AllOrigin.tla](../../../spec/tla/AllOrigin.tla) profile `AllOriginRestart`
(remote origin X, `Transition="none"`) maps onto this addendum like this:

- `STARTING` is local and below the model: the new incarnation takes no
  protocol role until exclusion completes.
- `FenceOrigin` → `EXCLUDING`. It precedes the next step, as in the model.
- `RestartOrigin` (needs `OldActive /\ OwnerRunning`, which is continuous A, an
  intact disk, and `originFenced`) → `LOCAL_VERIFY`+`DISCOVERING`.
- `ReconcileOrigin` → `RECONCILING`+`INSTALLING`. It needs every grant to X to
  have `disk>0`, so this profile does not have the stage-then-DECLINE route (the
  profiles below do). It resets X's `learned` (old-incarnation acceptances are void) and
  sets `pin` (old sources stay pinned).
- `Grant` refuses `known` origins, which matches "no grant to an unreconciled O".
- The successor's DECLINE is the model's post-reconcile `Decline`. The model
  does not tell launches apart; the R02 graph rule is what lets the successor
  launch make that choice in the bytes.
- Re-accepting a durable COMMIT is `Emit`/`Deliver` with the new `stamp`.

The successor never COMMITs an old grant, although the model allows it. That
only removes behaviours, so safety is kept. Torn tails and their release,
the single exclusion facts and authority discovery are **outside** the model.

**The stage-then-DECLINE route** has its own profiles since 2026-12-29,
`AllOriginUnstaged` and `AllOriginUnstagedSetBack`, with one return of X as in the
rule. They tell launches apart, split `ReconcileOrigin` into report, seal and install,
let the old launch write until it is excluded, let A forget F0 under the seal, and may
lose the successor at any step. No DECLINE overrode a durable COMMIT, and A never held
a choice that O's history lacks. The successor made a fragment only where neither the
disk nor the report had a frame for the grant, and a DECLINE only behind exactly one
fragment (`RouteStrict`). The set-back profile has one exception, the one T2 names: a
COMMIT that O's disk lost and of which A never had a trace. It had no effect, and the
DECLINE gives none. Six mutations each break the route: no exclusion, a report that
hides a durable choice, no comparison with A's ledger, a late message of the old launch
that A accepts, a second fragment beside a reported one, and a COMMIT by the successor.
The last two only write a state that the rule forbids; they show no further harm.
[Scope and limits](../../../spec/tla/models/06-transport-and-all-origin.md#x-restart-with-an-unstaged-grant-2026-12-29),
[results](../../../spec/tla/AllOrigin-results.md#x-restart-with-an-unstaged-grant-2026-12-29-unpinned-tlc-development-evidence).
The model has one X grant, and its steps are not runtime evidence.
