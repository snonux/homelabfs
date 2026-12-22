# NFS7 fill r7 (run `nfs7-20261222-r7`, 2026-12-22): W0 PASS, blocked in review, never run

[Window plan](../../NFS7-window-plan.md) · [window r5](../20261218-nfs7-r5/README.md) ·
[r6 undo](../20261219-nfs7-r6-undo/README.md) · [plan.json](plan.json) ·
[W0 evidence](W0-preflight/) · [W1 dry run](W1.log)

Task a55. Base: main `6678aa75` (n65 merged: volume lock and dead-man fixes in
`nfs7-serve.sh`) plus the tool changes made for this fill, below. Everything so
far was read-only: no VM was started or stopped and nothing was written on f3,
Rocky or f2.

**Blocked, not to be run:** the second review found that f3's own firewall (pf)
drops everything Rocky sends to 172.31.254.1: every pass rule names another
interface, and only `lo0` is skipped (read again on f3 at review). W5c's first
ping would have failed after both Rocky outages. f3's pf configuration is
production and stays as it is; the next fill, r8, runs the server in a jail with
its own network stack on the private bridge, which pf does not filter.

## Round 1 stopped, and the change

W0 first stopped at 18:49Z ([round1-stop](round1-stop/)): Rocky has no `nc`,
which W5c's drop-counter probe used. No package was installed. The probe in
`nfs7-rocky.sh` (`prep_net_verify`) now uses `socat`, which Rocky has: same
source port 40000, same 3 s connect timeout, exit 0 only when connected (tried
on the workstation against an open and a closed port). A probe that fails for
another reason cannot pass the step, because the `out` drop counter must rise.
`ROCKY_TOOLS` in `nfs7-window.sh` asks for `socat` instead of `nc`. In
`nfs7-unrecorded.txt` only two hashes changed: `nfs7-rocky.sh` and the W0
heredoc that carries the tool list. The three recorded answers of
`nfs7-rocky.sh` (pin-check, lan-check, boot-check) still count, because
`nfs7_recorded.py` proves that the script is unchanged outside
`prep_net_verify`, which none of them runs.

## Round 2 (18:50Z): W0 passed, the review blocked

[round2-blocked](round2-blocked/), plan `bfe1ab76…`. W0 and the W1 dry run
passed, but the independent review found two window steps that could never pass:

- **B1, W5c:** the nftables table did not parse: `fwd` is a reserved word, and
  each chain's last rule lacked `;`. No fake parses nft's language.
- **B2, W6.1:** the step waited for f3 to count a refused connection, but W5c's
  own table drops the unreserved source port on Rocky.

Fixed at `c3a15525`: a table that parses; `nft -c` in `prep-net` (dry run too)
and, read-only, in W0; a failed load gets a journal result; W6.1 now needs
Rocky's `out` drop counter to rise and f3 to count nothing. f3's own refusal is
proven off the lab only (`nfs5-daemon.sh`). `nfs7_recorded.py` carries the
recordings over for this one reviewed hash of `nfs7-rocky.sh`, which differs from
the recorded version only in functions that `prep-net` alone calls.

The rehearsal, now with the real table loaded, then failed twice
([before](rehearsal/fail-before-fixes.txt)), both faults of the tools:

- **W6.3:** cap and watchdog were both 120 s. A write that completed just after
  the hold restarted the watchdog's time, so the cap came first. The cap is now
  140 s and `fail` may come 135 s after the hold.
- **W8-p3-f:** a first open of 0.5 ms or more counted as old data. The delay is
  now 0 if the first look saw the new data.

That log ends with a shell syntax message: the script was edited while it ran.
The [second rehearsal](rehearsal/pass-c3a15525.txt), from an unchanged checkout
of `c3a15525`, passed every step ([summary](rehearsal/summary.json)).

## Round 3: W0 PASS (19:25Z)

The facts are those of round 2: Rocky running on its default kernel
`5.14.0-741.35.1.el9_9`, `rocky.conf` `c101adf1…4c581`, the lab guests stopped
([W0-preflight](W0-preflight/)). New: Rocky's `nft` accepts W5c's table, and W0
records f3's pf rules. **W1 dry run** ([W1.log](W1.log)): `RESULT PASS W1`, one
change planned, `90-hfs-nfs7-private.conf` (fix B6 of r5).

f3 had been powered off and was started at about 17:45Z at Paul's request;
Rocky started with it. f3's free memory is read again before W1b (rule M0).

## Artifacts

`plan.json` SHA-256
`1b0d7cf47a66b9ac226f9d0d84379dd194261d662fa51f54fe9fc766e2252e27`; hashes in
[artifacts.txt](artifacts.txt). Both binaries are built from `6678aa75` with
go1.27.4: `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build -trimpath
-buildvcs=false -a ./cmd/homelabfs`, and `go test -trimpath -buildvcs=false -c
./internal/nfsfront` with the same environment. `homelabfs` was built twice with
the same hash.

## Decisions carried into the window

- W8-b makes about 577 real mutations; this is a stated exception (plan §6).
- NFS6-F1 (a killed daemon leaves its admin socket, and the next one refuses to
  start) does not occur here: every restart in W6-W8 follows a SIGTERM stop, and
  after SIGQUIT only a refuse-all server starts, which makes no admin socket.
- Every step: dry run on the real hosts, comparison with §6, `--apply` only on a
  match; any difference ends the window. Rocky stops only by `vm stop`.
