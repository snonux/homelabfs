# Review round 1 for task 155

Task 155 (Y3: daemon configuration keys for the W1 options), branch
`claude/daemon-config-w1-options-h10hh9` (93bed7e code, 899f38b race record),
reviewed against `origin/main` c8ddf0f. The merge base is 17cac4b, 35 commits
behind main. The branch merges onto main without textual conflicts.
Reviewer host: `uname -n` = `vm` (cloud container). There is no `ask` CLI and
no crap-check script here, so neither was run. That is not a blocker.

```text
Review round 1 for task 155
Checks run:
- git diff origin/main...branch --stat: only internal/daemoncli/{allorigin,config,replserve,w1keys,w1keys_test}.go
  and docs/spec/{Administration,Configuration,Replication-protocol}.md. No normalnode, admin, fsservice, cmd,
  storage format, golden, v1/E2 or Takeover.md change. No Test/Fuzz/Benchmark func removed.
- go build ./... ; go vet ./internal/daemoncli: clean.
- go test -count=1 ./internal/daemoncli: ok (9.2 s).
- go test -race -count=1 -timeout 60m ./internal/daemoncli ./internal/runtimeprep: ok (13.5 s, 2.8 s).
- go test -count=1 ./internal/controlledruntime (importer, no -race): ok (247 s). cmd/homelabfs: no tests.
  The worker's -race record covers controlledruntime (1014 s). I did not repeat it.
- Non-root: daemoncli as uid 65534 (nobody), vendored copy: ok (7.1 s).
- Default path on main: the body of TestW1KeysAbsentChangeNothing rewritten for main c8ddf0f (no W1 fields;
  newServeCluster, startReplicationServe, install, FormationAttest, listing, close):
  goroutines 2 -> 4 -> 2; control dir [authority cluster.json incarnations incarnations/<inc>.json node.json
  normal-journal]; install true; formation "normalnode: readiness gating is off"; config file names no W1 key;
  Readiness()/Promises() nil. Identical to the branch's assertions.
- Doc checks on a local merge of the branch into origin/main: check_readme_size.py OK; doc_index.py check OK;
  check_doc_size.py FAIL (see BLOCKING 1).
- Mutants (go test ./internal/daemoncli each):
  killed: hasW1Key -> false; transition hook always; readiness hook always; admin socket always; promises never;
          path-overlap check off; abs/clean path check off; 16-endpoint limit off; generation UUID check off;
          transition-needs-readiness check off (10 killed)
  SURVIVED: Grants: grants -> Grants: nil (w1keys.go:98); run() skips admin close (replserve.go:218);
          closeJournal skips grants.Close (replserve.go:163); grantReader returns a typed nil (w1keys.go:120-124)
BLOCKING:
1. docs/spec/Replication-protocol.md:2075 (the new "W1 daemon configuration (155)" section): the file grows
   from 2126 to 2212 lines. On current main, tools/docs/oversized-docs.txt records 2126, and an oversized doc
   may only shrink (AGENTS.md; Test-automation.md "Documentation checks"). To see it: merge origin/main, then
   run `python3 tools/docs/check_doc_size.py`. It prints "FAIL docs/spec/Replication-protocol.md: grew to
   2212 lines (recorded 2126)". Fix: move the 155 section (and if needed the W1 history) into a part file
   indexed from Replication-protocol.md, with a docs/Index.md line (doc_index.py write), so the parent does
   not grow.
2. internal/daemoncli/w1keys.go:98 with internal/daemoncli/w1keys_test.go:400-414 (TestServeEtcdGrantClient)
   is a false pass. The etcd keys exist to hand the coord client to the promise floor as its GrantReader. The
   mutant `Grants: nil` passes the whole suite. The test checks only `serve.grants != nil` and that an
   unreachable etcd refuses the install with ErrPromiseStartup. A nil GrantReader also refuses with
   ErrPromiseStartup (StartupWaiting), so the test passes even when the client is never wired in. To see it:
   apply the mutant and run go test ./internal/daemoncli. Fix: assert the wiring directly, e.g.
   serveReplication(loaded, roles, grantReader(serve.grants)).Promises.Grants == serve.grants. Better, also
   use a GrantReader that records calls and reaches the read path, which would also kill the typed-nil
   mutant.
NON-BLOCKING:
- Untested close paths (mutants that survived). run() closing the admin socket and closeJournal closing the
  grant client are not covered: closeSolo does its own close, and TestServeReadinessKeys never checks the
  socket after s.stop. If the admin close were lost, a restarted replication-serve would refuse with
  "existing admin socket path preserved". Suggest checking that the socket is gone, and the audit log kept,
  after stop.
- grantReader's typed-nil guard (w1keys.go:120) is correct but untested. The promise startup path in these
  tests never calls GetGrant.
- Key/cert file permissions are not checked by daemoncli or coord.loadTLS. Coordination.md:55 leaves "files/
  ancestors and credentials require administrative protection" to deployment, so this is not a regression.
  The rest of the client holds: the CA is pinned (RootCAs from the given file only, no system roots), TLS 1.3
  minimum, client certificate with a CN required, https-only endpoints, no plaintext or insecure fallback.
  Errors carry paths and generic TLS messages, never key bytes. The client is opened before normalnode.Start,
  and a refused start leaves no incarnations/ entry (tested). Consider an owner/mode check on the key file
  (refuse group/world-readable), as the operator documents assume.
- Configuration.md says all_origin_etcd_endpoints are "https URLs", but loadConfig (and status admission)
  accept http://. Only coord.NewEtcd refuses it, at start (tested as "plaintext endpoint"). Either validate in
  checkW1Keys or word the doc as "refused at start".
- Configuration.md (296 lines) and Administration.md (459 lines) are changed docs over 150 lines without the
  summary block AGENTS.md now asks for. The rule postdates the branch base. Add the blocks when rebasing.
- TestW1KeysNegatives is 68 lines (a table). It is test code, but over the 50-line guideline.
- Verified and OK:
  - Admin socket: 0600, private parent, exclusive create (an existing path is preserved), peer UID must equal
    the daemon euid. Controls are denied and audited (EnableTestHooks false, no ToggleFault). readiness and
    transition are Read-level observations only. replication-lag is unadmitted.
  - The W1 keys need all_origin. serve, mount and the controlled runtime still refuse all_origin, so none of
    them can read a W1 key.
  - The fail-closed defaults (formation has no key; a gated daemon stays RECOVERING; promises without etcd
    install nothing; Delivery has no key) are recorded with their reasoning in Replication-protocol.md.
  - The red-first claim matches strict key decoding on main.
  - x55 (TestR22ReplicaRestartCatchesUpWithoutGatingServing) is in normalnode, which is unchanged and not run
    here.
Verdict: BLOCKED
```

---

# Review round 2 for task 155

Head reviewed: ebe36a0 (2d41566 merges main c8ddf0f, 399e349 holds the
fixes, ebe36a0 records the race run). Current origin/main: 7446276 (with z55,
208c9ae, the byte limit). Reviewer host: `uname -n` = `vm` (cloud container).
There is no `ask` CLI and no crap-check script here, so neither was run. That
is not a blocker.

```text
Review round 2 for task 155
Checks run:
- Trial merge of ebe36a0 with origin/main 7446276: three textual conflicts, all trivial (see NON-BLOCKING 1).
  Resolved as: oversized-docs.txt = main's file with "2125 141813 docs/spec/Replication-protocol.md"
  (main records 2126 141843, so lines and bytes both shrink); Configuration.md and Administration.md = main's
  v55 summary blocks (the branch's own blocks dropped; the 155 sections below them kept).
- Doc checks on that merge: check_readme_size.py OK; check_doc_size.py OK ("5 listed ... none of those grew";
  every other doc over 150 lines has a summary block); doc_index.py check OK; check_links.py --live OK
  (134 files); pytest tools/docs: 56 passed.
- B1 (doc split): docs/spec/Replication-protocol-W1-config.md (134 lines, 7555 bytes, summary block, Index line
  via doc_index.py). Replication-protocol.md 2126 -> 2125 lines, 141843 -> 141813 bytes; the old "Next slice"
  bullet is replaced by a pointer. Fixed.
- B2 (dependency): TestServeEtcdGrantClientInstalls / TestServeRunClosesGrantClient
  (w1keys_etcd_linux_test.go) use go.etcd.io/etcd/server/v3/embed. No new module: go.mod and go.sum are
  unchanged against main (go.sum 188 lines). server/v3 v3.6.16 is already a direct requirement on main,
  used by internal/coord/etcd_test.go the same way. Apache-2.0, 3.7 MB in the module cache. Test-only:
  `go list -deps ./cmd/homelabfs` contains no etcd/server package. Test time: 0.4-0.7 s and 3.0 s.
  A fake GrantReader would prove only the wiring (TestServeReplicationPassesGrants already does that).
  The embedded etcd also proves the real coord client reaches the floor over client-cert TLS 1.3. That is
  what the keys exist for, and it costs nothing new. The choice is sound. Fixed.
- go build ./... ; GOOS=freebsd go build ./... ; go vet ./internal/daemoncli (linux, freebsd): clean.
- go test -count=1 ./internal/daemoncli ./internal/runtimeprep (merged tree): ok.
- go test -race -count=1 -timeout 60m ./internal/daemoncli ./cmd/homelabfs (merged tree): ok (13.9 s;
  cmd has no tests). Importers on the frozen 9p path, without -race: controlledruntime ok (378 s),
  viewcontrol ok (370 s), guestbridge ok (38 s), controlledvalidation ok (111 s).
- Non-root: daemoncli as uid 65534 (nobody), vendored copy of the merged tree: ok (9.5 s).
- Default path: the body of TestW1KeysAbsentChangeNothing is byte-identical to round 1 (899f38b) and passes
  on the merged tree.
- Lost tests: no Test/Fuzz/Benchmark func on main is missing from the merged tree. TestW1KeysNegatives
  (branch-only, never on main) is split into NeedAllOrigin, Combinations, EtcdValues, EtcdKeyFilePrivate and
  CaseSensitive. Each of its 18 table cases and the case-sensitivity case is present, and refusedConfigs
  still checks both loadConfig and status admission.
- Functions: none over 50 lines in w1keys.go, replserve.go or either test file.
- Mutants (go test ./internal/daemoncli each), all killed:
  M1 Grants: grants -> nil                  (TestServeEtcdGrantClientInstalls, TestServeReplicationPassesGrants)
  M2 grantReader returns a typed nil        (TestGrantReaderTypedNil)
  M3 key permission check -> return nil     (TestW1KeysEtcdKeyFilePrivate)
  M4 https scheme check removed             (TestW1KeysEtcdValues)
  M5 mode mask 0o077 -> 0o007               (TestW1KeysEtcdKeyFilePrivate)
  M6 run() skips admin close                (TestServeRunClosesAdminSocket)
  M7 closeJournal skips grants.Close        (TestServeRunClosesGrantClient)
  M1-M3 are three of the worker's seven. M4-M7 are extra.
- Round-1 non-blocking items: run-path closes tested (M6, M7); typed nil tested (M2); key check: Lstat,
  regular file, owner == euid, mode & 077 == 0, symlink refused, missing refused (stricter than ssh, which
  follows a symlink); https authority checked in loadConfig and in status admission; summary blocks added
  (superseded by main's on merge); negatives split. Configuration.md:104-108 and the part file state the
  key and endpoint rules correctly.
- 055 overlap: 055's head 30fd241 adds docs/spec/Replication-protocol-formation-recovery.md. A three-way
  trial merge (main + 155 + 055) conflicts only in adjacent lines of docs/Index.md and doc_index.py (keep
  both lines) and in oversized-docs.txt. Replication-protocol.md merges cleanly, at 2123 lines and 141873
  bytes. That is over main's recorded 141843 bytes, so check_doc_size.py FAILS on the combined tree. The
  growth is 055's: its own head is at 141903 bytes, while 155 alone shrinks the file by 30 bytes. Whichever
  merges second must re-measure and keep both counts at or under the record.
BLOCKING: none
NON-BLOCKING:
1. The branch no longer merges cleanly with current main (7446276). Conflicts in tools/docs/oversized-docs.txt
   (z55's 'LINES BYTES PATH' format), docs/spec/Configuration.md and docs/spec/Administration.md (both
   sides added a summary block). Resolution, checked above: take main's file with
   "2125 141813 docs/spec/Replication-protocol.md", and main's summary blocks. Merge main again before
   landing.
2. 055 coordination (above): the combined tree breaks the byte limit for Replication-protocol.md. Flag it to
   055 (its pointer bullet adds bytes). It is not a 155 defect.
3. checkPrivateKeyFile checks the key at load time, but coord.NewEtcd opens it later by path (a small TOCTOU
   window on an operator-owned path). Refusing symlinks also refuses Kubernetes-style secret mounts
   (..data symlinks, 0644). Neither matters for the FreeBSD guests. Note it in the part file if such a mount
   is ever planned.
4. The owner != euid branch is not tested (it would need a second uid). It is fine as it stands.
Verdict: PASS
```
