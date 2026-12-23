# Review round 2 for sb5

Reviewed: `sb5-csi-command`, head `3c360bf`. Report only; no reviewed file was changed.
**Early state: the trial merges are still running.**

- **B1 is fixed.** My own packet test of round 1, repeated with the rules taken from
  `docs/spec/CSI-deployment.md`: a user process of the guest no longer reaches the host
  through a Service. Only root's direct connection from a reserved port passes.
- Tests, vet, lint, FreeBSD build, documentation checks: pass.
- **Found (N1, remainder):** `checkPlace` checks the way to a target, the mount follows
  it later by name. A pod that swaps a directory of its own `emptyDir` for a link in
  between gets the mount put outside kubelet's directory. Shown with real mounts.

Verdict: none yet
