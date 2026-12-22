# Review of q65 (operation-ID set under Trim), round 1

IN PROGRESS: first findings only; the verdict is at the end when done.

- Reviewed: `64462b4` against `8d873a8e` (m65 itself is not reviewed here).
- Findings so far, none blocking yet:
  - Trim also never runs with the NFS volume budget's sizes: write 14,334 got
    `NO_SPACE` with 28,699 frames and 0 trims. The new spec text names that
    budget as if it were enough.
  - The flaky normalnode test is real (reproduced, package not touched by q65).
