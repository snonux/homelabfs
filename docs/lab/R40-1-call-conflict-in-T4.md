# R40-1: the CALL_CONFLICT recall in zq3-r40's T4 (task 745, 2026-12-16)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


This follows up zq3-r40 finding R40-1. The run record is
[`docs/lab/results/20261216-zq3-r40/README.md`](results/20261216-zq3-r40/README.md);
its R40-1 section points here.

No lab time was used. The inputs were the record, the r40 run sheet's
ce4 rule, the T4 case code (`tools/lab/retained9p/guest.py`), the daemon
(`internal/viewcontrol`), the guest patches
(`tools/integration/linux9p/patches/0003`, `0004`) and these files from the
private evidence: the OBSERVE JSON files, `recalls-p11.txt`,
`p11-guest-dmesg.txt` and the RUN-LOG's admission timing. No
`ctrl-run/*/stdout.log` file was opened.

**Conclusion: most likely a peer conflict with m1's admission lease, not
proven.** The most likely source is m1's observation lease from the
probe's own admission (`stat-root[1]`): the guest had finished that
observation and only its release was still queued, so it logged nothing.
vj4 exempts only the requester's own leases, so such a conflict is the
designed behaviour. But it **cannot be told apart from a vj4
self-exemption failure** (m0's own admission lease not exempted) without
the deferred `conflict` field below: both give the same recall, the same
missing guest line and the same counters. So **the sheet's rule stays as
it is**: a CALL_CONFLICT without a qualifying peer re-check line is still
a finding against vj4, and the next fill adds no exemption (review round
1, default decision recorded on task 745).

## Facts

- `recalls-p11.txt`: `dc99b987` `CALL_CONFLICT/MKDIR`, scope ALL,
  requesting domain `8bb5c73c` (m0), started 19:48:41.54Z, COMPLETED after
  6.27 s, acks 10, `max_blocked_us` 0. It is the only CALL_CONFLICT recall
  in the run.
- At T4's baseline OBSERVE (sequence 16, 19:48:22Z) the controller ledger
  showed `Leases` 0, `Reservations` 0, `Tickets` 0 and `Recall` false.
  So whatever conflicted was created after the baseline, inside T4's
  request.
- T4 was dispatched at 19:48:31Z: the RUN-LOG entry that starts the
  `bg-t4-next.sh` `nohup` line is stamped `19:48:31Z .. 19:48:31Z` (one
  second resolution).
  `next` took 56.53 s. The guest's admission took 7.48 s (`identity-checked`
  to `admitted`), and its last two stages were m1's root: `open-root[1]`
  at +5.26 s, `stat-root[1]` at +6.95 s and `root-admitted[1]` at +7.48 s.
  The probe's `terminal` came 55.81 s after `identity-checked`. So
  `admitted` fell between 19:48:38.5Z and about 19:48:40.2Z. The recall
  started 1.3 to 3.0 s after the admission ended. That is also the gap
  after m1's `fstat` returned: `guest.py` emits the `stat-root` step
  before the `fstat` (line 414), so +6.95 s is its start and it had
  returned by `root-admitted[1]` at +7.48 s.
- m1's provider claims went from 87 to 95 in T4, the same 8 as in the
  sync case and in each release (admission open and GETATTR of the root,
  and the close, release and exit at the end). So in T4, m1 made only the
  admission's calls.
- `self_admissions` stayed 29 from T4's baseline to its retained OBSERVE.
  `advances` went from 199 to 212.
- The guest dmesg has no `9p-hfs` line between 991.79 s and 1171.78 s of
  uptime (the recall is at about 1065-1072 s). All 16 `re-check failed`
  lines of the whole run are from m0's session. m1 logged none.

## What T4 does

`namespace(p)` in `guest.py` runs entirely on m0 (`roots[0]`):

1. `p.directory()`: `mkdir-exclusive` of the case leaf on m0. This is the
   only MKDIR in the request and its first mutating call after the
   admission. Then `open-leaf`.
2. `create-exclusive` of `namespace` in the leaf.
3. A forked child does `unshare(CLONE_NEWUSER)` and opens the file. The
   open must be denied.

The case has **no cross-domain step**: unlike `credentials` and
`metadata`, it never uses `roots[1]` after the admission. The record's
guess ("m1 creating a directory while m0 held a view on the same parent")
does not match the trigger either: the requester was m0, not m1. The
probe touches m1 only in `open_domains`, which every case and release
runs: it opens m1's root and `fstat`s it.

## Why the MKDIR conflicted

`recallBarrier` (`internal/viewcontrol/admission.go`) starts the ALL
recall when `conflicts(scope, read)` is true. For a mutating CALL that
happens when any active lease is not exempt, or when any reservation is
open. The check is not per object. `exemptSelf` (vj4,
`self_conflict.go`) skips only a Targeted DOMAIN READ lease whose Scope is
the requester's own full context. Every peer lease conflicts, by design.

Each candidate, given the baseline's zero leases and reservations. The
table does not assume vj4 works, since vj4 is what the rule tests:

| Candidate | Possible here? |
|---|---|
| An open reservation (write or dirty drain) | No. Nothing wrote between the baseline and the MKDIR. |
| An m0 PAGE, OBJECT or EXCLUSIVE_DIRTY lease | No. The namespace case does not mmap, and the baseline had no lease. |
| An m0 observation lease with a different Scope | No. A Scope changes only through a REOPEN, and no recall ran between the baseline and this one. |
| An m0 `target:null` bootstrap lease or a renewal | Unlikely. Bootstrap runs at mount time, and the guest never renews (`renewLease` comment). |
| **An m1 Targeted observation lease** (admission's `stat-root[1]`, release queued) | **Yes.** vj4 must recall it by design. |
| **m0's own Targeted observation lease that vj4 failed to exempt** (admission's `stat-root[0]` or the mkdir's own lookup, release queued) | **Yes, if vj4 regressed.** This is the r20 MKDIR (ALL) case vj4 was written for (`self_conflict.go`). |

Nothing recorded separates the last two. Both give a `CALL_CONFLICT`
recall requested by m0 with scope ALL (`recallBarrier` always starts the
all-domain recall), no guest line, and the same timing. `self_admissions`
staying at 29 through T4 fits both: with vj4 working, the MKDIR was not
admitted by the exemption because a peer lease was there; with vj4
broken, it was not admitted because the exemption failed. The run's 45
self-admissions (whole run: OBSERVE sequence 23, `t10-post-quiesce.json`,
as summarized in `recalls-p11.txt`; 29 of them before T4 and 31 by T4's
post-release OBSERVE, sequence 19) show vj4 working at other moments of
the same daemon, which makes a regression less likely but does not rule out a
failure on this path (for example a Scope mismatch only after admission).

The guest side shows why an m1 lease can still be active.
`hfs_begin_cap` (patch 0003) runs every hfs request through
`hfs_mmap_begin` when the bridge is on; for a non-mutating one (here the
root open and `fstat`) that acquires a Targeted DOMAIN READ observation
lease (`hfs_mmap_observe_lease`, patch
0004). `hfs_mmap_end` then only marks the lease revoked and queues its
VIEW_RELEASE on the mount's cleanup workqueue. The syscall returns before
the host has seen the release. This is the same window vj4's comment
describes for the requester's own leases. There it shows up as
`self_admissions` (45 in the whole run, so own releases often lose that
race).
For a peer lease there is no exemption, so if m1's release was still
queued 1.3 to 3.0 s after its `fstat` returned, m0's MKDIR met it and
started the all-domain recall. The same queued-release window applies to
m0's own admission lease, which is why the two candidates look alike.

Why no guest line: `attribute re-check failed` (`hfs_attr_restamp`,
patch 0003:5931-5951) and `observation re-check failed`
(`hfs_mmap_recheck_note`, patch 0004:7571) are logged only while a
request is **in flight** and the view moves under it. m1's
observation had ended: `stat-root[1]` had returned and its lease was only
waiting for release. A STOP on a revoked lease that is waiting for release
is acknowledged without any log line. So the sheet's condition (a
qualifying line from the other session) cannot detect this kind of
conflict.

Why only T4: every case and every release runs the same admission
followed by a mutation on m0 (the case's `mkdir-exclusive`, or the
release's unlink or rmdir). That is eight chances in the run, and the
recall came once. That fits a race with a queued release, but it does not
prove one. r39 had no CALL_CONFLICT recall.

## Verdict: no rule change

- **Not shown to be a product defect.** If the lease was m1's, vj4 behaved
  as designed ("every peer lease of any kind conflicts as before"). The
  recall completed in 6.27 s, with `max_blocked_us` 0 and no errno. T4
  passed and was released.
- **The rule is kept as it is.** The ce4 rule (a CALL_CONFLICT without a
  qualifying peer `re-check failed` line is a finding against vj4) can
  over-report a peer lease that is waiting for release, as here. It stays
  anyway, and R40-1 stays a finding.
- **Why no exemption.** An earlier draft proposed treating an m0 ALL-scope
  CALL_CONFLICT within dispatch + `admission_ms` + 5 s as expected. That
  window is blind to a vj4 regression on the first mutation after
  admission: an unexempted own admission lease gives the same requester,
  scope and timing. With vj4 fully broken, all eight post-admission
  mutations of a run would recall and every one would be recorded as
  expected. An exemption that cannot see the defect it is meant to catch
  is not fail-closed, so the default (review round 1, recorded on task
  745) is to add none.

## Limits and an optional follow-up

- **Not proven.** The ce4 recall history records the trigger (kind,
  opcode, requesting domain), not the lease or reservation that
  conflicted. OBSERVE's x35 lease summary is taken only at the quiesce
  points, and at the retained OBSERVE `Leases` was 0. The m1 attribution
  rests on ruling out the other candidates.
- **The way to settle it, deferred (not filed):** a diagnostic `conflict`
  field on a CALL_CONFLICT history record, naming the first conflicting
  lease's session and kind (and whether it is Targeted), or
  "reservation". It would tell a peer conflict (m1's session) from a vj4
  self-exemption failure (m0's own session) from OBSERVE alone. Only once
  it exists could a rule exempt the peer case. It changes daemon bytes, so
  it would need a candidate rebuild. Following `docs/Direction.md`
  (making one zq3 run finish comes first), it is recorded here, not
  started.
- **Not a regression of r40's daemon:** `conflicts()` and `exemptSelf`
  are unchanged since vj4. A host-side wait for a queued peer release
  instead of a recall would be a design change. Nothing here calls for
  it: the cost was one 6.3 s recall in a passing case.
