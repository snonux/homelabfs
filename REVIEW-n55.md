# Review round 5 for task n55 (storage core design, revision 4b, 882c34b)

Reviewer host: `vm` (`uname -n`), cloud session. Final confirmation round:
only the round-4 points (B1, B2, N1-N7; REVIEW-n55.md at 30af47f) were
judged. A remaining detail with a clear fix is NON-BLOCKING, as the round
instructions say.

```text
Review round 5 for task n55
Checks run:
  git fetch origin n55-storage-design main n55-review-1
  git diff origin/main...origin/n55-storage-design -> README.md (+14),
    docs/design/Storage-core.md (new, 1397 lines); docs only, no code,
    no test removed, no golden or format file touched
  git diff aabe9fa 882c34b -> Storage-core.md only (+109/-42), the 4b fixes
  build/lint/test/-race, mutants: skipped (no code changed; reviewer card)
  ask info: not available in the cloud (no ask CLI); not a blocker
  crap-check.sh: not available in the cloud; not run (docs only anyway)
  Code read to check claims:
    internal/fsservice/service.go:307-309 (discover counts every frame from
      sequence 1; NO_SPACE when frames > MaxFrames or bytes > MaxBytes;
      equality still opens)
    internal/fsservice/service.go:558-562 (defaults 4096 frames, 64 MiB)
    internal/journal/segment/recovery.go:142-143 (open refuses the
      (Segments+1)th directory entry), :284-289 (defaults 1024, 1 GiB)
    internal/journal/segment/writer.go:121,213 (writer refuses a rotation
      at the segment limit)

BLOCKING: none

NON-BLOCKING:
  N1 (B2, the 296 MiB number: it is too low by one interval; the correct
    figure is 328 MiB). docs/design/Storage-core.md:715-719, repeated at
    :1051, :1128 and :1389. The 296 MiB count (P-1 and P below `through`
    64 + suffix 160 + two served intervals 64 + segment 8) leaves out the
    very effect that B2 fixed for the normal peak. Take the recovery after
    a lost redo commit, record at epoch P, suffix 160 MiB. The redo commit
    P+1 skips C8/C9 (R8), so nothing is trimmed. P+2 is cut as soon as
    layer P+1 is committed, and P+3 runs. After C7 of commit P+2 the
    worker may cut P+3 and fill P+4 (the next cut needs only C1-C7, 5.3
    C7) while C8, C9 and T2 of commit P+2 still run. Only that T2 trims
    P-1 and P: the floor is next_floor of record P+1, the last SEAL at or
    below T(P) = the old `through`. Just before it the journal holds
    P-1, P (64), the suffix (160), P+2, P+3 and P+4 (96) and a segment
    (8): 328 MiB. After that T2: 8 + 160 + 96 = 264 MiB. Before T2 of
    commit P+3, which trims the redo suffix: 8 + 160 + 4 x 32 = 296 MiB.
    So the maximum is 328 MiB, and "until the next two commits" is right.
    Below-through is at most P-1 and P plus a segment, because commit P's
    T2 ran before commit P+1 began. That assumes one committer that runs
    C1-C9 and T1-T2 of a checkpoint before the next one starts. The design
    implies this but does not state it: state it in 5.3. If the committer
    did not work that way, below-through could also hold P-2 (+32 MiB).
    Safety is not affected: 328 MiB is still below the growing-command
    hard limit (512 - 64 = 448 MiB), and above the 192 MiB soft limit as
    the text says. Clear fix at merge:
      - 5.5: "can reach 328 MiB until the next two commits: intervals P-1
        and P below `through` (64 MiB), the redo suffix (160 MiB), three
        served intervals (96 MiB: after C7 of commit P+2 the worker cuts
        P+3 and fills P+4 while that commit's C8, C9 and T2 still run)
        and a segment";
      - :1051, :1128, :1389: 296 -> 328.
  N2 (B1, discover's bound is strict): service.go:309 refuses on
    `frames > MaxFrames`, and segment discover refuses only the
    (Segments+1)th entry, so "at the limit" opens. Freeing commands may
    fill up to the limit. B1 holds only if nothing outside admission
    appends a frame before the next open (an OPEN or SEAL written at
    start, or a torn-tail repair). The text "the rotation they may cause"
    covers rotations caused by commands. Suggest one sentence in 5.3:
    frames that the service writes on its own (start, repair, the redo
    commit, if it journals anything) are counted in the reserve, never
    in the space left to freeing commands. The acceptance-12 frame case
    then checks it at the exact limit.
  N3 (B1, leftovers count): segment discover counts every directory entry
    against Limits.Segments and Limits.Bytes, including leftover segments
    that R2 skips after a crash in the middle of T2. That is safe only if
    admission counts segments on disk, not segments after the floor.
    Say "retained journal = segments on disk" in 5.3.
  N4: README.md (task branch) still says "Revision 4 ... awaits the
    confirmation of its last fixes". At merge, update it to revision 4b
    and round 5 (AGENTS.md: README current in the same change).
  N5: :1051 (section 7) says "journal at most 168 MiB with the defaults"
    without "unless a pin holds it", which acceptance 5 and 5.5 have.

Confirmed as fixed:
  R4-B1 frames and segments reserved. Gj is now in every unit
    the open checks (5.3:554-556): 64 MiB, 16,384 frames (2 x 8192), 10
    segments (64/8 = 8, plus 2 for rotations). The table of hard limits
    for growing commands (:580-584) names Limits.Bytes and apply.MaxBytes
    (less 64 MiB), apply.MaxFrames counted as discover counts
    (service.go:307 is `frames++`; less 16,384), and Limits.Segments (less
    10). A freeing command is refused only when its own frames, or a
    rotation they cause, would pass a limit (:586-588). At S4/S5 the
    reserve is one eighth of the whole-history limits: 512 of 4096
    frames, 8 of 64 MiB, Segments/8 with a floor of 2 (:590-596). 5.4
    "No budget refuses an open" (:640-645) and the S4 row (:1216) state
    the same. Acceptance 12 (:1193-1196) names journal frames and segments
    as their own budget cases, the frame case with small metadata commands
    under a pin that blocks trim, and S4/S5 against the whole-history
    limits. My round-4 failure case (2-frame commands under a pin reach
    131,072 frames far below 448 MiB) is now refused at 114,688 frames,
    and the next open passes.
  R4-B2 peak. 5.5 (:704-713): five intervals plus less than one segment,
    from the cut after C7 to the T2 of the same commit: 5 x 16 + 8 = 88 MiB
    keeping up, 5 x 32 + 8 = 168 MiB at the hard limits, below 192 MiB.
    The intervals and floors check out (T2 of commit K left a segment of
    K-2, then K-1 .. K+3). The 4.1 row (:258), the 5.3 soft-limit row (:523),
    section 7 (:1051) and acceptance 5 (:1127) all use 168/88. No 136, 72
    or "four intervals" is left. The lost-redo figure is now stated where
    "at most" is claimed, but its value is wrong (N1 above, a clear fix).
  R4-N1: R5 measures bytes and frames (160 MiB or 40,960 = 5 x 8192);
    R7 bounds the merged layer (163,840 = 5 x 32,768 keys, 80 MiB =
    5 x 16) with R5's refusal. Fixed.
  R4-N2: 5.4 (:646-653) narrows G to a clean stop and a kill (at most two
    intervals after the durable index). A lost commit on a full data
    dataset may refuse, fail closed, files kept, outside acceptance 12.
    Fixed as proposed.
  R4-N3: 5.2 (:451-454): ftruncate and zeroing of a cut block under the
    odd/even steps, dropped blocks leave the dirty set, F3 skips blocks
    at or beyond the size; 8.6a has the truncate case. Fixed.
  R4-N4: table of open groups, not objects (5.2, 6:946-950); untouched
    groups of a hot file are still verified; metric for the longest
    unverified time; the "cannot slip through" argument (:955-958) holds
    per group (a group enters before the first payload change, leaves
    only after a commit that changes its `sum` record). Fixed.
  R4-N5: S3 meaning of "open" (from W6's odd step until the index holds
    the new checksums), 5.2 and 8.6a. Fixed.
  R4-N6: "Small volumes": reserves are dataset space on top of the budget;
    sizing rule for both datasets; quota-equal-to-budget caveat; o55
    measures the page cost. Fixed.
  R4-N7: one pair of names, "keeping-up peak" and "hard-limit peak",
    used in 4.1, 5.3 and 5.5. Fixed.
  Section 14 maps every R4 item (B1, B2, N1-N7) to where it is addressed.

Verdict: PASS
```

The 296 MiB figure the round asked me to check is wrong. It should be
328 MiB (N1). It is a stated bound, not a safety mechanism: the value stays
below the 448 MiB hard limit, and the fix is a one-line change in four
places. By the rules of this round that makes it NON-BLOCKING, to be fixed
at merge.
