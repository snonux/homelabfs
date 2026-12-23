# Review of 1d5: an origin goes on after its session

Independent exclusivity review, report only. Drop this file at the merge.
Reviewed: `origin/1d5-session-return` at `6b88967f` against `5f493364`. Most runs
were on `e61cd383`; the commit after it changes only tests and one paragraph.
No code was changed. The reviewer's tests (`TestR1d5…`) and mutants are not
committed; the text says what each did.

## Verdict

**PASS.** No run and no path in the code let two nodes write as the same origin,
accept under two authorities at once, or let a replaced node ungate itself
towards the new authority. No acknowledged write was lost or applied twice.

**A without B (F1) is safe, but A should not close C's session for it.** It is no
reason to hold the merge, as it is not new and nothing is wired. It must be solved
before any use: one lost A-B connection can stop every write of the cluster.

9b5 N3 at `5f493364`: **PASS** for the merge, see `REVIEW-9b5-2.md` on `9b5-review-2`.

## Blocking findings

None.

## Non-blocking findings

**F1. While A has no session with B, a write from C stops C for good, and often
the whole cluster.** Without `all_origin_readiness`, A is not READY without B. It
refuses C's message and closes C's session, with C's operation in doubt.

*Is it safe?* Yes. A REQUEST is refused before it reaches A's Machine, so nothing is
granted or applied. Later messages are refused before they are handled, so nothing
is acknowledged. C stays gated and never writes again under this authority. 1d5 does
not make it worse: before, any end of the session gated C.

*How easily does it happen?*

- Only C writes, every 200 ms, transport timeout 2 s: C's session never idles, A-B
  does. C was gated for good in 8 of 8 runs, after 4 to 6 s (`TestR1d5OnlyCWrites`).
- A-B cut once at a chosen moment (`TestR1d5Gap`, `TestR1d5GapThenB`):

| A-B lost | C | B afterwards, all three READY |
| --- | --- | --- |
| just before C's write | gated, 4 of 4 | writes, 3 of 3 |
| 2, 8 or 15 ms after its start | gated, 12 of 12 | **cannot write either**, 9 of 9 |
| 25 ms after its start | written, 16 of 16 | not tried |

In the second row A's only outstanding slot holds C's operation, so nobody's write
is granted until an install. The document says that the slot may be held, but only
names C as stopped.

*Should A answer "not ready" and keep the session?* Yes for a REQUEST, but that
alone is not enough. Both answers were tried as temporary patches with the same test:

| A's behaviour | A-B lost before the write | lost during the write |
| --- | --- | --- |
| today | C gated | C gated |
| REQUEST answered BUSY, session kept | 16 of 16 denied, and the retry applied | C still gated |
| A does not depend on B for C's operations | 16 of 16 written | 64 of 64 written |

- *BUSY* fits what exists: `Refused` takes it as not in doubt. It is right only if B
  is the one thing missing (session READY, same launch, hash and floor), and only for
  an operation the Machine does not have. Otherwise it would deny an accepted
  request. `snapshotGate.refuse` already asks that inside the stream lock. The
  denied ID stays used: the caller must retry with a new one.
- After a grant there is nothing left to deny. A must then finish the operation.
  This is what the design says (Cluster-and-ownership: loss of B stops *owner-origin*
  completions), and what `dependenciesLocked` does with the key.
- **Recommendation:** make `all_origin_readiness` a condition for any daemon that
  plans REQUESTs, or drop A's dependency on B for remote origins without the key.
  Add BUSY only if A is to stay unready without B on purpose. The patch replaced only
  the dependency; the real key was not tested.

**F2. The failing idle test is fixed in `6b88967f`.** At `e61cd383`,
`TestSessionReturn/idle` failed in 3 of 13 runs because of F1: in a trace, all 4
failed writes met A-B down, and all 48 writes with A-B up succeeded. The new `fresh`
waits for both sessions; the idle tests then passed 12 of 12, and all return tests
3 of 3 with `-race`. This is a fair fix of the test. But no test now shows the
*idle* case of F1; only the restart of B does.

**F3. A write that races with the end of the session gates the origin.** `Submit`
registers the operation before it sends. After the link had ended and before the
close hook ran, a `Submit` sent nothing, yet the origin then stayed gated over
three more sessions (`TestR1d5Window`). A send that surely failed could be undone.

**F4. A hung journal sync stops the daemon's dial loop.** The loop now calls
`OriginGate()` (`replserve_loops.go:171`), which waits for the origin's lock. While
a handler hangs in a sync, there is no redial and no READY log; `Ready` and
`SessionWith` still answer (`TestR1d5HungSync`).

**F5. The origin now lives longer, and forgets nothing.** After 40 denied
operations over 40 sessions, with nothing out, the origin still kept journal room
for 40 operations and 40 table entries (`TestR1d5Growth`). Before 1d5 the first
idle timeout ended this. A denied operation no longer needs its room.

**F6. A retried REQUEST can stall both sides.** By reading, not shown: if a send
fails after delivery and the caller retries on the same session, A may deny the
first and grant the second. The origin refuses the grant of a denied operation and
closes; A's slot stays outstanding. A stall, not a wrong write.

**F7. Rules that no author test holds.** See the mutants. The most useful addition
is a test with *two* finished operations and a cut that covers only the older one:
choosing the oldest slot instead of the newest in `newest()` survives everything.

## The one question

**Why a return gives no new right.** Exclusivity comes from the promise floor, the
fence and the old holders' close reports, never from a session. `Return` runs only
for a session that is READY under the installed hash, with the launch that the
authority names; every install, also of the same authority, releases the origin
object for good. So a returned origin can do nothing that it could not do on an
unbroken session.

| Attempt | Result |
| --- | --- |
| A is offered a successor authority while C is away (manifest version raised, same epoch) | nothing written yet: C stays gated until A has the old authority again, then returns. After a publication, A can install neither (BUSY) and C stays gated |
| Promise for a higher epoch on A or C, before or during the handshake | nothing is published afterwards. With the promise only on A, late in the handshake, C's origin can open, but A serves nothing |
| C restarted as a new launch, old process still running | the old process never gets another session. A's table may still list its old session as READY, but every message on it is refused (as before 1d5) |
| A, B or C restarted, real daemons (author's test, passes) | no return, no origin for the new launch |
| Messages of the old session on the new one: grant, acceptances, selection, PUBLISHED, denial | refused while away; after the return no replay wrote a frame or changed a state |
| Denial from another sender, launch, authority or session | ignored |
| Every prefix of a write lost with the session, 6 seeds | 12 returned, all with the write acknowledged; 78 gated. Never open with a write in doubt |
| Two reconnects at once, also concurrently with `-race` | one session wins; no deadlock, no race |
| Clock jumps | by reading: no clock or lease takes part in a return |

**In doubt.** An operation acknowledged at A but not at O keeps O gated. Returning
and asking again would be wrong today, because nothing is sent again; refusing is
right.

**Takeover and emergency** (by reading). No code takes "no live session" as proof
that an origin closed. In the specification, I7 asks for a promise first and then a
sealed report. A return reads the floor again in `Negotiate`.

**Snapshot barrier, retention and bulk** (by reading). They use the session's
READY, not the origin's gate, and 1d5 changes neither. The author's test of a
barrier held for longer than the timeout passes.

**The session layer** is unchanged where nothing is lost: only the hook that builds
or returns the origin, the note of a denial, and the refusal of a grant after a
denial are new.

## What an application sees

- While the session is away, `Submit` fails at once with `ErrBlocked` and registers
  nothing. Reads fail until the next READY, then go on, also with a gated origin.
- A write already out waits until its caller gives up, without a bound. It may have
  been applied; the caller is not told, and it is never acknowledged falsely.
- A barrier not yet attested ends with an error.

## A key of its own?

**No.** Replication is off by default. The return is stricter than a session that
never ended, so a key would protect nothing; without it, origins die at the first
idle timeout. F1 needs
`all_origin_readiness`, which exists, not a new key.

## Random model

Three real nodes, one message delivered at a time from a random connection, so
sockets reorder and any suffix can be lost. Steps: writes, cuts on one or both
sides, double reconnects, BUSY holds, installs of the same authority, restarts of C
with the old process kept, late close hooks. Checked after each step: the published
log never changes; each acknowledged write has one slot and stays; no name is
applied twice; no open origin has an older write in doubt; no replaced process
gets a session.

300 seeds of 150 steps, no violation: 4780 writes, 1492 acknowledged, 1799 denied,
4500 cuts, 2566 returns, 879 double reconnects, 467 restarts, 443 installs, 437
reconnects of a replaced process.

## Mutants: each new rule undone

| Rules undone | Result |
| --- | --- |
| `origin`, 23 mutants | author's tests fail for 21. Survivors: newest slot (F7); a denied operation is never sent again |
| `nothing in doubt` skipped; origin keeps its old session | the model fails as well |
| manifest's cut ignored; peer is not M; denial not passed on; no `Away` at the close; gate not logged | author's tests fail for each |
| the bound session is not updated after a return | only the model fails |
| `Away` when the next session comes before the late close hook | survives everything. By reading it costs only availability: the return is refused |
| the hash comparison in `originReturns`; the skip of `buildOrigin` | survive; by reading no effect, as an install drops the origin and `buildOrigin` returns early |

The model does not notice when the cut check is left out, since no A in it loses
published state. Only the author's unit tests hold that rule.

## Checks run

- `go test -race`: `origin`, `authz` and `sequencer` pass.
- `go test -race ./internal/normalnode`: passes alone (13 min). With other jobs
  running, `TestTrimEachKind` and `TestTrimFailedStepEachKind` hit their 30 s limits;
  on the base commit `TestTrimEachKind` does so under load too.
- `daemoncli`: the author's return, idle and long-hold tests at `6b88967f` pass, also
  with `-race`. The reviewer's 18 writes over 18 ended sessions pass with `-race`,
  5 of 5.
- At `e61cd383`: `go vet`, also for FreeBSD; formatting; linter: clean, apart from two
  unused fields in the reviewer's files. Documentation index at `6b88967f`: clean.

## 9b5 N3 at `5f493364`

**PASS.** The reasons are in `REVIEW-9b5-2.md` on `9b5-review-2`, round 3.

## Not checked

- `all_origin_readiness` switched on.
- A successor with a really higher epoch that is installed and serves; only the
  promise for it was tested.
- Restarts of A or B in the random model.
- The emergency paths, bulk and retention during a return, and clock jumps: by
  reading only.
- `daemoncli` as a whole with `-race`, SIGKILL, power loss, FreeBSD at run time, the
  real 30 s timeout, and the lab.
- More than about 21 writes in one test cluster: A's fixed view limits are reached
  there, with or without ended sessions.
