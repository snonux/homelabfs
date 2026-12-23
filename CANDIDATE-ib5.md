# Candidate ib5 test report

Commit tested: `3c0fc83c80c3b1d49c03a9424bc419eba7bc9430` (`origin/candidate-ib5`), merge base with `origin/main`: `67795a07b5ab9e569f0a558223470dc2300ffd4c` (the tip of main when the run started; main has since moved to `2d7ceba031618b22777f75ccdd54c4923b026efa`, which this run does not cover).

Machine: cloud container, 4 CPUs, 16 GB RAM, linux/amd64, go1.27.5. No lab host was used.

92 packages with tests: 92 passed, 0 did not. Tests: 17137 passed, 0 failed, 34 skipped. Counts include subtests.

## Build, vet and documentation

| Check | Result |
|---|---|
| `go build ./...` | pass |
| `GOOS=freebsd go build ./...` | pass |
| `go vet ./...` | pass |
| `GOOS=freebsd go vet ./...` | pass (build and vet only; no FreeBSD test was run) |
| `python3 -m unittest discover -s tools/docs -p 'test_*.py'` | pass, 63 tests |
| `check_readme_size.py` | pass |
| `check_doc_size.py --base origin/main` | pass |
| `doc_index.py check` | pass |
| `check_links.py --live` | pass |

## Test runs

`rest`, `controlledruntime` and `simtest` started together; `nfsfront`, then `storagecrash`, ran beside those still going. Package times are therefore times under load.

- `rest`: commit=3c0fc83c80c3b1d49c03a9424bc419eba7bc9430 rc=0 wall=2774s tmpdir=None cmd=go test -json -count=1 -timeout 60m -p 2 -race (103 packages)
- `controlledruntime`: commit=3c0fc83c80c3b1d49c03a9424bc419eba7bc9430 rc=0 wall=2080s tmpdir=None cmd=go test -json -count=1 -timeout 60m -p 1 -race (1 packages)
- `simtest`: commit=3c0fc83c80c3b1d49c03a9424bc419eba7bc9430 rc=0 wall=1320s tmpdir=None cmd=go test -json -count=1 -timeout 60m -p 1 -race (1 packages)
- `nfsfront`: commit=3c0fc83c80c3b1d49c03a9424bc419eba7bc9430 rc=0 wall=240s tmpdir=None cmd=go test -json -count=1 -timeout 60m -p 1 -race (1 packages)
- `storagecrash`: commit=3c0fc83c80c3b1d49c03a9424bc419eba7bc9430 rc=0 wall=340s tmpdir=/dev/shm/hfs-crash cmd=go test -json -count=1 -timeout 60m -p 1 (1 packages)

## Packages

All at `3c0fc83c80c3b1d49c03a9424bc419eba7bc9430`, with `-race` except `internal/storage/storagecrash`.

| Package | Result | Passed | Failed | Skipped | Time (s) |
|---|---|---:|---:|---:|---:|
| cmd/hfs-nfs1-dev | pass | 2 | 0 | 0 | 1.2 |
| deploy/csi | pass | 10 | 0 | 0 | 1.4 |
| internal/admin | pass | 212 | 0 | 0 | 4.6 |
| internal/admin/emergencyadmin | pass | 73 | 0 | 0 | 1.3 |
| internal/admission | pass | 55 | 0 | 0 | 1.1 |
| internal/apply | pass | 491 | 0 | 0 | 98.6 |
| internal/behavior | pass | 55 | 0 | 5 | 5.0 |
| internal/checkpoint | pass | 135 | 0 | 0 | 47.1 |
| internal/checkpoint/closure | pass | 55 | 0 | 0 | 5.9 |
| internal/cluster | pass | 90 | 0 | 0 | 2.5 |
| internal/compat | pass | 15 | 0 | 0 | 1.1 |
| internal/compat/inventory | pass | 71 | 0 | 0 | 2.2 |
| internal/compat/simtest | pass | 8 | 0 | 0 | 2.2 |
| internal/controlledruntime | pass | 479 | 0 | 0 | 2017.9 |
| internal/controlledvalidation | pass | 210 | 0 | 2 | 161.2 |
| internal/coord | pass | 58 | 0 | 0 | 11.7 |
| internal/csidriver | pass | 144 | 0 | 1 | 27.3 |
| internal/csihost | pass | 41 | 0 | 0 | 36.6 |
| internal/csihostapi | pass | 56 | 0 | 0 | 7.6 |
| internal/csirecord | pass | 216 | 0 | 0 | 48.9 |
| internal/daemoncli | pass | 361 | 0 | 6 | 52.9 |
| internal/emergency/activation | pass | 56 | 0 | 0 | 2.5 |
| internal/emergency/admit | pass | 39 | 0 | 0 | 2.5 |
| internal/emergency/exit | pass | 39 | 0 | 0 | 2.8 |
| internal/emergency/gate | pass | 104 | 0 | 0 | 1.1 |
| internal/emergency/hostreg | pass | 49 | 0 | 0 | 2.1 |
| internal/emergency/launchverify | pass | 44 | 0 | 0 | 1.3 |
| internal/emergency/local | pass | 38 | 0 | 0 | 5.8 |
| internal/emergency/registry | pass | 58 | 0 | 0 | 2.1 |
| internal/emergency/retain | pass | 50 | 0 | 0 | 11.2 |
| internal/failpoint | pass | 52 | 0 | 0 | 1.1 |
| internal/fencebroker | pass | 108 | 0 | 0 | 63.6 |
| internal/fencebroker/codec | pass | 27 | 0 | 0 | 1.1 |
| internal/fencebroker/filestore | pass | 89 | 0 | 0 | 16.2 |
| internal/fencebroker/sshexec | pass | 155 | 0 | 0 | 66.7 |
| internal/fsapi | pass | 99 | 0 | 0 | 1.1 |
| internal/fsservice | pass | 302 | 0 | 3 | 1066.5 |
| internal/fuseadapter | pass | 87 | 0 | 7 | 7.2 |
| internal/guestbridge | pass | 464 | 0 | 0 | 316.6 |
| internal/guestviewmodel | pass | 13 | 0 | 0 | 1.0 |
| internal/index | pass | 78 | 0 | 0 | 4.3 |
| internal/journal/emergency | pass | 350 | 0 | 0 | 2.4 |
| internal/journal/record | pass | 685 | 0 | 0 | 17.4 |
| internal/journal/segment | pass | 1331 | 0 | 0 | 83.3 |
| internal/labrunner | pass | 397 | 0 | 0 | 44.5 |
| internal/logicalview | pass | 40 | 0 | 0 | 1.5 |
| internal/metrics | pass | 29 | 0 | 1 | 2.0 |
| internal/nfsbudget | pass | 5 | 0 | 0 | 1.0 |
| internal/nfsfront | pass | 397 | 0 | 3 | 227.4 |
| internal/nodemount | pass | 160 | 0 | 2 | 35.4 |
| internal/normalnode | pass | 529 | 0 | 0 | 95.9 |
| internal/normalpublic | pass | 103 | 0 | 0 | 5.5 |
| internal/origintxn | pass | 21 | 0 | 0 | 6.9 |
| internal/placement/count | pass | 34 | 0 | 0 | 1.0 |
| internal/placement/handoff | pass | 47 | 0 | 0 | 1.2 |
| internal/placement/policy | pass | 19 | 0 | 0 | 1.1 |
| internal/recovery | pass | 85 | 0 | 0 | 3.5 |
| internal/recovery/evidence | pass | 17 | 0 | 0 | 1.2 |
| internal/recovery/fence | pass | 20 | 0 | 0 | 1.1 |
| internal/recovery/fullrestart | pass | 32 | 0 | 0 | 2.8 |
| internal/recovery/loss | pass | 71 | 0 | 0 | 16.3 |
| internal/recovery/placement | pass | 86 | 0 | 0 | 8.0 |
| internal/recovery/promise | pass | 1174 | 0 | 0 | 5.2 |
| internal/recovery/promotion | pass | 41 | 0 | 0 | 1.1 |
| internal/recovery/rejoin | pass | 21 | 0 | 0 | 1.0 |
| internal/recovery/selection | pass | 56 | 0 | 0 | 1.1 |
| internal/recovery/transition | pass | 366 | 0 | 0 | 9.6 |
| internal/replication/allorigin | pass | 23 | 0 | 0 | 1.1 |
| internal/replication/authz | pass | 41 | 0 | 0 | 1.3 |
| internal/replication/delivery | pass | 54 | 0 | 0 | 2.3 |
| internal/replication/memory | pass | 48 | 0 | 0 | 1.9 |
| internal/replication/origin | pass | 48 | 0 | 0 | 1.8 |
| internal/replication/receiver | pass | 19 | 0 | 0 | 1.1 |
| internal/replication/sequencer | pass | 86 | 0 | 0 | 58.6 |
| internal/replication/simtest | pass | 3194 | 0 | 0 | 1258.1 |
| internal/replication/verify | pass | 27 | 0 | 0 | 28.1 |
| internal/retained9plab | pass | 10 | 0 | 0 | 1.4 |
| internal/retention | pass | 323 | 0 | 0 | 72.4 |
| internal/runtimeprep | pass | 117 | 0 | 1 | 3.6 |
| internal/secevent | pass | 8 | 0 | 0 | 1.0 |
| internal/sim | pass | 205 | 0 | 0 | 301.7 |
| internal/snapshot | pass | 96 | 0 | 0 | 1.1 |
| internal/snapshot/barrier | pass | 262 | 0 | 0 | 11.0 |
| internal/snapshot/restore | pass | 38 | 0 | 0 | 2.4 |
| internal/storage | pass | 463 | 0 | 0 | 187.5 |
| internal/storage/storagecrash | pass | 557 | 0 | 1 | 329.5 |
| internal/transactions | pass | 109 | 0 | 0 | 62.6 |
| internal/transport | pass | 117 | 0 | 0 | 3.3 |
| internal/txconformance | pass | 17 | 0 | 0 | 1.5 |
| internal/vfs | pass | 53 | 0 | 0 | 5.6 |
| internal/viewcontrol | pass | 317 | 0 | 2 | 977.4 |
| internal/workstats | pass | 1 | 0 | 0 | 1.0 |

## Skipped tests

Two tests skip themselves only because of `-race` and were not run without it, so this run says nothing about them: `internal/controlledvalidation` TestReaddirCleanupFullPageWithinRealDefaultCredits and `internal/viewcontrol` TestZQ3RunWorkloadFitsLifetimeBounds. The others are subprocess entry points, opt-in runs, or need root or a tool this container lacks.

| Package | Test | Reason printed |
|---|---|---|
| internal/behavior | TestAppendDiagnosticHelper | append_diagnostics_test.go:26: private subprocess entry point |
| internal/behavior | TestBehaviorHelper | behavior_test.go:16: private subprocess entry point |
| internal/behavior | TestLockDiagnosticHelper | lock_diagnostics_test.go:35: private subprocess entry point |
| internal/behavior | TestExecutableCredentialHelper | process_credential_test.go:97: private subprocess entry point |
| internal/behavior | TestStopSignalHelper | process_stop_test.go:24: private subprocess entry point |
| internal/csidriver | TestCSISanity | sanity_test.go:46: set HFS_CSI_SANITY=1 (builds csi-sanity) |
| internal/controlledvalidation | TestReaddirCleanupFullPageWithinRealDefaultCredits | readdir_cleanup_test.go:103: fixed size, skipped under -race (task eu4; HFS_RACE_FULL=1 runs it): seeds 256 entries through the real journal, about 385 s under -race |
| internal/controlledvalidation | TestReaddirCleanupProductionConsumerRealHost | readdir_cleanup_test.go:255: explicit production C consumer build required; ordinary Go tests do not claim consumer acceptance |
| internal/daemoncli | TestAdminStatusHelper | admin_test.go:74: subprocess fixture only |
| internal/daemoncli | TestLinuxBehaviorCLIIntegration | behavior_integration_linux_test.go:27: requires explicit approved root behavior CLI run |
| internal/daemoncli | TestBehaviorFixtureHelper | behavior_test.go:268: private owned-helper entry point |
| internal/daemoncli | TestCrashWriterHelper | crash_test.go:20: subprocess crash fixture only |
| internal/daemoncli | TestLinuxCLIIntegration | integration_linux_test.go:25: requires explicit HOMELABFS_CLI_INTEGRATION=1 authorization |
| internal/daemoncli | TestCSIKilledDaemonHelper | nfscsi_etcd_linux_test.go:18: subprocess fixture only |
| internal/fuseadapter | TestLinuxBehaviorEINTRBoundary | behavior_eintr_linux_test.go:24: requires explicit HOMELABFS_FUSE_INTEGRATION=1 authorization |
| internal/fuseadapter | TestPortableBehaviorHelper | behavior_linux_test.go:22: private subprocess entry point |
| internal/fuseadapter | TestLinuxPortableBehavior | behavior_linux_test.go:34: requires explicit HOMELABFS_FUSE_INTEGRATION=1 authorization |
| internal/fuseadapter | TestControlledParticipantHelper | buffered_linux_test.go:194: trusted child entry point |
| internal/fuseadapter | TestLinuxBufferedIntegration | buffered_linux_test.go:331: requires explicit HOMELABFS_FUSE_INTEGRATION=1 authorization |
| internal/fuseadapter | TestLinuxMultiuserBufferedIntegration | buffered_linux_test.go:688: requires explicit HOMELABFS_FUSE_INTEGRATION=1 authorization |
| internal/fuseadapter | TestLinuxIntegration | integration_linux_test.go:76: requires explicit HOMELABFS_FUSE_INTEGRATION=1 run authorization |
| internal/metrics | TestRuleFilePromtool | rules_test.go:93: promtool not available |
| internal/nodemount | TestPlacement | host_test.go:290: needs root in the root namespaces: readlink /proc/1/ns/mnt: permission denied |
| internal/nodemount | TestRealNFSMount | nfs_test.go:37: set HFS_NODEMOUNT_NFS=1 (root, NFS client) |
| internal/fsservice | TestInheritedSourceJournalFileLimitChild | native_file_limit_test.go:58: child only |
| internal/runtimeprep | TestExportBootstrapFixture | bootstrap_fixture_test.go:46: set HFS_BOOTSTRAP_FIXTURE_DIR to a fresh directory to export the G1 fixture |
| internal/fsservice | TestReopenAfterEveryBudgetChild | reopen_budget_test.go:467: budget child: run only by TestReopenAfterEveryBudget |
| internal/fsservice | TestWriteScalingMeasure | write_scaling_test.go:350: measurement only: set HFS_I55_MEASURE=1 |
| internal/viewcontrol | TestT5SpeedProfile | t5_profile_test.go:47: opt-in profile: HFS_T5_PROFILE=1 (task b45) |
| internal/viewcontrol | TestZQ3RunWorkloadFitsLifetimeBounds | zq3_workload_phases_test.go:476: fixed-size zq3 run: 600 s under -race; runs without -race (HFS_RACE_FULL=1 forces it) |
| internal/nfsfront | TestNFS11F1Evidence | budget_exhaustion_test.go:153: evidence run for finding NFS11-F1 (about a minute); set HFS_NFS11_F1_EVIDENCE=1 |
| internal/nfsfront | TestCrashChild | crash_test.go:59: crash child: run only by the crash tests |
| internal/nfsfront | TestReuseReopenTime | reuse_test.go:92: evidence run (about a minute); set HFS_S5_REOPEN=1 |
| internal/storage/storagecrash | TestCrashChild | child_test.go:175: crash child: run only by the harness |

## Packages not run

Not run although they have tests: none.

No test files, so only built and vetted:

- cmd/hfs-behavior
- cmd/hfs-controlled-runtime
- cmd/hfs-fence
- cmd/hfs-lab
- cmd/hfs-retained9p-operator
- cmd/hfs-runtime-prep
- cmd/hfs-smoke-driver
- cmd/homelabfs
- internal
- internal/csidriver/fakehost
- internal/csidriver/walk
- internal/emergency/hostreg/hostregtest
- internal/journal
- internal/nfsfront/nfsdev
- internal/replication
