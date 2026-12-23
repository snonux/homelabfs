# Review 7b5, round 3: isolated fence exercise on f3

**DRAFT**, head `addc0a16`. More follows.

## BLOCKING

**S1. A dry run ends with `RESULT PASS`, also while Rocky is down.**
(`fence-window.sh:831`; sheet 5.1.) Without `--apply` nothing is done, but the
last line is the same as after a real success. Two ways, both tried:

1. Rocky is down after a STOP. The operator types `finish --run "$RUN"`, without
   `--apply`. It prints three `+` lines and `RESULT PASS finish`, exit 0. Rocky
   stays down, the key stays enabled.
2. The dry run of 2.4, then `window --apply`, and the driver dies just after
   Rocky's stop. `tail -n 20` of 5.1 shows `RESULT PASS window` as its first
   line: that of the dry run. 5.1 says that Rocky may be down if there is *no*
   `RESULT PASS` of `window` or `finish`.
