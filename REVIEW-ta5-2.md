# Review of ta5 (nfs-supervise): exclusivity and crash

Review round 2, of `60f5ec8` (fixes in `b33d3ed`). **In progress: first findings.**

## BLOCKING

None so far.

## NON-BLOCKING, so far

1. **The configuration is read twice** (attack 4). If `dir` in the `nfs_csi` file changes after
   the supervisor's check and before its new daemon reads the file, the daemon serves with the
   records of the other directory and `checkReady` accepts it. Seen: a stage recorded there,
   SIGTERM accepted, exit 0, "no stage is recorded and nothing answers now".
2. SIGHUP does not look at `node.json`, at `volume.json` or at the records before it stops a
   healthy daemon. Seen for each: the guest got 0 before and 5 after.

Storm, trial merges and the other attacks follow.
