# Fence exercise r2, 2026-12-23: passed

Run `fence-20261223-r2` of the [run-sheet](../../Fence-exercise-sheet.md) with
`hfs-test0` on f3, tools and program of commit `c0e72a64` (its Go code is that of
`8919eecd`, which passed the full race suite). Every step ended with `RESULT PASS`.
**This is not a fence proof**: `fence_proof` is false in every result.

| Case | Expected | Result |
|---|---|---|
| `clean-stop` | `STOPPED`, foreign targets refused | `STOPPED`, 1 attempt, 10.4 s; Rocky as target refused twice |
| `changed-launch` | refused, nothing armed | `changed since enrolment` |
| `lost-supervisor` | `UNKNOWN` | `UNKNOWN` after 119 s, though the guest did stop |
| `hung-guest` | `UNKNOWN` | `UNKNOWN` after 120 s |
| `lost-connection` | 3 or more lost replies, then `UNKNOWN`, or `STOPPED` after a complete reply | more than 10 lost, then `STOPPED` on a complete last reply |

- Rocky: asked to stop at 12:08 local time, healthy again at 12:15; same kernel, no new
  failed unit, LAN and boot checks passed. Replication done without an error.
- Memory: projected after the stop 14.997e9 bytes; at Rocky's start 15.177e9 bytes were
  available. The projection was a little low, as it should be.
- The helper, its folder and its key line were removed from f3 (`uninstall`).
- [r1](../20261223-fence-r1/facts/f3-facts.txt) stopped at `facts`, with nothing changed:
  three facts were read wrongly. Fixed in `31526293` and `c0e72a64`, reviewed before r2.
- Checked by eye (sheet 2.5): Rocky's VNC console showed its login prompt.

Replaced in these files: hardware addresses (`MAC`), network addresses (`ADDR`), public
keys (`KEY`), the user name (`USER`), the home directory (`~`).
