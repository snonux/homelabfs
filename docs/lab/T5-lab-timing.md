# T5 timing against real lab data (task b45)

## Part B: recall times in zq3-r40 (evidence reading, 2026-12-17)

Sources: r40's token-free evidence only: `recalls-p11.json`/`.txt` (the
controller's recall history, 22 of 64 slots, none omitted), the 20 OBSERVE
replies of Phase 9 and T1-T10, `t4-status.json`, `p10-timing-final.json`,
the guest dmesg and `RUN-LOG.md`. No case stdout, operator file or key was
read, and no host was contacted. Public record:
[r40](results/20261216-zq3-r40/README.md).

### What T5 needs and what the rig measured

- guest.py ends a case request after at most 240 s. After r29's 7.3 s
  admission, about 232 s are left. T5 dirties 1024 pages in batches of
  `Reservations` (4), so it needs 256 recall rounds. That allows at most
  **0.906 s per round** (0.227 s per page).
- The off-lab rig (task 945, [T5-scale-test.md](T5-scale-test.md) on branch
  `claude/945-t5-scale-test-rxzyiv`) took 1363.4 s for 256 rounds:
  **5.33 s per round** (1.33 s per page), including 4 DRAIN_WRITEs and a
  ledger save per round.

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
The host's own share is small: issuing a phase took at most 29 ms, and
checking an ack took 5 ms median (20 ms max). **Nearly all of each phase is
the time until the controller accepts an ACK**, about 1 s per phase: from
phase start to the first accepted ACK, median 1.35 s (STOPPED), 1.09 s
(INSTALLED_DRAIN), 1.08 s (INSTALLED_FINAL) and 1.07 s (REOPENED),
22 samples each. The next section says what that interval holds.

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
- So **the interval from phase start to ACK `at_us` includes the probe**,
  together with event delivery to the guest (its VIEW_POLL), the guest
  kernel's work, the ACK's trip over 9p, `Prepare`, the check and the ledger
  save. The history cannot tell these parts apart.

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
  accepted 48-71 ms after the first (four phases; STOPPED 174 ms). The second
  ACK therefore paid no probe of its own, or probes are that short. It also
  bounds check, save and reply at about 50 ms, so the ledger save is not the
  second-long part. In T2's ALL recall, the gaps were 54-208 ms for the last
  three phases, and 2.97 s and 1.22 s for STOPPED and INSTALLED_DRAIN.

**Verdict: the evidence cannot settle it, but it bounds it.** It does not
refute that each phase pays a probe. A DOMAIN recall's only ACK of each
phase is a first send, so it would probe every phase. But if a probe during
a recall costs what an OBSERVE probe costs (at most about 0.36 s median), it
explains at most about a third of the roughly 1.1 s per phase. At least
about 0.7 s per phase then sits elsewhere: event delivery, the guest kernel,
or the 9p hop. The probe could be slower inside a recall (for example while
the guest is busy), and nothing in r40 rules that out.

**Fields a next candidate would need** (diagnostics only, recorded like the
recall history):

- Per accepted ACK: the bridge receive time before `Prepare`, the `Prepare`
  duration, whether `refreshFor` reused the observation or probed, and the
  probe's start and duration. With these, ACK `at_us` splits into
  wire-to-host, probe and check-plus-save.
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
of T5's 0.906 s per round.

### Comparison and conclusion

| Figure | Per round | Against T5's 0.906 s |
|---|---|---|
| T5 needs (232 s / 256) | 0.906 s | 1.0x |
| Off-lab rig, 4 DRAIN_WRITEs per round | 5.33 s | 5.9x |
| r40, fastest recall (empty, DOMAIN) | 3.51 s | 3.9x |
| r40, median recall (empty) | 6.39 s | 7.1x |
| r40, ALL recalls (empty; 2 samples) | 6.27 s, 9.41 s | 6.9x, 10.4x |

- **The lab and the rig measure different things, so they are not compared
  as a ratio.** The rig has no guest VM, no 9p and no SSH probe. Its 5.33 s
  per round is in-process work: the 4 DRAIN_WRITEs and the controller's
  ledger saves, which write about 29 MB each because the retained source
  cuts hold the 4 MiB payload (945's likely cause, not measured). An r40
  recall drained nothing. Its 6.39 s median is the guest round trip of five
  ACK phases, probe included. On the lab a T5 round would pay both: the
  recall's guest wait and the drain and save work. So the two costs may add.
  Neither figure is a lab T5 round, and neither one alone fits 0.906 s.
- **T5 does not fit a 240 s case request at r40's speed.** At 6.39 s per
  round, 256 rounds need about 1636 s for the recalls alone. Even at the
  fastest r40 sample (3.51 s) they need about 899 s, 3.9 times the 232 s.
  The dirty drains would add to this. If the guest kernel uses one recall per
  page instead of one per batch of 4, the cost is up to 4 times higher.
- **Certainty.** The lower bound is firm in direction: 22 of 22 samples are
  over 0.906 s by at least 3.9 times, and the recall cost has to be paid
  before any page is drained. The size of the gap is less certain. All
  samples come from one run, only 2 are ALL-scope, and **none drained a
  dirty page**. So r40 gives the cost of the recall mechanism only, not a
  measured T5 round. A real T5 round on the lab adds drain and save work to
  the recall, so it could only be the same or slower. The exception is if the
  roughly 1 s ACK wait per phase has a removable cause (Part A; the probe
  section above bounds the probe's share).
- **Consequence.** Running T5 as an ordinary case (option D) needs either a
  recall that is about 7 times faster on the lab, with the drain and save
  cost also cut, or a reviewed T5-only deadline in `guest.py` and `controller.py` (finding T5-945-1). At r40's
  speed, that deadline must allow about 1650-2400 s for T5's recalls (median
  to the slower ALL sample), before drains, reads and admission.
