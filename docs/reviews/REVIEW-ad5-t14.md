# Independent review: T14, a node that comes back (task ad5)

2026-12-30, of the commits `d7d5bb961` to `ffe1db003`, against [part 21](../spec/Takeover/21-a-node-that-comes-back.md) and the sections of parts 15, 18 and 19 that it names; then of each cure up to `a5f3e88be`. Written down by the author from the reviewer's four reports.

**Verdict: may be merged.** No write that a client was told of was lost or changed, and no two nodes served beside each other. The first look found two ordinary restarts of the returned node that would have closed the volume for good; both are cured.

| # | Finding | Severity | State |
| --- | --- | --- | --- |
| H1 | One more start of the returned A, and every later takeover hangs at `S1`, with B's guest stopped: its report named only the present launch, and the one before had written frames into A's own journal | high, proved | cured in `b0b56a93a`: each launch with a join record under the successor is named |
| H2 | A start of the returned A behind its promise ends every second takeover: the node knew only the first authority again | high, proved | cured in `b0b56a93a`: it is about the successor also while something holds it |
| M1 | A start of A's daemon in the same guest blocks a second takeover, and the advice for `NO_BASE` led there | medium, proved | text and advice in `b0b56a93a`; the base may come later. The refusal stays: finding 3 of part 11 |
| N1 | The look of T12 refuses each guest that was started again, as only the broker knows how that ended. So H1's cure was of no use on the merged state | high, proved | cured in `d98f70c23`: `takeover-start --stops-recorded` |
| N2 | A late base could take the place of what the next authority began with | medium, proved with a forced order | cured in `d98f70c23` |
| L1 | `Endpoint.AnyLaunch` worked once for each node | low, proved | cured in `b0b56a93a`: `OnlyLaunch` |
| L2 | A base that others can write was taken | low, proved | cured in `b0b56a93a` |
| L3 | A refused base was read again at each tick | low, by reading | cured in `b0b56a93a` |
| B1 | Nothing before `I4` looks for room for the base, so a full disk shows only at `V1`, which then waits | low | open |
| B2 | A directory sync that fails as the base is written shuts that launch, as at any file of a successor | low, proved | open, and known of the store |

**What held:** cut, damaged, swapped, linked, too large and foreign base files; the checkpoint rule (`gaveUp`, `unpromised`) with a promise about this authority and about a third one; the order of the two copied files; sessions of another launch that open beside a change of the role; state that is kept behind a refused install while another authority is chosen.

**Not checked:** power cuts at each write of the return, `-race`, a base of real size, a third takeover, the way of a former sequencer that leads again (`errCheckpointLineage`), the QEMU fence host beyond a reading.

Tests: `takeoverback_again_linux_test.go`, `takeoverproof_base_linux_test.go`, `successor_base_file_test.go`, `returns_test.go`.
