# Review round 4 for task n55 (storage core design, aabe9fa)

Reviewer host: `vm` (`uname -n`), cloud session. Confirmation round: only the
five focus points were judged for the verdict; everything else is
NON-BLOCKING.

```text
Review round 4 for task n55
Checks run:
  git fetch origin n55-storage-design main
  git diff origin/main...origin/n55-storage-design  -> README.md (+14),
    docs/design/Storage-core.md (new, 1330 lines); docs only, no code,
    no test removed, no golden or format file touched
  build/lint/test/-race, mutants: skipped (no code changed; reviewer card)
  ask info: not available in the cloud (no ask CLI); not a blocker
  crap-check.sh: not available in the cloud; not run (docs only anyway)
  Code read to check claims: internal/fsservice/service.go:297-310
    (discover returns NO_SPACE when retained frames > Apply.MaxFrames),
    :558-569 (defaults 4096 frames, 64 MiB, 16 MiB segments)

BLOCKING:
  B1 (focus point 4, acceptance 12 / 5.4 "No budget refuses an open"):
    docs/design/Storage-core.md:607-612 says the retained journal "stays
    within Limits.Bytes, MaxBytes and MaxFrames, because growth stops Gj
    below them". No mechanism does that for frames (or for
    Limits.Segments): Gj is two hard-limit intervals in BYTES (:546-547,
    "counted ... against Limits.Bytes"), and the only retained-journal
    hard limit is "Limits.Bytes less Gj" (:515). Open refuses on frames:
    discover returns NO_SPACE once frames > Apply.MaxFrames
    (internal/fsservice/service.go:309), and the design keeps MaxFrames as
    a retained-journal limit (:258, 131,072 frames at S6; scaled to 16,384
    frames for a 64 MiB budget by :550-555).
    How to see it: a pin (unresolved PREPARED) blocks trim; a workload of
    small metadata commands (2 frames each, a few hundred bytes) reaches
    131,072 frames at roughly 40-60 MiB of journal, far below the 448 MiB
    byte hard limit. Growing commands are still admitted, the next open
    exceeds MaxFrames and is refused: exactly what acceptance 12 forbids.
    Without a pin the retained journal is at most ~5 x 8192 frames, so the
    gap needs a pin (or S4/S5, where the journal is the whole history and
    MaxFrames is still the old 4096 default: acceptance 12 is required
    from S4 on, :1158, and the design does not say how S4 admission stops
    growth before 4096 frames).
    Fix: give the retained journal a frame (and segment-count) hard limit
    as well: growing commands get NO_SPACE at MaxFrames less Gj_frames
    (two hard-limit intervals, 16,384 frames by default) and at
    Limits.Segments less a segment reserve; state which limit applies at
    S4/S5 (whole history); add "frames" and "segments" to the journal
    budget cases of the acceptance-12 test (:1137).

  B2 (focus point 3, journal numbers): the peak of 136 MiB (5.5,
    :661-667; repeated at :515, :998, :1074) is derived as "four intervals
    plus less than one segment", taken "just before T2 while commit K+1
    runs". But the next cut needs only C1-C7 (:497, :1036 "C8 and C9 are
    not on the path to the next cut"), and the cut rule (:474-475) allows
    cut K+2 as soon as layer K+1 is committed and log K+3 exists (C7). So
    between C7 and C9/T2 of commit K+1 the worker may cut K+2 and run
    K+3, which may grow to its hard limit (K+2 is not committed, :514)
    while C8 unlinks del files and C9 trims. The journal then holds
    K-1, K, K+1, K+2, K+3: five intervals plus a segment, 5 x 32 + 8 =
    168 MiB at the hard limits (88 MiB keeping up), not 136/72.
    Separately, :998 and :1074 say "at most 136 MiB" without the
    lost-redo-commit case that 5.5 itself names (160 MiB plus a segment).
    Safety is not affected (168 MiB is below the 192 MiB soft limit, and
    the R5 recovery bound is unaffected because index K+1 is durable in
    that window), but the stated bound is false and acceptance 5's
    "Journal on disk: at most 136 MiB" can fail.
    Fix (either): (a) state the peak as five intervals plus a segment
    (168 MiB at the hard limits, 88 MiB keeping up; still under 192 MiB)
    and correct :515, :998, :1074 and the S6 row text, adding the
    lost-redo case where "at most" is claimed; or (b) make cut K+2 also
    wait for T2 of commit K+1 (C9 bounded by the segments it unlinks) and
    keep 136 MiB.

NON-BLOCKING:
  N1 (point 1, R5 measures bytes only): R5 (:598) bounds the suffix by
    journal bytes (160 MiB), but an interval is cut by bytes OR frames
    OR layer keys OR layer bytes (:476-477). A suffix of more than five
    intervals of small metadata frames passes R5 (well under 160 MiB)
    while its merged layer exceeds 80 MiB, and R7 lifts the layer limits
    because "R5 has bounded the suffix" (:600). Only reachable after two
    lost commits (out of scope), so not a durability bug, but the "R5
    refuses it, fail closed, before any redo" claim (:627-628) is false
    for that shape. Fix: R5 also refuses more than 5 x 8192 frames, and R7
    refuses (same message) if the merged layer passes 5 x 32,768 keys or
    80 MiB.
  N2 (point 4, G vs the redo commit): 5.4 says recovery's writes are
    "what the data reserve G is sized for" (:610-612). G is two commits
    of one hard-limit layer each, plus pre-images of two intervals
    (:540-545); the redo commit is one commit of up to three intervals
    (stated bound, :622) or five after a lost redo commit, with pre-images
    of as many. On a data dataset at the growing-command floor, the redo
    commit can therefore need more than G (worst case one page per key:
    3 x 128 MiB > 256 MiB). An ordinary kill leaves at most two intervals
    after the durable index (the cut rule forbids a third), so the
    acceptance-12 kill case fits; the paper argument should say so, and
    say that after a lost commit on a full dataset the redo may get
    NO_SPACE and refuse (fail closed, files preserved). Fix: either size
    G from the R5 bound or narrow the sentence as above.
  N3 (point 2, truncate and the sequence lock): W6 (:440) raises the
    sequence around pwrite only; nothing says a truncate (ftruncate, or
    the range entry that drops blocks) raises it or removes the dropped
    blocks from the dirty set. F3 (:468) reads back "each block written
    up to s": if a later truncate cut such a block, F3 reads zeros or a
    short block with an even, unchanged sequence and blocks the volume on
    a false mismatch. Fix: the payload change of a truncate also runs
    under the odd/even sequence, and F3 skips blocks beyond the current
    size (or the truncate drops them from the dirty set). Add the case to
    test 8.6a.
  N4 (point 2, pass coverage of hot files): the pass skips any object in
    the open table (:895), and an object stays there until the last layer
    holding a change of it is committed (:451-453). A file written in
    every interval (a log) is never verified by the pass at all, also not
    its old, untouched blocks; F3 checks only new writes. Suggest skipping
    only the `sum` groups that have dirty-set entries, or recording in
    the metrics how long an object has been skipped. The 24 h full-pass
    target of D7 is not met for such a file.
  N5 (point 2, S3 placement): race test 8.6a puts the pass part in S3,
    but the open-object table is defined by interval layers and C6
    (:451-453), which arrive in S4/S5. Say what "open" means in S3 (for
    example: written since the last index update) so the S3 test is
    meaningful.
  N6 (point 5, small volumes): the rule is sound as a mechanism (never
    refused, reported at start). Numbers check out: I = min(16, 64/32) =
    2 MiB; G = 2 x 4096 keys x 4 KiB (32 MiB) + 2 x 1024 pre-images
    (~8 MiB) = ~40 MiB; Gj = 2 x 4 MiB = 8 MiB; unsynced payload hard
    limit 4 MiB. A growing command needs 44 MiB free on the data dataset
    beyond what is stored. The reserve is dataset (pool) space, not part
    of the 64 MiB logical budget, so:
      - on the lab (each guest's own ZFS pool, hundreds of MiB free) the
        whole 64 MiB budget stays usable;
      - on a data dataset quota'd to the budget (64 MiB), only ~20 MiB
        (64 - 40 - 4, less index pages) is usable: about 31%, which is
        unreasonable as a default sizing;
      - at the 1 MiB floor (budgets up to 32 MiB) G stays ~20 MiB and Gj
        4 MiB, more than the whole budget of a 16 MiB volume.
    The worst case behind G (one new index page per key) is very
    pessimistic. Suggest: state that the reserves come on top of the byte
    budget, give the sizing rule (data dataset >= budget + G + unsynced
    limit + index; journal dataset >= Limits.Bytes), and let o55 measure
    the real per-key page cost so G can shrink. The journal side scales
    MaxFrames down to 16,384 at 64 MiB, which makes B1 more likely there.
  N7: the 4.1 limits row (:258) still calls 136 MiB "the normal peak"
    while 5.5 calls 72 MiB the keeping-up peak and 136 MiB the hard-limit
    peak (and see B2). Use one name.

Confirmed as correct:
  R3-B1: the bound of five hard-limit intervals (160 MiB journal, 80 MiB
    layer) is consistent in 2 (RAM and recovery rows), 5.3, 5.4, 8.5,
    8.6, 11 and 13; R5 refuses before any redo, names size and bound,
    preserves every file. The ordinary-crash count of three is
    conservative (the cut rule allows two after the durable index); five
    after a lost redo commit holds (three plus P+2 committing and P+3
    running; P+3 cannot be cut until P+2 is durable). Bytes-only caveat
    in N1.
  R3-B2: sequence lock (odd from first pwrite to the dirty-set note),
    open-object table, F3 skipping on odd or changed sequence, the pass
    skipping open objects and rechecking sum records, the mutex never held
    across I/O, race test "between pwrite and note" placed in S3 (pass)
    and S5 (F3): present and correct for writes. Truncate gap in N3.
  R3-B3: 8 MiB segments (D7, 4.1 table, 5.1, 8.2, S6 row), 192 MiB soft
    limit = 6 x 32 MiB, Gj = 2 x 32 MiB = 64 MiB, journal hard limit
    512 - 64 = 448 MiB: consistent. The 136 MiB peak is not (B2).
  Acceptance 12 / 5.4: correct for bytes, objects, names, payload bytes
    (limits checked against new plans only; progress images gone from
    S4). The remaining R5 refusal (more than one lost index commit) is
    correctly outside the rule: acceptance 12 covers clean stops and
    kills, where at most one commit is in flight and none is lost. Frames
    and segments are not covered (B1).
  Small-volume rule: arithmetic correct; usability caveat in N6.

Scope: docs only; no wiring, so Direction item 4 holds trivially. No
v1/E2 golden or format changed. Takeover.md not touched. README updated
in the same change (Current status entry and doc table); its claims match
the design.

Verdict: BLOCKED
```
