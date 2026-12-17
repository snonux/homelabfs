# Review round 1 for task c55

Task: c55 (NFS9, docs): align the remaining documents with the NFS guest path.
Reviewed: `origin/main...origin/claude/nfs-guest-path-docs-pbb7kh` (one commit,
`4d1cd43`; merge base `fcf9194`). Host: `vm`.

```text
Review round 1 for task c55
Checks run:
- git diff origin/main...origin/claude/nfs-guest-path-docs-pbb7kh: 9 files,
  README.md plus the eight named documents; +268/-54.
- Scope: no file under internal/, cmd/, docs/lab/ (run records and evidence),
  docs/spec/CSI.md or AGENTS.md changed; no golden or format file changed.
  No serving-path code touched.
- Every new NFS statement compared with docs/NFS-guest-path.md and the top of
  docs/Direction.md (version, transport, FILE_SYNC, nolock, AUTH_SYS 16 groups,
  host-only network, admission, NFS3ERR_JUKEBOX, hard mount, G1-G10 table,
  f0 safety limits, fallback in a disposable guest, zq3 superseded at r40).
- Relative-link and anchor check over all links in the nine changed files:
  all resolve. Inbound-anchor check across docs/ for renamed headings: see
  BLOCKING 3.
- git grep for zq3 / "now contains" / NFS code in the tree (no NFS code exists).
- Not run: build, lint, go test, -race, mutants and crap-check (docs-only task,
  card step 2 and 4-6 skipped). `ask info` and crap-check.sh are not available
  in this cloud session; neither counts as a blocker.
BLOCKING:
1. docs/spec/Kernel-policy.md:233 - "task `zq3` validated the exact real-daemon
   FreeBSD FUSE → bhyve/lib9p → Rocky kernel → pod path". The original read
   "validates" (a requirement). zq3 never validated that path: it ended
   incomplete and superseded, T5 never passed (NFS-guest-path.md "What happens
   to the 9p work"; Direction.md item 3). The past tense is a false claim that
   zq3 passed, which the task focus forbids. Fix: "task `zq3` was to validate
   ... (incomplete, superseded; best run r40)".
2. docs/Packaging-and-rollout.md:14 - "the FreeBSD HomelabFS daemon, which now
   contains the NFS front end". No NFS front end exists in the code (git grep
   for NFSv3/NFS3ERR in *.go finds nothing) and NFS-guest-path.md says
   "Nothing here is implemented or tested yet"; the same document's banner
   says so too. Fix: "which is to contain the NFS front end (NFS1-NFS5)".
3. docs/Deployment-tests.md:52 - renaming "## Early compatibility gates" to
   "## Early compatibility gates (*historical (9p)*)" changes its anchor to
   `#early-compatibility-gates-historical-9p` and breaks four inbound links to
   `Deployment-tests.md#early-compatibility-gates`: docs/Platform-interfaces.md:138,
   docs/lab/Publication-boundary-options.md:15, docs/Integration-tests.md:19 and
   docs/spec/CSI.md:71 (a file this task must not edit). See it
   with `grep -rn 'Deployment-tests.md#early-compatibility-gates' docs`.
   Fix: keep the heading text unchanged and carry the historical marker in the
   first body line (already present). The other renamed headings
   (Lab-operations "Approved 9p regression phase", "Retained-9p zq3 runs:
   latest state"; Packaging "Agreed direction") have no inbound links today,
   but the same pattern is safer there too.
NON-BLOCKING:
- docs/spec/Kernel-policy.md:302 "On the NFS path the recovery boot is the
  retained previous stock kernel" and docs/Packaging-and-rollout.md:62 "On the
  NFS path there is no new guest kernel" are not stated by the plan (rollback
  belongs to NFS7) and pull in different directions: stock kernel updates still
  arrive and Kernel-policy itself says the admitted stock version and pinning
  are open. Mark both as "open, see NFS-guest-path.md (NFS7)" or record them as
  a delegated default.
- docs/Security.md:115-116 states that the 9p permission, per-volume scope and
  no-private-paths requirements apply to the NFS export. Sensible and fail
  closed, but not in the plan; record it as a delegated default (AGENTS.md
  requires recording such decisions). The sentence also points at "the next
  paragraph", which sits under a "Historical (9p)" heading; name the
  requirements inline instead.
- docs/Security.md:96 "It is not the WireGuard replication path" is an
  inference (host-only, never leaves the host), true but not plan text.
- docs/Security.md:164-165 still frames the SEC coverage map around
  "pre-zq3"/"post-zq3 security wiring (EW4)". Direction.md item 4 says wiring
  no longer waits for a guest gate; the line is unmarked in an aligned
  document. Mark historical or say "post-gate (b55)".
- The task asked for the "open, see NFS-guest-path.md" items to be listed in
  the worker's report. The documents mark them consistently (export/mount
  fields, mount options and cache settings NFS6, addresses/port/filter rules
  NFS7, remount action after daemon restart, per-volume export scoping,
  stock-kernel and nfs-utils pinning, pkgrepo content for Rocky). The two
  statements in the first bullet should be added to that list.
- docs/Lab-operations.md: the zq3 run section is correctly marked frozen, but
  its long body below keeps present-tense "latest state" wording; the added
  preface covers it, no change required.
Verdict: BLOCKED
```

What is correct and checked: the G1-G10 table matches the plan verbatim; the
AUTH_SYS, 16-group, host-only, no-encryption, admission and JUKEBOX text in
Security matches the plan's Design table; the f0 safety list (server, exports,
stunnel, CARP, mount monitors, PVs, consumers) is copied, and nothing suggests
the production NFS is used; 9p text is marked, not deleted; no file under
docs/lab/results changed; the README line is accurate and makes no claim that
zq3 passed or is still the gate.
