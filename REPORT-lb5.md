# lb5: store installation check, incidents, tombstone copy, reader

Drop this file at merge. Branch `claude/lb5-fence-store-slices`, on top of
`claude/kb5-fencebroker-tests` (with REPORT-kb5.md) and origin/main `fc30ad6`.
All of slices 2 to 4 and the reader are here as code and documents. Nothing ran
on FreeBSD or the lab, and nothing was installed.

## What is new

- **External copy** (`copy.go`, `filestore.Open(dir, copyDir)`): order is store,
  copy, then anything that relies on the tombstone. Every read needs both equal.
  Missing, older, newer or different is an incident.
- **Reader** (`filestore.Read`): no lock, no write, one moment or an error.
- **Installation check** (`hfs-fence store-check`): read-only report.
- **Spec** `docs/spec/Fence-store.md` (File store section moved out of Takeover
  part 9, which is near its size limit) and **runbook** `docs/lab/Fence-store.md`.
- **Fix found in kb5:** a recovery grant killed before its audit record could
  borrow the confirmation of an earlier grant. Now only the newest grant record
  counts, and it names the incarnation.

## Decisions (safest default; owner may override)

1. The copy is on f3, on a second ZFS pool, outside the boot environments. With
   one pool the policy stays unavailable. f3's pools were not checked. An
   off-host copy is deferred.
2. No automatic repair, also not after a kill between store and copy. That trace
   is recognised as "interrupted" and finished by hand.
3. Only tombstones are copied. A rollback to a moment after the newest tombstone
   is not noticed: it allows no new launch, but an operation can run again and an
   ordinal can be reused.
4. A damaged store has no way back yet: its three guests stay unavailable.
5. The reader's answer can be stale or not yet durable. The launch guard must
   keep the broker from writing between its read and the launch.

## Proof

- Red first, against stubs of the same API (no copy, one-pass reader, empty
  check, old grant rule): all new test groups failed. Then green.
- Kill before and after every write of store and copy, in memory and over files,
  through stop, grant and second stop: exactly 6 kills fall between the two, and
  each refuses everything for that VM. All others complete when repeated.
- Whole-store rollback to every earlier state while the copy stays.
- Reader: the broker writes 1 to 3 records at every read point.
- 31 rules removed one by one: 30 noticed. The other (comparing the copy in the
  second read) is redundant: the copy must equal the store anyway.
- `-race`: fencebroker (all), launchverify, hostreg pass. Plain run with the full
  state table passes. fencebroker `-race` 30 s, 62 s beside 12 busy processes.
- Build and vet for linux and freebsd, golangci-lint: clean except the QF1008 in
  hostreg/launch.go that main has too. Docs checks pass without the reports.

**Default daemon:** it imports neither `filestore` nor `sshexec`. This time the
stripped binary is **not** byte-identical to main. Symbol names, symbol sizes and
code size are identical. The Go line-number table is 144 bytes longer, which
moves later addresses. The differing code bytes looked at are address operands.

## Not run

FreeBSD (`flock`, ZFS, `statfs`, `/sbin/zfs get`), the lab, unrelated packages,
crap-check.sh, shellcheck. The runbook's openssl pipe ran here on Linux with a
throwaway key; its other commands did not run.
