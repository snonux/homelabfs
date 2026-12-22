# Isolated fence exercise (s15)

Status: **not run**. The code was tested against fakes only. This runbook is
for the local orchestrator. It stops disposable guests `hfs-test0..2` and
nothing else, and it is not a fence proof: every result says
`fence_proof: false`. The rules are in
[the fence policy](../spec/Takeover/09-v1-authority-and-fence.md#ssh-executor-and-enrolment-s15);
read [Lab operations](../Lab-operations.md) first.

## Check these facts on f3 first

They were taken from FreeBSD and vm-bhyve knowledge, not seen on f3. A wrong
one makes the tools refuse; do not work around it, report it.

- `sysctl -b kern.boot_id` prints 16 bytes.
- `pwait -v PID` prints `PID: exited with status N.`, and a waiting pwait shows
  `kqread` in `ps -o wchan`.
- `lockf -kn` closes its lock in the child, so the detached supervisor does not
  hold it. If it does, `observe` after `arm` fails and nothing is stopped.
- bhyve exits with status 1 after an ACPI power-off (0 is a reboot).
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

Rocky must be stopped cleanly and the guests started with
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
stopped, sends at most three ACPI stops and observes for at most 120 s. Exit 0
with `"outcome": "STOPPED"` is a pass. A fresh boot needs new launch UUIDs and
a new enrolment.

## Cases to run

| Case | How | Expected |
|---|---|---|
| Clean stop | as above, each guest once | `STOPPED`, one attempt |
| Changed launch | restart the guest after the preflight | refused before any stop |
| Rocky as target | `-target rocky`; also `"name": "rocky"` in the config | refused |
| Lost supervisor | after `arm`, kill the run's `pwait` on f3 | `UNKNOWN`, guest still running, or `UNKNOWN` although it stopped |
| Lost connection | block the runner's SSH to f3 during the observation | `UNKNOWN`, or `STOPPED` only after a complete later reply |
| Hung guest | suspend the guest's bhyve with `SIGSTOP`, then `SIGCONT` after the run | `UNKNOWN` after 120 s; the guest may power off after `SIGCONT` |

## Failure

On `UNKNOWN` or any error keep the guest, `/var/db/homelabfs-fence/launch/` on
f3 and the evidence directory as they are. Do not force the VM off. The guest
may still stop later, because an ACPI request may have reached it. Look at it
with `vm list` before anything else, and never treat it as stopped because it
is silent.
