# R40-1: the CALL_CONFLICT recall in zq3-r40's T4 (task 745, 2026-12-16)

This follows up zq3-r40 finding R40-1. The run record is
`docs/lab/results/20261216-zq3-r40/README.md` on branch `zq3-r40-record`
(not merged when this note was written). This note moves into the
record's R40-1 section once the record is merged.

No lab time was used. The inputs were the record, the r40 run sheet's
ce4 rule, the T4 case code (`tools/lab/retained9p/guest.py`), the daemon
(`internal/viewcontrol`), the guest patches
(`tools/integration/linux9p/patches/0003`, `0004`) and these files from the
private evidence: the OBSERVE JSON files, `recalls-p11.txt`,
`p11-guest-dmesg.txt` and the RUN-LOG's admission timing. No
`ctrl-run/*/stdout.log` file was opened.

**Conclusion: the sheet's rule over-reports. This is not a product
finding.** The recall is a peer conflict with m1's observation lease from
the probe's own admission (`stat-root[1]`). The probe had finished that
observation and only its release was still queued, so the guest logged
nothing. vj4 exempts only the requester's own leases, so this conflict is
the designed behaviour. The fix is to the rule, for the next fill (below).
The probable source is found by eliminating the alternatives. It is not
proven, because the daemon does not record which lease started a recall.

## Facts

- `recalls-p11.txt`: `dc99b987` `CALL_CONFLICT/MKDIR`, scope ALL,
  requesting domain `8bb5c73c` (m0), started 19:48:41.54Z, COMPLETED after
  6.27 s, acks 10, `max_blocked_us` 0. It is the only CALL_CONFLICT recall
  in the run.
- At T4's baseline OBSERVE (sequence 16, 19:48:22Z) the controller ledger
  showed `Leases` 0, `Reservations` 0, `Tickets` 0 and `Recall` false.
  So whatever conflicted was created after the baseline, inside T4's
  request.
- T4 was dispatched at 19:48:31Z (the wrapper's resolution is one second).
  `next` took 56.53 s. The guest's admission took 7.48 s (`identity-checked`
  to `admitted`), and its last two stages were m1's root: `open-root[1]`
  at +5.26 s, `stat-root[1]` at +6.95 s and `root-admitted[1]` at +7.48 s.
  The probe's `terminal` came 55.81 s after `identity-checked`. So
  `admitted` fell between 19:48:38.5Z and about 19:48:40.2Z. The recall
  started 1.3 to 3.0 s after the admission ended, and 1.8 to 3.5 s after
  m1's `stat-root[1]` returned.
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

Each candidate, given the baseline's zero leases and reservations:

| Candidate | Possible here? |
|---|---|
| An open reservation (write or dirty drain) | No. Nothing wrote between the baseline and the MKDIR. |
| An m0 PAGE, OBJECT or EXCLUSIVE_DIRTY lease | No. The namespace case does not mmap, and the baseline had no lease. |
| An m0 observation lease with a different Scope | No. A Scope changes only through a REOPEN, and no recall ran between the baseline and this one. |
| An m0 `target:null` bootstrap lease or a renewal | Unlikely. Bootstrap runs at mount time, and the guest never renews (`renewLease` comment). |
| **An m1 Targeted observation lease** | **Yes.** This is the only candidate the request's own operations create. |

The guest side shows why the lease can still be active.
`hfs_begin_cap` (patch 0003) runs every non-mutating hfs request (the
root open and `fstat`) through `hfs_mmap_begin`, which acquires a
Targeted DOMAIN READ observation lease (`hfs_mmap_observe_lease`, patch
0004). `hfs_mmap_end` then only marks the lease revoked and queues its
VIEW_RELEASE on the mount's cleanup workqueue. The syscall returns before
the host has seen the release. This is the same window vj4's comment
describes for the requester's own leases. There it shows up as
`self_admissions` (31 in this run, so own releases often lose that race).
For a peer lease there is no exemption, so m0's MKDIR, sent about 2 s
after m1's `fstat`, met m1's lease while its release was still queued. The
result was the all-domain recall.

Why no guest line: the `re-check failed` lines
(`hfs_mmap_recheck_note`, the attribute re-check) are logged only when an
observation is **in flight** and the view moves under it. m1's
observation had ended: `stat-root[1]` had returned and its lease was only
waiting for release. A STOP on a revoked lease that is waiting for release
is acknowledged without any log line. So the sheet's condition (a
qualifying line from the other session) cannot detect this kind of
conflict.

Why only T4: every case and every release runs the same admission
followed by a mutation on m0 (the case's `mkdir-exclusive`, or the
release's unlink or rmdir). That is eight chances in the run, and the race
was lost once. T4's gap from `stat-root[1]` to `root-admitted[1]` was the
shortest of the four cases (530 ms; the others were 636, 1640 and 605
ms). This is consistent with a race, but it does not prove one. r39 had no
CALL_CONFLICT recall.

## Verdict and the rule fix

- **Not a product defect.** vj4 is meant to recall peer leases ("every
  peer lease of any kind conflicts as before"). The recall completed in
  6.27 s, with `max_blocked_us` 0 and no errno. T4 passed and was
  released.
- **Over-report by the sheet.** The ce4 rule asks for a peer
  `re-check failed` line. That cannot detect a peer lease that is waiting
  for release, which is the common case right after the probe's own
  admission touches m1.

Rule fix, for the next fill's ce4 paragraph. This is the default taken
under the standing instruction; it stays fail-closed:

> A CALL_CONFLICT recall is also expected when all of these hold: its
> requesting domain is m0; its scope is ALL; and it starts no later than
> the request's dispatch time + `admission_ms` + 5 s (both from the run
> log). Record it as a peer conflict with m1's admission observation
> (release still queued), not as a finding against vj4. Every other
> CALL_CONFLICT recall without a qualifying `re-check failed` line is
> still a finding against vj4.

The 5 s is a default with margin over r40's measured 1.3-3.0 s. The
exemption covers only the admission window, which every request has. A
CALL_CONFLICT after a cross-domain step later in `credentials` or
`metadata` (their `roots[1]` stat, rename or open) is probably the same
kind of silent peer lease. It stays a finding until a run shows one, so
the rule still errs towards reporting too much.

## Limits and an optional follow-up

- **Not proven.** The ce4 recall history records the trigger (kind,
  opcode, requesting domain), not the lease or reservation that
  conflicted. OBSERVE's x35 lease summary is taken only at the quiesce
  points, and at the retained OBSERVE `Leases` was 0. The m1 attribution
  rests on ruling out the other candidates.
- **Optional, deferred (not filed):** a diagnostic `conflict` field on a
  CALL_CONFLICT history record, naming the first conflicting lease's
  session and kind, or "reservation". It would make the next such recall
  provable from OBSERVE alone. It changes daemon bytes, so it would need a
  candidate rebuild. Following `docs/Direction.md` (making one zq3 run
  finish comes first), it is recorded here, not started.
- **Not a regression of r40's daemon:** `conflicts()` and `exemptSelf`
  are unchanged since vj4. A host-side wait for a queued peer release
  instead of a recall would be a design change. Nothing here calls for
  it: the cost was one 6.3 s recall in a passing case.
