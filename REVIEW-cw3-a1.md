# Review 1 of cw3, slice A1: the pinned SSH transport

> **What:** the independent review of `cw3-a1` at `db02ea75` against `origin/main`
> `6354a660` (drop at the merge). **When:** before merging it, and before A2 to A5 use the
> transport. **Sections:** verdict, blocking, conditions, non-blocking, the seven answers,
> tests, not checked.

Report only; no reviewed file was changed. "Tried" means: run in a test of this review
(branch `cw3-review-a1-tests`) or by hand where it says so. "Read" means: from the code only.

## Verdict

**PASS with conditions.** C1 belongs in this change. C2 and C3 must be closed before the first
slice that sends a command with effects (A3), and are small enough to do now. `Serve` still
refuses every operation, so nothing here can reach a machine today.

## BLOCKING

None.

## CONDITIONS

**C1. `checkKnownHosts` can miss a second host key that ssh accepts (medium, now).** The check
splits a line with `strings.Fields`, at every Unicode white space. ssh ends the list of names
only at a space or a tab. A line of the form (`<VT>` is a vertical tab)

    x<VT>ssh-ed25519<VT>KEY1<VT>,f0 ssh-ed25519 KEY2

is for the check a harmless key of `x`. For ssh it is KEY2 for `f0`. Tried with VT, form feed,
a carriage return inside the line, U+0085, U+00A0 and U+2003: the check accepts the file and
OpenSSH finds two keys for `f0`. Tried against a real `sshd` on loopback: with another key
pinned and the server's own key hidden this way, the command ran. The file is pinned and
approved, so somebody has to approve such a line, but the promise "exactly one plain line for
each alias" is what this check exists for. **Fix:** refuse every byte outside printable
ASCII, space, tab, the line feed and one carriage return before it; split at space and tab.

**C2. Two adapters at once can both send to one volume (medium, before A3).** `begin` reads the
directory and then creates its own file. Two adapters with different commands can both read
before either writes. Tried: both were admitted in the first round. The same command in the
same step is safe, because its file is created exclusively (tried with eight at once). Only
the lock of `hfs-lab` keeps two adapters apart, and it does not cover everything (read):
`hfs-smoke-driver` started by hand takes no lock, and if `hfs-lab` dies its lock is free while
its adapter still runs. After such a death the journal asks for reconciliation first, so it
also takes a wrong statement by the operator. **Fix:** hold an exclusive `flock` on a file for
the volume in the state directory from `begin` until the end is recorded.

**C3. "A caller sends a read before a command with effects" is only a comment (medium, before
A4).** `RunProbe` sends without `CheckSystem` having passed, and also after it failed (both
tried). The read is what separates "wrong machine" and "refused login" from "uncertain"; without
it one refused login leaves a sent record that only the operator can close, and L10 is stopped
too. **Fix:** let the transport remember a passed `CheckSystem` for each machine and refuse a
command with effects without it.

## NON-BLOCKING

**N1. Two answers are believed without proof (low).** The pinned probe gives neither.
(a) Go matches JSON names without regard to case and the last one wins, so
`"uncertain_children":[42]` followed by `"Uncertain_Children":[]` proves an end. (b) Status 97
always means "did not run", even if the output shows that the probe ran and left a process
(tried). Let the loader print a fixed line with 97 and require exactly that line.

**N2. A status alone is weak proof for A3 and A5 (low, read).** Only the probe has `proof`. A
login shell or a forced command that answers 0 to everything would put "ended with 0" on record
for a command that never ran. Give every command with effects a `proof` on its output.

**N3. A known failure cannot be tried again in the same step (note for A3).** L10 may have up to
three attempts, but the ledger admits a command once for each step. An unmount that answers
"busy" could then never be repeated, although the unmount rule allows it. It fails closed; A3
has to decide how attempts are named.

**N4. OpenSSL's system file is still read (note).** `ssh` opens the system's `openssl.cnf`, which
can restrict or replace algorithms, but names no key, host or route. "No configuration file"
in the document is about ssh's own files.

**N5. Garbage passes as a key (low, closed).** The check compares only the type at the start of a
key. ssh then finds no usable key, and the result is "uncertain" instead of "refused". A NUL
byte in a line does the same. The fix of C1 covers the NUL.

## THE SEVEN ANSWERS

1. **`run` and the ledger.** I found no path that records an end without a listed status from an
   ssh that ended by itself with all its output kept, and none that sends a command twice. Tried:
   a listed status with too much output, ssh killed or terminated, stdin not read, statuses 125,
   126, 143 and 255, and an empty record as a crash leaves it. The record is synced, with its
   directory, before ssh starts (read). If ssh never started, "ended, not sent" is right. A
   killed adapter leaves its ssh running, but then the end is missing and everything stops. Two
   adapters: C2, and yes, they rely on the lock of `hfs-lab` alone.
2. **The probe's end.** Not with the pinned probe: a child is registered before any signal can
   arrive, and only a reaped one leaves the list (read). Sixteen malformed or incomplete reports
   prove nothing (tried). The check itself is a little too trusting: N1.
3. **The ssh options.** Complete for OpenSSH 9.6. `ssh -G` with the adapter's own arguments shows
   no foreign source (a test). By hand, under `strace`, with a hostile user and system
   configuration (proxy command, no host key check) and a default login key in place: ssh opened
   none of them, and of host and login keys used only the private copy of `known_hosts` and the
   agent. Every key in the agent is offered, as documented. What is left is N4.
4. **`checkKnownHosts`.** C1. With only spaces and tabs between fields, about 400 random accepted
   files (markers, patterns, ports, negation, several names, quotes, comments, upper case) never
   gave ssh more than the one key.
5. **Injection.** None found. Address, port, user and alias are strict, and each is a separate
   argument; the address stands after `--`. No other text of the request reaches the command
   line, for all seven probe operations (tried). An alias `none` stays a name for ssh (tried).
   File names in the ledger come from IDs without dots or slashes (read).
6. **The hash.** All eight values change it (tried one by one). A plan without `guest_ssh`,
   without `host_ssh` or without any one field has no hash, so no approval can match it (tried,
   from JSON). The addresses of `ssh` and `target` must agree for the guest; for the owner there
   is no second source, so the reviewer of a plan must look at it.
7. **Nothing real in the repository.** The diff has only documentation addresses (RFC 5737),
   loopback, placeholder users and test keys made from fixed letters or at run time.

## TESTS

`cw3-review-a1-tests`, on the reviewed commit: `internal/smokeadapter/attack_test.go` and
`internal/labrunner/smoke_ssh_attack_test.go`. Names that end in `Today` hold a finding as it is
now and are to be turned round with the fix. All passed as an ordinary user with
`HFS_REQUIRE_OPENSSH=1` (OpenSSH 9.6, installed for this review).
The quick set with lint passed on `52ad56ee` (158 s). It ran as root, so there the one test with
a real server is skipped; its pass is the run named above.

## NOT CHECKED

- The lab, a real guest or FreeBSD host, and FreeBSD's `timeout` and `ssh`. Other OpenSSH
  versions: one before 8.5 does not know `KnownHostsCommand` and would refuse to start a session.
- The author's `TestRealSSHD` was not run (no repeat of the author's runs); this review uses its
  server helper.
- The full suite, and the race detector.
- What A2 to A6 will do with the transport.

Host: `vm`.
