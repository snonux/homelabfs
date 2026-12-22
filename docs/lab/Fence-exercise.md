# Isolated fence exercise (s15)

Status: **not run**. The code was tested against fakes only. The prepared run
(task 7b5, `hfs-test0` only) is the [run-sheet](Fence-exercise-sheet.md); its
scripts do the steps below. This runbook is
for the local orchestrator. It stops disposable guests `hfs-test0..2` and
nothing else, and it is not a fence proof: every result says
`fence_proof: false`. The rules are in
[the fence policy](../spec/Takeover/09-v1-authority-and-fence.md#ssh-executor-and-enrolment-s15);
read [Lab operations](../Lab-operations.md) first.

## Check these facts on f3 first

They come from the FreeBSD and vm-bhyve sources, not from f3. A wrong one
should make the tools refuse; do not work around it, report it. Two facts were
already seen on f3 (2026-12-22, read-only): `grep` refuses repetition counts
over 255, and `ps` shows bhyve as `bhyve: NAME (bhyve)`.

- `sysctl -b kern.boot_id` prints 16 bytes.
- `pwait -v PID` prints `PID: exited with status N.`, and a waiting pwait shows
  `kqread` in `ps -o wchan`.
- `lockf -kn` closes its lock in the child, so the detached supervisor does not
  hold it. If it does, `observe` after `arm` fails and nothing is stopped.
- bhyve exits with status 1 after an ACPI power-off (0 is a reboot).
- A bhyve started from a descriptor shows as `N: NAME (N)`.
- `/zroot`, `/zroot/bhyve`, `/zroot/bhyve/homelabfs-lab` and each guest
  directory are real directories (`stat -f '%HT %u'` shows `Directory 0`), not
  symlinks, and root-owned.
- `daemon`, `procstat`, `sha256`, `timeout` and `vm` are in the helper's `PATH`.

## Install the helper (once, as root on f3)

1. Create `/var/db/homelabfs-fence`, `bin` and `launch` below it, all
   root-owned with mode 0700, and an empty root-owned file `lock`.
2. Copy `internal/fencebroker/sshexec/hfs-fence-host.sh` to
   `/var/db/homelabfs-fence/bin/hfs-fence-host`, root-owned, mode 0500. Its
   SHA-256 must equal `hfs-fence helper-sha256` of the build in use.
3. Make a new SSH key for this run only and add its public half for the
   management user, as one line:

   ```text
   restrict,command="doas -n /bin/sh /var/db/homelabfs-fence/bin/hfs-fence-host \"$SSH_ORIGINAL_COMMAND\"" ssh-ed25519 PUBLIC-KEY s15
   ```

   The key can then do nothing else. Remove the line after the exercise.

The exercise needs no broker store. Before a broker first runs, its store also
needs, below `/var/db/homelabfs-fence` and root-owned, the directories `ops`,
`guard`, `attest` and `audit` with mode 0700, and the preflight's
`allowlist.bin` with mode 0400. Make them once: a missing one later is an
incident, never made again. The attestation key and the dataset have no
procedure yet ([remaining slices](../spec/Takeover/09-v1-authority-and-fence.md#remaining-slices-of-8b5)).

## Configuration

`config.json`, with fresh UUIDs for this run. For the exercise, incarnation
and launch may be run-made values. For a real takeover they must be those of
the daemon. `clients_enclosed` states that no client outside the guests uses
them.

```json
{
  "ssh": {"address": "10.20.0.133", "user": "paul",
          "identity_file": "/ABSOLUTE/run-key",
          "known_hosts": "/ABSOLUTE/homelabfs/docs/lab/f3-host-known_hosts"},
  "cluster": "UUID", "clients_enclosed": true,
  "guests": [{"name": "hfs-test0", "node": "UUID", "incarnation": "UUID", "launch": "UUID"}]
}
```

## Run

Run `hfs-fence` from another host, not on f3, and first close every session on
f3 whose command line has the guest's name as a word (for example an open
`vm console hfs-test0`): the helper counts it as the guest, and the exercise
ends UNKNOWN. A word `rocky` in a command line there makes the tools refuse.
Measure `vm list` on f3 first: `arm` calls it four times, and a call of more
than about 2 s makes `arm` fail (`supervisor did not arm`).

Rocky must be stopped cleanly, no `hfs-zq3-*` launch may exist, and the guests started with
`tools/lab/vms.sh` (never by these tools). No other lab run may use the guests.

```sh
go build -o hfs-fence ./cmd/hfs-fence
./hfs-fence preflight -config config.json -out enrolment.json
./hfs-fence exercise -config config.json -enrolment enrolment.json -target hfs-test0 -run s15-r1
./hfs-fence exercise -config config.json -enrolment enrolment.json -target hfs-test0 -run s15-r1 \
  -apply -evidence EVIDENCE-DIR
```

Preflight and the exercise without `-apply` are read-only. With `-apply` the
exercise arms the supervisor, checks that the running guest is not reported as
stopped, runs `vm stop` at most three times and observes for at most 120 s. Exit 0
with `"outcome": "STOPPED"` is a pass. A fresh boot needs new launch UUIDs and
a new enrolment.

## Cases to run

| Case | How | Expected |
|---|---|---|
| Clean stop | as above, each guest once | `STOPPED`, one attempt |
| Changed launch | restart the guest after the preflight | refused before any stop |
| Direct zq3 launch | not on f3: covered by the fake tests only | refused before any stop |
| Rocky as target | `-target rocky`; also `"name": "rocky"` in the config | refused |
| Lost supervisor | steps below | `UNKNOWN`, although the guest stopped |
| Lost connection | block the runner's SSH to f3 during the observation | `UNKNOWN`, or `STOPPED` only after a complete later reply |
| Hung guest | suspend the guest's bhyve with `SIGSTOP`, then `SIGCONT` after the run | `UNKNOWN` after 120 s; the guest may power off after `SIGCONT` |

**Lost supervisor.** The exercise goes from `arm` to `stop` without a pause, so
hold the guest back first. PID is `pid` in `enrolment.json`.

1. After the preflight and the dry run, as root on f3: `kill -STOP PID`.
2. Start the exercise with `-apply`. It polls for up to 120 s, because the
   suspended guest cannot act on the ACPI request.
3. When `journal.jsonl` shows the first `observe`, on f3:
   `pkill -9 -fx 'pwait -v PID'`.
4. Then `kill -CONT PID`. The guest powers off, but nobody supervised the exit.
5. The result must be `UNKNOWN`. A `STOPPED` here is a defect: stop and report.

The hung-guest case is the same without step 3, and with step 4 only after the
result.

## Failure

On `UNKNOWN` or any error keep the guest, `/var/db/homelabfs-fence/launch/` on
f3 and the evidence directory as they are. Do not force the VM off. The guest
may still stop later, because an ACPI request may have reached it. Look at it
with `vm list` before anything else, and never treat it as stopped because it
is silent.
