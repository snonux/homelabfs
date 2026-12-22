# Review round 2 for s15

Second look at fix commit `23fa51a3` (its parent `36f3be3` merges `origin/main`).
Report only: no code changed, no lab host contacted.

## BLOCKING

none

| Round 1 | State | Evidence |
|---|---|---|
| B1 command check fails on FreeBSD | resolved | The characters are checked with a shell pattern, the length with `${#1}`. The test `grep` now refuses counts over 255. My mutant that brings back `{1,512}` fails the tests. No other count in the helper is over 64. The new pattern is valid in the `patmatch` of FreeBSD 15.1 `sh`. The longest `stop` line has 378 characters, the limit is 512. |
| B2 Rocky not always seen | resolved | Both round-1 probes are now refused (`rocky is "running"`), and no `vm stop` is sent. Preflight, `arm` and `stop` all check. Removing the process, context, `vm list` or `hfs-zq3-*` part, or the check in `live`, fails a test. |
| B3 descriptor title not seen | resolved | `4: hfs-test0 (4)`, `bhyve: hfs-test0 (bhyve)` and `/dev/fd/4 ... hfs-test0` each give `no_domain=no` and `no_replacement=no`. |
| B4 unprotected safety checks | resolved | Every mutant of the seven rows now fails a committed test. My six probes still pass on the code. |

### New paths opened by the fixes

- **Positive result:** none found. The process match became wider. Its only
  exception is a process whose command line has the helper's own full path as a
  word, which no bhyve, loader or `vm` process has. A failed `ps`, `vm list` or
  `ls` is no answer. If Rocky starts after a proven stop, the stop stays
  positive; that is correct, because it is about the old launch.
- **Wrong target:** none found. The list of three names is unchanged. `rocky`
  and `hfs-zq3-` are only read, never passed to `vm stop`. The launch guard is
  now compared by the host, so a guard edited into the enrolment file is refused
  on `arm`, `stop` and `observe`.
- **Refusal of the legitimate exercise:** none found for the real f3 titles. I
  ran the helper's own filter over a process table with `bhyve: hfs-test0
  (bhyve)`, the capsicum children `bhyve: system.pwd (bhyve)` and
  `bhyve: system.grp (bhyve)`, `vm _run`, `zfs send` and `tail` on Rocky and
  guest paths, and the helper's `doas`, `lockf` and `sh` lines. It returned only
  the guest's bhyve and its `vm _run`; nothing for Rocky or zq3. With
  `bhyve: rocky (bhyve)` it returns Rocky's pid. The full exercise beside a
  running `hfs-test1` and its children ends `STOPPED` with one attempt. The f3
  listings recorded in the repo show no other form for Rocky.

## NON-BLOCKING

- The runbook does not say that any process on f3 with the guest name as a whole
  word blocks a positive result, for example an open `vm console hfs-test0`.
  The same holds for `hfs-fence ... -target hfs-test0` run **on f3 itself**: the
  exercise then always ends UNKNOWN. A word `rocky` on f3 makes the tools
  refuse. All of this fails closed. Add one line: run `hfs-fence` from another
  host and close such sessions first.
- `arm` now needs four `vm list` calls, two of them within the supervisor's wait
  of about 4 s. On the simulated host 1 s per call works (4.6 s in all) and
  2.4 s does not (`supervisor did not arm`). Measure `vm list` on f3 before the
  exercise. A repeated `arm` can still succeed if the supervisor became ready.
- Nine second-layer mutants still survive: exit status of `pwait`, VM UUID, pid
  in the process list, `$ROOT` mode, config owner, RPC cap, the exercise's own
  attempt cap, the dry-run recheck, and the comparison in `recheck`. For all but
  the two dry-run ones another check still stands behind them. A test in which
  the dry run meets a changed process would cover those two.
- The runbook says two facts were seen on f3 on 2026-12-22. I cannot check that
  from here; both agree with the FreeBSD source and the recorded listings.
- Still open from round 1, and stated by the worker: owner checks on `/zroot`,
  `/zroot/bhyve` and the guest directory.

## Checks run

| Check | Result |
|---|---|
| `go build ./...` linux and freebsd; `go vet` on `fencebroker/...` and `cmd/...`; `golangci-lint` on `fencebroker/...` and `cmd/hfs-fence` | ok, 0 issues |
| `go test -count=1 -race ./internal/fencebroker/... ./cmd/hfs-fence` | ok (`sshexec` 20.1 s) |
| 55 mutants (43 from round 1, adapted to the new text, and 12 new), 2 unmutated controls | 46 killed, 9 survived, both controls pass |
| Round-1 probes and new ones for titles, late Rocky, edited guard and `vm list` time | as described above |
| Default daemon against its merge base with `origin/main` | byte-identical (linux `92396853…`, freebsd `35860ca5…`); does not import `sshexec` |
| README size, doc size, index, links of the 3 changed docs | ok |
| New spec text against the rest of part 9 | consistent; the three limits of `vm stop` and the open partition demonstration are stated |
| `crap-check.sh`, `shellcheck`, tests of the module's other packages | **not run**: the first two are not installed here |

The code has still never run on FreeBSD or f3.

## Verdict

```text
Review round 2 for s15
BLOCKING: none
NON-BLOCKING: listed above
Verdict: PASS
```
