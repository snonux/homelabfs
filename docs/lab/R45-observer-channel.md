# R45: a cheap phase probe through one persistent observer channel per guest

Task r45, 2026-12-17. Cloud container, no lab and no private evidence:
the cost analysis below uses only the aggregated d45 numbers in the
[d45 record](results/20261217-d45-recall-timing/README.md) and
[D45-3](results/20261217-d45-recall-timing/D45-3-exporter-holds.md), plus
the code. **Nothing here has run against a guest.**

**Decision (observer, 2026-12-17, under Paul's standing "assume the
default" rule):** make the probe cheap, then a reviewed T5-only deadline
(task s45). The probe fix ships in the same next candidate as q45, so one
lab run confirms the gain. The channel is off by default; the candidate's
fill enables it with `Spec.ObserverChannel` (runtimeprep), which sets
`RuntimeConfig.ObserverChannel`.

## 1. What a phase probe costs today

Every VIEW_ACK whose bytes the installed observation does not already
record (the usual case for an ACK's first send), every SESSION_RETIRE and
every ordinary request older than `admissionReuse` (5 s) runs
`Admission.Refresh`, which runs `GuestObserver.observePhase`
(`internal/controlledruntime/guest_observer.go`). That is one new process
chain per probe:

| Part | What it is | Where |
|---|---|---|
| A. Host preparation | hash the pinned ssh executable (up to 64 MiB) and known-hosts file, stage the known-hosts and identity copies in a fresh `/tmp` directory, fork and exec ssh from its pinned fd | f3, daemon |
| B. SSH session start | TCP connect over the tap, key exchange, host-key check against the pinned copy, public-key authentication, session channel, exec request: several network round trips plus asymmetric crypto on both ends | f3 and guest |
| C. Remote program start | sshd's per-connection fork and privilege separation, PAM account and session (on Rocky this includes `pam_systemd` registering a logind session), root's shell running the command, `python3 -I` start and its imports (`hashlib`, `json`, `pathlib`, `struct`) | guest |
| D. The program's own work | read the manifest, the running kernel's and each loaded module's build-ID note, `/proc/modules`, the boot ID and `admission_v1` (read twice, at most three tries with a 50 ms pause when it changed between the reads); no file hashing in phase mode; encode about one JSON object | guest |

d45 numbers (aggregated):

- Daemon Prepare (c45 `prepare_us`, almost all of it the probe) per ACK:
  T1 27.8 s / 30 = 0.93 s, T2 19.8 s / 25 = 0.79 s, T3 20.6 s / 30 =
  0.69 s, T4 4.15 s / 5 = 0.83 s, bootstrap 6.6 s / 10 = 0.66 s. The probe
  is 60-75 % of recall time; median about 0.79 s of a 1.15 s phase.
- A whole lifecycle OBSERVE, which runs one full refresh probe plus the
  other evidence capture, took 0.471 s median and 0.722 s max over 17
  OBSERVEs at quiet points. So an idle probe is **at most about 0.47 s**,
  and a probe during a recall takes 0.2-0.45 s longer.

Which part dominates (inferred from the code; d45 timed only the whole):

- **D is small: high confidence.** In phase mode the program reads a few
  small sysfs/procfs files and at most 2 x 128 KiB of `admission_v1`; this
  is milliseconds. The only way it grows is the unstable-read retry, at
  most 2 x 50 ms, and only while both domains rewrite `admission_v1` (an
  ALL recall). Even then D is under about 0.1 s, at most about 15 % of a
  0.69-0.93 s probe and usually far less.
- **A is small: high confidence.** Hashing a ~1 MiB ssh binary and writing
  two small files are a few milliseconds on f3.
- **B plus C are the probe: high confidence for the sum, about 85-95 %.**
  **The split between B and C is not measured: low confidence.** Both are
  a fixed per-session cost paid on every probe, and both are sensitive to
  CPU contention on the guest's vCPUs and on f3 (the exporter's mutex was
  95 % busy in every d45 window), which fits the 0.2-0.45 s growth from
  quiet points to recalls. Either way, both disappear from the per-request
  path when one session serves many probes, so the design does not depend
  on the split.

The channel's own evidence measures the split in the next lab run (see
section 4): `channel_open_us` is B plus C (once per session),
`channel_work_us` is D as the guest measures it, and the rest of `probe_us`
is the per-request transport.

## 2. Design: one authenticated observer channel per guest

With `ObserverChannel` set, each admission (one guest) gets one
`observerChannel` (`internal/controlledruntime/observer_channel.go`). Its
session is one ssh process with **the same pinned executable, options,
known-hosts and identity** as the one-shot probe (`sshProbeOptions`), whose
remote command runs the channel server `probe/channel.py` with the exact
embedded installed probe prepended as `PROBE`:

1. The server says hello (`{"channel":"homelabfs-observer-channel/1"}`).
   Only then (authentication done) does the daemon remove the staged
   known-hosts and identity copies.
2. Per phase probe the daemon writes one request line
   `{"nonce":"<64 hex, 32 fresh random bytes>","seq":N}`.
3. The server checks the request (exact shape, `seq` one more than the
   last, nonce not the previous one), then **executes the whole installed
   probe afresh in phase mode** (same code, its own `alarm(8)`, a fresh
   globals dict; only the compiled code object is reused) and answers one
   line: `{"nonce","seq","observation":"<the probe's exact stdout>","work_ns"}`
   or `{"nonce","seq","error":"<Type: text>","work_ns"}`.
4. The daemon binds the reply to its request, then runs the same checks as
   the one-shot probe on the same bytes: 256 KiB bound, `strictJSON`,
   manifest hash. The result goes to `commit` exactly like a one-shot
   observation.

What does not change: `admissionReuse` (5 s), `measuredACK`, which
requests probe, `refreshMu` ordering, `commit`'s identity, high-water and
native checks, the ten-second bound (`phaseProbeTimeout`), the cy4 retry
rule and its classes. The admission observation itself
(`ObserveAdmission`, full mode with file hashes) stays a one-shot command.
No probe is skipped and nothing is reused that was not reused before.

## 3. Security

**What the channel trusts (the same as the one-shot probe):**

- the pinned host inputs: the ssh executable (SHA256), the known-hosts
  file (SHA256, private), the operator's identity file (owned, private) and
  the fixed guest host name;
- OpenSSH with strict host-key checking against the pinned known-hosts
  copy only, `BatchMode`, no configuration file, no forwarding, for the
  confidentiality, integrity and authentication of the session;
- root on the guest, which runs the probe. A compromised guest root can
  answer anything today too; the channel does not defend against it, and
  the identity, high-water and native checks in `commit` stay the defence
  against a guest that changes under the admission.

**What it adds against:** a stale, cached, replayed, reordered or
misattributed answer within the long-lived stream, and a session that
outlives the guest or host identity it was opened for.

**What it refuses (fail closed):**

| Event | Result |
|---|---|
| reply with another nonce or sequence number; a replayed earlier reply; an unsolicited line (a line waiting before a request goes out); a malformed, oversized or trailing-data envelope; both or neither of observation and error; a wrong hello | the channel **latches refused** (`errChannelRefused`, wraps `fsapi.Permission`): this probe fails, it is not retried (not a `GuestProbeError`), `commit` fences the admission, and the channel never opens a session again |
| an observation whose identity (boot ID, kernel and module build IDs, manifest, ABI, provider nonce, domains and protocols: everything but the per-domain observations, as in `commit`) differs from the channel's first observation, a **reboot** included, also across a reconnect | latches refused, fences |
| a manifest hash other than the pinned one | latches refused, fences |
| the pinned ssh executable or known-hosts file no longer hashes as pinned, or the identity file no longer hashes as at the first open (re-checked before **every** request) | latches refused, fences |
| a **host-key change** on the guest | the live session cannot change keys; the next session's ssh refuses the key (strict checking, exit 255): `GUEST_PROBE:SSH`, one cy4 retry that fails the same way, then the fence |
| the session ends (EOF, ssh exit, guest reboot or crash) | this probe fails with the one-shot classes (`SSH` for ssh's exit 255, `EXIT` otherwise); the cy4 retry opens a new session, whose first observation must still match the pinned identity |
| no answer within the bound (`phaseProbeTimeout`, or less from ctx) | the session is killed (so a late answer can never reach a later request), `GUEST_PROBE:TIMEOUT` |
| the probe raises on the guest | the one-shot exit-1 classes (`UNSTABLE` or `REFUSED`), the session is ended |
| the admission fences for any reason | the channel is closed for good |

The server side refuses too: a request of the wrong shape or length, a
sequence that does not count up by one or a nonce equal to the previous one ends the server
(exit 1), so the daemon sees EOF.

**What changes in exposure:**

- An authenticated root session to the guest stays open for the
  admission's life instead of a few hundred milliseconds per probe. Its
  remote command is fixed (the channel server), it accepts only the
  request line above and can only run the read-only phase probe; there is
  no shell and no forwarding. Its stdin is a pipe owned by the daemon.
- The staged known-hosts and identity copies exist only until the hello,
  once per session, instead of during every probe. ssh holds the key in
  memory for the session's life.
- If the daemon dies, the session's stdin closes and the server exits.

**Why a nonce and a sequence number:** the nonce (32 random bytes per
request) makes every answer specific to one request, so no earlier
answer, from this session or another, can be accepted; the sequence
number additionally pins the order. A caching server is excluded by the
server program itself, which the daemon sends with the exec request over
the authenticated session, as today's probe; per-request freshness is
visible in `work_ns` and in the probe's own `alarm`.

## 4. Default off, and what the next lab run should show

With `ObserverChannel` false (the default and the omitted key), the
admission has no channel, `runPhaseProbe` runs the one-shot command with
the same argv as before (`sshProbeOptions` only moved the option list),
and the configuration and OBSERVE evidence keep their bytes (all new
fields are `omitempty`). `TestObserverChannelDefaultOff` pins this.

With it on, the OBSERVE evidence of each admission adds `channel_opens`,
`channel_open_us` and `channel_work_us`. Expected in the next run, if the
analysis above holds: one or a few opens per admission, each about as long
as today's probe, and `probe_us / probes` per ACK falling from 0.7-0.9 s
to tens of milliseconds. If it does not fall, `channel_work_us` and the
transport rest say which part is left.

## Tests (`internal/controlledruntime/observer_channel_test.go`)

The pinned ssh primitive is a local process; it either runs the actual
channel server with a fixture probe, or plays a hostile server. One test
runs the actual installed probe inside the actual channel server against a
redirected local guest root. Covered: one session for many requests with
the probe executed per request; reboot and identity change (also across a
reconnect); known-hosts and identity-file change; a guest host-key change
at reconnect; timeout (the session is killed and the next request gets a
fresh one); nonce mismatch, sequence mismatch, replayed reply, unsolicited
reply, bad hello, malformed envelope, wrong manifest; the server's refusal
of malformed requests; the one-shot failure classes; closure on fence; and
default off.

Gaps: nothing proves sshd, PAM or a real guest; the gain is an estimate
until a lab run measures it.
