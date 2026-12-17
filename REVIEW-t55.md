```text
Review round 1 for task t55 (t55 + y55; branch claude/homelabfs-docs-checks-a8f363, 9659742 y55, 61d21fc t55; base origin/main 814d7944)
Host: vm (uname -n). Cloud run: there is no `ask` CLI and no crap-check script; no Go changed, so neither applies (not a blocker).
Checks run:
- git diff origin/main...HEAD -- AGENTS.md docs/status-log/: empty (hard rules and status log byte-unchanged).
- As root: check_readme_size.py OK (105 lines, 5307 B); check_doc_size.py OK (103 live docs);
  doc_index.py check OK (103 live, rest under 9 history entries); status_log.py verify docs/Status-log.md VERIFY PASS;
  cd tools/docs && python3 -m unittest: 26 tests OK.
- As uid nobody on a root-owned copy (git refuses: dubious ownership): the four checks pass and
  git_markdown_files() returns None, so the walk fallback runs. status_log.py verify fails (git show
  exits 128); the same failure happens on origin/main, so it is pre-existing. With safe.directory=*:
  all five pass, and the git list has 353 files.
- Tracked Markdown under hidden directories: none, so skipping hidden dirs on the git path drops no
  file that main indexed.
- Mutants of doc_index.py (unittest): killed: M1 walk keeps hidden dirs, M2 never use git,
  M3 ls-files --others, M4 git path drops skipped(), M8 skipped() always False.
  Survived: M5 drop the show-toplevel == root check, M6 drop the is_file() filter,
  M7 catch only CalledProcessError (git missing -> FileNotFoundError).
- Every one of the 9 corrections checked against code and docs:
  1 NFS1-result.md l.121-122/168 and NFS2-result.md l.112-114: Fedora 45, loopback. Only
    cmd/hfs-nfs1-dev imports nfsfront; daemoncli has no NFS key. TRUE.
  2 daemoncli/allorigin.go + replserve.go:93 (off unless all_origin); normalnode/delivery.go:22 imports
    replication/delivery; formation*.go, readiness.go present; spec/tla/AllOrigin-results.md exists. TRUE.
  3 AGENTS.md "No GOs or approvals needed"; the new texts keep reviewed fills and the hard rules. TRUE.
  4 Direction.md item 2 (9p, custom kernel, zq3 frozen; code kept until NFS10). TRUE.
  5 Direction.md item 4 (wiring does not wait; shared-host and canary use waits for b55). TRUE.
  6 Architecture NFS row: first slices in internal/nfsfront, off the lab only. TRUE.
  7 Lab-operations: NFS1 ended in GO on 2026-12-17, off the lab (NFS1-result.md l.6). TRUE.
  8 Motivation: matches AGENTS.md wording. TRUE.
  9 Storage-core: n55 merged (0be4d13), no l55/g55 commit on main, Progress-report l.102 "in work". TRUE.
  Code-tour: the corrections sit in a note above "<!-- moved text below -->"; status_log verify
  passes, so the moved text is unchanged. No new wrong statement found.
BLOCKING: none
NON-BLOCKING:
- docs/Security.md:94 "From the NFS plan; nothing here is implemented or tested" contradicts the new
  note at l.9-12 in the same file. AUTH_SYS with up to 16 groups is implemented and tested in
  internal/nfsfront: rpc.go, nfsfront_test.go:486 and fuzz_test.go:227. Suggest "mostly not
  implemented; AUTH_SYS parsing (16 groups) is in internal/nfsfront, tested off the lab".
- Remaining stale wording in docs linked from README:
  - docs/Kubernetes-and-migration.md:11 "(plan, not implemented)" for the NFS path. The guest
    mount is not implemented, but the front end's first slices are.
  - docs/Architecture.md:165 "an approved temporary clean shutdown ... of its existing Rocky VM".
  - docs/Test-automation.md:372 "Those actions belong to approved execution".
  Both approval phrases are per-run wording that AGENTS.md now covers by the standing approval.
  docs/Lab-operations.md:3 is dated history and can stay.
- y55 tests: the non-root "unsafe owner" fallback is not exercised by a unit test (only by my manual
  run as nobody), and neither are git-missing (M7), root-below-toplevel (M5) and tracked-but-deleted
  files (M6). The code is right for each; a test with git mocked to raise FileNotFoundError and a
  test with a subdirectory root would kill M5 and M7.
- Behaviour note: a new doc that is not yet `git add`ed is not seen by doc_index/check_doc_size on the
  git path, so a missing index line shows up only after staging. CI is unaffected. Worth one line in
  docs/Test-automation.md, which says only "outside a git work tree" and leaves out the
  unsafe-owner case.
- status_log.py verify fails for a non-root user on a root-owned checkout (pre-existing on main; git
  safe.directory). It could share the git fallback or print a hint.
Verdict: PASS
```
