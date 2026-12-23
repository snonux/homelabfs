# T5 timing against real lab data (task b45)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


## Part B: recall times in zq3-r40 (evidence reading, 2026-12-16)

Sources: r40's token-free evidence only: `recalls-p11.json`/`.txt` (the
controller's recall history, 22 of 64 slots, none omitted), the 20 OBSERVE
replies of Phase 9 and T1-T10, `t4-status.json`, `p10-timing-final.json`,
the guest dmesg and `RUN-LOG.md`. No case stdout, operator file or key was
read, and no host was contacted. Public record:
[r40](results/20261216-zq3-r40/README.md).

### What T5 needs and what the rig measured

- guest.py ends a case request after at most 240 s, admission included.
  r40's admissions took 6.9-9.7 s, which leaves 230.3-233.1 s. T5 dirties
  1024 pages in batches of `Reservations` (4), so it needs 256 recall rounds.
  That allows at most **0.90-0.91 s per round** (0.225-0.228 s per page).
  This note uses 0.90 s, the limit at r40's slowest admission. (945 used
  r29's 7.3 s admission and 0.906 s; no conclusion changes.)
- The off-lab rig (task 945, [T5-scale-test.md](T5-scale-test.md))
  took 1363.4 s for 256 rounds:
  **5.33 s per round** (1.33 s per page), including 4 DRAIN_WRITEs and many
  ledger saves per round (count unmeasured; Part A).

### r40 has no dirty-page recall

All 22 recalls COMPLETED. **None of them drained a dirty page**, so the lab
gives no direct T5 figure. It only gives the cost of the recall mechanism
with nothing to drain:

- Kinds: 21 `RELEASE/VIEW_RELEASE` (20 DOMAIN with one participant and
  5 acks, one ALL in T2 with 2 participants and 10 acks) and one
  `CALL_CONFLICT/MKDIR` (ALL, 2 participants, 10 acks, in T4).
- No DIRTY recall and no DRAIN_WRITE exist. `Reservations` was 0 in all 20
  OBSERVE replies. The strings `DRAIN_WRITE`, `DIRTY_RESERVE` and
  `EXCLUSIVE_DIRTY` appear in no token-free evidence file. The DRAIN phase
  took 13-670 ms (median 39 ms), which fits an empty drain. T5, the only
  case that dirties mapped pages, was deferred.
- The recall records carry no page or claim count. The drained count is
  therefore known only from the facts above: zero dirty pages. The claims
  in flight are not recorded per recall.

### Per-recall times (start to completion, `end_us`)

| UTC start | Window | Kind | Scope | Acks | Total s | DRAIN s |
|---|---|---|---|---|---|---|
| 19:31:09 | bootstrap | RELEASE | DOMAIN | 5 | 3.51 | 0.021 |
| 19:31:15 | bootstrap | RELEASE | DOMAIN (m1) | 5 | 5.98 | 0.026 |
| 19:34:26 | T1 | RELEASE | DOMAIN | 5 | 7.85 | 0.092 |
| 19:35:32 | T1 | RELEASE | DOMAIN | 5 | 6.10 | 0.025 |
| 19:36:15 | T1 | RELEASE | DOMAIN | 5 | 5.97 | 0.019 |
| 19:37:27 | T1 | RELEASE | DOMAIN | 5 | 7.83 | 0.069 |
| 19:38:19 | T1 | RELEASE | DOMAIN | 5 | 5.47 | 0.013 |
| 19:38:59 | T1 | RELEASE | DOMAIN | 5 | 7.45 | 0.029 |
| 19:40:22 | T2 | RELEASE | DOMAIN | 5 | 6.53 | 0.070 |
| 19:40:53 | T2 | RELEASE | **ALL** | 10 | **9.41** | 0.332 |
| 19:42:32 | T2 | RELEASE | DOMAIN | 5 | 5.50 | 0.041 |
| 19:43:24 | T2 | RELEASE | DOMAIN | 5 | 7.58 | 0.036 |
| 19:45:20 | T3 | RELEASE | DOMAIN | 5 | 7.50 | 0.024 |
| 19:45:58 | T3 | RELEASE | DOMAIN | 5 | 8.19 | 0.027 |
| 19:47:23 | T3 | RELEASE | DOMAIN | 5 | 5.29 | 0.039 |
| 19:48:41 | T4 | **CALL_CONFLICT/MKDIR** | **ALL** | 10 | **6.27** | 0.039 |
| 19:50:21 | T4 | RELEASE | DOMAIN | 5 | 5.94 | 0.043 |
| 19:51:57 | T7 | RELEASE | DOMAIN | 5 | 5.72 | 0.039 |
| 19:52:54 | T7 | RELEASE | DOMAIN | 5 | 6.92 | 0.069 |
| 19:53:47 | T7 | RELEASE | DOMAIN | 5 | 6.49 | 0.670 |
| 19:55:26 | T7 | RELEASE | DOMAIN | 5 | 6.29 | 0.048 |
| 19:56:31 | T6 | RELEASE | DOMAIN | 5 | 6.57 | 0.081 |

All recalls ran on m0's domain, except the second bootstrap recall (m1) and
the two ALL recalls (both domains). Only the T2 ALL recall had a blocked
request (`max_blocked_us` 1.05 s).

Summary over 22 samples: min 3.51 s, **median 6.39 s**, mean 6.56 s,
90th percentile 7.85 s, max 9.41 s. The two ALL recalls, the closest match
to T5's all-domain rounds, took 6.27 s and 9.41 s.

Phase medians (min-max): RECALL 1.48 s (0.79-4.05), DRAIN 0.04 s
(0.01-0.67), INSTALL_DRAIN 1.16 s (0.62-2.08), WAIT_DRAINED 1.27 s
(0.59-3.08), INSTALL_FINAL 1.12 s (0.82-2.05), REOPEN 1.09 s (0.58-1.72).
The measured host fields are small: issuing a phase took at most 29 ms, and
checking an ACK took 5 ms median (20 ms max). They leave out the probe and
the ledger saves (next section). Each phase lasts about 1 s, almost all of it
the time until the phase's ACK is accepted. From phase start to the first
accepted ACK, the medians are 1.35 s (STOPPED), 1.09 s (INSTALLED_DRAIN),
1.08 s (INSTALLED_FINAL) and 1.07 s (REOPENED), 22 samples each. DRAINED is
left out because it is not answered to its own phase start: the guest can
send it while the recall is still in INSTALL_DRAIN, where it is BLOCKED until
WAIT_DRAINED begins (`earlyDrained`). Measured from the WAIT_DRAINED start,
it took 1.24 s median (0.59-3.06 s). That interval is guest round trip plus
host work the recall history does not time (next section). It is not shown
to be guest wait.

### What the ACK wait holds: the probe hypothesis

The hypothesis (orchestrator, read from main, not measured): a VIEW_ACK
whose exact bytes the current observation does not hold yet makes
`refreshFor` (`internal/controlledruntime/producer.go`) call
`a.Refresh(ctx)`. That is one host SSH probe of the guest. Its comment says
an ACK's first send usually misses, so each phase may pay one probe before
the controller sees the ACK.

**Where the timestamps are taken** (`internal/viewcontrol/recall_history.go`,
`ack_reply.go`; `internal/guestbridge/service_execute.go`):

- A phase's `at_us` is taken when the controller advances the recall
  (`history.phase` from `recall.go`). `issue_us` covers only building that
  phase's events.
- An ACK's `at_us` is taken in `acknowledge` after `c.ack` accepted it and
  after `c.save()` made it durable (`recordAck`). `check_us` covers only the
  `c.ack` call. It covers neither the save nor anything before the
  controller was entered.
- `Producer.Prepare`, with `refreshFor` and its possible probe, runs in
  `Service.checkExecution` before `dispatchOperation` reaches the controller.
  The ACK is not BLOCKED meanwhile, so `blocked`/`blocked_us` stay 0.
- The ledger saves are outside both measured host fields. `check_us` covers
  only `c.ack()`. The per-ACK `c.save()` (`ack_reply.go`, before ACCEPTED)
  follows it, and the ACK's `at_us` is taken after that save. `issue_us`
  covers only `events()`. The phase-advance `c.save()` in `progress`
  (`recall.go`) runs before the next phase's `at_us` is taken.
- So **the interval from phase start to ACK `at_us` includes the probe and
  the ACK's own ledger save (write plus fsync)**, together with event
  delivery to the guest (its VIEW_POLL), the guest kernel's work, the ACK's
  trip over 9p, `Prepare` and the check. The history cannot tell these parts
  apart.

**What r40's token-free evidence shows:**

- No per-ACK, per-probe or refresh-count timing is recorded. The OBSERVE
  replies give only `probe_retries` 0 and `refresh_error` null for every
  sample (`p11-probe-retries.txt`). `guest-admission.json` in
  `f3-evidence.tar` is the first admission only, with no times. The guard's
  `observations.jsonl` holds memory and disk samples only. The guest dmesg
  has no probe lines.
- One indirect upper bound exists. Each lifecycle OBSERVE runs one
  `Admission.Refresh`, which is one fresh probe (`captureAdmission`,
  `lifecycle_evidence.go`). `p10-timing-final.json` puts an OBSERVE at
  **0.357 s median, 0.737 s max** net of the workstation-to-f3 SSH
  (20 samples), including client start and evidence capture. So outside a
  recall, a probe costs at most about 0.36 s (median).
- In the CALL_CONFLICT recall, the second domain's ACK of each phase was
  accepted 48-71 ms after the first (four phases; STOPPED 174 ms). The
  controller handles ACKs one at a time under its lock, and the first ACK's
  `at_us` is taken under it, so each gap is an upper bound on **one** ACK's
  check plus per-ACK save plus `recordAck` (at r40's ledger size). The second
  ACK also paid no probe of its own, or probes are that short. In T2's ALL
  recall, the gaps were 54-208 ms for the last three phases, and 2.97 s and
  1.22 s for STOPPED and INSTALLED_DRAIN.
- What these gaps do not bound: the **first** ACK's own save, which is
  inside the roughly 1 s and is not timed in any recall (in a DOMAIN recall
  every ACK is a first ACK). They are evidence about the same save at the
  same ledger size, not a measurement of it. Nor do they bound the advance
  save.
- The advance save has its own indirect bound. `acknowledge` calls
  `progress` right after `recordAck`, still under the lock, and `progress`
  advances, saves, then takes the next phase's `at_us`. So the time from a
  phase's last accepted ACK to the next phase's start (or to `end_us`) holds
  the advance, its `issue_us` and the advance save. Over all 110 transitions
  in r40 it was **1.6-31.9 ms, median 4.0 ms**. At r40's ledger size (about
  316 KB, `Bytes` in the OBSERVE replies), the advance save is not the
  second-long part.
- This holds for r40's small ledger only. T5's retained source cuts carry the
  4 MiB payload, so under 945's model each save writes a much larger ledger.
  r40 says nothing about save cost at that size. Part A can measure it.

**Verdict: the evidence cannot settle it, but it bounds it.** It does not
refute that each phase pays a probe. A DOMAIN recall's only ACK of each
phase is a first send, so it would probe every phase. But if a probe during
a recall costs what an OBSERVE probe costs (at most about 0.36 s median), it
explains at most about a third of the roughly 1.1 s per phase. At least
about 0.7 s per phase then sits elsewhere: event delivery, the guest kernel,
the 9p hop, or the first ACK's own save, which r40 does not time. The probe
could be slower inside a recall (for example while the guest is busy), and
nothing in r40 rules that out.

**Fields a next candidate would need** (diagnostics only, recorded like the
recall history):

- Per accepted ACK: the bridge receive time before `Prepare`, the `Prepare`
  duration, whether `refreshFor` reused the observation or probed, and the
  probe's start and duration, and the duration of its `c.save()`. With these,
  ACK `at_us` splits into wire-to-host, probe, check and save.
- Per phase advance: the duration of the advance `c.save()`.
- Per phase: when the guest's VIEW_POLL picked up the phase's event, which
  splits delivery from guest work.
- In the OBSERVE evidence: a probe count and the total probe time next to
  `probe_retries`.
- Ideally a guest-side timestamp of event receipt and ACK send in the
  kernel, in the same uptime clock the run already joins to UTC.

Any fix has to keep what the probe proves: fresh evidence of each phase's
ACK. Options to name, not chosen here: a persistent observer channel to the
guest, so a fresh observation does not need a new SSH session; or a reviewed
T5-only deadline (below). Widening the reuse window or skipping the probe is
not one of them.

### T1-T4 operation times

Per-syscall times are only in the case stdout, which was not read. Case-level
figures (`t4-status.json`; host claims from the OBSERVE replies, m0 + m1):

| Case | Admission | Case request | Claims | Release | Claims | Recalls in window |
|---|---|---|---|---|---|---|
| T1 `credentials` | 6.9 s | 201.58 s | 175 + 18 | 116.36 s | 98 + 8 | 6 (40.7 s) |
| T2 `sync` | 9.7 s | 127.71 s | 103 + 8 | 94.36 s | 68 + 8 | 4 (29.0 s) |
| T3 `metadata` | 7.4 s | 154.82 s | 109 + 31 | 78.13 s | 59 + 8 | 3 (21.0 s) |
| T4 `namespace` | 7.5 s | 56.53 s | 44 + 8 | 59.31 s | 41 + 8 | 2 (12.2 s) |

Wall time per host claim is 1.04-1.24 s. That is an upper bound, not a
per-claim cost, because it includes admission, recalls, the guest process
and any call without a claim. One OBSERVE round trip took 0.357 s median
(0.737 s max, 20 samples, `p10-timing-final.json`). That alone is about 40 %
of T5's 0.90 s per round.

### Comparison and conclusion

| Figure | Per round | Against T5's 0.90 s |
|---|---|---|
| T5 needs (230.3 s / 256) | 0.90 s | 1.0x |
| Off-lab rig, 4 DRAIN_WRITEs and many saves per round | 5.33 s | 5.9x |
| r40, fastest recall (empty, DOMAIN) | 3.51 s | 3.9x |
| r40, median recall (empty) | 6.39 s | 7.1x |
| r40, ALL recalls (empty; 2 samples) | 6.27 s, 9.41 s | 7.0x, 10.5x |

- **The lab and the rig measure different things, so they are not compared
  as a ratio.** The rig has no guest VM, no 9p and no SSH probe. Its 5.33 s
  per round is in-process work: the 4 DRAIN_WRITEs and many controller
  ledger saves. If 945's guess holds, each save would write about 29 MB,
  because the retained source cuts hold the 4 MiB payload (not measured). An
  r40 recall drained nothing. Its 6.39 s median is the time until each ACK is
  accepted, over five phases: guest round trip, probe and host saves at
  r40's small ledger size. On the lab a T5 round would pay both: the recall's
  ACK round trips and the drain and save work at T5's ledger size. So the two
  costs may add. Neither figure is a lab T5 round, and neither one alone fits
  0.90 s.
- **T5 does not fit a 240 s case request at r40's speed.** At 6.39 s per
  round, 256 rounds need about 1636 s for the recalls alone. Even at the
  fastest r40 sample (3.51 s) they need about 899 s, 3.9 times the 230.3 s.
  The dirty drains would add to this. If the guest kernel uses one recall per
  page instead of one per batch of 4, the cost is up to 4 times higher.
- **Certainty.** The lower bound is firm in direction: 22 of 22 samples are
  over 0.90 s by at least 3.9 times, and the recall cost has to be paid
  before any page is drained. The size of the gap is less certain. All
  samples come from one run, only 2 are ALL-scope, and **none drained a
  dirty page**. So r40 gives the cost of the recall mechanism only, not a
  measured T5 round. Under 945's model (at least one recall per batch of 4
  pages), a real T5 round on the lab adds drain and save work to the recall,
  so it could only be the same or slower. The exception is if the roughly
  1 s per phase until an ACK is accepted has a removable cause. The probe
  section above bounds the probe's share. Part A, which has no guest, can
  measure the host saves but not the guest round trip.
- **Consequence.** Running T5 as an ordinary case (option D) needs either a
  recall that is about 7 times faster on the lab, with the drain and save
  cost also cut, or a reviewed T5-only deadline in `guest.py` and
  `controller.py` (finding T5-945-1). At r40's speed, that deadline must
  allow about 1650-2400 s for T5's recalls (median to the slower ALL sample),
  before drains, reads and admission. A T5-only deadline would let T5 run,
  but it would not settle whether this speed is a product finding. That
  question stays open either way.
