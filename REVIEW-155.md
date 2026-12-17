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
