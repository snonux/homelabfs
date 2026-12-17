# Status log (history)

Until 2026-12-17 every task appended an entry to the README's *Current
status* section, which grew to 808 lines and about 170 KB. Task s55 moved those
entries **unchanged** (only relative links rebased) into the parts below,
split at the section's own boundaries. They are history and are not kept
current.

Current state lives elsewhere:

- [README](../README.md): the status paragraph, milestones only.
- [Progress report](Progress-report.md): kept by the observer session.
- [NFS guest path](NFS-guest-path.md): the current plan, gate and tasks.
- Lab runs: [docs/lab/results](lab/results).
- Task detail: the task, its commit and the topic's own document.

| Part | Content | Source lines (README.md at `0be4d13a`, origin/main after i55, z45 and n55) |
|---|---|---|
| [01 Recent entries](status-log/01-recent-entries.md) | Entries of 2026-12-14 to 2026-12-17: storage design (n55), write cost (i55), W1 formation (z45), NFS1, NFS2, NFS-path docs, d45, T5, R20-R22, W1, zq3-r40 | 15-134 |
| [02 Direction and milestones](status-log/02-direction-and-milestones.md) | The 2026-12-14 direction and the milestone list (zq3 high-water marks, wiring tasks) | 136-381 |
| [03 Splits](status-log/03-recovery-and-replication-splits.md) | Recovery, Layer-3, replication, SN and EM split entries (2026-12-12/14) | 383-452 |
| [04 Implemented and under test](status-log/04-implemented-and-under-test.md) | Local core, retained-9p bridge, lab tooling, zq3 campaign rounds | 454-639 |
| [05 Not implemented / open](status-log/05-not-implemented-and-open.md) | Open distributed core, specs, zq3 matrix findings, downstream gates | 641-819 |

`python3 tools/docs/status_log.py verify docs/Status-log.md` checks that every
entry landed exactly once and byte for byte, and that all links resolve.
