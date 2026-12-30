// Package resolved makes what follows from the survey of a takeover (steps L1, L2, M2 and M3; task ad5, slice T11;
// docs/spec/Takeover/19-the-successor.md, "The choice at both nodes"): the successor authority, the digest of the cut and
// the NormalRecovery. It is pure. Both nodes of the pair call it over what each has on its own disk, and get the same bytes
// or one of them does not go on. The view is that of nextview.
//
// Nothing here is called by a daemon.
package resolved
