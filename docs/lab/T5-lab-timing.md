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
time spent waiting for the guest's ack**, about 1 s per phase. These data do
not show why. Part A (profiling) should look there first.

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

- **The lab is slower than the rig, not faster.** An r40 recall with
  nothing to drain took 6.39 s median: about 1.2 times the rig's whole
  5.33 s round, which also drains 4 pages. The rig was not pessimistic.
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
  measured T5 round. A real T5 round on the lab could only be the same or
  slower, unless the roughly 1 s guest ack wait per phase is a fixed delay
  that can be removed (Part A).
- **Consequence.** Running T5 as an ordinary case (option D) needs either a
  recall that is about 7 times faster on the lab, or a reviewed T5-only
  deadline in `guest.py` and `controller.py` (finding T5-945-1). At r40's
  speed, that deadline must allow about 1650-2400 s for T5's recalls (median
  to the slower ALL sample), before drains, reads and admission.
