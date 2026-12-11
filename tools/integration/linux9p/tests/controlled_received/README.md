# Controlled guest component harness IPC

This harness runs actual owned guest provider/transport/receipt/physical helpers
with the actual owned C carrier and real Go Transport/Producer/controller/source.
Kernel credentials, virtio devices, sysfs, native FUSE mount/headers and MM/page
primitives are explicit substituted OS boundaries. No installed kernel, native
PTE/TLB execution, deployment, positive terminal session handoff or runtime
readiness is established. Component passes apply only to their recorded input
hashes; current C7 acceptance is tracked separately from C6 evidence.

The host builds the consumer after constructing its real fixture:

```
python3 build.py --source OWNED_LINUX --output FRESH_DIRECTORY --operator-key HEX32
```

The executable is `FRESH_DIRECTORY/consumer`. The public key is compiled into
the actual provider configuration; there is no runtime public-key setter.
`HFS_C6_LEDGER` names an exclusively created private directory for the actual C
carrier ledger. The enclosing runner supplies CPU/RSS/allocated-disk/available-memory/time guards. Swap usage and page-out
counters are recorded observations; they do not admit or stop a stage.

The first stdin line is canonical JSON with exactly
`{base,binds,credentials,os,provision}`. `base` is the actual host native-cell
highwater. `binds` and `provision` are the reviewed signed artifact bytes as JSON
objects. `credentials` contains one complete original Credentials per local
mount in registry order. `os` is the explicitly substituted OS boundary with
`{boot_id,provider_nonce,capture_tuples}`; the last field contains one or two
predeclared complete credential-capture tuples, with the first equal to each
mount's initial credentials. It is independent of the artifact fields so signed
wrong-boot/nonce artifacts cannot redefine that boundary. The consumer returns
`READY` after actual registration, provisioning/binding, enrolled client/device,
exact HELLO and superblock binding. Only HELLO may emit bytes before sb binding.

All later host commands have an integer ID. Responses are
`D ID ERRNO BODYHEX`, using `-` for no body. Errnos are negative Linux values.

* `RUN ID SESSION RESERVED OP PAYLOADHEX` calls actual `hfs_control` and keeps
  that session's latest actual privately received response. OP is a fixed
  protocol operation, not an interpreted shell command.
* `ADOPT_ROOT ID SESSION` consumes only the latest actual QUERY TERMINAL result,
  runs the actual ROOT result/capability validation, retains its real ROOT and
  DOMAIN capabilities and creates the actual empty unbound physical view.
  Response is the actual DOMAIN capability JSON.
* `ADOPT_DESCRIPTION ID SESSION OPCODE` validates the latest actual QUERY result
  for CREATE or OPEN and retains its real DESCRIPTION capability. It cannot
  install a capability supplied in the command. Response is that capability.
* `ACQUIRE ID SESSION` calls actual `hfs_lease_acquire` with the captured original
  credential and DOMAIN access, then `hfs_view_bind_initial`. It verifies the exact private SOURCE before binding, rejects detached/wrong
  spans and stale capture after initial binding, and retains the actual
  lease/receipt owner. Response is the actual Lease JSON.
* `RELEASE_START ID SESSION` activates the lease's actual preowned control ticket
  and sends its exact VIEW_RELEASE once through actual `hfs_control`, retaining
  its original bytes and response. It does not fabricate RELEASED or retirement.
* `PHASE ID SESSION PHASE` consumes the latest actual privately received EVENT.
  STOPPED calls actual `hfs_view_stop` and `hfs_view_seal`; INSTALLED_DRAIN and
  INSTALLED_FINAL call actual `hfs_mmap_install`; DRAINED calls actual
  `hfs_mmap_finish_drained`; REOPENED calls actual `hfs_view_reopen`. Each then
  uses actual `hfs_mmap_ack`, including before/after provider callbacks. No
  command sets a physical phase, revision or ACK hash directly. Response has no
  body; the independently emitted observation supplies the resulting record.
* `CHECK ID SESSION CASE` exercises the actual stored-object callbacks. Cases
  are `target`, `event`, `publication`, `cap`, `cookie_balance`,
  `forged_target`, `forged_event`, `forged_publication`, `bad_device`, `bad_map`,
  `retirement_refuses`, `nonnull_publication`, `wrong_channel`, `stale_target`. Each CHECK returns0 only after asserting the intended
  acceptance or refusal; unexpected acceptance returns a failure. Forged cases parse detached copies, even with public
  diagnostic flags set, and must receive no private authority. `cap` uses the
  retained DESCRIPTION when available and otherwise the actual ROOT grant.
* `END` closes the bounded fixture process without claiming terminal session
  retirement.

Native I/O is the existing mapped-test protocol: `W OFFSET FRAMEHEX` requests a
real host Transport write and receives `OK N` or `ERROR`; `R FD OFFSET COUNT`
receives `DATA HEX`, `AGAIN`, or `ERROR` when the host Transport.Read fails
definitively with `fsapi.IO` (since z54 a blocked cell the host never answers).
The consumer turns a FETCH that read `ERROR` into the Rbridge ERROR (reason
INVALID) the real lib9p encoder sends, so the actual guest returns `-EPROTO`.
FD11 selects result, FD12 recall.

Before native I/O the consumer emits `S ADMISSIONHEX` from the actual C snapshot
serializer. The host replaces only the existing observer fixture's complete
Admission record with those bytes, preserving its independently measured static
artifact fields. It never calls `sourceRig.observeACK` or synthesizes observations.

When actual transport waits on a real backend EAGAIN, its OS sleep primitive
emits `Y OUTER_ID`. The host replies `CONTINUE`, or issues nested commands
before CONTINUE. The backend has returned and released locks before this
scheduling boundary. Nested responses use their own IDs. This permits real
RELEASE/physical progress during a pending WAIT without fabricated results.
An initial WAIT can let the actual backend deadline elapse and return EMPTY; the
next WAIT reclaims that real control reply, retaining its nonnull original Ack
across actual internal polls until the real controller EVENT arrives.

`--scenario provider` nests the RELEASE_START of session 0's own lease in
session 0's WAIT: since task 784 a clean DOMAIN READ release recalls only its
own domain, so another session's release no longer gives session 0 an event.
Session 1's lease is released afterwards and only session 1 acknowledges that
recall. lib9p ends one WAIT after 1 s (`_wait_step`), so on a slow host the
WAIT can legitimately end EMPTY. The test retries such a miss, at most four
attempts in all, and a fourth miss fails with "receipt missing after 4
attempts" (aq4):

* If poll 0's answer came too late, lib9p sends no poll 1 and the nested
  release never runs. The test then releases the lease after the WAIT.
* After every miss, also the last one, the next WAIT must get exactly the
  release's EVENT from its only poll. Otherwise the test fails with "EVENT
  was lost", "EVENT was delayed" (a second poll, so the first got a wrong
  EMPTY) or "wrong EVENT" (another recall, phase, sequence or domain than
  the controller's history). The release was already answered `PENDING`, so
  its EVENT is saved, and contention makes the host run the same poll again
  instead of answering it EMPTY. The test then finishes that recall,
  releases the lease, retires the view (`VIEW_RETIRE`) and acquires a fresh
  lease. Without the retirement a released lease kept holding capacity and the fourth ACQUIRE failed with
  `-ENOSPC`. With it, and the bound temporarily raised to eight for the
  check, six forced misses in a row still ended in a verified EVENT (bh4
  review 1).

Any other outcome fails at once, for example an EMPTY before 1 s, or an EMPTY
for a poll sent once the host had published its answer to the release
(`Late`). `Late` goes by when a poll is sent, not when it runs. So a wrong
EMPTY stays unseen for any poll sent before that answer, whenever the poll
runs, if a later poll or WAIT gets the EVENT. The wrong EMPTY can also use
up the 1 s window and look like a miss. The passing attempt must have both
the nested release (`Nested`) and a real backend EAGAIN on the WAIT's own
recall reads (`Again`); every attempt logs both. A miss that the test did
not force keeps the fixture under `/tmp`, even if the test passes.

Each attempt also logs a timeline, which no check uses: when each native
cell reached the host, when its answer's header and body had been read, the
first 32 poll worker passes and their number (the consumer's one-way `P ID`
lines, which nothing answers), and the longest gap between consumer
messages. The times include the harness's own work and scheduling, so they
cannot always tell a slow host from a slow harness.

Since cr4 the timeline also shows the host side and the machine:

* In `provider`, the host transport worker's stages: `A` when a job's
  dispatch was admitted, `B` its mapping base and `R` its published answer,
  in ms like the rest. The rig's failure hook records them and injects
  nothing. VIEW_POLL and VIEW_RELEASE share one control worker, so the jobs
  come one after another in the order of their answers.
* How long the harness spent in the host Transport's Read and Write calls,
  and in handling the consumer's native messages in all.
* CPU time during the WAIT: the test process (host and harness, with its
  GC share), the consumer, how busy run.py's two pinned CPUs were and how
  much of that was other processes, how busy those CPUs' SMT siblings were,
  and the pinned CPUs' clock at the start and end. Since du4 run.py picks
  those two CPUs (the least busy on distinct cores, or `HFS_HARNESS_CPUS`),
  prints them in a `harness cpus: pinned to …` line and saves the choice in
  `harness-cpus.json` in the output directory.

cr4 measured what decides a miss (details in the linux9p README). lib9p
checks its deadline only when it reads an EMPTY answer. So the WAIT misses
only if poll 1's EMPTY answer is read after 1 s; an EVENT that comes later
from a poll sent in time still ends the WAIT with that EVENT. Every step on
that path is CPU-bound host work under `-race` on the two pinned CPUs. A
miss therefore means other work took those CPUs (or their siblings, or
lowered their clock), not a lost EVENT.

`POLL_WORKER ID SESSION 0|1` turns lib9p's poll worker pass off or on. The
consumer joins the real worker thread, because its native I/O would share
the consumer's stdio. With it on, every yield of a nested command runs one
pass of the worker's loop with the real `_wait_step`, so the WAIT keeps
polling during the nested release, as with a real exporter. lib9p's clock,
1 s limit and poll spacing are unchanged. Only these nested WAITs turn it
on. It differs from a real exporter:

* Passes run only at a nested command's yields, about every 10 ms plus the
  time for the messages. The real worker runs about every 4 ms, also when
  no command is nested.
* The pass and the WAIT's FETCH share one thread. The real worker has its
  own and competes for lib9p's lock. The harness cannot test thread races
  or lock contention.

`--scenario wait-window` (aq4) forces three event orders without load. Two
match what the ledgers show of two recorded `provider` failures, by delaying
when real answers are delivered: poll 0's answer until the window has
passed, and the release's answer until the window has passed (with poll 1
answered before the release, which the ledgers do not show). In the third
(`ActualWaitQueuedPoll`), a poll is accepted while the real release is
paused, so it waits behind it on the host's one control worker and runs just
after the release's answer is published. The pause is in the controller's
existing failure hook, after the recall and the reply are saved. The test
checks the order from the controller's and transport's own stages (the
queued poll may start more than once, because the host retries a refused
attempt of the same cell), and that
the poll's answer is exactly the EVENT read from the paused ledger. The
consumer, controller, transport, queue and worker are real; the pause, the
in-process transport calls and the substituted OS are not.

The negative cases each leave out the nested release, the backend EAGAIN,
the poll worker or the EVENT, and must fail within the attempt limit. For
the last one, each poll after the release waits until the host has
published the release's answer, so it must fail with exactly the `Late`
error. The real host cannot be made to answer a late poll EMPTY and then
give the same WAIT its EVENT. Table tests cover that decision, the
next-WAIT rule and the exact-EVENT check.

`--scenario dirty` releases session 0's EXCLUSIVE_DIRTY lease
through the complete production `hfs_lease_release` (`RELEASE_DONE`); that
recall stays all-domain, so both sessions still take part. Once the release
ticket is admitted (`RELEASE_READY`) the recall, `CLOSE_PENDING` and the drain
run nested in the release's scheduling yields. The abbreviated `RELEASE_START`
never admits its initial ticket, so session 0's freeze ticket (same family)
would wait for it forever (bh4).

The startup also exercises exact control-budget boundary arithmetic through the
actual reserve/unreserve callbacks: the permanently charged admission base cannot
be spent, refusal leaves counters unchanged, and ordinary capacity cannot borrow
control. This checks finite accounting, not C7 physically funded progress.
A disposable child forces the first actual HELLO allocation to fail after real
transport binding, then executes the actual mount failure decision and proves the
consumed session/client/device remain retained. The parent runs its independent
successful fixture; the failed child emits no native command.

`policy_run.py` covers the inert complete ACQUIRE/RENEW/RESERVE/FROZEN policy with
four positives and34 semantic/schema/original-byte negatives. Containing hashes
are recomputed so the intended comparisons are exercised. These unsigned codec
vectors never call the private factory and prove no FROZEN receipt adoption or
funded dirty runtime. The C7 commands below separately exercise actual DIRTY_RESERVE/FROZEN/nonempty
drain and protected claim/view floors. Positive terminal closure remains614.

C7 adds these test-only commands, all invoking the maintained production helpers:

* `REQUEST ID SESSION OPCODE ARGSHEX` calls actual `hfs_call`, including protected
  pre-send allocation. Returned real result references remain held until explicit
  disposal; the helper does not invent request state.
* `ADOPT_ROOT_PREPARE` validates/adopts the real ROOT/DOMAIN grants before a view
  exists; `VIEW_NEW` later calls actual `hfs_view_new_unbound`. Both refuse an
  existing view/root. This permits disposable file preparation before physical
  rights, without relaxing `hfs_call`'s UNBOUND snapshot refusal. `ADOPT_RESULT`
  validates and retains additional real ROOT/DOMAIN grants for issuer tests.
* `ISSUER ID SESSION INDEX` selects only a startup-declared capture tuple. The
  host constructor independently freezes that finite exact credential allowlist
  at its explicit native-attestation primitive boundary. Runtime JSON cannot
  add a tuple or change production verification.
* `DIRTY` obtains a real exclusive page lease, prepares/attaches a primitive page,
  obtains actual DIRTY_RESERVE and adopts its complete preowned obligation.
  STOPPED runs actual freeze and manifest sealing. `PIN` changes only the
  explicitly substituted DMA-pin primitive. `DRAIN` invokes actual dirty drain;
  later phases use real cache invalidation and closed-drain cleanup helpers.
* `PRESSURE ... COUNT` holds real registered-provider admissibility cookies;
  count0 fills ordinary reservation slots. Two sessions contribute pressure.
  `ORDINARY_REFUSES` requires actual `hfs_call` refusal without number/cell
  issuance. `UNPRESSURE` disposes only those exact cookie owners.
* `PACKAGE_REQUEST ID SESSION ARGSHEX` (6m4, zq3-r21 R21-1) holds ordinary
  bytes so that only the request's transport reservation plus 1 MiB stays
  free, less than its completion package, lists every fixture session on the
  global session list (as a mount does), then calls actual `hfs_call`
  GETATTR. Success must have retired at least one request across the
  sessions and keeps the result held; a refusal must be ENOSPC with no
  claim, cell, request or byte change. `PACKAGE_TICKET ID SESSION` does the
  same for one ordinary ticket from actual `hfs_view_ticket_prepare` (room
  for its 1 MiB reservation and family credit, not its view package) and
  puts the ticket again. `--scenario package`
  (`TestControlledReceivedActualPackageRetirement`,
  `TestControlledReceivedActualTicketPackageRetirement`) gives session 0
  retirable ROOT/CREATE (later GETATTR) requests and session 1 none: session
  1's call must succeed after exactly one RETIRE (session 0's), the same
  session's call after one RETIRE of its own, and with nothing retirable
  anywhere each refuses ENOSPC with no native bytes. Since km4 (zq3-r22
  R22-1) the request test also requires the consumer's stderr to carry
  `hfs_retire_shared_note`'s line for session 1's two rounds: `own retire
  -11 freed 0 requests, 1 of 1 other sessions freed 2; retrying the charge
  once`, then `... 0 of 1 other sessions freed 0; nothing freed, the charge
  fails`. Since 9n4 each line has `, ordinary lane used N of L bytes, S of M
  slots` before the `;`. The check requires the exact text around the
  numbers. A refused charge's lane must have had less free than either
  completion package (24 MiB) with slots to spare. A retried one must have
  had at least that much free. `PACKAGE_TICKET ID SESSION control` charges
  a control ticket instead, with the pressure on the control bytes, and
  must log `control lane used …`.
* `PACKAGE_REQUEST_BUSY ID SESSION ARGSHEX` (9n4, zq3-r23 R23-1) is
  `PACKAGE_REQUEST` with a concurrent retirement round. When the caller's own
  `hfs_retire_shared` round locks the session's retirement mutex, the mutex
  primitive (`primitive_mutex_lock`) first starts a thread that runs the
  actual `hfs_retire` on that session, and waits (at most 10 s) until it holds
  the mutex. The caller then waits for the whole round. A refusal keeps no
  claim; the round's RETIRE may advance the cell and free requests and bytes.
  `TestControlledReceivedActualBusyRetirementRetry` (`--scenario package`):
  session 0's call succeeds after exactly one RETIRE (the concurrent
  round's), logging `own retire -11 freed 2 requests, 0 of 1 other sessions
  freed 0, ordinary lane used … ; a concurrent round freed requests,
  retrying the charge once`. When the round has nothing to retire either, the call
  refuses ENOSPC with no native bytes (`... nothing freed, the charge
  fails`).
* gn4 (zq3-r24 R24-1): every round line now carries the caller's view
  retirement after its own requests (`own retire <e> freed <n> requests,
  view retire <e>, …`), and a retried charge that fails again logs
  `charge still failed after the retry: error -28, <lane> lane used … ; the
  charge fails` (`loggedRetryFailure`). `TicketPackageRetirement` ends with
  r24's round: a control ticket short of control bytes while session 0
  holds one retirable request frees it (ordinary bytes), retries once and
  must log both lines. A refused `PACKAGE_TICKET` after a round that
  retired something may only have lowered the counters; a success may also
  come from retired view tickets.
* dt4: both charge-pressure lines end with the lane's Received credits,
  after the outcome: `...slots; <outcome>; Received <used> of <limit>
  credits`. `loggedLine` now matches the whole line (anchored at both
  ends) and requires the limit to be half the rig's Received budget (2048)
  and the used count to be at most that.
* `PACKAGE_ACQUIRE ID SESSION` (gn4) is `ACQUIRE` with the control bytes
  short (`PACKAGE_TICKET control`'s pressure, both sessions listed) during
  the actual `hfs_lease_acquire`; the pressure ends before the initial
  binding. `TestControlledReceivedActualControlLaneRetirement` (`--scenario
  package`, mapped features): session 0 acquires and releases its lease
  through its recall, leaving a GRANTED acquire and a RELEASED release
  ticket charged. A control `PACKAGE_TICKET` then succeeds after a
  VIEW_RETIRE (`view retire 0`). With nothing retirable, `PACKAGE_ACQUIRE`
  refuses ENOSPC with no native bytes, so no VIEW_ACQUIRE is granted
  without a release ticket. After another release it is granted, with a
  VIEW_RETIRE before its VIEW_ACQUIRE.
* hp4 (zq3-r25 R25-1): `TestControlledReceivedActualHeldLeaseRetirement`
  (`--scenario package`, mapped features) uses only existing commands.
  Session 0 retires its ROOT, acquires and releases lease A through its
  recall, leaves three GETATTRs retirable, then acquires lease B (same
  credentials) and holds it, as T1's next observation held its lease. A
  control `PACKAGE_TICKET` must succeed after a VIEW_RETIRE, logging `own
  retire 0 freed 3 requests, view retire 0, 0 of 1 other sessions freed 0,
  control lane used …; retrying the charge once`. Under gn4's
  per-credential host rule it failed with r25's pair (`view retire -11`,
  then `charge still failed after the retry: error -28`). With only B's own
  tickets left, the next control `PACKAGE_TICKET` is refused ENOSPC with no
  native bytes.
* 8r4 (zq3-r28 R28-1): `--scenario slots` (`slot_command` in `consumer.c`)
  holds T6's owners through the production functions, with r28's guest
  budget (512 slots per lane):
  - `TOKEN N` holds the last reply's PATH grant as a lookup does (the
    dentry's parse and the inode's forget record); `DENTRY_DROP N` frees
    the first, `FORGET_TOKEN N` runs `hfs_forget_work` on the second.
  - `OPENED N` holds a description, `CLOSE N` runs `hfs_release`. A refusal
    must keep the description and block the session.
  - `FILL N`/`UNFILL` hold plain one-slot credits. `LANE` reports the
    ordinary slots, Received slots and bytes, and (review 1) the highest
    slot and Received use at any provider unlock since the previous `LANE`
    (`slot_peak_note` in `primitive_after_mutex_unlock`).
  - `CLOSE_CASES` checks the ledger for packages closed with 0 to 16 live
    children, each slot credit detached and freed exactly once (counted in
    `primitive_free`), no stale second release of any of them (review 2:
    `build.py`'s test-only `release_miss_hook` makes the copied
    `hfs_controlled_unreserve` and `hfs_controlled_received_release` call
    `primitive_release_miss` when they find no matching credit for a
    non-NULL pointer), and two forced interleavings: a close inside a
    reserve's first provider unlock, and a reserve inside the close's
    unlock (`slot_hook`, a one-shot hook after this thread's Nth provider
    unlock).

  `ClosedPackageSlots` (both feature sets) and `LockProbeSlots` (features
  32767, asserting its peaks) use them; see `8r4` in the integration README.
  The stage has a 900 s Go timeout.
* `CLOSE_PENDING` invokes actual provider STOP/retain while dirty pins, results
  and cookies remain. It asserts refusal preserves every owner; subsequent
  funded controls must use the typed closing path. It is no native unmount.
* `RELEASE_DONE`, `RETIRE` and `VIEW_RETIRE` run the actual full release and
  retirement state machines. `DROP_RESULTS` disposes held result references.
  The original session0 floor/retention-before-session1-release ordering is
  preserved as the saved-release continuation regression.
* `READDIR_CLEAN` invokes existing parent-funded cleanup while closing, including
  refusal of a detached generic control request.
* `FAULT ... OP MODE` substitutes one transport error: mode1 rejects the actual
  selected SEND before forwarding; mode2 loses a real fetched reply after the
  actual carrier/host protected it. Mode3 is limited to RETIRE/VIEW_RETIRE:
  after fetching the real reply it fails the next comparison scratch allocation
  of that operation's actual size. The complete reply and exact old cut remain
  owned while a later real request or acquisition arrives. Deadlines are unchanged.
  Lost candidates and their exact credits remain in the actual uncertain list.
* `BUSY_TAG ID SESSION COUNT` (964) makes alternate attempts on that session's
  control tag 65533 get the bounded EBUSY of the substituted
  `p9_client_hfs_tag_idle`. The actual `p9_client_hfs_exchange` then returns
  before any native byte, which the retry checks. `BUSY_TAG_CHECK` requires
  every injection to have been retried, the session unblocked and no
  uncertain candidate.
* `LATE_BORROW` schedules a real production result borrow at the mutex primitive
  boundary after the actual provider accepted its floor. The first reap refuses
  that live owner; freeing the result permits exact old-cut revalidation at the
  already accepted floor. It does not fabricate a proof or set lifecycle flags.
* `RESOLVE_GAP` invokes the actual mandatory provider. `GAP_NEGATIVES` and
  `FLOOR_NEGATIVES` exercise wrong original bytes/type/credentials/proof and
  detached-object refusal against real held replies. Hash decoding alone is
  explicitly distinguished from authority. `STATE` is read-only diagnostics.
* `RELEASE_NEGATIVES` uses the actual known cell/hash to force a real ACK JSON
  allocation failure after carrier funding and an oversized closed ACK refusal.
  Neither may change cells, send bytes or retain a reservation.
* `RETAIN_VERIFY` checks that final known/unknown cells, device, session, credits
  and ingress fencing remain owned when terminal retirement refuses.

The funded dirty case uses one actual4096-byte page, a nonempty exact manifest
and real DRAIN_WRITE through Service/Transport/Controller/Producer/source and
private guest Received provenance. It is not the later full4MiB canary/platform
acceptance. GAP cases retain actual DECLINED/result:null and protected proof_hash
rather than fabricating a Result. Issuer cases retire separate A/B/A contiguous
prefixes of one shared family floor with their original complete credentials.
Task614 owns positive final-session handoff; C7 never changes RELEASE_CELL into
that proof. Artifact/resource/installed-kernel gates remain separate.

R1 completion-ownership regressions

`--scenario allocate` uses the existing one-shot ALLOCATE SEND and fetched-reply
loss primitives, then actual same-request/same-cell allocation retry. It checks
saved channel/kind/body profile and unchanged local cell/claim counts before real
CALL/QUERY/adoption/floor completion. `--scenario dirty` runs both the
two-session funded dirty scenario (an all-domain recall of session 0's dirty
lease, see above) and retained-result pressure: real ordinary result borrowers
and ordinary VIEW_QUERY descendants saturate actual ordinary capacity without
control-class growth. Four separately transported/private EVENT owners per session
model the actual pending[3]+last-event lifetimes. Actual production reservation and
Received-prepare primitives model the parked WAIT and two floor prefetch capacities;
they create no Received association, receipt or physical state. Remaining shared
control quota is held, then the real Go/C nonempty FROZEN/drain/ACK/release/floor
path progresses through independently preowned lanes. Ordinary parent retirement
refuses until real borrowers are freed. Native scheduling, signatures, source and
physical predicates remain unchanged; the scheduling/resource substitution is not
installed-kernel or native concurrency proof.

HELLO startup observes actual frees and verifies its carrier remains charged until
token/data/JSON destruction and only then releases its actual candidate. The
monitor regression invokes actual maintained runner functions with real child
process groups, disappearance races, monitor exceptions and bounded termination.
It includes a TERM-responsive leader with a TERM-resistant descendant. The
shared helper observes exit with `waitid(WNOWAIT)`, retaining the leader's PID
until group cleanup finishes, then reaps it. This also cleans remaining group
members when the leader exits normally. The regression uses process-local
subreaping solely to observe and reap its synthetic grandchildren:
`TMPDIR=<owned> python3 tools/integration/linux9p/tests/common/runner_monitor_test.py -v`.

## Terminal scenarios (`614`)

`--scenario terminal-clean` checks actual maintained session destruction,
external DOMAIN/ROOT borrowers and exact retained-candidate retries before send
and after reply loss. `terminal-dirty` uses the actual dirty reserve, freeze,
drain and mmap control actors, complete production lease release, original
admitted description cleanup, and ordinary/view floors before private terminal
consumption. Its nested QUERY scheduling waits for actual initial release
admission; the abbreviated RELEASE_START helper does not establish that state
and must not be substituted for this path. The test retires one dirty session
while another enrolled session can continue on the shared endpoint.

`terminal-owners` checks that an actual unrelated reservation blocks any terminal
send until normal release, and that handoff/handoff/destroy is idempotent without
new RPCs. It forces a post-proof teardown failure by temporarily withholding
the original private registry-owner pointer, verifies that module/session
cleanup has not run, then restores that same owner and retries destruction.
These scenarios use the actual C observer serializer and private
Received/session lifecycle, with the same declared OS/native/MM substitutions
as the existing component harness.

`terminal-backend` separately runs the actual C exporter against the real Go
owners for64ordinary and16control old cells,79 settled Acks, signed terminal
handoff, exact reply replay and other-session continuation. This explicit
backend-only fixture skips Linux session construction and ignores C snapshot
updates, using the existing host-component OS observer substitute. It proves
both-leg exporter/C8 ownership and counters, **not** a Linux80-cell physical
closure or private Received consumption. HELLO and blocked RESUME retain their
existing verification:null contract; the final SESSION_RETIRED signature is
mandatory and checked against the enrolled key. No fixture supplies a signed
terminal reply itself.

`terminal-kernel80` complements the exporter test with all80 actual Linux
transport slots and private Received associations. Retired, non-authoritative
RETIRED_ID replies to the original VIEW_ACQUIRE and VIEW_RELEASE fill64
ordinary and16 control slots through actual hfs_control (since task q64 the
controller recycles retired rows and refuses a VIEW_QUERY of them, so the
control lane replays the release admission); a declared scheduling hook delays
native delivery while the requests enter. The single-threaded consumer issues
the other 79 replays nested in the first request's scheduling yield, so they
all ran inside that request's 30 s deadline (18.8 s at load 4, over 30 s with
`-110` next to a kernel build). A kernel would run them on separate threads,
so the test brackets the fill with `CLOCK_SPLIT_BEGIN`/`CLOCK_SPLIT_END`, a
declared substitution (ml4, `compat.h`) that charges each nested command's
real service time only to itself: once it returns, the yielding request's
jiffies resumes where it stood. Every bounded wait stays live, so a stalled
nested request fails with its own `-110` within its 30 s deadline. k84's
earlier `CLOCK_HOLD` froze jiffies for the whole fill, which also froze those
deadlines and turned such a stall into a 600 s go test timeout. Trade-off: a
stamp a nested request leaves in shared state can lie up to its service time
in the yielding request's future, which only delays a rate-limited kick. The
test logs the fill's real wall time. The evidence recorded by 614/814 predates
q64 (VIEW_QUERY control fillers); `evidence/k84` re-recorded it with
`CLOCK_HOLD`, `evidence/ml4` with the split. Normal freeing returns transient carrier/Received charges to
baseline. Actual terminal capture enumerates all80, clears the transport and
completion parents, and retains the tombstone through a forced post-proof
teardown failure and normal retry. Its dedicated signed stress enrollment uses
768MiB ordinary plus256MiB control within the existing1GiB maximum; ordinary
profiles and implementation limits remain unchanged.

`terminal-exhaustion` uses the explicit exporter-only OS/controller and kernel
observer boundary, without constructing a Linux registry or private Received.
Sixteen real signed terminal finals retain16 control cells and16 exporter
identity packages. Repeated admission of a seventeenth session refuses with
ENOSPC. All16 exact replies replay without another native request, and the
closed durable C8 records retain their final classes. The separate host race
test TestTerminalProducerPermanentControlExhaustion exhausts actual C8 control
credits with17 admitted scopes; the last request returns WOULD_BLOCK and all16
final identities and signed bytes remain. These are component capacity proofs,
not installed-kernel identity-exhaustion or native memory measurements.

`--scenario cleanup` runs task814's real C cleanup byte-funding regression for
both admitted minor4 tuples (features16383 and32767), using the unchanged
256MiB ordinary/control budgets. Actual `hfs_call` cleanup requests without a
unit (CLEANUP_REQUEST) charge the cleanup profile fresh (a 128 KiB request and
a 5-slot package with a 12 KiB reply cap, and the ALLOCATE receipt freed once
validated): they progress when control bytes are full and ordinary
exhaustion refuses them before claim/cell/native send. Since et4 (kt4) the
extracted production callers `hfs_flush`, `hfs_release`, `hfs_forget_work` and
`hfs_process_exit_work` run on the units their objects prepaid
(CALLERS_PREPAID, which replaced task 814's CALLERS_UNFUNDED): with the
ordinary lane full of slots, of Received slots, of bytes, then of all three
(one kind per caller) and the session's retirement stalled behind an
unadopted ROOT, each caller succeeds without a block, without a fresh lane
charge and without touching the overflow pool, and its unit's window slot
moves into its request. The description's second close (D12, T8) has no unit:
it fails ENOSPC with nothing numbered and no block. After the stall ends and
RETIRE runs, all four units have returned (UNIT_STATS). The refusal moved to
the grant: an OPEN, CREATE or LOOKUP whose units do not fit is refused with
ENOSPC before anything is numbered (`et4_test.inc`, below). Each cleanup
retains its local control request slot while its request, completion and
private Received descendants charge ordinary bytes. Closing provider ingress
still refuses a fresh cleanup even with `control=true`, and a prepaid one is
refused on a closing or blocked session before numbering, its unit staying
with its object.
Profile checks retain legacy0..3 and unknown-tuple classification, with no new
protocol admission. Exact snapshot retry revalidates the retained response,
keeps the canonical snapshot stable for held borrowers and returns all duplicate
completion bytes/slots. Setup and completed replies are adopted/reaped between
operations to stay within existing budgets. These are portable production-source
component checks with declared OS/MM primitives; they establish no installed
kernel, native PTE/TLB, ABI or deployment acceptance.

## Pending-allocation wait (`x84`)

zq3-r10 R10-1: `hfs_call` answered every request issued while another
request's ALLOCATE was unacknowledged with a local `-EAGAIN`, and the cleanup
callers blocked the session on it. `x84_test.inc` runs in every scenario
(first fixture session, before READY):

* the actual `hfs_call_admit_locked` decision matrix: an ordinary owner makes
  every caller wait, an earmark only cleanup callers, an uncertain or failed
  allocation or a closing session nobody; with the fence free only the FIFO
  queue head may number;
* the actual `hfs_call_admit`: it waits for a concurrent thread that clears
  the fence (epoch bump), leaves the queue with the old `-EAGAIN` at its
  deadline, and refuses an uncertain allocation at once;
* a concurrent owner whose actual `hfs_request_allocate` fails locally:
  the waiter returns at once (fails if `allocation_failed` is not set);
* in disposable children, the unchanged `hfs_release`: with a concurrent
  owner it waits and reaches its own numbering (an injected allocation
  failure then ends it locally; before x84 it returned `-EAGAIN` at once and
  blocked); with a fence injected between `hfs_call`'s two admission checks
  (from the allocation hook, mid preparation) it retries once and numbers
  after the clear; with an uncertain allocation it still refuses at once
  and blocks;
* the unchanged `hfs_flush` after its process is marked exited (as
  `hfs_process_exit` does before queueing PROCESS_EXIT): `-ESTALE` from
  capture, also for a non-last exiting thread, and 0 for the last thread,
  with no claim, cell or close sequence used and the session unblocked.

`--scenario cleanup` additionally starts each caller in CALLERS_PREPAID (and
`exit-cleanup` each `CLEANUP_CALLER`) with another request's pending ALLOCATE
(an earmark for FORGET and PROCESS_EXIT), cleared by a thread after 30 ms:
every production caller must wait and the host must still see exactly one
CALL each. Since et4 the x84 fixtures' descriptions carry their RELEASE unit:
a retry and an uncertain or failed allocation leave it on the description
(the failures are before numbering) and the window unchanged. run.py gives `cleanup` and `exit-cleanup`
a 900 s Go test timeout (two subtests of about 35-80 s each plus setup on a
two-CPU race build), and `wait-window` (four consumer builds and many
whole WAIT windows) and `slots` (8r4) too; the other scenarios get 600 s (bh4: one test has taken
up to 85 s on a loaded host, and `dirty` runs two).

## Prepaid cleanup units and the claim window (`et4`, kt4)

zq3-r28 R28-1: a cleanup took a fresh full ordinary request (18 slots, 3
Received, 36.6 MB) when it ran, so on a full lane a release, FORGET or
PROCESS_EXIT was refused and blocked the mount. Under et4
([design](../../../../../docs/design/et4-cleanup-reserves.md)) every object
prepays its cleanup when it is granted, and every session keeps at most 48
unretired claims plus unused units. `et4_test.inc` runs in every scenario
(first fixture session, before READY, in a disposable child):

* one unit charges exactly 7 slots, 2 Received slots and the kernel formula's
  bytes (3,085,797 with this struct layout), and its put frees each of its 7
  credits and its package exactly once (the 8r4 free and release-miss watch,
  so the check does not depend on address reuse);
* T13: a 5-slot, 2-Received cleanup package closed with 0 to 5 live
  children in every Received/plain mix, definite and uncertain, keeps
  exactly the parent and one credit per live child of the right kind,
  returns the rest once, refuses a sixth child of its own with -ENOSPC and no
  counter change, and lends that sixth child from the overflow pool instead;
* the admission matrix: a prepaid cleanup is refused before numbering on a
  closing (-ESTALE) or blocked (-EHOSTDOWN) session and needs no window slot;
  every other numbering on a full window gets the internal -HFS_EWINDOW;
* T2: a grant's units (one, two or a CREATE's three, all or none) are refused
  -ENOSPC by a lane full of slots, Received slots or bytes and by a full
  window, with nothing charged, numbered or sent;
* put sites P1, P6, P7, P8 and P11: a refused grant, a discarded description
  (both units, or the unused CLOSE unit), a capture refused after its
  candidate charged its unit, and a flush refused before numbering (the CLOSE
  unit goes back to the description);
* (round 2) 8r4's two close/reserve windows on a cleanup package (a late
  reserve fails -ESTALE and never borrows from the pool), two captures
  racing for one new process (the loser puts its unit after
  `processes_lock`, P8), and the overflow pool's borrowers: two gap rows and
  one retained reply copy, then gap rows until the pool refuses (-ENOSPC
  with no counter change; 13 more fit with this layout, 16 in all) and the
  same borrow succeeds once one returns.

The `capture` harness checks P8 under an 8-thread new-process race, and the
`view --pressure` harness P4 and P5 (`hfs_inode_get_fail` and
`hfs_evict_inode`).

`--scenario et4` (`TestControlledReceivedActualEt4*`, kt4 round 2) runs the
rest of the design's tests (section 9) end to end with the real host:

* `Et4InodeSites`: build.py now extracts the actual `hfs_lookup_once`,
  `hfs_inode_get`, `hfs_inode_get_fail`, `hfs_evict_inode` and
  `hfs_free_inode` (`inode.inc`); only VFS primitives are fixtures
  (`iget5_locked` over a small inode cache, `iget_failed`, the final iput as
  eviction then `hfs_free_inode` under `primitive_in_rcu`, where any mutex
  aborts, and `WARN_ON_ONCE`, which aborts unless a case expects it). On
  real LOOKUPs: NotFound and a refused LOOKUP put their unit (P1), an
  `hfs_object_ino` refusal leaves it to the caller (P2), a failed
  `iget5_locked` puts it (P3), a refused new inode is evicted with it (P5)
  and an existing inode's refused seed puts it (P4); a successful LOOKUP
  moves it into the forget record (M1), the last iput queues FORGET with it
  and the worker sends on it, and `hfs_free_inode` with a unit still on the
  chain only WARNs, once, and puts nothing (M34). In a child, a queued
  FORGET on a closing session is refused before numbering and keeps its
  unit for `hfs_session_free` (teardown vs queued FORGET).
* `Et4ReplyCap` (T7): the cleanup FORGET's QUERY reply is rewritten in the
  native exchange. 12,289 bytes fail EPROTO with no buffer of that size
  allocated; 12,288 bytes pass the cap (the buffer is allocated; the space
  padding then fails the reply parse, so "accepted" is shown at the cap,
  not as a used reply); a TERMINAL result with non-empty data and a
  matching id fails the closed-shape check (D8). Each blocks the session.
* `Et4RejectedCloseGap` (T6): the host REJECTS a prepaid DESCRIPTION_CLOSE
  (one refused credential check); close fails without a block, RETIRE
  resolves the gap inside the cleanup package with two
  `HFS_CLEANUP_PAYLOAD_MAX` buffers, and never borrows from the overflow
  pool: the refusal and the GAP_RESOLVE owner use the package's two
  Received slots (`HFS_CLEANUP_RECEIVED`; with one, the GAP_RESOLVE borrows
  a 441,252-byte pool child and the test fails).
* `Et4AbandonedCleanupGap` (T6's variant): a cleanup claim whose CALL never
  reached the host is not ABANDONed. Every cleanup is a control request and
  `hfs_abandon_eligible` skips control requests, so it stays retained with
  its unit and the session blocked. The test pins this fail-closed
  retention, which Paul chose on 2026-12-05 (design T6, amended).
* `Et4Races`: flush vs flush on the CLOSE unit (exactly one takes it; the
  other charges fresh; the pool stays idle and open) and T9 (PROCESS_EXIT
  and the final RELEASE at once, both prepaid, no block).
* `Et4WindowRaces` (zq3's Providers): two grants for the window's last two
  slots (the second retires once and fails ENOSPC with nothing charged),
  and a window-full GETATTR's own `hfs_retire` against a concurrent
  retirement round (BUSY_RETIRE): they serialize on the retirement mutex.
* `Et4PressureRaces`: mount A's `hfs_retire_shared` round inside B's
  prepaid FORGET and inside B's next unit allocation. Both sessions are
  listed in `hfs_sessions` (`share_sessions`) for the race, so each round
  returns 0 and retires one of B's requests (B's grant LOOKUP during the
  FORGET, then the finished FORGET during the grant). Unlisted, both rounds
  found nothing and returned -EAGAIN.
* `Et4ManyAtOnce` (T4, zq3's Providers): one mount filled to 47 units (8
  LOOKUP tokens with a description each, the process, then 22 grants), then
  all 39 cleanups in chains of 4 (each started in the previous one's QUERY
  poll; a single chain of 39 runs the outermost QUERY past its 30 s
  deadline in this single-threaded model), with no retirement between them.
  All succeed on their units; nr_requests peaks at 39.

The forced interleavings use `et4_query_again` (the QUERY's first FETCH
answers AGAIN, so its caller sleeps with its unit moved) and
`et4_sleep_hook` (the nested call runs in that sleep), the allocation hook
(`et4_allocation_hook`) and BUSY_RETIRE's thread. `run.py --run PATTERN`
narrows any scenario to the tests matching a Go `-run` pattern (with the
scenario's timeout), for example a mutation run aimed at its killing test.

`--scenario slots` adds `TestControlledReceivedActualLockProbeProcesses`
(T11): the T6 replay with r28's leftovers and real token counts, then 12 live
processes: the fstat and the release succeed with 27 of 512 slots spare at
the peak (485), and 9 more processes fit before a capture is refused with a
clean ENOSPC (21 in all; the design expected the 13th to be refused).

`--scenario window` (`TestControlledReceivedActualClaimWindow`, T12) uses the
real `controlledvalidation` provider with zq3's Providers (a window of 52)
and the default 8,192-reservation budget. While retirement works, LOOKUP
grants (GRANT_TOKEN, `hfs_lookup_once`'s charge order) run until the window
refuses one: 46 tokens plus the process's unit, 47 units. Then retirement is
stalled behind an unadopted ROOT (STALL: no `hfs_retire` can free anything,
as with a BLOCKED RETIRE), every token's FORGET still succeeds on its unit,
further grants and an ordinary GETATTR fail with a local ENOSPC, and the host
never answers NoSpace. After UNSTALL and RETIRE the window, the lane and the
pool are back to their exact baseline. `UNIT_STATS` asserts `nr_requests +
window_units <= 48` after every step. The ordinary variant fills the window
with 40 tokens' units first (signed budgets cap ordinary plus control bytes
at 1 GiB, and an unretired GETATTR holds 36.6 MB, so GETATTRs alone could
never reach 48) and then checks that the GETATTR that would pass 48 fails
locally.

`--scenario blocked-retire` (`TestControlledReceivedActualBlockedRetirementCleanup`,
T3) runs at r28's guest budget (1,024 reservations, 256 Received, 512 MiB):
with retirement stalled, grants fill the lane until one is refused; every
granted token is then released one after another, each FORGET succeeding on
its unit with the lane full, and after the stall ends every unit returns
exactly.

`--scenario unclear-cleanup` (`TestControlledReceivedActualUnclearCleanup`,
T5) fails a prepaid FORGET's QUERY exchange (FAULT QUERY 1): the session
blocks, the unit has already moved into the uncertain request (one more
request, one unit fewer, no fresh charge) and the forget record holds none.
An exact retry of that claim is not driven (REQUEST_CONTINUE validates a ROOT
result). `et4_test.inc` also checks the guest's half of T7: a cleanup result
that is not closed (data, count, attributes, capacity, a capability or an
entry) fails `hfs_result_closed` (D8); `--scenario et4` drives the
oversized reply end to end.

Since et4 the harness's default guest budget has 512 MiB of ordinary bytes
(was 256): each mount's overflow pool and cleanup units no longer left room
for `dirty`'s second lease. The host's half of T7 is
`internal/guestbridge` `TestCleanupResultClosedAndBounded`: for the four
cleanup opcodes `encodeResult` gives the closed shape, and the largest
TERMINAL QUERY reply is exactly 9,699 bytes. The interleaving "an x84 retry
between the two admission checks" is `x84_test.inc`'s CALLERS_PREPAID
clearer.

`--scenario both` (bh4) runs every `TestControlledReceivedActual*` test once,
as one stage per scenario (`provider`, `wait-window`, `passed-grant`, `advance`,
`corruption`, `dirty`, `interleaving`, `allocate`, `gap`, `abandon`,
`package`, `slots`, `mixed`, `effected`, `readdir`, the six `terminal-*`
groups, `cleanup`, `exit-cleanup`, `families`, `live-families`, `live-bound`, `process-families`), each with its own Go timeout and the runner's 1200 s stage
bound. It used to be one Go run of `^TestControlledReceivedActual` under
180 s, which timed out after three or four tests because each test builds
its own consumer. A failed stage no longer stops the others; the runner
fails at the end and names the failed scenarios. Stage outputs are
`actual-c6-host-SCENARIO.stdout`. Expect roughly 30-40 minutes on a loaded
two-CPU race build.

`--scenario families` (ct4, a stage of `both`;
`TestControlledReceivedActualFamilySlots`, verb `FAMILY_SETS` in
`ct4_test.inc`) uses 96 credential sets one after another on a lane filled
to 64 free slots: each is a new process that takes a lease's two tickets,
gives them back and exits. Every set must run and the ordinary lane must end
at its baseline, since each retirement round releases the idle families of
gone processes. Then 4 live sets must keep their families, records and
slots. Last, the fixture's own process gets one idle family (`FAMILY_OWN`)
and its PROCESS_EXIT is answered: the record must stay while that family
names the process, and the next round (`FAMILY_ROUND`) must release both.
The sets' own PROCESS_EXITs are not sent (the rig's host admits only the
fixture's credentials), so their records stay. `HFS_CT4_MEASURE=1` runs 600
sets on the unfilled lanes and only logs where they stop. See the main
README's ct4 section for the figures.

`--scenario live-families` (rx4, vv4 step S4, a stage of `both`;
`TestControlledReceivedActualLiveFamilyPlaces`, verb `PLACE_SETS` in
`rx4_test.inc`) builds the same rig with an enrollment signed with
`Bounds.LiveFamilies` 8 (`sourceRigLiveFamilies` in
`internal/controlledruntime/producer_test.go`; every other rig keeps 0 and
its old enrollment bytes). The guest must take the bound from the signed
enrollment (the reply's `live_families`). 24 sets one after another, each
exited and answered (the fixture calls the actual
`hfs_process_exit_answered`), must all run and leave the baseline's
families, records, places and slots. Live sets must then stop at 8 places
with `-ENOSPC`, nothing charged and no block. The sets send no VIEW_ACQUIRE
and no PROCESS_EXIT, so the host creates no rows for them: its
`LiveFamilies + 1` row bound is not tested here.

The scenario's second test,
`TestControlledReceivedActualLiveProcessFamilies`, is end to end on ox4's
rig (`process-families` below) under the same signed bound: four real
processes one after another, each with its own VIEW_ACQUIRE, VIEW_RELEASE,
VIEW_RETIRE and PROCESS_EXIT answered by the real host. The guest must
hold a process's two places until it has both the exit's answer and both
families' RETIRED, and have them back after the releasing round; the host
must end with 8 retired family rows. It stops at `LiveFamilies / 2`
processes, below the host's bound of `LiveFamilies + 1` rows: the host's
sweep (vv4 step S3) runs only at that bound, so this test also shows that
nothing is dropped below it. Past the bound is `live-bound`.

`--scenario live-bound` (5y4, a stage of `both`, Go timeout 900 s, 4 to 6
minutes) runs vv4's steps S3 (the host's sweep) and S4 (the guest's live
counting) together on the same rig and signed `LiveFamilies` 8. After every
stage a watch (`liveBoundWatch`) reads the host's family rows from a copy of
the open view controller's ledger file and checks them against the reading
before: at most 9 rows; the family of the session's latest VIEW_RETIRE has
its row (rule N); a row that went belonged to an exited process (the
provider's marker) with its floor at its last number and no ticket, was not
that family, and took its receipt with it.

- `TestControlledReceivedActualLiveBoundSequential`: 20 real processes one
  after another (40 families), the even ones exiting while they hold their
  lease. The guest must have both places back after each; the host's rows
  must reach 9 and never pass it, 31 rows must go in several sweeps, and no
  cell may be refused (no blocked cell in the transport's ledger).
- `TestControlledReceivedActualLiveBoundConcurrent`: processes that stay
  live. With 8 places held the guest refuses the next lease `-ENOSPC`
  before anything is sent, is not blocked, and runs a new process once a
  live one has exited. Then the worst case of the design's 3.7: 8 places
  held on the guest and 9 rows on the host, the ninth the latest
  VIEW_RETIRE's family of an exited process. Last, the guest is made to
  ignore its bound (verb `PLACE_BOUND` in `rx4_test.inc`, the only place
  where the rig overrides the signed value): the host does not admit the
  tenth family and changes nothing; the refusal is final for its cell
  (6y4), so the guest gets `-EPROTO` at once (well within 10 s, not its 30 s
  deadline) and blocks its session, and that cell is the run's only blocked
  one, class `NO_SPACE`. Before 6y4 the guest got no answer, gave up after
  its 30 s deadline (`-ETIMEDOUT`) and the cell ended pending or blocked
  `PERMISSION` by timing.
- `TestControlledReceivedActualLiveBoundReplay`: in that worst-case state
  the exited process's requests are sent again byte for byte (`RUN`). The
  kept control family still answers (`RETIRED` from its receipt,
  `RETIRED_ID` for its number 1). The dropped acquisition family's
  VIEW_ACQUIRE number 1 and its VIEW_RETIRE are refused (`-EPROTO`, blocked
  cells of class `STALE`), and the host's ledger is unchanged.

See the main README's 5y4 section for what the rig cannot send and for the
mutants.

Since rx4 `build.py` also reads the production text for precondition P-G
of the host's family retirement (`retire_precondition`: VIEW_RETIRE is sent
only by `hfs_view_retire_send`, under `session->retirement`, and a sent,
unanswered one blocks the session) and refuses to build for the changes
that `../../test_retire_precondition.py` lists (zx4; it is a text check of
three shapes, not a proof).
`compat.h` records each mutex's holder, so the production
`lockdep_assert_held` in `hfs_view_retire_send` is a real check in every
scenario that sends a VIEW_RETIRE (`provider` sends none on that path;
`dirty` does). See the main README's rx4 section.

`--scenario process-families` (ox4, a stage of `both`;
`TestControlledReceivedActualProcessFamilies`, verbs `PROCESS_START`,
`PROCESS_EXIT` and `PROCESS_STATE` in `ox4_test.inc`) runs 6 further guest
processes whose credentials the rig's host admits
(`sourceRig.admitProcesses`). Each sends a real VIEW_ACQUIRE, a real
VIEW_RELEASE through a recall and a real PROCESS_EXIT, half of them exiting
while the lease is held. After every stage the guest's record and families
and the host's bridge snapshot are compared with what ct4, rt4 and tv4
promise; at the end the host's view ledger must still hold both family rows
of every process (the legacy baseline of
`docs/design/vv4-family-retirement.md`). See the main README's ox4 section.

`--scenario effected` (`TestControlledReceivedActualEffectedGapRefusal`)
loses the reply of an admitted CREATE, which blocks the session (oc4+pc4).
A blocked session polls only exempt operations, so the test no longer
QUERYs the claim from the guest: it reads the CREATE's TERMINAL OK result
from the host's claim ledger (`Provider.Resolve`, read-only). The exempt
GAP_RESOLVE then reaches the host, which refuses the effected claim and
publishes no response; since z54 that cell reads as a definitive EIO, so
`RESOLVE_GAP` fails with -EPROTO (it used to wait out -ETIMEDOUT) and the
guest keeps the original request and candidate (fl4; see
`../../README.md`).

`--scenario exit-cleanup` (`TestControlledReceivedActualExitThenCleanup`)
runs the production PROCESS_EXIT worker first and then the same process's
DESCRIPTION_RELEASE and FORGET callers against the real host; both must
succeed without blocking the session and each CALL must run once. This is
the normal exit order (PROCESS_EXIT reaches the host first). It requires
host task 194 (ALLOCATE accepts an exited issuer for cleanup intents,
merged in 10b76df) and passes on main; without 194 the release's ALLOCATE
is refused Stale and `hfs_release` blocks the session.

## PATH tokens of repeated lookups (`at4`)

`hfs_d_revalidate` returns 0, so every walk is a new LOOKUP and a new PATH
token on the inode. Before at4 each token kept its prepaid FORGET unit and
window slot until the inode was evicted. Since at4 the actual `hfs_d_iput`
forgets a walk dentry's token when the dentry dies; the inode's own grant
stays until eviction (see `../../README.md`). A replaced or dying token
whose copies readers are still sending waits for the last of them (round
2: `hfs_grant_*` reader references). `at4_test.inc` drives the actual
`hfs_lookup_once`, `hfs_inode_get`, `hfs_evict_inode` and, since at4,
`hfs_d_iput`, `hfs_d_release`, `hfs_dentry_forget`,
`hfs_inode_unlink_forget`, `hfs_grant_put`/`retire`/`detach`,
`hfs_dentry_attach`, `hfs_lookup` (on a modelled `d_splice_alias` that
returns `at4_alias`) and `hfs_dcap_write` (as `at4_dcap_write`; build.py's
`inode.inc` and `dentry.inc`), on et4's inode fixtures, with the real host
answering every LOOKUP, FORGET, GETATTR, RENAME and UNLINK. A dentry's
death follows `__dentry_kill`: `d_iput` (or plain `iput` when the
production code has no `d_iput`, `AT4_D_IPUT 0`, which is how the first
red-first run used the same test), the eviction if that was the last
reference, then `d_release`.

`--scenario path-tokens` (a stage of `both`) runs:

* `RepeatLookupTokens` (red first): a file held open and stat'ed 130 times,
  on the harness default budget and on r28's (1,024 reservations, 256
  Received), both with zq3's host window. On main `a88a666` it failed at
  stat 43 (default: the claim window, 47 units) and at stat 36 (r28: the
  lane, 126 of 128 Received). With at4 all 130 succeed, the inode holds at
  most 2 tokens, LOOKUP and FORGET CALLs both equal the tokens issued, and
  the window and the lane end at their exact baseline. About 9 minutes.
* `RepeatLookupCases`: (1) a different inode's lookups and eviction leave
  the held inode's tokens alone; (2) two live dentries of one inode each
  forget only their own token, the older first; (3) the inode's own grant
  stays when its dentry dies first and goes once with the eviction; (4)
  the actual `hfs_lookup` directory-alias branch, with no reader in
  flight, forgets the replaced grant at once and the alias carries the new
  token; (5) a lookup inside `d_iput` (between taking the token and
  the `iput`, `at4_iput_hook`) keeps its new token; (6) a lookup after the
  last reference gets a new inode; (7) a rename and (8) an unlink between
  lookups: every held token's FORGET still succeeds. FORGET CALLs equal the
  tokens issued, the session never blocks, and the window and lane end at
  their baseline.
* `RepeatLookupAlias` (round 2, `PATH_TOKEN_ALIAS`): a directory (made by
  MKDIR) held as a cwd and walked 60 times; each walk's `hfs_lookup` gets
  the cwd's dentry back from `d_splice_alias`, so the inode keeps at most
  its own grant and the cwd's current token. Then the review's race,
  deterministically: two readers copy the cwd's token T_old with the actual
  `hfs_dcap_write`, a walk replaces it, the session's worker runs whatever
  that queued, and only then do the readers send their GETATTRs. Both must
  succeed; the first reader's `hfs_buf_free` queues nothing, the second's
  queues FORGET(T_old) once. A reader answered before the next walk holds
  nothing back. 63 tokens, 63 LOOKUP, 63 FORGET and 3 GETATTR CALLs, window
  and lane at their baseline. Red first on the round-1 commit `6821514`:
  the 60 walks pass, then the first reader is answered -13 after the
  replacement had queued FORGET(T_old).

Mutations (round 1, each killed by `RepeatLookupCases`): `hfs_d_iput`
without the forget (`no_forget`: case 1), the inode's own grant taken
(`object_taken`: case 3), any token's record taken (`any_token`: case 2
after it was made to kill the older dentry first; before, case 3), the
record queued without leaving the chain (`not_unlinked`: ASan
use-after-free, the eviction queues it again), and `hfs_dentry_forget`
taking the record without queueing it (`dentry_noqueue`: case 1).

Round 2, on the reader-reference code (`Alias|Cases`), all killed: the
alias branch without its forget (case 4, and alias round 1 holds 3
tokens); `hfs_grant_retire` forgetting while readers hold the grant (the
race: -13); the last reader's drop never queueing the parked record (no
FORGET after the second `hfs_buf_free`); and the round-1 set redone:
`d_iput` without the forget (case 1), the object grant taken (case 3;
alias round 0), any token taken (case 2; alias round 0), the record left
on the chain (ASan use-after-free; alias round 1) and `hfs_grant_retire`
never queueing (case 1; alias round 1).

## What an unused dentry keeps (`bt4`)

Before bt4 the dcache kept a dentry nobody uses until memory pressure or
the next lookup of its name, with its capability and, for a positive one,
its inode's token, unit and window slot. bt4's `hfs_d_delete` (the
`d_delete` operation) makes `dput` kill it instead; see `../../README.md`
for the measurement and the rule.

`bt4_test.inc` models the dcache decisions from fs/dcache.c of the pinned
kernel and runs the actual code between them:

| Modelled (`bt4_test.inc`) | Actual (build.py's `dentry.inc`, `namespace.inc`, `inode.inc`) |
|---|---|
| `bt4_dput`: `dput`/`retain_dentry` (kill if unhashed or if `d_op->d_delete` returns nonzero, else keep) | `hfs_d_delete` (through `hfs_dops`; absent before bt4, so the dentry is kept) |
| `bt4_kill`: `__dentry_kill` (unhash, `d_iput`, `d_release`) | `hfs_d_iput`, `hfs_d_release`, `hfs_evict_inode` |
| `bt4_d_delete`: `d_delete` (the only user: negative and still hashed; otherwise unhashed) | |
| `bt4_walk`: a hashed dentry of the name is revalidated and, on 0, invalidated; then a new dentry | `hfs_d_revalidate`, `hfs_lookup` (at4's `d_splice_alias` fixture for a directory alias), `hfs_dentry_attach` |
| `bt4_mkdir`, `bt4_remove`: walk, operation, `d_delete` on success, `dput` | `hfs_mkdir`, `hfs_rmdir`, `hfs_unlink` (`hfs_namespace` and its helpers) |
| `bt4_pressure`: the shrinker kills every unused dentry | |

LINK and RENAME are sent as `hfs_link` and `hfs_rename` build them, by the
test. `hfs_attr_install` (et4's fixture) gives a new inode the type in
`et4_attr_mode`, a directory while `hfs_mkdir` runs. The inode fixture holds
64 inodes.

`--scenario dentry-caps` (a stage of `both`, about 7 minutes) runs, with
r28's lab budget for the first two:

* `DentryCapsNames` (`DENTRY_NAMES negative 8`, then `removed 20`): names
  used once. The reply gives what the lane and the window hold beyond the
  baseline after the first name and after the last, then after four
  lookups of other names, after one repeat lookup of the first name, and
  after `bt4_pressure`. On main `ba32ff8`: never-existing names hold
  nothing; each removed name 3 slots, 1 Received credit and 246,810 bytes
  until its repeat lookup or the shrinker. With bt4: nothing is held at any
  point and no dentry is kept.
* `DentryCapsCached` (`DENTRY_NAMES cached 44`): 44 hard links of one file,
  each stat'ed once. On main `ba32ff8` each kept dentry held 11 slots, 3
  Received credits, a window unit and 3,356,887 bytes, and the 37th stat
  was refused ENOSPC at 126 of 128 Received. With bt4 all 44 succeed.
* `DentryCapsCases` (`DENTRY_CASES`, default budget): the five negative
  cases listed in `../../README.md`. Each ends with no unused dentry and
  the lane and the window at their exact baseline; 15 tokens, 15 FORGET
  CALLs.

In all three, FORGET CALLs equal the tokens issued and the session never
blocks.

**Why `cached` uses hard links.** The measurement needs many names that
exist at once, each with its own dentry, PATH token and unit, and nothing
else that changes the lane. Hard links of the one file the rig already has
give exactly that: one LINK per name, one inode, no removal afterwards, and
the same thing an `ls -l` of a big directory does to the lane. Directories
would work too (the review made four coexisting directories under ROOT,
all answered 0, on both trees); an early draft of this test that used them
got -28 on the third, which was not reproduced and is not a host limit the
design rests on.

**The limits of this rig's host** bound the sizes (pre-existing: it happens
on `ba32ff8` and with bt4 alike; traced by `lv4`; not part of bt4): after
one CREATE, 25 MKDIRs and 25 RMDIRs on a mount the 26th MKDIR fails. The
guest, the provider and the view controller leak nothing. The rig's host
enrolls `Bounds.SourceBytes` = 64 KiB (`newSourceRigDomainsOwnedSupervisor`
in `internal/controlledruntime/producer_test.go`), and that is used up:

* The source cut every admission captures is the whole applied catalog plus
  every payload (`captureState`, `internal/fsservice/controlled_view.go`),
  and `permit.CheckSource` (`internal/viewcontrol/admission.go`) refuses a
  mutation whose post-effect cut would exceed `SourceBytes`.
* The bounded store's catalog only grows
  (`docs/spec/Storage-implementation.md`): one receipt per applied
  operation from slot one, every object ever created (nothing reclaims
  them), a tombstone per removed name and every handle pin, released ones
  included. A directory made and removed again costs about 2,406 bytes
  (± a few, timestamp widths) for ever (MKDIR, RMDIR, the rmdir's LOOKUP
  and their two FORGETs); the retained catalog images of the review's runs
  reach 65,518 bytes after 155 applied operations.
* Before `mv4`, which CALL crossed the line decided how it failed. A MKDIR
  was refused cleanly (NoSpace, -28). A FORGET of a last lookup appends a
  receipt too (about 137 bytes); when it was the one that no longer fit,
  its claim stayed PENDING, its QUERY answered Permission and every later
  CALL of the session was rejected WouldBlock, so the next cell was never
  answered (EIO). In the review's two runs with zq3's provider limits the
  catalog image after 154 operations was 7 bytes longer than in the default
  runs (65,387 against 65,380 bytes on both trees: atime, mtime and ctime
  are wider), so there the 51st FORGET crossed the line and in the default
  runs the 26th MKDIR. No provider limit is the one that is reached; why
  those timestamps differ was not traced.
* Since `mv4` only the clean failure is left. The source preflight keeps
  room for the release receipt of every pin that is still active, so a
  FORGET always fits and at the limit a mutation gets NoSpace (-28),
  whatever the timestamps' widths. A refused FORGET would also end
  TERMINAL now, not PENDING.
* A FORGET can still be refused on a volume whose reserve is short (filled
  before `mv4`, or its `SourceBytes` lowered). Since `sv4` the guest does
  not block the mount for that TERMINAL NoSpace: `hfs_forget_work` keeps
  the token's record on `session->forgets` and logs one rate-limited line
  (`../../README.md`, sv4). This rig cannot produce the case: its host
  fills every volume under the reserve. The `reclaim` harness drives it
  with a result literal, and `TestForgetOnShortReserve` and
  `TestNoEffectCallsOnShortReserve` cover the host side.

`internal/viewcontrol/source_bytes_lifetime_test.go` reproduces this
without a guest: `TestRemovedDirectoriesStillFillSourceBytes` (26 pairs fit
64 KiB, about 2,406 bytes each, refused when one more does not fit; at
256 KiB the same pairs and 8 more pass),
`TestForgetAtSourceLimitStillSucceeds` (the once stuck FORGET: every FORGET
at the limit ends OK and the session goes on answering),
`TestLastReleaseAtSourceLimitStillSucceeds` (the same for the
DESCRIPTION_RELEASE of a last handle, `sv4`) and
`TestMutationsCannotUseForgetReserve`.

So the count of 51 is this rig's size, not a rule of a mount, but the
mechanism is the product's: `SourceBytes` is a budget for a volume's
lifetime of mutations and its payload bytes together
(`internal/runtimeprep/README.md`, capacity notes). The zq3 spec enrolls
6 MiB, about 2,600 such pairs on an empty volume; the store's own default
lifetime limits (4,096 pins, 4,096 objects, 16,384 operations,
`internal/storage/format.go`) are of the same order. For this rig it
means: `removed` stops at 20 names, a test stays well under 50 namespace
changes, and the lane is not filled with removed names: the figure of
about 108 in `../../README.md` is computed from the constant per-name
share.

Mutations (each on a `prepare.py` tree with only `hfs_inode.c` or
`bt4_test.inc` changed, then restored):

| Mutation | Killed by |
|---|---|
| `skip`: `hfs_d_delete` returns 0 | all three tests, with the red-first messages |
| `unwired`: `hfs_dops` without `.d_delete` | `DentryCapsNames` (60 slots held) |
| `negative_only`: returns 1 only for a negative dentry | `DentryCapsCached` (the 37th stat refused), `DentryCapsCases` (case 1) |
| `positive_only`: returns 1 only for a positive dentry | `DentryCapsNames` (60 slots held) |
| `eager`: `hfs_namespace` drops the dentry's capability after a successful UNLINK or RMDIR, whoever else uses the dentry (release while in use) | `DentryCapsCases` (case 3, before it reaches case 5: `hfs_d_iput` then finds no grant, so the removed name's token is not forgotten and the inode holds 2) |
| `model_in_use`: `bt4_dput` kills a dentry that still has a user (a test-model mutation: shows the cases would notice a VFS that did so) | `DentryCapsCases` (case 1) |

## Failed bind and slot floor (`w54`)

Each startup, after the actual accepted HELLO and before the real sb binding,
runs two disposable children; each reports `w54 regression NAME FAILED` and the
parent then aborts. `failed-bind-kill-sb` provisions the zq3-r3 value of 32
reservations in the child, runs the actual `hfs_fill_super` (extracted with
`v9fs_hfs_kill_super` into `super.inc`) and requires ENOSPC with no lane and
every credit returned. It then runs the actual `v9fs_hfs_kill_super`. The
session must end retained, closing, blocked and still claimed, and a NULL lane
reserve must refuse with ESTALE. `provision-slot-floor` (first mount only)
checks `hfs_controlled_base_charge` against an independent oracle of the mount
floor: 32 and floor − 1 refuse, the exact floor is accepted. VFS primitives that
fill_super reaches only after a successful bind abort.

The fixture also checks the floor's units against the actual accounting.
bind_super must charge exactly its 2 or 3 progress lane packages and
`HFS_MMAP_EVENTS_MAX + 3 + 2 [+ 1]` Received slots. A new process identity must
charge one control credit. Each successful `REQUEST` must charge one ordinary
owner (reservation plus 17-slot package, 3 Received). Each `ACQUIRE` must
charge one ordinary acquire and one control release ticket owner, plus one
credit per new family. A nested command or a pressure retirement changes the
request or ticket counts; the check is then skipped. On the pre-w54 source a
features32767 scenario such as `terminal-smoke` reproduces the zq3-r3 oops
(SEGV at 0xbd in `hfs_completion_reserve` ← `hfs_controlled_begin_close` ←
`v9fs_hfs_kill_super`), and the provisioning case accepts 32.

## Guest-requested view advance (`4h4`)

`--scenario advance` (`TestControlledReceivedActualViewAdvance`) needs the
xf4 host (task 3h4, merged on main); an older bridge refuses `"advance"`.
After the initial lease's release (its domain recall acknowledged phase by
phase) a CREATE moves the host cut, then:

* `ADVANCE ID SESSION` captures the cacheless view (`hfs_view_capture_ex`),
  calls actual `hfs_lease_acquire_ex` with `advance` and actual
  `hfs_view_advance`. It requires an advance candidate and asserts the target
  switch, revision + 1, the re-stamp and no block. A grant of the expected
  target is `-ENOENT`.
* `ADVANCE_REPLAY` re-sends the adopted lease's ticket (actual
  `hfs_view_exchange`, a VIEW_QUERY of the GRANTED ticket) and decodes the
  stored GRANTED against the original expected target with actual
  `hfs_lease_decode`: an ordinary verified lease of the same host lease.
* `ADVANCE_RELEASE` releases it with actual `hfs_lease_release` (an Advance
  lease: no recall) and keeps it for `ADVANCE_STALE`.
* `ADVANCE_STALE`, after a further CREATE and a second `ADVANCE`, decodes the
  released lease's stored reply: unadopted (`-EXDEV`), no block. The same
  reply on a ticket without advance is `-ESTALE`.

## Abandon of stranded claims (`hh4`)

`--scenario abandon` (`TestControlledReceivedActualAbandon`) runs the
actual `hfs_session_abandon_queue`, `hfs_session_abandon` and its helpers
(extracted by `build.py`) against the real mapped host. Its commands:

* `ABANDON_ARM ID SESSION` gives the fixture session the control queue and
  `abandon_work` that `v9fs_hfs_mount` and `hfs_session_new` give a real
  one. Other scenarios keep `session->control` NULL, so their blocks queue
  nothing and they are unchanged.
* `ABANDON_STEP` runs the queued worker if any (`true`/`false`);
  `ABANDON_PASS` calls `hfs_session_abandon` directly, as kill_sb does.
* `ABANDON_USERS +1/-1` models a caller still inside the last request;
  `ABANDON_FLAGS` reports its `abandoning`, `gap` and `terminal` flags.

Session 0 strands an ALLOCATED, never-called claim (`FAULT CALL 1`): the
worker skips it while a caller holds it, is not queued again, and the final
pass sends one ABANDON with the exact bytes. ABANDONED becomes `gap`,
RETIRE moves the floor to 2 and the GAP_RESOLVE proof equals the ABANDON
proof; a further pass sends nothing. Session 1 loses the reply of a CALL
that ran (`FAULT CALL 2`): the claim is KEPT, stays retained, and the
rerun sends nothing for it (its CALL is refused at admission). The QUERY
side of the promise is covered by the `tests/controlled` mode
`abandon-query`.
