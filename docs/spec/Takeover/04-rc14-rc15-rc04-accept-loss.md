# Ownership, fencing and takeover, part 4 of 10: RC14/RC15 decisions; RC04 restart, report and accept-loss

> **What:** part 4 of 10 of [Ownership, fencing and takeover](../Takeover.md),
> lines 1454-1907 of the old single file, moved with rebased links
> (task v55) and corrected since; by `ad5` T2 on 2026-12-24: a pointer to
> the pair at `D1`.
> **When:** for the RC14 and RC15 decisions, full-cluster restart,
> exclusion after a cold reboot, the recovery evidence report and accept-loss.
> **Sections:** RC14 promotion decisions; RC15 returning-owner implementation
> decisions; Full-cluster restart (gr3); Exclusion after a cold reboot; Manual
> recovery evidence report; Accept-loss command, with W2 serving (task 005);
> and 1 more. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### RC14 promotion decisions

Status: task `vz4` (RC14 of the recovery split), 2026-12-12, pre-zq3.
`internal/recovery/promotion` implements the pair choice (`Choose`), the R01
owner-origin tail plan (`PlanTail`, `TailPersisted`), the R04 fetch plan and
serving gate (`PlanFetch`, `Serve`) and the B-loss gate and R06 mapping
(`ClassifyHead`, `PartnerGate`, `Assess`) as pure functions; the sims are in
[Simulation](../Simulation.md#promotion-scenarios-r01-r04-r06-rc14). Nothing is
wired to the controller's participants or the serving path (W1). Each item
below is **decided 2026-12-12 under the owner's delegation; the owner may
override.**

- **Coverage across volumes.** "Longest verified durable coverage, compared
  per volume" is compared lexicographically over the closure's member volumes
  in ascending volume UUID order (selected serials per volume), never summed.
  Dominance alone is not a total order, and a sum would trade one volume's
  backlog for another's.
- **Answers.** Two status answers for one node (different launches) make the
  node ineligible for this attempt. A down node gives no answer.
- **Returning nodes.** A candidate marked returning (a former A or B in a
  recovery-only launch) is eligible only once its per-frame classification
  is complete (RC15). The replaced node and the predecessor's A are B' only.
  `FormerA` is an input: whether a `COLD` attempt passes it is RC16's
  decision; with it set the former A is B' only.
- **Preference.** A preferred A' that is unknown, outside some member's R,
  the replaced node, the former A or otherwise ineligible holds
  `NEEDS_OPERATOR(preference-refused)` and is never substituted. An eligible
  preferred A' without a distinct B' is `WAITING(partner-unavailable)`.
- **M1 ranking.** (Since T2 the pair is recorded at `D1`,
  [part 3](03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b).)
  `Pair.Candidates` is exactly `[A', B']`, so RC12's `M1`
  cannot fall through to a third node; a node that turns ineligible at `M1`
  leaves `M1` in `WAITING(pair-unavailable)` and the next attempt chooses
  again.
- **PARTNER.** A' is the continuous A in the launch named by the predecessor;
  only B' is ranked, excluding A's node and every revoked old-B launch (a new,
  classified launch of the old B's node is eligible). If A does not answer in
  that launch, `Choose` holds `NEEDS_OPERATOR(sequencer-discontinuous)` and
  never picks another A'; the caller abandons the profile for the crash path,
  as the `SURVEYING` row requires.
- **Owner-origin tail (R01).** B's sealed RAM tail is the A-stream frames
  B's acceptances name (target and dependencies) plus B's own acceptance
  frames, which exist only in B's RAM. The plan is the union of A's intact
  disk and that tail; identical copies are one frame. A tail frame of
  another creator (a remote W's operation), an acceptance B did not create,
  or a non-A frame on A's disk is `QUARANTINED(tail-foreign)`; differing
  bytes at one position are `QUARANTINED(tail-conflict)`. An unsealed or
  discontinuous tail is not a source and causes no hold: the disk frames are
  planned and missing RAM is never evidence of absence. `MATERIALIZING`
  persists the tail when the read-back durable receipts of exactly A' and B'
  each list every planned frame (`TailPersisted`).
- **Fetch plan (R04).** A target holds only `delivery.Derive`'s verified
  discharged prefix of each stream (`CURRENT`, `BEHIND`, `HOLE`); `UNKNOWN`,
  `LOST` and `UNAVAILABLE` hold nothing, and `CONFLICT` is
  `QUARANTINED(fetch-conflict)`. It fetches the rest, through the graph's
  last frame of that stream, from one survey source that preserved it: the
  creator when it did, else the smallest other holder node, never itself.
  No such source is `WAITING(fetch-source)`. Its own streams are not
  fetched.
- **Serving gate (R04).** Workload I/O on A' opens only when, in this order,
  the pair is distinct, the graph is not empty, A''s receipt (its exact
  launch) lists the whole graph, B' is RecoveryReady, B''s receipt lists the
  whole graph, and A''s own local apply position reaches the cut's last
  serial. The receipt's `Applied` field stays non-evidence; the apply
  position is A''s own state, which gates only A' itself.
- **Head slot.** A durable DECLINE that B did not accept is unretained like
  no choice at all (A appends it, then waits for B' to retain it). A DECLINE
  that B accepted is retained: A selects `NO_EFFECT` with M's retained
  DECLINE.
- **Partner gate.** The gate never times out. `Install` refuses the revoked
  launch and a zero launch, refuses a B' that does not retain an unretained
  head, is a no-op for the same B' again, and refuses a different second B'
  (a later loss of B' is a new `LoseB`). Only the installed B''s partner
  receipts count; the old launch's never do.
- **R06 mapping.** Each closure maps the lost node from its own roles only:
  A gives the `SEQUENCER` crash path, B the `PARTNER` profile, another member
  of R kept delivery obligations and no transition, a node outside R nothing
  (its origin role restarts under `7r3`).

### RC15 returning-owner implementation decisions

Status: task `wz4` (RC15), 2026-12-12, pre-zq3. `internal/recovery/rejoin`
implements the returning former A or B (`Begin`, `Classify`, `Preserve`,
`CatchUp`, `HistoryBinding`, `Eligible`, `AdmitPair`, `CheckPair`);
`segment.ReadOriginLocal` and `segment.QuarantineOriginSuffix`
(`origin_source_quarantine.go`) generalize the torn-evidence release; the sim
is R07 in [Simulation](../Simulation.md#returning-former-owner-scenario-r07-rc15).
Nothing is wired into the daemon or serving. Each item below is **decided
2026-12-12 under the owner's delegation; the owner may override.**

- **Entry.** A rejoin needs a new launch of the same node and an installed
  successor authority that names neither the old nor the new launch as A or
  B. A node the current authority still names is a `7r3` restart, not a
  rejoin.
- **Precedence per frame.** A contradiction is `CONFLICT` first. Then a frame
  the manifest references (an adopted choice included) or a retained
  obligation pins, or one inside a manifest source prefix held by the
  returning node's own old launch, is `REQUIRED_SOURCE`. Then a frame
  byte-identical to a verified durable copy elsewhere is `COVERED`. Otherwise
  the frame's grant decides. "Held by its own old launch" is implemented as
  a source whose holder is the stream's origin node (any launch of it): the
  classified streams are the returning node's own origin streams, so the two
  agree; a launch-exact check waits for wiring (W1; still deferred after
  W1's first slice, `zz4`, and after task 355: `internal/recovery/rejoin`
  has no caller in a running node, and on the serve path an installed
  authority is never replaced, so no returning node reaches classification;
  task 355's restart driver follows G-12: a restarted A or B only reports
  its transition hold, and `recovery.Machine` runs only for a node that is
  neither, a `7r3` restart under a continuous A, never a rejoin). `COVERED` takes the
  caller's verified held copies as given: the caller must list only copies of
  selected fragments (a held frame of an unselected grant would otherwise be
  kept as `COVERED` instead of `DIVERGENT_SUFFIX`).
- **Evidence of an adopted DECLINE is kept.** Frames bound to a grant whose
  slot the cut resolved by an adopted durable choice, COMMIT **or DECLINE**
  (the grant itself, PREPARED/CHOICE/RESULT acceptances, the fixed NO_EFFECT
  result, a matching selection), are consistent evidence of the adopted
  history and stay `REQUIRED_SOURCE`. Only a slot resolved NO_EFFECT by sealed
  closed absence (no durable choice: boundary class `staged`), or a grant the
  successor never selected, makes its bound frames `DIVERGENT_SUFFIX`. This
  narrows the table's "by durable DECLINE" case to frames outside the adopted
  DECLINE's evidence chain.
- **Grants past the cut.** A grant frame for a serial the cut does not
  contain (A durably appended it but the survey never saw it issued) is
  `DIVERGENT_SUFFIX`; another grant at a selected serial is `CONFLICT`. A
  durable COMMIT whose grant the cut did not adopt is `CONFLICT`.
- **Unbound frames** (open, frontier, barrier, recovery, close, lifetime
  frames) stay `REQUIRED_SOURCE` before the first divergent frame and join the
  suffix after it.
- **The divergent frames must be a suffix.** `discover` requires a contiguous
  stream, so a divergent frame followed by a kept frame cannot leave without
  a hole; it becomes `CONFLICT` and the closure quarantines.
- **Evidence tree and order.** Divergent frames move unchanged to
  `origin-v3/divergent-evidence/<mirror of OriginDirectory>/s<sequence20>.<sha256-hex>.frame`
  (a torn final frame: `.partial`), a sibling of `torn-evidence` with the same
  private-directory rules. The request must name the exact refs of the whole
  verified suffix (and the exact torn evidence); a frame inside a sealed
  instance or below the retained first frame is refused. Files move highest
  sequence first, each rename followed by an fsync of the evidence directory
  and then the stream directory, so a crash at any point leaves a contiguous
  prefix; a retry verifies whichever copy exists and completes. The stream
  then reopens and continues at the first divergent sequence under the new
  launch (its first frames in the sim are the R15 receiver's checkpoints).
- **Catch-up binding.** The predecessor history (the selected cut's origin
  streams and the node's own continued old stream) keeps its stream
  identities, which name the predecessor epoch and configuration; per the
  G-04 route only the frame creator launch changes. It is caught up under the
  predecessor authority, and that binding comes from current authority:
  `HistoryBinding` accepts it only if it hashes to a predecessor the installed
  successor manifest names, names the old launch in its former role, and
  binds each successor volume's history (same volume and generation) at a
  lower epoch. The R15 receiver refuses a stream of another epoch or
  configuration, so it cannot import that history under the successor
  binding as written. **Limitation:** catch-up of successor-configuration
  streams and of writes after activation, and installing the successor
  configuration in the new incarnation, are not implemented or exercised (in
  the sim the successor writes nothing after activation). The follow-up is
  W1 (post-zq3 wiring), which owns the successor's post-activation streams;
  until then the returning node reaches `REPLICA` only for the predecessor
  history. W1's first slice (`zz4`, 2026-12-17) keeps this deferred: no
  successor writes after activation on the serve path (every REQUEST is
  refused, G-09, or with `all_origin_client_io` a new authority over written
  data) and the transition install is not routed through
  `Replication.Install` yet ([Replication-protocol.md "W1 wiring"](../Replication-protocol.md#w1-wiring-first-slice)).
- **Derived state past the selected cut** (applied tree, published view),
  which the `DIVERGENT_SUFFIX` row also names, is not handled by
  `internal/recovery/rejoin`: the package classifies journal streams only.
  Discarding or preserving the derived state belongs to W1 (serving-path
  wiring); until then a returning node never serves, so none of it is visible.
- **State is RAM only.** Every disk step is idempotent, so a crash restarts
  the rejoin in another launch. A plan with a `CONFLICT` moves nothing.
- **No failback.** `Eligible(RoleSequencer)`, `AdmitPair` naming the
  returning node as A' and `CheckPair` with a replaced former owner as A' all
  return `ErrNoFailback`; B' (and passive replica) needs a completed catch-up.
  `kz3` is not implemented, so no path in this package grants A.

## Full-cluster restart, evidence report and accept-loss (RC04, gr3)

Status: specification addendum, task `gz4` (RC04 of the recovery split),
2026-12-12. **Partly implemented:** the full-restart survey, exclusion
routes and evidence report by RC16 (`xz4`, see
[RC16 implementation decisions](05-rc04-generations-rc02-entry.md#rc16-implementation-decisions)); accept-loss
by RC17 (`yz4`, see [RC17 implementation decisions](02-r17-streams-reconciliation.md#rc17-implementation-decisions)),
in simulation only. It closes planning gaps 13–17 for `gr3` and
gives RC16 (full restart, sim R09) and RC17 (accept-loss, sim R08) their
contracts. Every decision below is marked **Decided 2026-12-12 under the
owner's delegation; the owner may override.** It changes no v1/E2 golden, no
normal 3.0 or 3.1 byte, no serving-path code and no admin1.0 behavior. The one
new record kind is specified in
[Normal-format](../Normal-format.md#loss-recovery-record-rc04-addendum). It does
not widen the [native fence policy](09-v1-authority-and-fence.md#approved-isolated-fence-policy-native-vm-stop-v1)
or grant any lab, VM or loss-selection permission.

### Full-cluster restart (gr3)

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

A cold boot of every node is the all-origin transition above, entered with
every closure's predecessor launches unknown. There is no separate restart
algorithm.

1. Every node boots `RECOVERING` with workload gates closed. It loads its
   identity, keys, promise store (RC01/RC07), control root and journals before
   it accepts any recovery traffic. A node never asserts `ServingReady` from
   its own disk.
2. Per closure, the cluster runs `DISCOVERED` → `CLOSING` → `SURVEYING` against
   **every** predecessor authority it can reach, including authorities older
   than the last one a node remembers. The survey waits for a sealed report or
   a verified equivalent from every member of every predecessor S, including
   origins outside R ([Recovery](../../Recovery.md#failure-policy)).
3. Each predecessor launch needs positive exclusion by one of the
   [cold-reboot routes](#exclusion-after-a-cold-reboot) below. A launch that
   has none counts as unexcluded and blocks the closure.
4. When the survey is complete and every launch is excluded, selection runs
   through the ordinary rules (RC11). The transition then finishes
   `MATERIALIZING` → `INSTALLING` → `SERVING` automatically. Complete history
   needs no operator approval.
5. When any of the predecessor reports, equivalents, exclusions or required
   bytes is missing, the closure stays `BLOCKED` with the
   [evidence report](#manual-recovery-evidence-report) below. It leaves
   `BLOCKED` only by gaining evidence (the closure resumes at step 2), by an
   external baseline restore through `or3`, or by an approved
   [accept-loss](#accept-loss-command).

**Order independence.** The selected cut is a pure function of the final
verified evidence set. Node arrival order, the first two nodes up, the largest
epoch or sequence and report arrival time never select. Selection cannot start
before the survey is complete, so a report that arrives late cannot change a
selected cut. A node that returns after its report was replaced by a verified
equivalent is a returning former member (RC03/RC15), not a survey input.

Options considered: (1) a fast path that serves from the first two nodes with
matching tails. Rejected: the [all-node reboot](10-v1-controller-and-validation.md#all-node-reboot-and-exceptional-recovery)
rules forbid it, and an outside-R
origin can hold the only durable fragment. (2) Let operators mark a node
"rebooted" as exclusion. Rejected: a reported reboot is not proof. (3)
**Chosen:** the ordinary transition, with explicit cold-reboot exclusion routes
and a blocked state that carries an evidence report.

### Exclusion after a cold reboot

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

A node's own claim ("I rebooted", "I shut down cleanly", an audit line or a
new incarnation UUID) is never exclusion of its earlier launch. Exactly these
routes exclude a predecessor launch L after a cold reboot:

| Route | Evidence | Scope |
| --- | --- | --- |
| `host-boot-succession` | The fence broker's durable launch guard records the host boot ID with every guarded VM launch. L's VM launch carries a host boot ID that differs from the current host boot ID, the guard registry is continuous (never restored from a copy) and the guarded launcher is the only launch path. A host reboot ends every guest of the earlier host boot. | Enrolled `hfs-test0`–`hfs-test2` only, the existing allowlist. |
| `guard-recorded-stop` | The same guard records that L's exact VM launch ended, observed by the broker's own supervisor, before any later launch of that guest was granted. The broker signs it as a [recorded stop](../Fence-store.md#recorded-stop). | Same allowlist. |
| `guard-later-start` | The same guard recorded a later start of that guest by another launch, after it saw the guest stopped, in the same host boot ([below](#a-later-start-of-the-guest)). | Same allowlist. |
| `native-vm-stop-v1` | The approved [fence](09-v1-authority-and-fence.md#approved-isolated-fence-policy-native-vm-stop-v1) stops a launch that is still running. | Same allowlist. |
| `lifetime-exclusion` | The four facts of [Positive exclusion](01-recovery-unit-and-restart.md#positive-exclusion-excluding), when the guest kept running and only the daemon restarted. A changed guest boot identity satisfies fact 2 only together with facts 1, 3 and 4. | Any admitted node whose non-local client domains are covered (fact 3). |

The broker's guard registry is a durable root on f3. Its loss, a restore from
an older copy, the f2 replication sink, an unknown host boot ID or a guest
outside the allowlist gives no route. The launch then stays unexcluded and the
closure stays `BLOCKED` with `exclusion-unproven`. Accept-loss cannot approve
that away: a loss generation still needs positive exclusion of every former
serving domain ([all-node reboot](10-v1-controller-and-validation.md#all-node-reboot-and-exceptional-recovery)).

#### The host boot route as built

Task ad5, 2026-12-30: code and tests over a pretended host, off as all of the fence.
`fencebroker/succession.go`, `launchguard/kernel*.go`, `codec/recorded.go`. *Decided
under the owner's delegation, the safest default each time; the owner may override.*

**The record.** Under its exclusion and before the start command, the launch guard appends an audit record of
kind 11: the VM, the launch, the machine and its boot. Without it, or without knowing the boot, it starts nothing. It has no time: the guard asks nobody whether
the clock is right, and a time to come would block `broker-end`. *Why the audit:* its history is what a
node's [floor](../Fence-store.md#recorded-stop) names. A build before kind 11 refuses the store as
[newer](../Fence-store.md#record-checks), so no older guard starts a guest unrecorded beside it. A store from before is
read as ever and gives no such proof.

**Machine and boot come from the running kernel,** at each start and at each answer. The boot is its random ID (FreeBSD `kern.boot_id`, Linux
`boot_id`, from procfs only), never the time of the boot, which moves with the clock. The machine is SHA-256 over the UUID of
the firmware (`smbios.system.uuid`), that of the system (`kern.hostuuid`) and one that the [installation draws](../../lab/Fence-store.md#install-once) into
`/etc/homelabfs-fence-machine`, outside the store and all that is replicated. *Why three:* some boards share the first; FreeBSD takes the first for the second as a rule, and then the
second says nothing new; a disk takes the other two along. A missing one is an error, and so is a drawn one that equals another.

**One launch, one boot.** The guard refuses a launch that shares an identity with a start in another boot, machine, guest or launch, also under
a grant that still stands. After a restart of the host a fenced guest needs a new grant. *Why:* so a store that was
put back once never makes a guest that runs look like one of an earlier boot.

**The answer** is a [recorded stop](../Fence-store.md#recorded-stop) of form 1, under the same key and context. A question can say `HostBoot`: it travels as
`HFSFSQ2` instead of `HFSFSQ1`, has one byte more in the node's log, and gets form 1, which has after `evidence`: `host:bytes[32] || ran:uuid || now:uuid || started:u64`.
A recorded stop that proves the end still comes first, with zeros there. Else `proof` and `requested` are empty, and the guard is zero if the guest has no tombstone. That
is below every tombstone for a floor. The broker signs only if

- all of the recorded stop holds that is not about the stop: external copy, plan, agreeing records, no open operation, the floor, the views;
- a start of exactly this launch is recorded, and no other start shares an identity with it;
- the kernel names the machine of that record and **another** boot, and the boot that this broker was started for;
- no incident of the VM was recorded after the start;
- the inventory looked at the guest in the launch that the guard started last;
- **the host says so now,** asked last (`fencebroker.Looker`, by the helper's `inspect`): it is in that boot, has no permit of the guest, the guest's
  configuration is the enrolled one and [closed](../Fence-store.md#closing-the-open-paths), and no process and no vmm context of the guest is there **unless**
  the guard's last start of it was in this boot. *Why:* a guest that comes up past the guard is in the launch of the boot before, with no start recorded, and
  that launch would be called over while it runs. A later `rm` of the permit does not hide it. No answer, a late one, or a host that cannot be asked refuses (`ErrStanding`), and
  a person [looks](../../lab/Fence-store.md#a-launch-that-does-not-end).

**`C3` asks so only at a cold start** (`takeover-start --cold`), and takes such an end for no other question. Its other rules stay, that of
the [stale join record](11-broker-process.md#c3-at-the-node) too.

**It proves** that the launch is over and starts never again. It says nothing about the present launch, about the next one in the same boot, or about what a disk
lost with the power. **It rests on this, and nothing checks it:**

- nobody starts a guest past the guard [after the host was asked](../Fence-store.md#limits): root by hand can, with old identities;
- a restart of the kernel ends every guest. That holds for bhyve and KVM. A host that hands running guests to its next kernel or to another host, or saves
  them to a disk and loads them again (libvirt's `managedsave`, a bhyve built for snapshots), must not be one;
- the store was not taken along to a cloned system on a board with the same firmware UUID. A store that is put back gives no false proof, also twice: the
  guest that runs then has no start of this boot in it, or the inventory names another launch. A floor notices it too;
- the guest hands its daemon the launch that the host gave for this very start, and the host hands it over **before** the guard makes the permit.

**Shown** on FreeBSD 15.1 in a VM: the reader says what `kenv` and `sysctl` say, the same machine and boot after the clock was set
forward (`kern.boottime` moved), and another boot of the same machine after a power cut. **Not shown:** a guard and a broker on a host that is cut with real guests. At f3 there is [no store](../Fence-store.md#a-host-with-one-device), so no such proof.

#### A later start of the guest

Task ad5, 2026-12-31, in the same files: a guest that ended by itself (a panic, a power button) and was started again before the broker recorded its end. *Decided as above.*
**The proof.** The launch guard holds the locks of the helper and of the store, takes the old permit away, sees that the guest is stopped, with no process and no vmm context, and only then records the start of launch M. So when that
record is synced no run of an earlier launch L is there, and without a permit none can come up. **From then on the guard refuses L for good** (`ErrInhibited`), as it does every launch that shares an identity with a start behind which another launch of
that guest was started. The broker refuses a grant for it, and a request to stop it, before anything is revoked: the tombstone would only take the permission from the guest that runs. Whether M ever came up does not matter. A guard that is killed before the record proves nothing, and L may start again.

**The record is audit kind 12,** `started-in-turn`, with the bytes of kind 11. *Why a new kind:* a guard from before that rule could start L again behind the proof. It refuses a store with this record as newer. A start of kind 11 can be the earlier one, never the later one.

**The answer** is form 2, to a question that says `LaterStart`. That travels as `HFSFSQ3 || takes:u8 || question` (bit 0 `HostBoot`, bit 1 `LaterStart`), and an older broker says that it cannot read it. Then `C3` asks in the same try once more, with a new nonce, in the form of that broker: `HFSFSQ1`, or `HFSFSQ2` at a cold start. *Why that is safe:* it takes less for an end, and the answer means what it always did. No other refusal and no silence leads to it, and the next question is `HFSFSQ3` again. What only a later start proves waits for a newer broker. After `evidence` stands `takes:u8 || host:bytes[32] || ran:uuid || now:uuid || started:u64 || next:u64 || by:NodeLaunch`:
`next` and `by` are the number of the later start and its launch M, zero for a [restart of the host](#the-host-boot-route-as-built), and all but `takes` is zero for a recorded stop. That comes first here too. The broker signs a later start only if all holds that the list above asks, but for one thing: L's start and M's are
of the boot that is now. M has another launch **and** another incarnation. Without such an M the answer is *not found*, and `C3` can still order a stop of L, the last launch.

**`C3` asks so at every takeover,** not only at a cold start. *Why that is safe:* the proof is about exactly this launch, whatever else lives. **It rests on** the list above without its restart, and on this: the store is not put back within one boot. The *run* that was proven over stays over then, for a guest that starts again boots anew with another daemon. But the guard has forgotten M, and would start the launch L again for
whoever names its old identities; without names it draws new ones. **It does not prove** the end of the last launch: start the guest again through the guard, **in another launch**. *The same launch once more* is no later start: nothing proves the run before over, nor the daemon in it. The guard permits that, as a start that failed is made again so, and says it. **A guest that was fenced comes there easily,** as after a panic its standing grant still starts it: draw **new identities and a grant for them**, in [the order of the runbook](../../lab/Fence-store.md#plans-while-an-operation-is-open): shut down, grant, start. If its stop ended `UNKNOWN`, that start needs the proof given up and a grant first.

**Simulation broker.** RC16 and RC17 run against a sim-only broker in
`simtest` that enrolls **every** sim node, including an outside-R origin W.
It implements `host-boot-succession` and `guard-recorded-stop` over a sim host
boot ID and a sim launch guard. That enrollment exists only inside the
simulator: it does not widen the lab allowlist. A lab run (W4) with a node
outside `hfs-test0`–`hfs-test2` stays `BLOCKED` with `exclusion-unproven`
unless the owner enrolls that node by a separate decision.

**Owner attention.** `host-boot-succession`, `guard-later-start` and `guard-recorded-stop` are new
exclusion **evidence** routes. [Recovery](../../Recovery.md#bootstrap-checkpoints-and-safe-publication)
says additional fence targets or mechanisms need a separate user decision.
These add no target and no stop action, only new evidence recorded by the
existing broker. They are decided here under delegation, and the owner may
override them independently of the rest of this addendum.

### Manual recovery evidence report

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

The report is an **observation**, not authority. Building, reading or
approving it changes nothing. Its digest is what an accept-loss plan binds.
It covers every field `Recovery.md` (Evidence) and the v1 all-node reboot
section list.

**Encoding.** Canonical JSON, schema `homelabfs.recovery-evidence/1`: UTF-8,
object keys sorted bytewise, no insignificant whitespace, no duplicate keys,
no floats. Unsigned 64-bit values are decimal strings. UUIDs are lowercase
hyphenated. Hashes are lowercase hex. A `NormalRef` is an object with `stream`
(all `OriginStream` fields), `sequence`, `creator` (`node`, `incarnation`),
`kind` and `sha256`. An unknown value is JSON `null`, never zero or empty.
Arrays are sorted by the key named below. Maximum size is 4 MiB. Its SHA-256
over the exact canonical bytes is the report digest. The Go type and codec
belong to RC16 (`internal/admin/evidence_codec.go`); how it is served belongs
to W2.

| Field | Content |
| --- | --- |
| `schema` | `"homelabfs.recovery-evidence/1"`. |
| `cluster`, `closure` | UUIDs. |
| `observer` | Launch that built the report. |
| `observed_at` | RFC 3339 UTC. Diagnostic only; never ordering or freshness. |
| `state`, `wait_reason` | `RECOVERING` or `BLOCKED`; one of `missing-report`, `missing-source`, `exclusion-unproven`, `uncertain-result`, `contradiction`, `missing-dependency`, `emergency-active`, `registry-rollback`. |
| `authorities` | Every predecessor authority: hash, `recovery_generation`, `registry_revision`, `admitted` S, volumes with `epoch` and `replicas` R, `sequencer`, `owner_partner`. Sorted by hash. |
| `promise` | Highest known transition promise (registry revision, epoch, term, transition), or `null`. |
| `issued` | Per sequencer launch, `issued_through` and whether its grant ledger is continuous; `null` when unknown. |
| `selected` | Per volume, the known selected cut (`serial`, certificate ref) and visible/installed/checkpoint cuts, each `null` when unknown. |
| `origins` | One entry per member of every predecessor S: `launch`, `in_replicas`, `report` (`COMPLETE`, `SEALED_EMPTY`, `EQUIVALENT`, `MISSING`, `UNKNOWN`), the report or equivalent ref, `lost_ram`. Sorted by launch. |
| `sources` | Per origin stream and holder: durable `through`, last ref, verified flag. Sorted by stream, then holder. |
| `exclusions` | Per predecessor launch: `route` (one of the four above or `none`), attestation hash or `null`, `cache_domains_covered`. Sorted by launch. |
| `slots` | Every missing or uncertain slot: ordered slot, grant ref or `null`, `class` (one of the six boundary classes or `unknown`), known choice, result state (`PENDING`, `INDETERMINATE`, `TERMINAL`), request identity when known. Sorted by serial. |
| `unknown_outcomes` | `true` whenever any slot or frontier is unknown. Request lists are never claimed exhaustive. |
| `contradictions` | Pairs of conflicting refs, preserved. |
| `dependencies` | Missing transaction, home, anchor, payload-base or result refs. |
| `pins` | Retained snapshots, checkpoints, backup, offline-replica and transfer pins (RC05 categories). |
| `usable` | Verified checkpoints and complete sources that a recovery could start from. |
| `choices` | Ordered list of offered actions: `WAIT` (names the missing evidence), `RECOVER_SOURCE` (names a launch or holder), `RESTORE_BASELINE` (names an artifact, `or3`), `ACCEPT_LOSS` (per volume cut, the excluded stream suffixes, count of known excluded slots, `unknown_outcomes`). `ACCEPT_LOSS` appears only when every precondition of accept-loss except approval holds. |

### Accept-loss command

*Decided 2026-12-12 under the owner's delegation; the owner may override.*
This amends [Administration](../Administration.md#explicit-test-fault): the
test-fault surface still exposes no loss hook. Accept-loss is a separate,
recovery-level operation with its own plan and approval.

**Command names.** The future `hfsctl recovery` client (alongside
`hfsctl emergency`) talks to the local admin socket. None of these is installed
yet.

| Command | Admin operation | Level | Effect |
| --- | --- | --- | --- |
| `hfsctl recovery evidence --closure UUID --out FILE` | `recovery-evidence` | Read | Writes the current canonical report. No effect. |
| `hfsctl recovery preview accept-loss --closure UUID --evidence FILE --cut MANIFEST --out PLAN` | `loss-preview` | Read | Writes immutable canonical plan bytes and their digest. No effect. |
| `hfsctl recovery approve --plan PLAN --confirm TEXT --out APPROVAL` | `loss-approve` | Recovery | Writes an approval token after checking the confirmation text. No effect on history. |
| `hfsctl recovery accept-loss --plan PLAN --approval APPROVAL` | `accept-loss` | Recovery | The destructive step: runs the plan. |
| `hfsctl recovery status --transition UUID`, `resume --transition UUID` | `loss-status`, `loss-resume` | Read, Recovery | Report or resume the same attempt. Resume never enlarges it. |

**Plan.** Canonical JSON `homelabfs.loss-plan/1` with the evidence digest,
cluster, closure, a fresh transition UUID, the expected coordination registry
revision of the closure reservation and the expected policy revision, the
observed emergency-registry state
(must show no emergency intent or active generation for any member), the
predecessor authority hashes, the per-volume loss cut, the baselines (RC05
closure checkpoint digests), the excluded stream suffixes, the known
uncertain grants, every holder and stream to preserve, every former launch
with its exclusion route, the prospective A and B launches, and
`observed_max_serial`: the largest identity-namespace serial found in the
surveyed storage evidence (promise stores, transition manifests, kind-19
records), `0` if none. The namespace itself is allocated at `L2`. A rollback, and nothing
else, also has `terms_sha256`: the SHA-256 of the [terms](../../design/Rollback-in-the-daemon.md#the-steps)
with the new authority. Its registry revision is that of etcd's policy, as a volume
without a takeover has no reservation.

**Approval token.** Canonical JSON `homelabfs.loss-approval/1`: `action`
(`"accept-loss"`, or `"restore-baseline"` for a rollback), `plan_sha256`, `closure`, `transition`,
`expected_registry_revision`, `evidence_sha256`, `acknowledged`
(`excluded_slots` count, `unknown_outcomes: true`, `excluded_suffixes` count),
the kernel-observed approver peer (UID, GID, PID), and a fresh nonce. The
approval digest is the SHA-256 of these bytes. `--confirm` must equal
`<action> <closure-uuid> <first 16 hex of plan_sha256>`. A generic `--yes`,
`--approved-run`, an emergency approval or a normal-mode approval never
substitutes. An approval binds one plan. Any change of cut, holders,
exclusions, prospective pair or registry revision needs a new plan and a new
approval. The admin socket authenticates peers by kernel credentials only; the
token is not a credential and grants nothing alone.

**Audit.** These operations use the existing admin audit outcomes
([Administration](../Administration.md#bounded-protocol-and-audit),
`internal/admin/server.go`): `denied`, `requested`, `applied`, `rejected`.
There is no `uncertain` event.

- A Control- or Recovery-level request the server does not admit (unknown
  operation, wrong UID, a policy that refuses the level, wrong expected
  target) writes one `denied` event and has no effect. Today every
  Recovery-level operation named here takes that path: admin1.0 without the
  W2 hook maps unknown operations to the Recovery level and admits none, and
  the daemon's served command (W2, below) admits the Read level only unless
  an EM24 policy is configured, because EM24 gives the recovery level no
  implicit daemon UID
  ([Administration](../Administration.md#privilege-levels-and-the-recovery-administrator-em24));
  with a policy (EW1) only its listed recovery UIDs are admitted.
- An admitted `loss-approve`, `accept-loss` or `loss-resume` first writes
  `requested`. Failed intent logging denies the effect. Then it verifies the
  plan, approval, evidence digest, registry revision and emergency state. A
  failed check writes `rejected` and has no effect. Otherwise it runs, and
  writes `applied` with the step reached, or `rejected` with the step at which
  it stopped (for example `L4` waiting on exclusion).
- If the completion event cannot be written, the reply is an explicit
  uncertainty error, as for test faults. Only `loss-status` and the durable
  step store say what happened.
- Each event adds `plan_sha256`, `approval_sha256`, `transition` and `step`
  (null when not reached). Read-level `recovery-evidence`, `loss-preview` and
  `loss-status` are never audited, admitted or refused, like `status` today;
  a refused Read request only returns `permission denied`.

The audit is diagnostic. The authoritative record is the durable controller
step store (RC02), the coordination reservation and the
[loss record](05-rc04-generations-rc02-entry.md#normal3-loss-record).

#### W2 serving (task 005)

*Decided 2026-12-18 under Paul's standing rule (fail closed, smallest
scope, feature deferred); the owner may override.* Off by default.

- **Socket.** `admin.Config.Loss` (nil by default) dispatches the six
  operation names to `loss.Command.Serve`; nil keeps the admin1.0 denial
  above. The daemon sets it only with `all_origin_accept_loss` on the
  replication-serve socket. Only a peer's request runs the command; no
  daemon path calls it.
- **No implicit daemon UID (review round 1).** EM24's policy has no
  implicit daemon UID and `recovery` must not list it
  ([Administration](../Administration.md#privilege-levels-and-the-recovery-administrator-em24)).
  Without `all_origin_admin_policy` the daemon's command gets an `Authorize`
  that admits the Read level only: `loss-approve`, `accept-loss` and
  `loss-resume` from any peer, the daemon UID included, write one `denied`
  event and do nothing (`TestServeAcceptLossKey`,
  `TestAcceptLossCommandRefusesRecovery`). With it (EW1,
  [EW1 daemon dispatch](../Administration.md#ew1-daemon-dispatch)) the
  command's `Policy` admits exactly the listed UIDs per level, so the daemon
  UID is still denied Recovery (`TestServeAdminPolicyAppliesToLoss`,
  `TestCommandPolicyAdmitsOnlyListedRecoveryPrincipal`,
  `TestApplyAdminPolicyAdmitsRecoveryPrincipalToLoss`). That is EW1a (l15);
  the rest of EW1 is task e65 (EW1b). `admin.CallLoss` serves the
  daemon UID only. A recovery principal reaches the command with `homelabfs recovery` through
  [the entrance](../../Security.md#the-recovery-administrators-entrance) (`o15`); in the daemon it is
  then rejected, as nothing is wired behind it. The checks below apply to an admitted request.
- **Typed-back confirmation.** A served command must have
  `Command.VolumeID` (`Serve` refuses without it) and also requires, on `loss-approve`, `accept-loss` and `loss-resume`,
  `confirm_volume` equal to the daemon's volume ID and `confirm_evidence`
  equal to the full 64-hex evidence digest the plan binds; the plan must
  cut that volume. A mismatch is `requested`, then `rejected`, with no
  effect. The confirm text above is unchanged and still required.
- **What is lost.** Approval still refuses unless the current report, with
  the plan's digest, offers `ACCEPT_LOSS` (cuts, excluded suffixes, slot
  count, `unknown_outcomes`); a changed report refuses it.
- **Audit.** `LossEvent` lines go into the admin audit file through
  `AuditLog.RecordLine`; reopening the file validates both line types.
- **Daemon today.** No RC16 survey, durable step store or side effects run
  in the daemon, so `recovery-evidence` answers "no evidence report",
  `loss-status` knows no transition and `loss-preview` is not served;
  `loss-approve`, `accept-loss` and `loss-resume` are denied (above), and
  even if admitted would be rejected (`loss.ErrUnwired`). The full sequence over a real socket runs against
  the R08 simulator world (`TestW2AcceptLossOverAdminSocket`).
- **Not done.** coord's
  `loss_hold` and namespace serial for accept-loss ([a rollback has them](../Coordination.md#rollback)), a durable step
  store, a daemon evidence source, the typed request-identity wire version,
  and releasing or superseding a held reservation.

**Sequence (RC17).** Each step persists intent before acting and verified
completion after it. A crash at any point resumes the same transition.

| Step | Action and completion predicate |
| --- | --- |
| `L0 PLANNED` | Preview only. No durable change. |
| `L1 APPROVED` | Verify the token against the exact plan bytes, the current evidence digest and the expected registry revision; persist intent. A mismatch refuses with no change. |
| `L2 RESERVED` | One coordination transaction (RC10) compares the policy revision and requires a normal policy (no emergency policy installed, [Coordination](../Coordination.md)); puts a `loss_hold{closure, transition}` into that policy, which bumps its revision; reserves the closure and registers the transition; allocates a fresh random recovery-generation UUID linked to the predecessors (a rollback brings it, and `L2` [claims it](../Coordination.md#rollback), create-only); and allocates the next identity-namespace serial. The controller then refuses to continue, with `registry-rollback`, unless the serial is above `observed_max_serial`; the reservation stays and the closure stays `BLOCKED`. Last, it re-reads the emergency registry (see below). From here the old generation can never be reopened. |
| `L3 PRESERVED` | Emergency recheck, then preserve every listed holder's old streams, replica copies and control roots: rename into a `loss-preserved/<transition>/` tree on the same pool, sync, and record a manifest of exact file hashes. Re-verify the hashes. Nothing is deleted or rewritten. A rollback [shuts them in place](../../design/Rollback-in-the-daemon.md#l1-to-l7) instead: the digest of all files is that of the statement, the mark `rolled-back.json` keeps `node.json`, and `node.json` alone is written over. |
| `L4 FENCED` | Re-verify positive exclusion of every former launch and serving generation in the plan. Persist the new promise (RC07) at the prospective A and B before any acknowledgement. A rollback stores none: a new store of another generation cannot hold one about the old. Missing exclusion stops here, waiting. |
| `L5 MATERIALIZED` | Install the baseline plus the selected cut into fresh private roots on prospective A and B; verify both durable receipts. |
| `L6 RECORDED` | New A writes the kind-19 loss record as the record directly after the first `OriginOpen` (kind 1, `NormalOpen`) of its new-generation stream; B holds a verified durable copy. |
| `L7 INSTALLED` | First of all retire the predecessor authorities' volumes in every installing node's promise store ([P1d](07-rc09-rc12-rc01-promise-store.md#where-a-participant-persists-its-promise-p1); a rollback at the old directories), then install the new authority (new generation), the identity namespace set and the rejection mapping; verify cache barriers; remove `loss_hold` from the policy by CAS; then `SERVING`. |

**Emergency recheck.** After the `L2` transaction commits, and again before
each of `L3`–`L7`, the controller reads the emergency registry. If it cannot
be read, the step waits. If it shows an emergency intent, activation or exit
for any closure member, the step does not start: the closure is held at that
step with `emergency-active`, the reservation and `loss_hold` stay, and only a
superseding plan and approval (after the emergency workflow ends) continue it.

Abandoning before `L2` leaves no effect. After `L2` the attempt can only
finish, or be superseded by a new plan and approval with a fresh transition
in the same new lineage. It never returns to the old generation.

### Normal recovery generation and the emergency generation

*Decided 2026-12-12 under the owner's delegation; the owner may override.*

- A normal transition without loss (`er3`, `fr3`, `gr3` with complete history,
  preferred-owner handoff) keeps the recovery generation and links
  predecessor configurations.
- A normal-mode loss allocates a **new** random recovery-generation UUID through
  the coordination registry CAS at `L2`, linked to the exact predecessor
  generations. It does not use the emergency host-side control registry and
  does not change the emergency mode.
- Emergency activation allocates its own emergency generation through the
  emergency registry ([Emergency](../Emergency.md)). Emergency exit keeps the
  emergency generation in the successor normal authorities. A later normal loss
  then allocates a further generation linked to it.
- The two flows share one shape (preview, immutable plan digest, separate
  approval, CAS against an expected predecessor, persisted intent, resume by
  transition UUID), but their approvals are not interchangeable. An
  emergency loss plan stays inside the emergency workflow.
- **Exclusion between the two flows.** The coordination registry and the
  emergency host-side registry have no joint CAS, so RC04 uses three checks:
  1. `L2`'s transaction requires a normal policy and puts `loss_hold` into it.
     Coordination already blocks normal allocation while an emergency policy
     is installed. Because `L2` bumps the policy revision, any emergency
     policy install prepared against the earlier revision fails its CAS.
  2. The emergency recheck after `L2` and before every later step stops the
     loss at the next step boundary when an emergency intent appears.
  3. Plan and approval bind the observed emergency state, and `L1` refuses
     when it changed.

  The matching check on the emergency side is **open** and owned by
  `qw3`/`rw3`: emergency preview and apply must refuse while a `loss_hold`
  names a member closure. Until then, an emergency intent registered in the
  host-side registry after `L2` is caught only at the loss's next step
  boundary, so a loss step already running (at most one) can overlap an
  emergency intent. Activation of either flow still needs its own separate
  approval. `rw3` owns any later composition that imports one lineage's
  sources into the other.
  Update (EM11, 2026-12-13): the emergency-side check is specified by
  Emergency-format D9 and "EM11 registry decisions" and implemented in
  `internal/emergency/registry` (preview and every new-transition CAS refuse
  on a scope `loss_hold`); it is no longer open in the simulation layer.

