# Review: the daemon removes a dead socket at its start

Independent review of 2026-12-30 of commit ea4666e77, on `ad5-r2` at 5e605ab37. Report and tests only (`review_ad5_sockets_test.go` in `internal/admin` and `internal/daemoncli`). Spec:
[socket and authentication](../spec/Administration.md#socket-and-authentication).

**Verdict: PASS.** I found no way to lose the socket of a living daemon of this build. Both findings are for later.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | Low (a volume that stays down) | A daemon that dies between `bind` and `chmod` leaves a socket that no start removes, and the CSI supervisor removes it no longer | before the supervisor runs unattended | below |
| 2 | Low, test | `cl5Look` lost its refused start that comes late | next change of that test | below |

### 1: a death before the mode

`Listen` binds, and then sets the mode. In between the socket has what the umask leaves, 0755 or 0700. `removeStale` wants *exactly* 0600 (0660 at the recovery entrance), so such a dead socket stays and refuses each start. For the
daemon that is as before. For the supervisor it is new: it took a dead socket of the daemon's user with any mode, and now it refuses, so a person has to come. The window is some microseconds, a kill has to hit it, or a power cut that keeps the name and loses the mode.
Tests: `TestReviewSocketsShowsADeathBeforeTheMode`, `TestReviewSocketsShowsASupervisorThatRefuses`.

**Cure:** drop the look at the mode and keep type and owner. The lock is what proves; the directory is private, and at the entrance only the daemon's user can write in it, so the mode says nothing more.

### 2: the start that is refused late

`cl5Look` starts a daemon over a disk behind a power cut, has it refused, and looks whether that cost the disk something. These daemons have no takeover key, so the old socket refused in `admin.Listen`, behind the opened journals and
at the end of the start. Now the lock refuses before a journal is opened, and the look behind it proves nothing. The other changed tests are as strong as before, or stronger.

**Cure:** let something refuse late, for example an audit log with mode 0644: `TestReviewSocketsTheRefusalThatComesLate` shows that it comes behind the journals.

**Since:** finding 1 is cured on 2026-12-30: the mode is not looked at any more.

## What I attacked

- **Two daemons over one `control_dir`.** `replication-serve` keeps the shared lock of `normal-journal` from before its `Listen` until its admin server is closed, in the good end and in each failed start. The remover needs the exclusive one, for as long as it looks and removes. A
  second start at the same moment can be refused by that short lock; it starts at the next try. The end that closes nothing (`endsAsItIs`) keeps the locks until the process is gone.
- **A copy of the volume.** Its own volume lock is free, the lock of the audit is not. The supervisor looks at the volume's only; the spec says so, and forbids such a copy.
- **A daemon that stops slowly.** It closes the listener first and removes the name last. In between a connection is refused, and only the locks tell: they go behind the name, in all three places. A start by the supervisor in that window is refused.
- **Many at once.** Eight starters over one directory and one entrance, half of them killed, also with `-race`: never two, never a living socket gone, and whoever had the lock never found one that it could not remove.
- **The entrance.** Two daemons with different control directories and one directory of the entrance: the second is refused and leaves no socket. A link, a directory or a pipe in place of the lock file is refused. The group cannot open the lock file, so it cannot hold it.
- **The path.** The kind is looked at without following a link, and device and inode again before the removal. Only root and the daemon's own user can change the name in between, as the directories are checked first.
- **FreeBSD.** A full backlog gives `ECONNREFUSED` there too (from memory; the code says the same), so a refused connection proves nothing, and the code does not take it for a proof. On Linux it is `EAGAIN`, which keeps the socket. `flock` on a directory opened for reading works on both.
- **A start that is refused now and was not before:** only finding 1. The lock of the audit is new, but whoever has it has the socket too.

## Limits, none new

- **An older build that lives** locks neither the audit nor the entrance. A copy of its volume, or a second daemon at its entrance, has only the look at the connection. One node, one build at a time.
- **The audit log that somebody moves away** while its daemon runs takes the lock along. The volume's lock stays, so this too needs a copy of the volume. The same goes for a dataset that is mounted over `normal-journal` while the daemon runs.
- **A dead `replication-admin.sock` with no `normal-journal`,** as a start with trim leaves it when it removes an empty one, stays for a person.

## Not checked

Nothing ran on FreeBSD; `go vet` for it only. No power cut, no real CSI supervisor over a killed daemon, and the changed `tools/lab/test_nfs6_client.py` was read, not run. The author's own tests of the start were run once with mine.
