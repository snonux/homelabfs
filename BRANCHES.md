# Branches until 2026-12-27

Every branch of HomelabFS at the handover to the cloud. The branches themselves are deleted, except those
that `docs/Handoff-state.md` lists as worth retaining. Nothing is lost: the commit is on `main`, or it is a
parent in the history of the branch `archive/branches-20261227`.

Read a file that an old note names, such as "REVIEW-cc5.md on cc5-review-1":
`git fetch origin archive/branches-20261227`, find the name below, then `git show COMMIT:REVIEW-cc5.md`.
Bring a branch back: `git branch NAME COMMIT`.

| Branch | Commit | Date | On main | Last subject |
|---|---|---|---|---|
| (no branch) 1508df89 | 1508df89e4ffe8c3554691e2061e18de533a8824 | 2026-12-26 | no | 8m5 red check only: run exclusive create crash probes on unchanged main |
| (no branch) 1ea15887 | 1ea158876e9ac449c12f9e43a0cec18baa539ba2 | 2026-12-27 | no | Hand the project over to a cloud environment: tasks, checks and VMs in the repository |
| (no branch) 4160a3f0 | 4160a3f078ad71b6cfa33117b2746b28ed50dc4a | 2026-12-26 | no | WORK ONLY, never for a merge: the commands of a session that hung, to be played back (mc5, the pair M1 to M8) |
| (no branch) 51114398 | 511143984e3e5c6257f813932f69b2f221a8df90 | 2026-12-23 | no | tmp |
| (no branch) 805cec1e | 805cec1e521241b7e25d999aad349d9004b2ef70 | 2026-12-26 | no | TRIAL ONLY, not for a merge: metrics writes to the jail's own path, not through its link |
| (no branch) ff6c6e8e | ff6c6e8e39547085d16463396d4d27cb762068a2 | 2026-12-26 | no | 8m5: the sheet names all trials |
| 005-review-1 | 1fa12f7facd7af79fd82bd26b777a0a21220146a | 2026-12-18 | no | 005 review round 2: PASS |
| 055-review-1 | f53358c7c18545dadba6db786420a840bbbeee4a | 2026-12-17 | no | 055-review-1: review of task 055 (Y2 half-formed group recovery), BLOCKED |
| 0c5-review-1 | 50e7e02f514cf8b2ba6e1ce8e60607a7bd8fd9d4 | 2026-12-23 | no | 0c5 review round 1: runs green, PASS |
| 105-review-1 | f8479a896a65d9bea72c81d7b17f7b6995c7872e | 2026-12-22 | no | 105: independent durability review of the W3 first slice, round 1 |
| 105-review-2 | 944f0821e800789deaafc2726a9c6b0fa691c32c | 2026-12-22 | no | 105: independent durability review of the W3 first slice, round 2 |
| 105-review-3 | d4e1cd56c4df562361fd5a7610e2816790a41f11 | 2026-12-22 | no | 105: independent durability review of the W3 first slice, round 3 |
| 155-review-1 | 236ec61b91c6865e7b205a5fd0d4072413428fcf | 2026-12-17 | no | 155 review round 2: PASS (B1 doc split and B2 grant wiring fixed; merge main again before landing) |
| 165-review-1 | 7eb09b295e12c5432e49348a67103e54060272b8 | 2026-12-17 | no | 165: review round 1 of 7z4 (NFS4 round-4 follow-ups): PASS |
| 1d5-review-1 | 9842a5c0eeacbec108c26184776bcaad2409e325 | 2026-12-23 | no | Review 1d5: PASS on exclusivity; A without B is safe but stops writers |
| 1d5-review-tests | 60d763ad0d16a78b3ac3bf9c65268c20e679fc51 | 2026-12-23 | no | 1d5: tests of the review, for the author to take over |
| 205-native-suite | b018fdff1b32cff1e8a86c0115a4a491ddb1faa6 | 2026-12-23 | no | 205 step 2, INCOMPLETE: native suite window 1, tool, driver and rehearsal |
| 255-review-1 | 605221b43eb187092d1bd3f8dbfb7ee8d593566a | 2026-12-18 | no | 255 review round 2: PASS (install generation binds V1; ABA variations hold) |
| 265-review-1 | 8d737e61363ae753b619f6fbf4a3583413b05503 | 2026-12-18 | no | 265 review round 2: PASS |
| 2c5-remove-when-full | f6cca0e952bb640fa169b7bbabf8e8ede9266185 | 2026-12-23 | no | 2c5: make the B1 test independent of the host's speed |
| 2c5-review-1 | b17666edbd57efcc9acb68a806783b3083596adc | 2026-12-23 | no | 2c5 review: rounds 1 and 2, BLOCKED on a doc sentence and an annotation |
| 2c5-review-2 | 945e91515d9eebabbd04a0c10a1828f91277334e | 2026-12-23 | no | 2c5-merge review, round 3: PASS |
| 2d5-review-1 | a619b6829266536c94ef738f23b9a40c82dc1fac | 2026-12-23 | no | 2d5: independent durability review of the parent sync, PASS with conditions |
| 355-review-1 | be60221551b0d3815fcef2cc9a19cabe651f69b7 | 2026-12-18 | no | 355 review round 2: PASS |
| 365-review-1 | 55da78f7abe526ba89823f1da528229d7bdb44a0 | 2026-12-18 | no | 365: review round 1 (PASS) |
| 3d5-review-1 | 9acb44e3a9de178c66e12a5b042ddbdb8f4fca6c | 2026-12-23 | no | Review of 3d5, round 1: PASS |
| 455-review-1 | a6afb7309994d53f36f6c2586b651c9c1f61ca10 | 2026-12-17 | no | 455 review round 1: BLOCKED on TestAdmission false pass; GO evidence holds |
| 465-review-1 | dfd398090cafe8cc6b42bb7f1a27e05f577afce3 | 2026-12-18 | no | 465-review-1: round 1 review of task 465 (PASS) |
| 4d5-review-1 | a448db4dd35eb91b29def40913cb273c7a61a595 | 2026-12-23 | no | 4d5: independent durability review, PASS |
| 4m5-replica-resync | 3b60d0d81ed2a610054b12d4a82a7ff0efc8de00 | 2026-12-26 | yes | 4m5: drive replica checkpoint resync so B's pin can end |
| 4m5-resync-review | e962018de8e389780f5d1a5772ff91fd895e7033 | 2026-12-26 | no | Review of 4m5: tests that a replica cannot fetch a checkpoint on bulk |
| 555-review-1 | 31aa6e709cfd61ce1022d3139bea02f5c14326e7 | 2026-12-17 | no | 555: review round 1 (PASS, no blocking findings) |
| 565-review-1 | c148cff30f1b47a093ec48ee260a64abb91542f2 | 2026-12-17 | no | 565 review round 1: PASS |
| 655-review-1 | f6807150e2f550f8018ff88b6bf6450c68df8315 | 2026-12-17 | no | 655 review round 2: PASS |
| 665-review-1 | 9910e2a01291d46f9a8506f79e50bd46e46336b9 | 2026-12-17 | no | 665-review-1: round 2 (PASS) |
| 735-r38-candidate | 2b3b959b3bbad38b4c9469038eeddc4d2108d4c2 | 2026-12-15 | yes | 735: gitleaksignore the two r38 reuse.json sha256 false positives |
| 755-review-1 | 770a6dff59289392a8f49681f3d48a702230791e | 2026-12-17 | no | Review round 4 for task 755: BLOCKED (Takeover.md over the byte limit after merging main) |
| 765-review-1 | 91cba5c813ec4cd832baa58349cf92b08377fef4 | 2026-12-17 | no | 765 review round 1: PASS |
| 7b5-facts-fix | af2b00ea18bb51047f7ebecfa8adf1c492318fc2 | 2026-12-23 | yes | 7b5: the fence exercise passed on f3 (r2), with its evidence |
| 7b5-review-1 | 5b4e10da5e309f3588e98306695d39c9a1ec28ba | 2026-12-22 | no | Review 7b5: correct one word in N9 |
| 7b5-review-2 | d6737dbacc59c9861a4b60618080d5f61aee3576 | 2026-12-22 | no | Review 7b5 round 2: reproduction scripts (drop at merge) |
| 7b5-review-3 | 5e04b6d52a55cf68ec4033d1cf32ebbbdf5c589d | 2026-12-23 | no | Review 7b5 round 3: BLOCKED on the dry run's RESULT PASS |
| 7b5-review-4 | 882952cb2aba2243a5eb901cf6cd211e5f9527ff | 2026-12-23 | no | 7b5: review round 6, PASS |
| 7c5-review-1 | cf743c67295520b423c0ef194b561c9eb64bf65d | 2026-12-23 | no | 7c5: review round 1, PASS |
| 7d5-review-1 | 36b12db8d88c916a9776fc4d832eef5df515a2c7 | 2026-12-23 | no | Review of 7d5, round 2: PASS, B1 is fixed |
| 7m5-clocks-final-review | 51fd557b40bcb25d8774b289c042dcecb15b184e | 2026-12-26 | no | 7m5 J2 final review: independent six-reading envelope tests |
| 7m5-clocks-review | fe2d5c685547bb391bd5a3d3d42b02bf93f70a5e | 2026-12-26 | no | 7m5 J2 review: independent clock-end and connection-delay tests |
| 7m5-clocks-round2-review | e01db9cbe6447ecf27173aafa71c89c97b29461b | 2026-12-26 | no | 7m5 J2 round 2: independent clock-offset review tests |
| 7m5-signal-review | 8960a6459e04e5195db79a941a5470b32d6fde37 | 2026-12-26 | no | 7m5 J2 signal review: independent tests of the kill and live CPU samples |
| 7m5-workspace-warnings | d8c7fad32fd77edcb6dd155ec5e49473aa03f128 | 2026-12-26 | yes | State how long the export fails and why startup time grows |
| 855-review-1 | 2973f4d36b63a369ffc9dafc340ba0dad2f94c35 | 2026-12-17 | no | 855-review-1: review round 3 for task 855 (NFS5), verdict PASS |
| 865-review-1 | 45622cbe6d4590a3f3f6b121a2b6f62e41c29482 | 2026-12-18 | no | 865 review round 1: PASS |
| 8b5-review-1 | 784826f6daaedced7e09c35489b7b2b6d07ab3e3 | 2026-12-22 | no | 8b5: fencing review of slice 1, round 1 (report only) |
| 8b5-review-2 | 23fc30739c3c681785d289bd47356b4abc7f5edd | 2026-12-22 | no | 8b5: fencing review of slice 1, round 2 (report only) |
| 8l5-review-1 | c711dcc5fae66c3865f6e545f70f51c76157195a | 2026-12-25 | no | review: 8l5-asks-again b01ac111: PASS with conditions; the rule that is not built |
| 8l5-review-1-tests | 5a0faeced2fdf8617ba050f453f1bda9d03baa37 | 2026-12-25 | yes | review: two frames that A never wrote in the copy that a restarted node reads |
| 8m5-told-fixture | 212a627676c656b060ac6f7f1c5b5fcba6150368 | 2026-12-26 | yes | 8m5: require positive reply ordering even on a timeout in the fixture |
| 925-review-3 | 8872e663d43c8401497ad0c7696a448c7f290277 | 2026-12-14 | no | 925 review round 3: PASS |
| 965-review-1 | 6ec5b4f97d77753afb5af72449aff06a4680a6b8 | 2026-12-18 | no | 965: review round 1 (PASS) |
| 9b5-coordinated-capture | e2e79a4a3c9ede7a13d1f335ddcbc6ccb44bae71 | 2026-12-27 | yes | 9b5: distinguish retained capture bytes from independent disk readback |
| 9b5-coordinated-hold | 87208d4e156c2465d3bb2a392ac4c231ee121c60 | 2026-12-27 | yes | Review both origins one acknowledgment before coordinated release |
| 9b5-delivered-planning | 1bd55bc35bf0ff1839c76486a161cb612608cb31 | 2026-12-26 | yes | Keep decoded commands independent of the request checked before grant |
| 9b5-delivered-write | 10a4566ef22da1a6f94983cba2d1bff1910a42d2 | 2026-12-26 | yes | Merge commit 'ccb927dc' into 9b5-delivered-write |
| 9b5-installed-planner | e1b65525bb6c959a5e49380b7ea619915b42b35d | 2026-12-26 | yes | Merge commit 'be07f7ed' into 9b5-installed-planner |
| 9b5-proof-index | d8f9a36dece7b595dd101216c09598b4be9156f0 | 2026-12-27 | no | 9d5: refresh the W1 configuration guide size in the generated index |
| 9b5-review-1 | 4391c0f586a65473a08e1a73d73735679a67494f | 2026-12-22 | no | 9b5: review round 1, PASS (drop at merge) |
| 9b5-review-2 | 335f2735bf0a65e2592c173fb1d145f403244ae8 | 2026-12-23 | no | Review 9b5 round 3: N3 at 5f493364 is closed, PASS |
| 9b5-review-tests | a33208c1c0f14d4ea486b7c90a0900da1607e952 | 2026-12-23 | yes | 9b5: tests from review round 2: session rules, damage, idle origins |
| 9b5-transition-capture | d8f8cc08557e8c30cabaf135fe521f3fd1574c33 | 2026-12-26 | yes | 9b5 review: restore an encoded continuation against matching and divergent journals |
| 9c5-code-review | 9c6fb158f5dd25ace2fe3f5fdb174afdb9fe8fc3 | 2026-12-23 | no | REVIEW-9c5-code: P1 at f65bc734, PASS |
| 9c5-code-review-tests | edb3ebfc65eedb9621b9b1d3cd0fdc3995a94c3d | 2026-12-23 | no | rc5 review: the linear C6 against the old one on hand-made and random tails |
| 9c5-design-review-1 | 48b55dcb6854021b84ca17159dea8521f821e753 | 2026-12-23 | no | 9c5 design review round 1: findings, probes P3 P5 P9, BLOCKED (B1) |
| 9c5-design-review-2 | 16e50a6f214d2543bbc15acf849032270c458269 | 2026-12-23 | no | 9c5 design review round 2: PASS |
| 9c5-reuse-local | 49d554ea0dae6728ea755ec2ff4e65552fa5874d | 2026-12-23 | yes | 9c5: the test of a trimmed journal's beginning asks the checkpoint for the floor |
| 9d5-activation-evidence | 206750f201aa53d9404939553274413f9fc5f3a8 | 2026-12-27 | yes | Exercise consumed replica intent, changed interior history and altered activation inventory |
| 9d5-client-sync | e921e12432d361b57acfb4c5e6aa18613cb6978e | 2026-12-26 | yes | 9d5: keep the previous publisher connected on loss of another origin’s cut |
| 9d5-exclusion-proof | 49ebb39bf61318f8f88060f726b14aea2faf54d1 | 2026-12-26 | yes | 9d5: document the control-root proof and mandatory confirmations |
| 9d5-first-formation | d44d72fe1873a735aef76bc2e65e6d90d8446637 | 2026-12-26 | yes | Merge commit '25ef33df' into 9d5-first-formation |
| 9d5-formation-coord | 1b3e271f9809b48a163da10ba2e6e3524524b12a | 2026-12-27 | yes | 9d5: report no installed authority when the promise floor refuses it |
| 9d5-formation-retry | db88868423ff242d67895ad5113f447b7f4360e2 | 2026-12-26 | yes | Merge commit 'fa33b57b' into 9d5-formation-retry |
| 9d5-formed-restart | 01b95d7625fe202f31283233a3d35a4687964e8f | 2026-12-26 | yes | Merge commit '70b3bffe' into 9d5-formed-restart |
| 9d5-launch-order | 18a537a4a01bdf76e7f655586a15a1065b794be4 | 2026-12-26 | yes | 9d5: document the limits of local order after matching history loss |
| 9d5-limit-queue | 1056a5aca47719d3047b1284c1f1fef1a0041c24 | 2026-12-26 | yes | 9d5: register the room wait under SequencerGate and prove a stop takes priority |
| 9d5-m1-boot | 407af64e61812065c855ffdac6edab1781412bbd | 2026-12-27 | yes | 9d5 build one disposable first authority from three local daemon launches |
| 9d5-m1-carrier | 1523aa1f8d35ddb7dd0e5dea050d2d5670f5a1d0 | 2026-12-27 | yes | 9d5 Carry the lab profile on the first READY A–C session and refuse replacement |
| 9d5-m1-driver | 17dc2418077d79dd31b5f00b8458a063c96180a0 | 2026-12-27 | yes | 9d5 add disposable loopback M1 client with explicit per-reply observation |
| 9d5-m1-front | edc32a6989959e17fd6ca66ec21675b5dd8e4a89 | 2026-12-27 | yes | nfsfront: add the closed M1 object RPC subset (9d5) |
| 9d5-m1-observe | 251413aef0c750ece980058c134c6d104650445f | 2026-12-27 | yes | nfsfront: gate opt-in M1 lab RPCs on explicit receipt and observation |
| 9d5-m1-origin | 693822bed96396054d89b45a047240283021e2d8 | 2026-12-27 | yes | 9d5 Bind both lab frontends to numbered C operations and observed durable RPCs |
| 9d5-m1-plan | 71e9a7eb643c1110e70978d867ceab299fe0ef4d | 2026-12-27 | yes | 9d5 Refresh client design index size after the M1 plan |
| 9d5-m1-wire | cd649e44285305456ea22c7f916cd6b66d451f09 | 2026-12-27 | yes | 9d5 bind M1 frontend calls, replies and observation on a distinct normal session feature |
| 9d5-ordered-absent | d5359af2decebb525066a27b2705cc4419612eb1 | 2026-12-27 | yes | Review ordered rejoin with the partner gone before C publishes |
| 9d5-ordered-continuation | 9b179d38ceaec8d91e5563af6778678ccff743d1 | 2026-12-27 | yes | Merge commit '1b3e271f' into 9d5-ordered-continuation |
| 9d5-ordered-draining | 12902dc2647dd7600b4a080597f9d6f1967252b2 | 2026-12-27 | yes | Exercise one sequencer redial, shared deadline, changed launches and lost STATUS replies |
| 9d5-ordered-grant | bfcfdaf8299c9fb60d1c7d208bf5d4bceb7cca66 | 2026-12-27 | yes | 9d5: check the formation fixture closes its root successfully |
| 9d5-ordered-proof-notes | 3624d005f7dbd40564051034ea475b1f97c16974 | 2026-12-27 | yes | 9d5: document the first ordered replica rejoin and the limits of the socket proof |
| 9d5-ordered-published | f0ffd90328ec67219dd1d9795244e3d8afa06d6a | 2026-12-27 | yes | 9d5: keep the acknowledgment test on the renamed exclusion field |
| 9d5-ordered-read | e83e1c74d45e27ae8f8715abe2e884c1cc46867d | 2026-12-27 | yes | 9d5: check both ends admit the successor and bind the minimum to slot two |
| 9d5-ordered-requests | c75c120d3ad5698c84be52e0415e4c2ecf92631a | 2026-12-26 | yes | Merge commit 'cb84e5ff' into 9d5-ordered-requests |
| 9d5-ordered-scope | d126e158e6b2445876b0500e90495f31947ef5e0 | 2026-12-26 | yes | Merge commit 'a7dcdb8b' into 9d5-ordered-scope |
| 9d5-ordered-write | aa4c8960224dbaedb2e7a95435d6be3ccdc17296 | 2026-12-27 | yes | Review ordered writes at the exact space threshold, across refusals and in the successor journals |
| 9d5-partner-history | 168ca369475896deaa125fe90feb94bfe70abc55 | 2026-12-27 | yes | Review exact partner fragment and receipt binding with independent histories |
| 9d5-partner-inventory | 788a83c26cf3d9de9b9eee1ccad71ec34eeb1b44 | 2026-12-27 | yes | 9d5 inventory all five uses of the partner stream in the restart proof |
| 9d5-partner-seal | fa818307e033ecf9c02053d782f0e625fe87b75c | 2026-12-27 | yes | Merge commit '4c4cf5e2' into 9d5-partner-seal |
| 9d5-plan-readback | bc1eb288d94f34ed63b312fffb4e42906c1e724e | 2026-12-27 | yes | Review readback after cached install intent, replacement and sync faults |
| 9d5-plan-retry | ea42e4777b9262f56e9ec4935b6a7bda6e7bcdb4 | 2026-12-26 | yes | 9d5 review: confirm all three fresh disks before exercising the dispatch queue |
| 9d5-postscan | 3a9f3123243a1df74714523a6239164d2f9c3dbd | 2026-12-27 | yes | Merge commit '788a83c2' into merge/rejoin106 |
| 9d5-published-install | 38c84d4b780e059ca157d7ccbd6ef0e32813a0ac | 2026-12-26 | yes | Merge commit 'ae6990d5' into 9d5-published-install |
| 9d5-published-seal | 81c70b60a91fa1dbf48955a375d2640f6376747d | 2026-12-26 | yes | Merge commit 'f045ed54' into 9d5-published-seal |
| 9d5-readdir | 16bed259fe436a69e32a6068c058988cecc454be | 2026-12-26 | yes | 9d5: serve READDIR with kind and revision on the client path |
| 9d5-real-seal-plan | dbfce66e952b63050ad9b641a9b46837dda5c039 | 2026-12-26 | yes | Bind the successor restart plan to the actual synced journal seal after two client writes |
| 9d5-rejoin-notes | a434a1d451825055f8fa3c6e20ce7eff55fd309b | 2026-12-27 | yes | 9d5 and 9b5 document the limits of ordered restart and coordinated barrier tests |
| 9d5-reply-timeout | 93fff657963b010548a29180f0c0f8fea053ea34 | 2026-12-26 | no | 9d5: include the optional wait bound in the client outcome summary |
| 9d5-request-ids | 974ea256cb17ca8688d5eaa32f0b3a9e0a4f3e8c | 2026-12-26 | yes | 9d5: confine numbered history to one unretired install and document retry limits |
| 9d5-restart-coverage | 392c0e2216eb9367e3e8870c06a4022e0778dde0 | 2026-12-26 | no | Merge 9d5 retained acceptance checks with independent volume and evidence-priority tests |
| 9d5-restart-intent | 2acd4c5997707ef8f53e1f3bbba09239a995b888 | 2026-12-26 | yes | 9d5 review: use the ordinary loopback listener after the first launch |
| 9d5-restart-scan | e04a8605dbbe76c74d74168cef0076baa7f57d8f | 2026-12-26 | yes | 9d5: state the immutable history requirement and scan limits |
| 9d5-restart-sync | 3579d743ce3bb38b9d2e54d9131366eb5c5cd493 | 2026-12-26 | yes | Specify durability and repeat inventory between inspection and submission |
| 9d5-review-1 | 51a058687a5710a70340f0780efa850187e58e67 | 2026-12-23 | no | Review of 9d5, round 2: pass with one condition |
| 9d5-review-2a | 149f4959d2ba6dd887a64b50b262c5e0fff552d3 | 2026-12-23 | no | Review of 9d5 slice 2a: pass with conditions |
| 9d5-review-6a | ce2762f4694facf4451d7be99e4567cbbc5b911a | 2026-12-23 | no | Review of 9d5 slice 6a, round 2: pass with conditions |
| 9d5-review-6a-tests | 141dde9d0958109fd32f2e016c862d7eefd292e7 | 2026-12-23 | yes | 9d5 slice 6a review, round 2: tests for the word that a node looked |
| 9d5-review-6b | 33409fbcc4b484a2167bca3074c2609c7c58b07e | 2026-12-24 | no | 9d5 slice 6b: independent review, PASS |
| 9d5-review-6b-tests | 378d5786dde5119026908dfd4b395a915bcdee07 | 2026-12-24 | yes | 9d5 slice 6b: tests of the independent review |
| 9d5-review-6c | 077b7e7d82fe9c60e0c68880d4053785204998c4 | 2026-12-24 | no | Review of 9d5 slice 6c6: PASS |
| 9d5-review-6c-tests | 5f70262ccfe6d3b8e2fc75302d2cffb72b4382e8 | 2026-12-24 | yes | 9d5 slice 6c0: tests of the second look |
| 9d5-review-6c1-tests | fa34e09b7c7042dbadd996c1a13fdb461adf6462 | 2026-12-24 | yes | 9d5 slice 6c1: the review's replay waits for the lost envelope |
| 9d5-review-6c2-tests | c2d42d271f8a9a72520d2a24ec49ed951e5f2b1a | 2026-12-24 | yes | 9d5 slice 6c2: tests of the independent review |
| 9d5-review-6c3-tests | 1bfd033831a231337e3a3291b7061b6a6e820774 | 2026-12-24 | no | Review tests for 9d5 slice 6c3: the permanent ledger |
| 9d5-review-6c4-tests | 6a3f9d5e69e2f9eb76a17abba62a865aad2fbf21 | 2026-12-24 | yes | 9d5 6c4: the review's tests |
| 9d5-review-6c5-design-tests | 0e0c9928d6610e0870e766c67141c919ce245e61 | 2026-12-24 | yes | 9d5 6c5 design: the review's tests |
| 9d5-review-6c5a-tests | 2f269c96ad8c15ec61f7ed5ad520bcb3b83e4535 | 2026-12-24 | yes | 9d5 6c4b and 6c5a: the review's tests |
| 9d5-review-6c5b | 7db801c8784275e3ce99b030abf49d593279df7c | 2026-12-24 | no | Review of 9d5 slice 6c5b: PASS with conditions |
| 9d5-review-6c5b-45 | dd0e6a3b8527b1abfc9ae8a11b80e942ae8a64bd | 2026-12-24 | no | Second look at 9d5 slice 6c5b, conditions 4 and 5: merge and proposal PASS with conditions |
| 9d5-review-6c5b-45-look-tests | 6c242d5c8698211d20bad5b6d5cc5122e698eb04 | 2026-12-24 | yes | Review tests, second look at 9d5 slice 6c5b, conditions 4 and 5 |
| 9d5-review-6c5b-45-look-tests-main | 6f1fe5a3a38cf4de42ab6b8467d569115c7d0c38 | 2026-12-24 | yes | Review tests on a trial merge with main: the end of a loss beside the journal repair |
| 9d5-review-6c5b-45-tests | 244b7fb0c02e2c74a8ec2d5177c423de3bf6a38d | 2026-12-24 | yes | Review tests for 9d5 slice 6c5b, conditions 4 and 5 |
| 9d5-review-6c5b-6 | fd719765d4f0c16984f33642a279474cf67a6fd9 | 2026-12-24 | no | review: 9d5-6c5b-6, condition 6 and F2: PASS with conditions |
| 9d5-review-6c5c-tests | 35548ce48cc9810e0a3a4a8728f9de15994b827d | 2026-12-24 | yes | 9d5 6c5c: the review's tests |
| 9d5-review-6c5c2-tests | 32f3cfa22352bdfa04419625a4e5a904dbd456d1 | 2026-12-24 | yes | 9d5 6c5c2: drop a review test that no producer can reach |
| 9d5-review-6c5d-tests | 668158fd3000f81a451645428b4fbc4bc160c213 | 2026-12-24 | yes | Review tests of 9d5 slice 6c5d |
| 9d5-review-6c5e-tests | b6a27ca2c20fc4d2edbca0c24185439a8ee95f40 | 2026-12-24 | yes | Review tests of 9d5 slice 6c5e |
| 9d5-review-6c6-tests | cf4b79df6b09b2b81ea9788d36bd551a01352f54 | 2026-12-24 | yes | 9d5 6c6 review: attacks on images without old receipts |
| 9d5-review-6c7 | 789616f8e0041f0a4f901b7d24be9904ccedfdd6 | 2026-12-24 | no | Review of 9d5 slice 6c7: PASS |
| 9d5-review-later | 2ec3890d2ac33587394aea1b9d818f305d668f57 | 2026-12-24 | no | Review of 9d5-later-answer: PASS with conditions |
| 9d5-review-tests | 6aa24e7727a73a82eb912bcbedd816782059fb7e | 2026-12-23 | no | 9d5 review: test for a session that closes during another node's step (R1) |
| 9d5-review-tests-2a | e559ebf80049864ee7855b764abcecfd0dcbed61 | 2026-12-23 | no | 9d5 slice 2a review: tests for two losses, a loss during the return and the bound of a wait |
| 9d5-review-u1-tests | fd3a62e1f142e740173ce565c83c1fed4516bc41 | 2026-12-24 | yes | 9d5 U1: independent review tests for a copy whose last frame was cut |
| 9d5-review-u1b-tests | 293cbf6dfc469b85de52b28ca582bc2a30ead64f | 2026-12-24 | yes | 9d5 U1b: independent review tests for a copy whose last seal was cut |
| 9d5-review-way1 | fe9e4fbacab49c4a93aca1ca61af9ec826113c0b | 2026-12-24 | no | Last look at way 1 (1f737d05): PASS with conditions, finding 9 |
| 9d5-review-way1-last-tests | 721e2eed27283c418d11147b9168d1762f22e98a | 2026-12-24 | yes | Last look at way 1: a trimmed origin, an earlier repair, and what waits for the closure store |
| 9d5-review-way1-look-tests | ac4b0bdd0e0d4a7d11789ef050817e882fdba171 | 2026-12-24 | yes | Second look at way 1: attacks on the witness, the origin's own disk, the doubt and its cost |
| 9d5-review-way1-tests | cfacb7b9facdcad24118620e54e76ca69b80519c | 2026-12-24 | yes | Review tests of way 1: five attacks on the note of a loss, and one on the store |
| 9d5-seal-reply | aae6274960379b30f759382de68a05130c4ca9d7 | 2026-12-26 | yes | Include independent checks on first seal replay and refusal |
| 9d5-serial-seal | 7f62f8ab619c8bd0b3d10c76870fbe80b03a65bd | 2026-12-26 | yes | Document continuous first seal limits and when its decision takes effect |
| 9d5-session-exclusion | 9e360dd285cee07c873544039008f3ebf81ffae1 | 2026-12-26 | yes | Wait for A to see its partner READY before checking its own origin |
| 9d5-session-install | fe92314ad15d2ddb690dff3596662a9c37fe7b9b | 2026-12-26 | yes | Merge branch '9d5-session-exclusion' into 9d5-session-install |
| 9d5-stream-inventory | ad07f4d65e3ed2d9c96ce8748d933be282eed47b | 2026-12-26 | yes | 9d5: keep the inventory authority digest from STARTING through discovery |
| 9d5-sync-wire | 80eedab071c5f21e148c8d0bd305a3a299ac8969 | 2026-12-26 | no | 9d5 Sync: document live controls and check declared roles and stale epochs |
| 9d5-witness-explain | 706d252f10e133759d59f816869104159cdd4514 | 2026-12-26 | no | 9d5 diagnostic: compare the full checkpoint with its last baseline in isolation |
| 9d5-witness-fixture | aacdd320691f64cafde27bf7560aa82976fe1c45 | 2026-12-26 | yes | 9d5: finish each due publication before scanning the stopped checkpoint fixture |
| a55-r3fix-review-1 | 111a4d199058f62c09ae78eaf4e4d5ca684b2fb2 | 2026-12-18 | no | a55: review round 1 (PASS, no blocking findings) |
| a55-r6-undo | 32d26faef4fb1c69c717156d6d3c4ef67676689a | 2026-12-19 | yes | a55 r6-undo round 3: undo-w3 applied per review item 5, PASS |
| a55-r7 | c83986a66c77b54709a1e6099afe4fd07da972a3 | 2026-12-22 | yes | a55 fill r7: blocked by f3's pf rules, never run |
| a55-r7-fill | 2f622b62f5ac11993363266ebb1a837bd639ed8a | 2026-12-19 | yes | a55: merge the undo-w3 evidence for r6 (dry runs and the apply) |
| a55-r7-review-1 | 1447e2496bc8e109c5b268bbad7b23d766151122 | 2026-12-22 | no | a55: review of fill r7: correct where uniq is used (N8) |
| a55-r7-review-2 | 439ed531ab9b4c6fc5ddd44782fca217d55e618c | 2026-12-22 | no | Review round 2 for a55 fill r7: BLOCKED, f3's pf drops the private network |
| a55-r8 | 9821ed9c94ff543f9691fbd2381d0a4147f572a1 | 2026-12-23 | yes | Merge main (progress report) into a55-r8 |
| a55-r8 | d874b52eceac6702b1638f2da212868bc2b18103 | 2026-12-23 | yes | a55 r8: W8 passed, three mount profiles |
| a55-r8-review-1 | d3a2d3c82ee95d337e8800dee71c8c8d99f2b16c | 2026-12-22 | no | Review of a55 fill r8: BLOCKED, pflog0 is in every VNET jail on f3 |
| a55-r8-review-2 | 7e1cd723f3276853b10fd1930a8599239b44803a | 2026-12-22 | no | Review round 2 of a55 fill r8: PASS, B4 fixed, four notes |
| a55-r8-review-3 | df8023ac142721112b896554f0b1f3df5916bb7f | 2026-12-22 | no | Review round 3 of a55 fill r8: PASS, the window may run |
| a55-review-1 | 47def39dbd30b2feb9ad5baba9b824843b6b62c8 | 2026-12-19 | no | a55: review of the undo-w3 dry run, round 2 (PASS, apply in a sub-folder) |
| a55-w0-fill | f3cbbdd76d104586af3c64f21893074c6e840644 | 2026-12-18 | yes | a55: NFS7 window W0 fill (nfs7-20261218-r1): read-only facts, STOP |
| a55-w0-fill-r2 | 75d44a6fa76c37ef3ae668c7fac090a05001b36e | 2026-12-18 | yes | a55: W0 fill r2 (nfs7-20261218-r2): STOP on f2 down and B4 |
| a55-w0-fill-r3 | db9f8fa613902a37ad6f6e623225f16acb68c187 | 2026-12-18 | yes | a55: NFS7 window r3: W1-W3 applied, STOP at W4's dry run, rolled back |
| a55-w0-fill-r4 | 88b4970741b13f62660f61889aa0f57aad05b08c | 2026-12-18 | yes | a55: W0 fill r4 (nfs7-20261218-r4): STOP on r3's keep directory |
| a55-w0-fill-r5 | 80de9df5c6ae32bea13584a2fbcb4b9e267f888a | 2026-12-18 | yes | a55: NFS7 window r5: W1-W5b applied, STOP after W5b, rollback |
| a55b-review-1 | 53b32936bd3170663003995b4c8adf81d184da47 | 2026-12-18 | no | a55b review round 6: BLOCKED (W8 dry run skips the check of the staged homelabfs W4 left) |
| a55b5-review | a89de6da9ecb8e027274e1363f1f0d0cd4c983c1 | 2026-12-18 | no | a55 B5 review round 7 re-check: PASS (three blockers fixed in 7b3f1e44) |
| a55p2-review-1 | e67f78304f9ea53baa75e1fdb02731e4ef2c3702 | 2026-12-18 | no | a55p2 review round 3: PASS |
| a55p3-review-1 | dd33fded4f1ee67ef31717791c080683236e4fef | 2026-12-18 | no | a55p3 review round 2: PASS (round-1 notes 1-6 verified) |
| a55r5-review-1 | 34ae461acef05ab5e0729f3b990ecb69936d6d28 | 2026-12-18 | no | a55 fill r5 review round 1: PASS |
| a65-review-1 | d8025a671efe99d6880bf8ae800d6d189a17c6fb | 2026-12-18 | no | a65: review round 1 (PASS) |
| ab5-backup-release | 38472c8d336c6db3d6af9e1d50951f64fcdfc4e9 | 2026-12-22 | no | ab5: report (drop at merge) |
| ab5-review-1 | a773674669faf6f5bd4e5770d818e3cca6b24348 | 2026-12-22 | no | review ab5 round 1: BLOCKED on two findings |
| ab5-review-2 | dca9548bd435dbb94f5ca4ee9298a8f69af2b7ae | 2026-12-23 | no | ab5: durability review round 2, PASS |
| ad5-local-ask | f410c3afb485e269acab29478ec5c2bbbd5a4959 | 2026-12-26 | yes | Exercise a held node asking its own D3 door through the takeover requester |
| ad5-review-design | 4714ee5507737ec60f15e9a30a3fb5c5f8b693e1 | 2026-12-24 | no | Review of the takeover design (ad5): PASS with conditions |
| ad5-review-origintxn | 4c35b86271bf7c04a3f9555b7a2cd3917aeb746f | 2026-12-24 | no | Last look at ad5-origintxn d3469265: PASS with conditions, finding 5 |
| ad5-review-origintxn-last-tests | 8174075036fe0bd9830d5882364a5237c96f0054 | 2026-12-24 | yes | My two broad tests run their scenarios side by side |
| ad5-review-origintxn-tests | 7a2d3e64a00fc4303022979881cc159c874a13b5 | 2026-12-24 | yes | Review of ad5-origintxn: attacks with disks made by survey.Seal |
| ad5-review-promise-sync | 93fde3ed7b100b4ab25290c15c2c83a0e0bff220 | 2026-12-24 | no | Review of ad5-promise-sync: the emergency journal's witness |
| ad5-review-promise-sync-tests | 89f512827d7c038b2a7c3069ff74a9aec9ece11d | 2026-12-24 | no | Review tests of ad5-promise-sync: missed places, refused starts |
| ad5-review-t1 | a1d002043ab0e469b9e2a108fda64fa20bd30ba6 | 2026-12-24 | no | Review of ad5 T1, the watch on etcd: PASS with conditions |
| ad5-review-t1-tests | c7733c3f91cb994ffc0de17c498b62d50acc7fc6 | 2026-12-24 | yes | Review tests of ad5 T1: one watch for all rounds, and lint |
| ad5-review-t1-tests-9d5 | 0a230f6ca11b626b41e574f28a840da435238675 | 2026-12-24 | no | Trial merge of ad5-etcd-watch with 9d5-6c5b-45, and the largest replication-lag reply |
| ad5-review-t2 | b40576ce2415e7aa2772f45da6310a12fc8781ba | 2026-12-24 | no | review: ad5 T2, quoted links as text |
| ad5-review-t4 | fe31f74536dca5897b013a47160382680614ed0f | 2026-12-24 | no | Review of ad5 T4: Select against every admitted disk |
| ad5-review-t4-tests | 0816408090ee7e52fb2c4f176f64ed3ec93c2147 | 2026-12-24 | yes | Tests of the independent review of ad5 T4 |
| ad5-review-t5 | bcdae1a83574a0c6f5b0e17f5ab33fc40ba2d3d6 | 2026-12-24 | no | Review of ad5-t5 0ff49408: PASS with conditions |
| ad5-review-t5-2 | 9df4f900e8d2406281aa5366a50d1940e3a7b10e | 2026-12-25 | no | Review of ad5-t6-3: PASS with conditions, the start of a held node |
| ad5-review-t5-2-tests | e1b087096211c4380acd1db6bece36878601b4e9 | 2026-12-24 | yes | Review tests of ad5-t5, second round: lint |
| ad5-review-t5-3-tests | ca4aff7c363353e365abc466b3cff5751954361c | 2026-12-24 | yes | Review tests of ad5-t5-cures: Close on a low revision |
| ad5-review-t5-tests | a26d5ff0883338d6dcf80012351f45bd5ef3aa7d | 2026-12-24 | yes | Review tests for ad5-t5: two writers, a copy put back, refusals, newer files |
| ad5-review-t6 | 34cb129ebdd6c02a9284c324a8dae6b9b252f0e4 | 2026-12-25 | no | Review of ad5 T6 6i-3 (865110e5): part 18, PASS with C79 to C81 |
| ad5-review-t6-2-tests | 192394ff871c11bfec0c49d1bcaeb5f3e3f1c3c5 | 2026-12-25 | yes | Review tests of ad5-t6-2: lint |
| ad5-review-t6-3-tests | af16514f5ea05c0340e8c80917d5d4b9f845c46d | 2026-12-25 | yes | Review tests of ad5-t6-3: any error as a detail, each pair of a refusal |
| ad5-review-t6-5-tests | 8fc772249b212b39c88a9b0b3b11d37be8ea9031 | 2026-12-25 | yes | ad5 T6 step 5: tests of the independent review |
| ad5-review-t6-6a-tests | dad6ac8af206af49ff43ba1205bc6f7b3e34ae9d | 2026-12-25 | yes | Review of T6 slice 6a: tests of an attacker (ad5) Damage of every bit and length, leftovers, strange stores, i |
| ad5-review-t6-6b-tests | 25b661843cde613023d2ddcf255a1176670f5ad5 | 2026-12-25 | yes | Review tests of T6 slice 6b: the name of the report |
| ad5-review-t6-6h-tests | 85edece466df8445c97ad9fee9e4042ce63c19db | 2026-12-25 | yes | A hung status takes the admin socket, an uncertain answer, a controller that asks (review of ad5 T6 6h) |
| ad5-review-t6-6i-4 | cb3a1b2b6514a7c06b6949012be75c8f71145c24 | 2026-12-25 | no | Review of ad5 T6 6i-4 (be944be7): part 19, PASS with C82 to C85 |
| ad5-review-t6-6i-4-tests | 0e1ed40be01a5dbdc129587737b56e157d5652d5 | 2026-12-25 | no | Review tests of 6i-4: the session at the node, over a fake and a real carrier |
| ad5-review-t6-6i-5a | 8cda6baabc4305f0d21245166831208f02cc347c | 2026-12-25 | no | Review of ad5 T6 6i-5a (e47d4a66): part 20, PASS with C86 |
| ad5-review-t6-6i-5a-tests | e59f3bca1428796941c436977bcc5d1e748db863 | 2026-12-25 | yes | Review tests of slice 6i-5a: one set of rights, and the exchange at an install (ad5 T6) |
| ad5-review-t6-6i-5b | e93f052b6fe281b3bd980e2fcacdedbb1b1644b4 | 2026-12-25 | no | Review of ad5 T6 6i-5b (b23b29d9): part 21, PASS with C87 |
| ad5-review-t6-6i-5b-tests | 6df11902eea20af9abd7dc74d206ee695d00db82 | 2026-12-25 | yes | D4 is not answered while work of a role hangs (review of ad5 T6 6i-5b) |
| ad5-review-t6-6i-6 | 8c532bee45a8cb5ac4e49dc99ce351272219878b | 2026-12-26 | no | Review of 6i-6 (ad5), part 22: PASS with one condition, C88 |
| ad5-review-t6-6i-text-tests | 4f829a565e3618c1fdf917fd820cda29b8346c25 | 2026-12-25 | yes | What the code does today where part 16 decides (review of the text of ad5 T6 6i) |
| ad5-review-t6-6j | 667f7fd91779f2e28dcdb163c432db2663904769 | 2026-12-26 | no | Review of 6j: three of the eight changes are seen by my tests, not four |
| ad5-review-t6-6j-tests | 11c8492b9cae4e3f15f575ee7d889804db168f2d | 2026-12-26 | yes | Review test of 6j: a second SIGTERM may come behind the end |
| ad5-review-t6-before-tests | de0608ad56216a93acddfec02bb4f4bc86b70ebe | 2026-12-24 | yes | Review tests of ad5-t6-before: etcd's replies, the kept revision, a refused attempt |
| ad5-review-t6-tests | 02a28f83ff221cce51a7610d6e0f5e4014928ebe | 2026-12-25 | yes | Review tests of a stopped session, C26 and the takeover session (ad5) |
| ad5-self-review | 6194c701e5cdbb7ae3bed892e3f1d1c5f763bb2b | 2026-12-26 | no | ad5 review: attacks on AskSelf, the local takeover door (T6 step 7) |
| ad5-t5-steps-draft | dab0caf16bb77778870966500c9cd1b3b7141dd1 | 2026-12-24 | no | WIP draft: the four steps D3, D4, C1 and C2 (T5, second half) |
| ad5-t6-self | 058643ca9cf1b580835fa7511a6a61aef1f3c699 | 2026-12-26 | yes | ad5: a controller can ask its own node through the same door (T6 step 7) |
| astra-8m5-excl | 10ba2d00a97bc88e2de4a12b3c47005dd8ad6b16 | 2026-12-26 | yes | Merge 8m5 exclusive CREATE and verifier in one frame (8c5aadf8) |
| b55-fill | ff060209ff32f54c848bba119ee31595ecc352b2 | 2026-12-23 | yes | b55: the fill of the guest gate names the commit and the hash of its build |
| b55-fill-review-1 | f1ba0144273003106cf6db066d87790dda9e1732 | 2026-12-23 | no | b55: review 1 of the guest gate's fill, BLOCKED by three findings |
| b55-fill-review-2 | 47eb7942a2c49de5178f6236391254607cdcc43b | 2026-12-23 | no | b55: review of the guest gate's fill, round 2: PASS if a fourth rehearsal passes |
| b55-stack | 6eb3e3651b54aa0f747a973897850fd6776f4139 | 2026-12-23 | no | 2c5: do not share a file's release list with the planned reclaim |
| b5fix | e95c3a1d150eea555b7a461ed1bc2cd6a3b13739 | 2026-12-18 | yes | a55 B5: an empty run-dirs section is not a foreign directory |
| b65-review-1 | ca3bb82f3168250eebd1754e0a93888ec2508fd8 | 2026-12-18 | no | b65: review round 1 (PASS) |
| batch-review-20261222-2 | caaba27a9d22f514b8c87a53f2730085b9109d34 | 2026-12-22 | no | Review batch 2: note that the report itself is not in the docs index |
| batch-review-20261222-3 | 57ea7acb7608f5c1890a0160801e0f352a472677 | 2026-12-22 | no | review: batch 3, 5b5 blocked, 0b5 s15 t15 6b5 pass (drop at merge) |
| batch-review-20261222-4 | 6e0022fef0c4221a5f9eaf0b9b1e506bcb7ac629 | 2026-12-22 | no | Batch review 4: ra5, eb5, 105, jb5, 8b5 (report only) |
| batch-review-5 | 83f708a48a9489233539226d24b0f024a785d1cc | 2026-12-22 | no | Batch review 5: controlledruntime passes without the race detector |
| batch-review-6 | 21d21b05d4589bb9cc8bd7ab2fa52c81ba01f34a | 2026-12-23 | no | review batch 6: 1c5, 4b5, 5c5, 6c5, j65, 3c5, 4c5, 8c5: findings |
| batch-review-7 | 0ff505c284052d4277ea039ab42de1b576b7430a | 2026-12-23 | no | review batch 7: ic5, jc5, uc5, nc5 and the last commit of 7b5: findings |
| batch-review-8 | 127dafc54ecfb62a30f15717065497831cd340a3 | 2026-12-23 | no | review batch 8: tb5, pc5, yc5, kc5, xa5, oc5, 0d5 and the direct commits |
| bb5-fix | b2b239418816d69577dc79f649c828e4e9489520 | 2026-12-23 | yes | bb5: no barrier step starts once an abort waits |
| bb5-model | 05eaf1b43727aba0331deaff972f8d6d32fe558b | 2026-12-23 | no | bb5: fault model of the durability review |
| bb5-review-1 | 4c6d7e6e0bf49f32bfa18869f22f54e6dc5d115d | 2026-12-22 | no | bb5: finish review round 1, BLOCKED on B1 and B2 (drop at merge) |
| bb5-review-2 | 33446d3bb54ffff5b67533d857c442a204d5d3db | 2026-12-22 | no | bb5: durability review round 2, blocked on B3 and B4 |
| bb5-review-3 | 1cbb1555fa865490b751b4dd3fdc70ab1ee8ed71 | 2026-12-23 | no | bb5: review round 3 covers the later abort fix |
| bb5-review-4 | a5338bc27124d098f85cf507cca980c413c5ac10 | 2026-12-23 | no | bb5: durability review round 4, pass |
| bb5-room-probe | bef7332d136785048e269fbbdb1e438232857286 | 2026-12-23 | no | bb5: probe for a snapshot record refused for lack of room |
| bc5-review-1 | 1587c91fdc933145e4c55d6dd18cc3ac197e5989 | 2026-12-23 | no | Review of bc5, round 3: PASS |
| c35-et4-bound | 48dadbce7c22fef6da33f5d4b948b9bcfe8e4bfc | 2026-12-16 | yes | c35: record the clean controlled_received rerun (cr-both-2: 33 of 33, rc 0, 2963 s) and the killed session-exi |
| c55-review-1 | d01f728396fcdcf0d3f38e81c73b045316652bff | 2026-12-17 | no | c55 review round 1: BLOCKED (3 blocking findings) |
| c65-review-1 | cfbab86a7bbb8f725d22a05e48c520c7488d271a | 2026-12-18 | no | c65 review round 1: PASS |
| canary-freeze-tests | a80ac077dff1054d0b88fbe4f6015ce3d4bb14ba | 2026-12-26 | yes | Canary watcher's test: a rest only where the timeout or the ps was cut off, in each of the two looks |
| canary-review-load | 410e8eccab0fb95b4dee0d9e6ffd10aeaa484b5a | 2026-12-26 | no | Review: the socket sites' list at f78af16f |
| canary-review-load-tests | 455bc19e79bb37fa0964c66dd8e0643fd9465d78 | 2026-12-26 | no | Test: a stopped load through to the verdict, a ps without an answer is no life |
| candidate-ib5-report | ede3dd4424e2d1605ccbf8283366d0f5ec3d1c5d | 2026-12-23 | no | Report the candidate-ib5 test run at 3c0fc83c |
| candidate-vb5-report | a9502cdc6b99a7d9a06839eb15fb0e1f41163d6a | 2026-12-23 | no | Report the candidate-vb5 test run at f481a488 |
| cc5-review-1 | 1b110e1d13a86963d19572bcd7e59e3ba203b44e | 2026-12-23 | no | cc5: review 2: PASS with guest_vm refused |
| cl5-l1 | 81f0d7976db807e0f96f753d38af36eda529f16f | 2026-12-25 | yes | cl5-l1: the texts that the check of step 1 named (T1 to T4) |
| cl5-review-1 | 1a2e5956210b56291def3706f5bd6ada004c64c0 | 2026-12-25 | no | REVIEW-cl5: the runs of part 5 |
| cl5-review-1-tests | 03662cff98c28b3c374471fde915ca80c3417565 | 2026-12-25 | yes | Review of cl5: attacks on the mark of a short journal, the emergency tools and the status |
| cl5-review-10 | 9204bb0a9179eb75b29dbcb3654ef318ab44bd47 | 2026-12-26 | no | Tenth review of cl5: slice B may be merged; three sentences of the list change |
| cl5-review-10-tests | 0432574ef451a55c13fefa53213b46eb4d6933da | 2026-12-26 | yes | Tenth review of cl5: tests of the reviewer |
| cl5-review-2-tests | 5e6b1cc8ce1b188848b625fb3e7a345311df4747 | 2026-12-25 | yes | Second review of cl5: attacks on the cure of K1 to K7 |
| cl5-review-3-tests | 14639c78f435e9b38fd88423f620fa71cf0521a2 | 2026-12-25 | yes | Third review of cl5: three histories in each part by default, eight with HFS_CL5_LONG=1 |
| cl5-review-4-tests | 26a25f5383e597a829a271dbb2935e6d3c7583b3 | 2026-12-25 | yes | Fourth review of cl5: 80 histories by default |
| cl5-review-5-tests | e50ba4ba2f36f48cb17bfac672ae7069301964ff | 2026-12-25 | yes | Fifth review of cl5: one of the two sweeps without a list only with HFS_CL5_LONG=1 |
| cl5-review-6 | 5578da098ff9c970de9430ac148415773388e289 | 2026-12-25 | no | Sixth review of cl5: part 2, the check of step 1 |
| cl5-review-6-tests | 222cfa2eac984786c84e9027a69a143e7da5769d | 2026-12-25 | yes | Sixth review of cl5: Q7, the origin's trace hides the question to the others |
| cl5-review-6b-tests | 8cd2e9bfe0ec73b71f345dbc600066535e8fe906 | 2026-12-25 | yes | Check of step 1 after the sixth review of cl5: R1, a link with a like name |
| cl5-review-7 | 96ff5bc020f739b5f26457a9988690602b912bd7 | 2026-12-26 | no | Seventh review of cl5: the report |
| cl5-review-7-tests | 9e1281f10dd40e01fffe9f1d5e87e53d2ef3a8dd | 2026-12-26 | yes | Seventh review of cl5: the test that mounts is for Linux only |
| cl5-review-8 | afe91abf33fc3754b4dd9a95d8af189328b13405 | 2026-12-26 | no | Eighth review of cl5: the report |
| cl5-review-8-tests | 747881f003700447402b8c59821d5095555f15c4 | 2026-12-26 | yes | Eighth review of cl5: the time of born behind a log replay, and on a file system that is not here |
| cl5-review-9 | c86ed806f19f8efced3521383c619cdad9cfc231 | 2026-12-26 | no | Ninth review of cl5, part 2: the note of the ends and the list of losses |
| cl5-review-9-tests | 018d94f38cc0633463151c0a44c6c9bcc2fd9f0a | 2026-12-26 | yes | Ninth review of cl5, part 2: tests of the note of the ends |
| claude/025-rehearsal-20cjuv | 2f138899b27f134e8e838ba1c45c0386552f11fe | 2026-12-14 | yes | 025: rehearsal round 2, stock-Rocky legs from the r35 pre-mortem |
| claude/125-delta-review-rw21k3 | 999f10f036300a16144dea1df4824e8ed4475f2d | 2026-12-14 | yes | 125: review round 1 fixes (status-block obligations, kernel trigger tests) |
| claude/625-pm5-p10-dryrun-0hhfgs | ce6bf7dbf786905882b7e67463107e2ce7bb33f3 | 2026-12-14 | yes | 625 review round 1: ARM stand-in records --lost-intent with no default |
| claude/725-pm4-guard-budget-4r2gdu | 80ba738c52c7b4d0d15e8dcaf05e346f6dcb1e5a | 2026-12-14 | yes | 725 review round 1: doas for the guard check; charge the T7->T9 gap |
| claude/7z4-review-round-2-ve6ojf | 9d782ef2b9ebbf5f1d9e4f0a63b195fe43ed24e0 | 2026-12-17 | no | 7z4 review round 2: BLOCKED (cut-pass test flaky under -race) |
| claude/a45-lab-tests-parallel-lsaixp | 916b51b8649195742c299594dd93ec1391a9ce8e | 2026-12-17 | no | a45: review round 1: short-bound modules run alone, phase and exit tests |
| claude/a45-review-1-052svd | 96689b4e23bc9a299bf78e314b28a132e870e3b8 | 2026-12-17 | no | a45 review round 1: BLOCKED |
| claude/a55-review-1-hah7rh | 3766d723fdd0d5b47400e5c41739fc430e819757 | 2026-12-17 | no | a55 review round 2: PASS |
| claude/authenticated-first-start-formation-qbl0s9 | b02b9f94fdf06c28fbe6bf2d70703b413c322269 | 2026-12-17 | yes | Merge remote-tracking branch 'origin/main' into claude/authenticated-first-start-formation-qbl0s9 |
| claude/commit-cost-journal-history-r16bgk | d5a2c2782223c325487bd1cc6f87c316ef455663 | 2026-12-17 | yes | f55: review round 2 - steady-load test really steady, per-segment pieces |
| claude/daemon-ack-probe-cheap-le9xvj | 0bac3a8a157dcdf597b9f27aef2b75a4db76770c | 2026-12-17 | no | r45 WIP: persistent authenticated observer channel for the phase probe (stopped by orchestrator) |
| claude/daemon-config-w1-options-h10hh9 | ebe36a052d9d05bdf5ba240840870fa7734e3d96 | 2026-12-17 | yes | 155 review round 1: record the -race run on 399e349 |
| claude/donor-send-transport-timing-788kx6 | bb0ee1a90a9cea1f0a37a000f6ad84df09cca54e | 2026-12-17 | no | q45: record transport timing for donor sends |
| claude/e25-225-payload-index-fpnw21 | 7b625badde32f0b762ea16fe630bd180e238c8bf | 2026-12-15 | yes | e25: 225 follow-ups (one payload_index order, pendingHolder stops at first holder, drop HSt) |
| claude/fb5-checkpoint-producer | d4657f357bf4432027e909c7ee868f0dbcd93f1e | 2026-12-23 | yes | fb5: the producer's tests do not depend on the speed of the machine |
| claude/group-recovery-half-formed-lvrblr | 30fd24142e4aefd262b01e888b1510ccb4d47e82 | 2026-12-17 | yes | 7z4/055 (Y2) review round 1: record the final runs |
| claude/homelab-cloud-worker-j5qgf5 | acfc5ed6ee5e971fffd45602492166b4b5e7b030 | 2026-12-22 | no | fb5: report of the first slice (drop at merge) |
| claude/homelab-fs-cloud-task-2zzin2 | 8f42432f72110dbff58be36fb2af31acc37f6aa7 | 2026-12-22 | no | q15: report of the first slice (drop at merge) |
| claude/homelab-fs-cloud-task-30b34b | 77fb0b49d6e63368d628bbf570a7b80b5a165ec8 | 2026-12-22 | no | r15: report of the first slice (drop at merge) |
| claude/homelab-fs-cloud-task-svnadz | c35cbd661c9426a4b5e4a57a8c4e9559f12e4a99 | 2026-12-22 | yes | p15: fix review 1 (hung worker, held front end, textfile mode) |
| claude/homelab-fs-cloud-worker-7bueds | 7c35e27eefa3172a922646a177e471f57830535b | 2026-12-22 | no | a55: worker report, fill r8 preparation (drop at merge) |
| claude/homelab-fs-r15-published | c61ccf8f5d792c8bb3d937fd5234629fe57e8d5e | 2026-12-23 | yes | r15: report of slice 3a (drop at merge) |
| claude/homelab-fs-r15-resume | ccb0fedd19ec57f4702bb1744c09ef80e262e802 | 2026-12-23 | yes | r15: report, updated for review 1 (drop at merge) |
| claude/homelab-fs-task-tpout9 | d9cbab1ca3eb13733ba4dc03d077c2b8895154c4 | 2026-12-22 | no | REPORT-ib5: results of the first slice with the fix for review B1 |
| claude/homelabfs-bb5-barrier-stream | 6dca320f614b18ab301eb61d8411931b62154263 | 2026-12-22 | yes | docs: regenerate the index after the merge |
| claude/homelabfs-cloud-worker-eceis1 | 82d46d9e55bf42e5cfdb11ccec715890640cce71 | 2026-12-22 | no | REPORT-9b5: summary, drop at merge |
| claude/homelabfs-docs-checks-a8f363 | 61d21fc10bd5839cec824eb0f51bbf71c9cb50bf | 2026-12-17 | yes | t55: correct README and linked docs to the current state |
| claude/homelabfs-docs-stage-2-q8d8sl | edac42d202d4d50c7dd03fd15853884267611239 | 2026-12-17 | yes | v55: split spec/tla/README.md into an index plus parts |
| claude/homelabfs-docs-tooling-dlpuy2 | 6839659eccfd28f487a8e545f1df0ba7ad738677 | 2026-12-17 | yes | z55: limit live docs by bytes as well as lines, with a stated margin |
| claude/homelabfs-lean-readme-1qfcjr | d6e71f7d2f14c3b46bec7fb35b6c96ded8a81879 | 2026-12-17 | yes | r55 review: status paragraph after i55/z45/n55, size baseline, live lab docs |
| claude/homelabfs-storage-lazy-plan-si3g44 | d8abf4f4828b049ac56018a76855f08b59c213e5 | 2026-12-17 | yes | 7z4: merge main (f55, i55); planning hooks count in workstats.Visited |
| claude/homelabfs-test-races-lsqv76 | 5cb155226f5bd5e800094d3811caaad6bea30c37 | 2026-12-17 | yes | x55 (7z4): fix two normalnode test races under -race |
| claude/journal-segment-corruption-dwfy2e | ab5e126ff7af97bcad13b8dfa57b99e2eaf7ab3d | 2026-12-18 | yes | b65 review: pin the guards of abandonedOpen and the removal stages |
| claude/m65-s6b-impl | 2bc414d92fa22fe15df3eab059caa1da68c0750e | 2026-12-19 | yes | m65: S6b docs, the remaining decisions in plan section 9 |
| claude/mutant-n2-n3-tests-0d9piv | 9cf1db189ab49df1114b7c61a14f1c935336a6a5 | 2026-12-18 | yes | 965: pin h55 review N1-N3 with refTable unit tests |
| claude/n55-review-round-1-tjw0pj | 0cea4ce1e66c6710fa2d1cc76f34dc1c1a28b57c | 2026-12-17 | no | n55 review round 5: PASS (lost-redo journal peak is 328 MiB, not 296) |
| claude/nfs-front-stress-test-m8flbx | 1d971fb581557473f0fe53d554b5bfefc5677743 | 2026-12-17 | yes | 7z4: NFS4 round-4 follow-ups (owner check, send queue, stress, hooks) |
| claude/nfs-guest-path-docs-pbb7kh | 17c426959c9072ffa4f38dd4f598128da77ce0e6 | 2026-12-17 | yes | c55 (NFS9) review round 1: fix the three blocking items and the notes |
| claude/nfs-owner-group-access-lktdfg | 54cb4ae45f45e040998f971ad132650ba653c936 | 2026-12-18 | yes | q55 round 2: correct the Linux BAD_COOKIE claim; record it as a known limit |
| claude/nfs-port-111-fault-test-d9zacr | c3634ccde3c3d2bc7366e89344d0ae40ac472dc6 | 2026-12-19 | yes | h65 review round 1: the scan follows other modules; allowed forms carry no answer |
| claude/nfs2-namespace-attributes-kg7rck | 3f4ad870a3adc58a41088895ae55faf060830a94 | 2026-12-17 | yes | 555: point the Readdir scan finding at the storage design task n55 |
| claude/nfs3-durability-retries-0n7j0e | d16f4066e7e276d683fe06a0fe3976db18fd11f9 | 2026-12-17 | yes | Merge origin/main (lean README) into claude/nfs3-durability-retries-0n7j0e |
| claude/nfs4-authority-revocation-xpktv1 | a8105f8cb1772b9ef1cf1f47650046410c640081 | 2026-12-17 | yes | Merge remote-tracking branch 'origin/main' into claude/nfs4-authority-revocation-xpktv1 |
| claude/nfs5-homelabfs-guest-path-6olv2z | 637d10bffc8851f12abc8ec43561a3819ab94a24 | 2026-12-17 | yes | 7z4/855 (NFS5): daemon keys and nfs-serve for the NFS front end, off by default |
| claude/nfs6-mount-profile-b9h7rw | 3acf948ff9359849f292f465d60f5a6f475028cc | 2026-12-22 | no | 955: worker report (drop at merge) |
| claude/nfsv3-server-daemon-slice-xcr2e8 | 759074059d04837e11dc8a87150331b3f2b60fea | 2026-12-17 | yes | Merge remote-tracking branch 'origin/main' into claude/nfsv3-server-daemon-slice-xcr2e8 |
| claude/q15-placement-exchange | a453d9172c2fe5d2c9451ed83f5c8c0a56aa2101 | 2026-12-22 | yes | normalnode: A's time to answer a placement summary starts after the send (q15) |
| claude/r55-review-round-1-zww0dw | 2d654d3ccf3823d544092b65ba6131d7a575ed59 | 2026-12-17 | no | r55 review round 1: PASS (report in REVIEW-r55.md) |
| claude/review-a55-recovery-split-kxzm82 | 72c9dc34301aaab38b46de4ef96d8080540c8609 | 2026-12-18 | no | a55 (W0 fill r3) review round 1: PASS |
| claude/review-a55p2-round-1-ybjhbt | e67f78304f9ea53baa75e1fdb02731e4ef2c3702 | 2026-12-18 | no | a55p2 review round 3: PASS |
| claude/review-b65-journal-corruption-zmmbae | ca3bb82f3168250eebd1754e0a93888ec2508fd8 | 2026-12-18 | no | b65: review round 1 (PASS) |
| claude/review-f55-recovery-split-g0wsiq | 486100c14436b8905002ae4cc6bca6134ed3d52f | 2026-12-17 | no | f55 review round 1: BLOCKED (background check starves under load; merge breaks i55 tests) |
| claude/review-f55-round-2-z4kzn8 | 83abb40a68fe5af8e5e447c1c6c6dbfd25fd8cde | 2026-12-17 | no | f55 review round 2: BLOCKED (steady-load test hits the history limit) |
| claude/review-f65-worker-card-ih2j7g | 6cc5a91dde710ee21289b235f88869a85abad287 | 2026-12-18 | no | f65 review round 1: PASS; f65 over i65 |
| claude/review-k55plan-worker-card-v2y9fj | 6fb04d704c489c21de0cf8292824deac0612e46e | 2026-12-18 | no | k55plan: review round 2 (PASS) |
| claude/review-l55-recovery-split-22a6rb | 5238ad742ddef90cf1620aeef5be0ba207fc9656 | 2026-12-17 | no | l55 review round 2 (7z4, S2 lazy plan): PASS |
| claude/review-l55-recovery-split-qoyjzi | 844c58d013090d14f7efbdae82b3d866e2265f9d | 2026-12-17 | no | l55 review round 1: BLOCKED (property test missing) |
| claude/review-m55-recovery-split-8mxfel | 432dfcd760bfa4d3ed6d1b27fdb7030f8ff51242 | 2026-12-17 | no | m55 review round 2: S4 plan revision 2 (PASS) |
| claude/review-m55-recovery-split-xu1frs | fdf9bfbb2ee5f69c7d8c893df50dcf8d7c66b59a | 2026-12-17 | no | m55 review round 1 (S4a A1+A2): BLOCKED on two stale claims |
| claude/review-n55-recovery-split-bkc129 | a573de3aef65fd0e097e6860bcb723c885239704 | 2026-12-17 | no | n55 review round 3: revision 3, BLOCKED (R3-B1..B3) |
| claude/review-n55-round-1-bb20bp | 4a9d6bd3e32dd5ac03756f579f02e07a399cbe88 | 2026-12-17 | no | n55 review round 2: revision 2, BLOCKED (R2-B1..B4) |
| claude/review-s35-recovery-split-qiivdk | a8535d6b7232ceb4d06bf230cc34a0ae1426d8c9 | 2026-12-17 | no | s35 review round 1: PASS |
| claude/review-task-005-worker-card-tu3uzv | 1fa12f7facd7af79fd82bd26b777a0a21220146a | 2026-12-18 | no | 005 review round 2: PASS |
| claude/review-task-055-round-1-46yog7 | 51dec8c16569a6eed6defec0e34891920c461055 | 2026-12-17 | no | 055-review-1: round 2 review of task 055 (Y2 half-formed group recovery), BLOCKED |
| claude/review-task-565-recovery-dhnqlz | c148cff30f1b47a093ec48ee260a64abb91542f2 | 2026-12-17 | no | 565 review round 1: PASS |
| claude/review-task-655-6e69pt | f6807150e2f550f8018ff88b6bf6450c68df8315 | 2026-12-17 | no | 655 review round 2: PASS |
| claude/review-task-655-recovery-jwct5z | d47f1b5abd0ef410a45ce951b383dcc593210305 | 2026-12-17 | no | 655 review round 1: BLOCKED on a false MKNOD durability claim |
| claude/review-task-765-recovery-czt26j | 91cba5c813ec4cd832baa58349cf92b08377fef4 | 2026-12-17 | no | 765 review round 1: PASS |
| claude/review-task-a55-worker-ebguoy | 111a4d199058f62c09ae78eaf4e4d5ca684b2fb2 | 2026-12-18 | no | a55: review round 1 (PASS, no blocking findings) |
| claude/review-task-v35-round-1-vbzetr | 2cbb8849bfae264a8609c5aa62475d154120af85 | 2026-12-16 | no | v35 review round 1: PASS (no blocking; 6 non-blocking notes) |
| claude/review-v55-recovery-split-j2r427 | b31c2c670c303cfe7146dd972ca8cf322aded42e | 2026-12-17 | no | v55 round 2 review, round 1: PASS |
| claude/review-v55-recovery-split-n0aqx1 | 302eec970789bac287c67f10a674adc3bcd92945 | 2026-12-17 | no | v55 review 1: PASS, no blocking findings |
| claude/s3-storage-step-bwbvhv | b39e88b24ef88803176439ab66678e567a9672ec | 2026-12-17 | yes | g55: merge l55 (S2 lazy plan, with main and f55) at d8abf4f4 |
| claude/s4-homelabfs-phase1-plan-m62cp2 | 925657906f1bd287c36692372c6b4d1ce9a3abef | 2026-12-17 | yes | m55 review round 1: S4 plan revision 2 (observer's decisions on B1, B2) |
| claude/storage-reclaim-pin-flake-review-82h1a9 | cfbab86a7bbb8f725d22a05e48c520c7488d271a | 2026-12-18 | no | c65 review round 1: PASS |
| claude/storage-reclaim-pin-flake-yh5bxw | ab916472c0fec0ec2282c10d21873eae1041733e | 2026-12-18 | yes | c65: storage work bound: strict index-read count, load-tolerant time |
| claude/storage-s4a-homelabfs-mf0o36 | d57de36be3634a2757e5cec02c110484ab01014f | 2026-12-18 | no | m55 S4a A4: bounded reap; Store.Pin, PinsOf and Orphans; releases map instead of a journal scan |
| claude/t5-deadline-timing-rules-w88zjy | 605ae73d4faf66a247c12cc306779c5f86a8167a | 2026-12-17 | no | s45: fold the plan-cap rule into validate_shape's cap check (merge hygiene for x45) |
| claude/t5-fill-guard-resumed-6ub19o | 22a3701eda25e66fce2b34366b85e4ec63ea0a98 | 2026-12-17 | no | x45: T5 fill guard against a voided resumed credit |
| claude/t55-review-1-ktkifg | 006481b8673d0715bc94ac2c86e0b7bbe1b48210 | 2026-12-17 | no | t55 review round 1: PASS, no blocking findings |
| claude/task-265-review-round-1-sman0a | 8d737e61363ae753b619f6fbf4a3583413b05503 | 2026-12-18 | no | 265 review round 2: PASS |
| claude/task-365-review-round-1-90jgnf | 55da78f7abe526ba89823f1da528229d7bdb44a0 | 2026-12-18 | no | 365: review round 1 (PASS) |
| claude/task-455-review-round-1-oui2hr | 1c7e659cc2a980759d9957bb31de46bf8c458e0c | 2026-12-17 | no | 455 review round 2: PASS; round-1 admission false pass fixed |
| claude/task-565-homelabfs-p8a13s | 3eb69728bd28eb482214f105b73f1acb9930ebb1 | 2026-12-17 | yes | 565: blocked volume answers a final NFS error, not JUKEBOX forever |
| claude/task-665-homelabfs-uqygjd | 7826841c5710b208f176f2319e924305c52749bc | 2026-12-17 | yes | 665 review 1: no environment value on sudo argv; progress is bytes_recv |
| claude/task-755-review-round-1-w9svgr | 770a6dff59289392a8f49681f3d48a702230791e | 2026-12-17 | no | Review round 4 for task 755: BLOCKED (Takeover.md over the byte limit after merging main) |
| claude/task-755-review-round-2-ezvgp0 | ad26e4d25d20bdeab5ed31ca6f601523224a01e5 | 2026-12-17 | no | Review round 2 for task 755: BLOCKED (detached connections close gracefully) |
| claude/task-855-review-round-1-s2sqd8 | 2973f4d36b63a369ffc9dafc340ba0dad2f94c35 | 2026-12-17 | no | 855-review-1: review round 3 for task 855 (NFS5), verdict PASS |
| claude/task-m55-review-round-1-bnojtc | cbee82b9381e4ebfa39e347de6110505bac3d7d0 | 2026-12-18 | no | m55 review round 3: B1 alone on main PASS, S4a part 2 PASS |
| claude/task-y25-homelabfs-w5c868 | 447e46cd15164f1946c82a8ea3c44f7011986363 | 2026-12-15 | yes | y25: fix test link ordering race; document Link's in-order duty |
| claude/u25-r36-2-t9-errno-4g3kse | 73c53dd29e3e4c917e9ddc61c9ab70434c79d339 | 2026-12-15 | yes | u25: T9 expected errnos and correlator armed_domain_blocked (zq3-r36 R36-2) |
| claude/volume-budget-nfs11-wau2z1 | 614158751e9585b6f745d0632e02304aeecc96ca | 2026-12-17 | yes | e55: summary block for docs/NFS11-result.md |
| claude/wk5-failures-2hvowc | f2fb544b2771f6b7a6f79dee1d71b41f10e73e96 | 2026-12-26 | yes | Canary evidence: what the dead-man said is taken and judged (D103) |
| claude/worker-card-cache-eviction-7tetn4 | 41fa22ddcfffc3a16e6556be22ee53292386948c | 2026-12-18 | yes | 265 review 1: the start sweep never hides a block (fail-open fix) |
| claude/worker-card-task-0g9tsc | 982196a58bc84131055f7c4625cddba375a11c1e | 2026-12-19 | yes | l65: hard-limit crash cases reach their point under load |
| claude/worker-card-task-11m1hx | 5d2c419c2f60c40426a73bceeb3907da1821fe86 | 2026-12-18 | yes | a65: check the pipe Close errors in the crash harness (errcheck) |
| claude/worker-card-task-3qofcc | 6a7bd9956c5c16a83a9974960bb4cbb342be39d1 | 2026-12-18 | yes | d65: merge origin/main (f65's F3 fix) into the crash harness follow-ups |
| claude/worker-card-task-4rea29 | eb9d327fbe3d4b0310561cfed1bbe71235e48ca0 | 2026-12-18 | yes | a55p3 round 2: deadline, mountinfo only, mutant-killing tests |
| claude/worker-card-task-4s2aua | 89e2794c18dfdade7d16987669a1de9e375ffa81 | 2026-12-17 | yes | 465: prefix check damage test bounds by reads, not wall time |
| claude/worker-card-task-6dhq8e | 95fa50ac929a11752a12203fd542307c35b3dd02 | 2026-12-18 | yes | g65: merge origin/main (f65's F3 fix, d65's harness split) |
| claude/worker-card-task-8ch9ym | 57b2c259276e80fd0fbfa0ad52e05529989a5467 | 2026-12-18 | yes | Merge remote-tracking branch 'origin/main' into claude/worker-card-task-8ch9ym |
| claude/worker-card-task-8hd43p | e107b8dc5b80a2a6d2c340ff95d50897ad5068cc | 2026-12-18 | no | i65: reopen after a kill inside reserve (empty reservation file) |
| claude/worker-card-task-96yzm5 | c9edf0f610d2412b02ffbef0be460ce481942858 | 2026-12-18 | yes | k55: S5 plan review round 1 fixes |
| claude/worker-card-task-9eqrd4 | 55ffd6788ae349e00b733c460ce2f3abd572ce66 | 2026-12-19 | yes | m65: re-split the S6b plan after review round 4 |
| claude/worker-card-task-bg6o8h | 4e6ef695af5697a1df2c8f076eb467448c5e46b9 | 2026-12-18 | yes | Merge remote-tracking branch 'origin/main' into claude/worker-card-task-bg6o8h |
| claude/worker-card-task-bizmtd | 63f19d5a949feec57f600c2f4801d567913dc2dd | 2026-12-18 | yes | Merge origin/main (f65, d65, g65) into k55 S5 part 1 |
| claude/worker-card-task-c7hjyu | 30586c399b3f50da997add29dba5a868e3e26ffc | 2026-12-17 | yes | a55 (NFS7) plan round 2: fix the five review blockers |
| claude/worker-card-task-hoikec | feb0ecb98c4145a10a36a8fa982346ace947757a | 2026-12-18 | yes | Merge remote-tracking branch 'origin/main' into claude/worker-card-task-hoikec |
| claude/worker-card-task-hy0i2p | 940d1d60f74c9841fae5f560d09aa24d095eb4c5 | 2026-12-18 | yes | 365: run replication/simtest tests in parallel (-race 1379 s -> 476 s) |
| claude/worker-card-task-i7ctnm | dd88f97e0e0a1a222e0e31e98ab743e5a0f95cd7 | 2026-12-17 | yes | 855 (NFS5) review round 2: record the 100-run evidence in NFS5-result.md |
| claude/worker-card-task-iaejg9 | d74081cfdf83621d17b2f4c59848f2d42f956cdc | 2026-12-18 | yes | l15 (EW1a): review round 2: the client refuses on directory, socket or config ownership |
| claude/worker-card-task-itldvy | 3b3518b612ab4b4f3e78cc052b4d5fa4132f85a8 | 2026-12-18 | yes | j55: publish a request's completion and drop it from accepted under one lock |
| claude/worker-card-task-j25alf | 88b755d61c8b65fa51d5735c07ce9fe34140aec4 | 2026-12-18 | yes | 005 review round 1: the daemon's accept-loss command admits no Recovery level (EM24) |
| claude/worker-card-task-jfq5y3 | 933d275955f09de3e2cd5aa15a1bd11a4fee3c5a | 2026-12-18 | yes | 255 review round 1: bind V1 to its I3's install generation (no ABA) |
| claude/worker-card-task-jv9m4j | 892c74bc880aac91068e65a506a55d71a735b408 | 2026-12-18 | yes | a55 phase 2 round 2: restore the pin fail-closed tests on the Hosts rig |
| claude/worker-card-task-mmha53 | 61b6de26f0fcfc17bf9a8d51cedd9830f07a56cd | 2026-12-17 | yes | v55 round 2: split docs/spec/Normal-format.md into an index plus 3 parts |
| claude/worker-card-task-p6yofp | 943b6962ac8a4764989265c0814ca670b4add1ee | 2026-12-17 | yes | 765: nfsfront final refusal is an explicit Config field; NOSPC only for WRITE data |
| claude/worker-card-task-pta5v7 | 5ccef781bf2f9584e706a1f506ba864f170354de | 2026-12-18 | yes | f65: a kill inside reserve no longer refuses every reopen (d65 F3) |
| claude/worker-card-task-q0nu48 | a975561a1ec200de3ff3b25ae5cde1e6a24fdd46 | 2026-12-19 | yes | e65 review round 3: pin the whole attested launch; true plan status |
| claude/worker-card-task-tfvrv6 | 23865103f1a5ab9e7c5579d3988945f5f85c0d6b | 2026-12-18 | yes | m55 review s4b2 B2: Durability S4b says which index trigger leads to which outcome |
| claude/worker-card-task-thhl48 | e5dc00ba3fc2042a101ee54290e009bc332c6b16 | 2026-12-17 | yes | 865: nfs-serve fail-for-good, drill hold and --refuse-all for hard mounts |
| claude/worker-card-task-vyp1va | 44ef88f2f221a2486e1c93715b13840172435462 | 2026-12-19 | yes | a55 B7 on main: h65's scan and its test back to origin/main |
| claude/worker-card-task-wzf5qh | 9d431d255c1ad3c9b8d7c454dfbb86ee4611fd74 | 2026-12-18 | yes | h55: record the final check in docs/NFS12-result.md |
| claude/worker-card-task-yzieyc | ef9ca0cf0221671d39e816f9460e52045730edbf | 2026-12-18 | yes | 355 review round 1: record the race, simtest, 9p and full-suite runs on e6a304e |
| claude/write-scaling-test-counters-34imei | 48fbd56793106f8485eebc5278356bc54dc8ce3b | 2026-12-17 | yes | i55 review round 1: count the Recover scan, pin every hook |
| claude/x35-observe-lease-kinds-m3nka9 | e806c8458e092c824b121ab806df1e19dd3139d9 | 2026-12-16 | yes | x35: token-free lease summary in the view controller's ledger evidence |
| claude/x45-review-1-m952b7 | 36642388d9af4a526a23d8d30148d62f6c0dc5ec | 2026-12-17 | no | x45 review round 1: PASS (no blocking findings) |
| claude/x55-review-round-1-9dg19d | 2d987c3e4073e621af00a6477f04970407d5e9d6 | 2026-12-17 | no | x55 review round 1: PASS |
| claude/y35-review-1-44idk1 | b5a5d5af35f1667b5852548c92c8e5ea6f5be72f | 2026-12-16 | no | y35 review round 1: PASS (kernel reuse justified, pins consistent, 4 of 5 pin mutants killed; recipe-default g |
| claude/z55-review-1-aqysep | baa3394bda9f2b01c6d71c54b347c75e4902bafc | 2026-12-17 | no | z55 review round 1: PASS |
| claude/zq3-completion-rule-docs-8ezi7x | f02ac8a75b71228604c4a97141a9b51e9e6c3ac4 | 2026-12-17 | no | v45: record three observer decisions and the lost-test merge rule |
| core-stack | cd4acf3387c82ed5784a9cbc6e8a3139117073ad | 2026-12-23 | yes | 8c5: merge reserved ports for the tests' servers |
| csi-claim-settle | 48b5a24b232e72fc293090c6aaa7473676c6cca9 | 2026-12-27 | yes | daemoncli: synchronize the lost-claim command test with readoption |
| cw3-preserve | c0f5fff606b2244fe791a9e4f4c381c849232e03 | 2026-12-26 | yes | cw3 review: isolate volume outcomes and keep removal ahead of diagnosis |
| cw3-review-1 | 861690ce11144e8c0c1e395cbab417d0264bff8f | 2026-12-24 | no | review 1 of cw3 (NFS checks of the smoke runner): PASS with conditions |
| cw3-review-a1 | 508bd45cb296bbf86ea07e27327a1b172a438dca | 2026-12-24 | no | review 1 of cw3 slice A1 (SSH transport): PASS with conditions |
| cw3-review-a2 | 2f6bc5dbeb5c876184c5f392b4de5da23a274272 | 2026-12-24 | no | review of cw3 slice A2, second look: PASS with conditions |
| cw3-review-a2-tests | 96d804461a15490f1f7d785c03f2e7dadfa74168 | 2026-12-24 | yes | review cw3 A2, second look: hidden mounts against the kernel, own digest, cleanup, probe reports |
| cw3-review-a3 | 953d14083f40750148a0ac06f2297d625dd8dab1 | 2026-12-24 | no | review of cw3 slice A3, second look: PASS, one finding for the slice that brings the health |
| cw3-review-a3-tests | df226da12d7686c7037a8c9f297a1b67ec767588 | 2026-12-24 | yes | review cw3 A3: attacks on L10's scripts, on its record, and on the walk of the mount table |
| cw3-review-a3-tests2 | b2b36b5ae221701a35dc59e05c64e56a9537da0e | 2026-12-24 | yes | review cw3 A3, second look: RED tests for F1, a removal that cannot be repeated |
| cw3-review-a4 | 7d2e8ceeb4c79c6c3cd7e33844aef26b84230961 | 2026-12-24 | no | review of cw3 A3 removal and A4: name the last red commit |
| cw3-review-a4-tests | 7781c638c381309081d288d3bf13271f26b4e67f | 2026-12-24 | yes | review cw3 A4: RED test for P1 without a case that loses nothing |
| cw3-review-a4b | e7c2dc543834c0099834dc50346d4bc6a57a66df | 2026-12-24 | no | second look at cw3 A4: result of the quick set |
| cw3-review-a4b-tests | 464c8d0836923a186d6864cd09e7bb2919e7d5bf | 2026-12-24 | yes | review cw3 A4 second look: RED tests for S1 and S2 |
| cw3-review-a5 | 390390c54b6ba60743d8f34e24122b12e7b0e816 | 2026-12-24 | no | review of cw3 A5: result of the quick set |
| cw3-review-a5-tests | 0bd5556b4666570dbd04bd183c06be128481a529 | 2026-12-24 | yes | review cw3 A5: one helper for the fake ssh's text |
| cw3-review-facts | 2af1cf1a1aae803b86644ccdf760f3d2b23400d8 | 2026-12-24 | no | second look at the cw3 daemon facts: PASS with conditions |
| cw3-review-facts-tests | 81175df604ee5cf371aee13df7e93c36052da047 | 2026-12-24 | yes | review cw3 daemon facts: RED tests for S1 to S5 |
| cw3-review-facts2-tests | 0417a041e87c55e833ab5e81ef2391ef51101a52 | 2026-12-24 | yes | second look at the cw3 daemon facts: RED tests for N1 and N2 |
| d45-fill1 | 4ba7abb37885d6e75493b0fae86a8b322db6591a | 2026-12-17 | yes | d45 fill: apply the Fable review's C1, N9 and N10 (docs and facts only) |
| d55-review-1 | b0215c7069d35857c7a2dd20953d7a127874c0f1 | 2026-12-23 | no | d55: independent review of the 9p removal: PASS with conditions |
| d65-review-1 | 5cef3a2ecffd2596ba3774c57acaa7a36e74f987 | 2026-12-18 | no | d65 review round 1: correct a timing note |
| dead-man-test-race | 15e5d582bf27b48993db242411dd13045b736a39 | 2026-12-26 | yes | nfs7 tool tests: a dead-man that ends between two looks at it has ended |
| diagnostic/told-first | 1eaf2e338ad956b420c3c82480b4e73a8f681cd8 | 2026-12-26 | yes | zb5: require alias readiness before checking idle IO and resumed stage |
| e25-review-1 | 093fa6a5c5d7bbb46bddf0d7810cf5e456f92d82 | 2026-12-15 | no | e25 review round 1: record controlledruntime -race result |
| e3-merge | f7963fded4a37071878ea7d421704283cde356a9 | 2026-12-26 | yes | Run sheet and spec: r4 is the run of the removal that counts, and what it did not play (7m5, J1) |
| e55-review-1 | d6d4d60f1e04d9924a90db07f74c90c9253d27d0 | 2026-12-17 | no | e55 review round 2: PASS (B1, B2 fixed; read-cost finding; trial merge) |
| e65-review-1 | c5ba07923040b190afd0432690f504b61c32cf30 | 2026-12-19 | no | e65 review round 4: PASS, both round-3 items fixed |
| ec5-journal-use | 404f5f32a3b89dd39f51ff8445d774ed0f1c58f4 | 2026-12-23 | yes | Merge remote-tracking branch 'origin/main' into ec5-journal-use |
| ec5-review-1 | 201cb865186b49dd203749a391c97f950e59cd5b | 2026-12-23 | no | ec5: review, round 2: PASS |
| el5-review-1 | 54b0b49d061664983fd3ec5ada092e2f7dc1c18a | 2026-12-25 | no | Review of el5-full-dataset, second look at 164e2ad9: PASS with conditions |
| el5-review-2-tests | 90eaa2985fcf51b81d31da006f442adbfb603b57 | 2026-12-25 | yes | el5 second look: the tests pass lint |
| el5-review-tests | afd1934e3e02ea94b61cdc5af8eb076d2dce3c34 | 2026-12-24 | yes | el5 review: a case of two bytes, and one refused start that fits |
| evidence-scrub-review-1 | 960f6ca75e814a91c5898922d8751ab3a354fab5 | 2026-12-25 | no | Review of evidence-scrub, part 4: the cures at 29b7ea80: PASS with conditions |
| evidence-scrub-review-1-tests | 1d411cdfaa3efa7f3e7dcb8ac8674468e5a4b105 | 2026-12-25 | yes | Review tests of evidence_scrub.py, 29b7ea80: a coloured name of a disk for which the tool refuses |
| f3-carries-r2 | e663d5a14ac63fa3bec36d94ef902dab5d2ccb43 | 2026-12-25 | yes | f3 carries production: Rocky and the lab guests start beside no other VM; the docs say so |
| f55-review-1 | 486100c14436b8905002ae4cc6bca6134ed3d52f | 2026-12-17 | no | f55 review round 1: BLOCKED (background check starves under load; merge breaks i55 tests) |
| f65-review-1 | 6cc5a91dde710ee21289b235f88869a85abad287 | 2026-12-18 | no | f65 review round 1: PASS; f65 over i65 |
| fb5-2-review-2 | 5885b71d3310c296de750196f8b86fbb0cfc90b3 | 2026-12-22 | no | fb5: round 2 durability review, final: BLOCKED on a race in a new test |
| fb5-2-review-3 | 4414e4661a16aad5067717118416799ee6cff06f | 2026-12-23 | no | fb5: review round 3, PASS for both heads |
| fb5-4-review-1 | 9ec820c69cba0e03c67629bc571d3803e4a85a67 | 2026-12-23 | no | fb5: durability review of slice 4, the survey: PASS |
| fb5-review-1 | 90f1b530c4e1b049227519515a3d73e2adfd2303 | 2026-12-22 | no | Review fb5: add the last race result |
| fb5-review-2 | 3fdfb859e8f95e9e3f249af1ad0b206b2a50adb0 | 2026-12-22 | no | fb5 review 2: race results and final verdict |
| fb5-review-3 | df372e578fbf5230a1b6d96ee106497c13ba229d | 2026-12-22 | no | fb5: review of the slice 1 fix: PASS |
| fb5-slice1-fix | de974b094b3fd4f862ebec4236a75a5f064e521f | 2026-12-22 | no | fb5: check results of the slice 1 fix (no file changed) |
| fc5-review-1 | ca25686c30b5b02bc8fbf1e527857d739d8b4e35 | 2026-12-23 | no | docs: review of fc5, round 2 (PASS) |
| fix-refuse-all-final | ed379ca24f2173032b09ebf50e8e9da0d834c365 | 2026-12-18 | yes | nfs-serve: test newNFSFront's own final-refusal check (review rfa N1) |
| fl5-more-review | 1f819dc04d9c9a6624e7b6268d9c7bc77f467f96 | 2026-12-26 | yes | docs: second look at the cures of the pair's judge: merge, and run after 6m5 |
| fl5-more-review-tests | f4e850026c8b64b469ae74459c5ffb9cd908e899 | 2026-12-26 | yes | lab: attacks on the cures of the pair's judge: clocks at random, the failed write in a new file |
| fl5-pair-review | 54f5d0ee5c38d2b755cc0ab34144d6285707cb83 | 2026-12-26 | no | Review of fl5: the tests are at 11a7f14c |
| fl5-review-1 | 1438460e6e621df6fdf5fbd04612af880c728025 | 2026-12-25 | no | Fourth look at fl5 0469c527: PASS with conditions, none before the merge |
| fl5-review-2-tests | 8bb97d3018ca035827ab780dbc0633d60dc5462f | 2026-12-25 | yes | fl5 second look: failed stops, a full disk without the key, evidence, old notes, damaged indexes |
| fl5-review-3-tests | 6f72e0535b1334474a74d73dd8ad0b0f8aaa744d | 2026-12-25 | yes | fl5 third look: starts on a full dataset as ZFS answers, a removal there, the waits |
| fl5-review-4-tests | 060e9c43cede57be1fecdd83d7a71c90e0f14ac2 | 2026-12-25 | yes | fl5 fourth look: deaths of a removal without the rename, older builds, a shorter journal |
| fl5-review-tests | 1529a59f8b67f1ba3d526d9ebe9d2639d3f0b082 | 2026-12-25 | yes | fl5 review: a name of its own for each failure |
| fl5-stop-test | f8514ae878e97249578035a49a8ea2b913b1144c | 2026-12-25 | yes | fl5: a test whose cases were all skipped does not say that no stop failed |
| g55-review-1 | 42464e2a432cde173ca7aecd63de65fd606e9723 | 2026-12-17 | no | g55 review round 1: record the replication/simtest -race result |
| g65-review-1 | f461fc61f85bb2e39981dda25f88b80dfdde83e9 | 2026-12-18 | no | g65 review round 1: PASS |
| gap-qr3-lz3 | 83d71dc68849273a50bf6c0513b0423cec409efc | 2026-12-23 | no | qr3, lz3: gap report (not for merge) |
| gb5-f7 | 266f8e31556fd3bdbe228ad52d9ba1a5c42c7487 | 2026-12-23 | yes | gb5: a copy's directories are durable before it is confirmed (F7) |
| gb5-review-1 | 8d59651e951f9b03c6ea8d1fbf06f0fa11ee05d3 | 2026-12-23 | no | gb5: publish the review's lock probe and seven switches as text |
| gb5-review-2 | b90a2269b056c73354dfaa08cfd78b02ffa2b1e2 | 2026-12-23 | no | gb5: second durability review, part 2: the lease-holder design |
| gc5-review-1 | 87ff5653e5713cdff9c427b2d733aada7eb82b11 | 2026-12-23 | no | gc5 review: storagecrash green on the trial merge; PASS |
| gc5-zfs-review | accb93dc68f0b1f3709af63fb382908c86a906ce | 2026-12-23 | no | REVIEW-gc5-zfs: round 3 at 0c0ca26d, PASS |
| gc5-zfs-review-tests | 2417d58225ae03f921d8fc1de8f4570e872fa5bf | 2026-12-23 | yes | gc5-zfs review round 2: pin the cut after Close gave up |
| gl5-review-1 | c30a7205635114eee888eeefde987ce08f3b9fc2 | 2026-12-25 | no | Second look at gl5 4fe8fc69: PASS with conditions, none before the merge |
| gl5-review-2-tests | 0886a2fa951f02184cf2fc793cd682aff4813289 | 2026-12-25 | yes | gl5 second look: the largest size ever, common patterns, removes of symlinks, trim with the flag |
| gl5-review-tests | a5dde6790f01c1ed02393baef8ca8906a5f02652 | 2026-12-25 | yes | gl5 review: the mix ends for each size of file |
| goroutine-mark | 39423cc7a102fd87205a8354cc19a29a74a8591e | 2026-12-25 | yes | normalnode tests: count the goroutines started since a mark, not those of the process |
| guestgate-evidence-review | 1fa0b005a6509ed58a657e886d5715c0663cf83c | 2026-12-26 | no | guestgate-evidence review: independent G4 window and B2 tests |
| h25-r35-1-podman-argv | bec5db9929fed3b9400ca85a22f70811dae6ea8c | 2026-12-15 | yes | h25 (R35-1): fix T7's podman run argv, stage podman's /etc/mtab link |
| h55-review-1 | 31b7c4bfa7b3a6d80e0ff2e8fc2c84787615e609 | 2026-12-18 | no | h55: review round 1 (PASS, no blocking findings) |
| h65-review-1 | 3f1cca4be2e3d6c31b49004a5d64aff0c35b5eea | 2026-12-19 | no | h65 review round 2: PASS (round-1 blockers fixed; N2/N4/N5/N9 non-blocking) |
| hb5-book-doubt | 4ec39d652226620435421c5e4faee06fbd396a27 | 2026-12-26 | yes | hb5 review: keep warnings unwritable across multiple clean opens before allowing repair |
| hb5-bootstrap-frames | 3d26deb2d1216abdb4e0f86301f230f4e1707e04 | 2026-12-26 | yes | Bind the receiver to fsservice in normalnode to keep closure tests acyclic |
| hb5-design | 2c331c89b344af3af96be1417b5da0ee7cc92a8a | 2026-12-23 | no | hb5: the red test for sc5 leaves with its fix, which is on a branch of its own |
| hb5-evidence-dirs | b120358631a55c207eae8e87bfad14534484c12e | 2026-12-26 | yes | hb5 F7: sync each existing evidence directory name before using it |
| hb5-formation-parents | 96ddd87fd3230ac15844a66b89e6bd673516a22f | 2026-12-26 | yes | hb5 F7: sync the parent of each formation directory on reuse |
| hb5-frames-repro | 2809b18a99599ce9316ed5e25d1f07cb5a2713ff | 2026-12-26 | no | Exercise a modified operation with an internally consistent digest before the redo check |
| hb5-pair-pin-history | 1bc90774739af83ac7bdf3e2879af69f87c73df1 | 2026-12-26 | yes | hb5 review: lose partner history during a pin read and restart in the other role |
| hb5-parent-sync | 6c5b0d9dc25e6b3831c0abefdda265bf4a99b71e | 2026-12-26 | yes | hb5 F7: finish pending file and directory syncs before crediting recovered records |
| hb5-replica-claims | 3bf9da7d31b3b6bfe3142982d5b38bc14b04ed2e | 2026-12-26 | yes | hb5 confirmation: require the claim directory sync before installing an existing stage |
| hb5-replica-readback | 7a1e02d349823cad309e082f29163907817d44f4 | 2026-12-26 | yes | hb5: verify adoption at the installed query and reopen one copy at a time |
| hb5-replica-room | de17b7c3fa3b800b73e9ecfc720123362b068a40 | 2026-12-26 | yes | hb5: test both copies, duplicate archives and size limits and document the replica check |
| hb5-review-archive | 6ee747cf13a621aff1f139abb6fe254e70986cd0 | 2026-12-24 | no | review: hb5-archive, third look at c6c7edcd |
| hb5-review-archive-2-tests | 5dbf440340318d15e1e4e971187830b0764ffc53 | 2026-12-24 | yes | normalnode: two rules of the archive's room that no test held |
| hb5-review-archive-3-tests | a72dd81b6691ccb4e4045981fbc8b978f7cd5bf4 | 2026-12-24 | yes | Third look at the archive's limit: real small disks under three daemons |
| hb5-review-archive-tests | 68a3ba4898f21da5d3551a55c98d8db337754aae | 2026-12-24 | yes | review: WIP, two tests for mutants that survived |
| hb5-review-denials | f5a9ce7699d5aee03e8ae8dc221e0701781bdf42 | 2026-12-24 | no | Durability review of hb5-denials: PASS |
| hb5-review-denials-tests | cdfa3039073ebac436943a71026b7b6e3ace63da | 2026-12-24 | yes | Review attacks on denied requests: full budget, overtaking, grant after a denial |
| hb5-review-floor | 551980e8654cacc77e7a5c0759266e897db650c9 | 2026-12-24 | no | review: hb5-floor-trim, the quick set |
| hb5-review-floor-tests | 278a3a8a4446624b3c26338b6f28647acc26caa4 | 2026-12-24 | yes | review: attacks on the trim's frames below the write floor |
| hb5-review-h1h4 | 63642dd11142956e26d3e0e90d931cecc28905af | 2026-12-24 | no | Second look at hb5: hb5-h1-h4-fix (af605a5d) against F1 to F5: PASS with conditions |
| hb5-review-h1h4-tests | 0c3be55f7dbb4a4546ea7e467160f5ab2f427871 | 2026-12-24 | yes | hb5 review: a push without a session is no stream that waits |
| hb5-review-h1h4-tests2 | 8417a7d0de611f9616d1c97d3308f551be2c9d3a | 2026-12-24 | yes | Second look at hb5: a failing disk while healing, and a contrary end after it |
| hb5-review-torn | 370e8c8608ec8dd4a8c4c8f24a946f2359dabaaa | 2026-12-24 | no | Second look at hb5-torn-earlier: PASS with conditions |
| hb5-review-torn-tests | 3d538024e30ca0abd67217bcc3ff8f57d90888ac | 2026-12-24 | yes | review tests: attacks on the way out for a torn earlier journal (hb5) |
| hb5-review-torn-tests2 | 0161622cf990862668c14c3aee7d67a7d2624f1f | 2026-12-24 | yes | Review tests: second look at the way out for a torn earlier journal |
| hb5-review-trim-look | 146de78623c835c8a5370e4b91e34ae620383058 | 2026-12-24 | no | review: the number of releases in L3 |
| hb5-review-trim-look-tests | 2e1ec8bcbda1b604d75334bb6ff5ad6a28e7e3cd | 2026-12-24 | yes | review: the loop of the two low nodes, as the lint wants it |
| hb5-round-accounting | 5d8b1007ee3d1c3dd3efdd4228674174b460bad2 | 2026-12-26 | yes | hb5: a trim round counts only if no pass that may hold a release ended as blocked |
| hb5-round-review | d7753a97d16a84db89a2e14522d20eb37dedcce6 | 2026-12-26 | no | review of hb5 round accounting: a waiting release of a copy is missed while that copy is blocked |
| hb5-serve-pin-history | 1bc90774739af83ac7bdf3e2879af69f87c73df1 | 2026-12-26 | yes | hb5 review: lose partner history during a pin read and restart in the other role |
| hb5-slot-prefixes | 976a5375732303e78a4d7ca395ab706bb7fd803d | 2026-12-26 | yes | Check ordinary fragment and prepared positions against all earlier cuts |
| hb5-slot-prefixes-opus | 7783812ab3ba8c4c2e8577dadaf1af4d94305173 | 2026-12-26 | yes | Bind prepared receipts and keep one journal per node in bootstrap checks |
| hc5-review-1 | b934e964318d463c46494bb9b362bba5343b621a | 2026-12-23 | no | hc5, qb5: reviews final, verdict in the first line, runs that were not done |
| i55-review-1 | 1f60131caafa4edffec49a0fce585182a362228b | 2026-12-17 | no | i55 review round 2: PASS (Recover scan counted, hooks pinned) |
| ib5-probes | 11f2c9ea526cd4771d56e515d849feac096a8c6a | 2026-12-23 | no | ib5 review probes of rounds 3 to 5, not for merge |
| ib5-review-1 | 25c3b05d36d42bbef694ccef6f452f63c6c227fd | 2026-12-22 | no | Review task ib5: race run stopped, 4 of 55 packages passed |
| ib5-review-2 | 9fc584bb901cb1fe3fba990e7f57de096addc2d5 | 2026-12-22 | no | Durability review of task ib5, round 2: race results |
| ib5-review-3 | def66c40cdfb739c5eb94d78338794c413cb3a3e | 2026-12-22 | no | Durability review of ib5 slice 2 and qb5: BLOCKED by B1 |
| ib5-review-4 | 41146656204dddf2f4256a45f7a00d9027f7b386 | 2026-12-23 | no | review: ib5 slice 2 round 4, correct the join row |
| ib5-review-5 | d12e00cddaf952a40d4e429f68adbe72a60464de | 2026-12-23 | no | review: ib5 slice 2 round 5, correct the 48x5 row |
| inspect/qc5-1eaf | 1eaf2e338ad956b420c3c82480b4e73a8f681cd8 | 2026-12-26 | yes | zb5: require alias readiness before checking idle IO and resumed stage |
| integration/asker-local | 2e1310f7c3b929024a105ffdfdaac25b63ab2206 | 2026-12-26 | yes | ad5 review: check the detached write deadline and refusal to continue after timeout |
| integration/batch-1a17 | 76fbf8f5fd543ea31b2a711ef6df0d6272576e06 | 2026-12-26 | yes | 9d5: account for the four activation partner reads in the service inventory |
| integration/batch-1eaf | ed09aedf96631014a857671c8438d5c6fce45e96 | 2026-12-26 | yes | cl5 tests: release spent traversal snapshots to bound temporary inode use |
| integration/batch-1eaf-final | 1a17671ca953673be8f7380d29b087e0aa640533 | 2026-12-26 | yes | 9d5: describe the holder wait before and after a cut is issued |
| integration/batch-4e81 | dc49cd3357660da271ecb32f3739c63f3ba051ab | 2026-12-26 | yes | Reconcile every ordinary position and refuse omitted final decisions |
| integration/batch-76fb | b210adb1340105c2c3f6fd781d20a0cd5bd51253 | 2026-12-26 | yes | Merge 9d5 sealed grant decisions with review f7f43a11 and same-stream ordering |
| integration/batch-76fb-clean | 4e81091e619c10382d7e9a9822df4b58cd894353 | 2026-12-26 | yes | Merge 8m5 fixture cache and exec cleanup with independent ownership checks |
| integration/batch-76fb-homes | fb8f11c54c5e86758fd1e439648129c3731dafbb | 2026-12-26 | no | Merge 8m5 fixture home cleanup at process exit and independent ownership checks |
| integration/batch-b210 | 296c31dced316f811bd738c6dc017774d4a65c26 | 2026-12-26 | no | Merge cw3 saved L07 validation with independent replay tests |
| integration/batch-ce2a | e3b282c5b1aca41456b417e1c3df4fc2cbfe28ea | 2026-12-26 | yes | cw3: retain the operator instruction used by preservation reports |
| integration/batch-e3b2 | 1eaf2e338ad956b420c3c82480b4e73a8f681cd8 | 2026-12-26 | yes | zb5: require alias readiness before checking idle IO and resumed stage |
| integration/batch-fb8f | 5520342263df1c5c56551fca0631f204cb0d371c | 2026-12-26 | no | Merge cw3 saved L07 validation with independent replay tests |
| integration/batch-serial | 1c488f21eb5cdb4e7766c4e4c98f41d5dbd09166 | 2026-12-26 | yes | Merge 9d5 successor installation plan test over real grants and the synced seal |
| integration/canary-f2fb | ca44dea40c7c7262a9743eae8d25a0436b0e2e21 | 2026-12-26 | no | zk5: regenerate the NFS7 command inventory for the reviewed watcher handover |
| integration/canary-stack | 681c68b53a0d10e11adf25e029c10c85ddd933b3 | 2026-12-26 | yes | zk5: synchronize the stale ps status fixture with the first rename |
| integration/core-681c | ab796f75dce9d521b466a00f2c8f1e0c3e268c44 | 2026-12-26 | yes | Merge ad5 local requests through the same participant door with review 6194c701 |
| integration/core-876a | bbfdc2967bc9feeb678b71b12a2936d985a17f90 | 2026-12-26 | no | Merge hb5 F7 formation parent persistence with review f7428913 |
| integration/core-ab79 | 956496574bd810b83be64f7173747fe645d7f22f | 2026-12-26 | no | Merge 4m5 replica resync and N1 with review e962018d and confirmation 9bab4bb5 |
| integration/core-ab79b | ce2acaf2ab1f03b7de5c60bcd39284040729c5c4 | 2026-12-26 | yes | Merge 9d5 checkpoint fixture synchronization at each due cut |
| integration/core-ce2a | 7735d13e9a568e06333424aea5bd410f45b228be | 2026-12-26 | no | Merge mb5 inventory exceptions and independent checks f5745ff0 |
| integration/hb5-review | f88dd375fb220657863fb3c4b59c0ca06194219e | 2026-12-26 | yes | hb5 R2: check skipped targets even when every retention floor is known |
| integration/ordered-io | 191f86084de21fe907a0880b88c64759779338f8 | 2026-12-27 | yes | Merge commit 'e83e1c74' into integration/ordered-io |
| integration/planning78 | 0121a7a145e27ab7ba5e4139579959892035f6a1 | 2026-12-26 | yes | Merge commit '5d11e5f7' into integration/planning78 |
| integration/r15-mixed | 68e32152fc252c6eae4e922b427bf0095d985e23 | 2026-12-26 | yes | r15: bind K to the exact selection in its sealed result and reject repeated certificates |
| integration/readdir-fix | 9745568cac05f082a2e30b05086fc5f115730b02 | 2026-12-26 | yes | 9d5: keep the absolute read deadline on sends detached from early replies |
| integration/readers-version-reply | e92fe74f43a1d2581fb522d467bd35082c017f04 | 2026-12-26 | yes | Fit the restart summary within 600 lines |
| integration/resync-next | 6c68c50b4ea2edc0d7f2ed4afc4ecde8e020c0e8 | 2026-12-26 | yes | 4m5: fetch verified checkpoints on a READY bulk session with explicit staging budgets |
| integration/resync-report | 66f2ffb03ccb34ed06f973487092acbf25d3fd06 | 2026-12-26 | yes | 4m5: keep the resync pass and its reports off without a matching policy |
| j45-d45-candidate | d25f53c095085ea3143347740eb4c7f01b82ea4a | 2026-12-17 | yes | j45: gitleaks ignore for the d45 evidence digests |
| j55-review-1 | 25658612bc1dcce26bdd0e16f14533614488d2f4 | 2026-12-18 | no | j55 review round 1: PASS |
| joined-cl5b | 5289ba4659b09e039767e1aaec60df81fbc74a85 | 2026-12-26 | yes | Merge cl5's slice B: the ends of the journals are noted at a clean stop, and a start compares them |
| joined-with-5b | f8dcf9d2021a92b9b743b749e5f7acca91c632a1 | 2026-12-26 | no | Merge r15's slice 5b: the successor's view has the answered writes of other origins (off) |
| k55plan-review-1 | 6fb04d704c489c21de0cf8292824deac0612e46e | 2026-12-18 | no | k55plan: review round 2 (PASS) |
| k55s5-review-1 | 10d315c03587a0c4d97d8cca90fa3b8c7f78117f | 2026-12-18 | no | k55s5 review round 2: PASS |
| k55s6-review-1 | 042ea3f647cb073362ddbd6bac683e86bf0e795f | 2026-12-19 | no | k55 S6a review round 4 (removal of the torn-block merge): PASS |
| l15-review-1 | 8a09847c7cc2621186f2b9b2b13103682dc32ea9 | 2026-12-18 | no | l15 review round 2: BLOCKED (expected client error in docs) |
| l55-review-1 | 844c58d013090d14f7efbdae82b3d866e2265f9d | 2026-12-17 | no | l55 review round 1: BLOCKED (property test missing) |
| l65-review-1 | ecafec7794ec00494654802e2718e98f12413e4d | 2026-12-19 | no | l65: review round 1: correct the merged doc size |
| lb5-review-1 | bfcc232522889a6abac58ff60526bc523ad512ad | 2026-12-22 | no | lb5: fencing review, correct a count |
| lb5-review-2 | 533d00ee1f78815738835b6902fd04909022f736 | 2026-12-22 | no | lb5: independent fencing review, round 2 (pass) |
| lc5-review-1 | 37b32eb0d9f17b75139f635caa1fdb2baf55dac9 | 2026-12-23 | no | docs: review of lc5, round 2, and of tc5 (both PASS) |
| m15-code | bc0f06385a18156529e59aab85a22476d018d281 | 2026-12-26 | yes | Report closure checkpoints outside the initial version gate as unsupported |
| m55-review-1 | 432dfcd760bfa4d3ed6d1b27fdb7030f8ff51242 | 2026-12-17 | no | m55 review round 2: S4 plan revision 2 (PASS) |
| m65-review-1 | 94b1e142312529aba174b56d2fa32d8920f892e0 | 2026-12-19 | no | m65 S6b implementation review round 1: BLOCKED |
| m65-review-2 | e89a2289e1e7e890e6e8390177554df4eaa803ec | 2026-12-22 | no | m65 review round 2 (narrow re-check of c2ef95a): BLOCKED |
| m65-review-3 | efb80f42b1b5bb981328123ea656947412045652 | 2026-12-22 | no | m65 review round 3 (97e4f2a1): BLOCKED |
| m65-review-4 | 12cfb80872791123bb7dd4a79d026ba5730e7224 | 2026-12-22 | no | m65 review round 5 (ae7eeb5c): PASS; round 4 report final |
| mb5-5c-on | 9343430a971a9b43da88578501c8e3ca691e3883 | 2026-12-25 | no | docs: size classes of the index after the merge (parked) |
| mb5-inventory-g1 | cef227bc7f5c9c42640cb726ec70efa273eb1ecc | 2026-12-26 | yes | mb5 review: test two edits that retain each launch word in the reviewed file |
| mb5-review-1 | f4966ba07e7a03d24fb429302f061edfd6624da6 | 2026-12-24 | no | Review of mb5 slice 5a, the launch guard: PASS with conditions |
| mb5-review-2 | f1016bf60d0c31635263a1e4b33df799c2f8508f | 2026-12-24 | no | Review of mb5 slice 5b, the permit file: PASS with conditions |
| mb5-review-5c-on-tests | 475a5ac014583340f7084216db693d0545213821 | 2026-12-24 | no | Review of mb5-5c-on: the real output of zpool list as a test |
| mb5-review-authorizer | ff68974f9f1f43d7c3107486003a8c7dfa1e1814 | 2026-12-24 | no | Review of broker-end guest by guest: result of the quick set |
| mb5-review-authorizer-tests | b5beb9a4b166a4f3774b98f8d41fd8726f738891 | 2026-12-24 | yes | Review of mb5-authorizer: a value that was never used |
| mb5-review-before-run | 02a28474bcbfc23e6a4c66880638a3e3ce2081c2 | 2026-12-24 | no | Review of mb5-recorded-stop-2, fifth part: the checks |
| mb5-review-before-run-tests | 05e55d7ed5b393d76d60a0f7ff418869eba8cf70 | 2026-12-24 | yes | Review of mb5-before-run: attacks as tests |
| mb5-review-broker-end-tests | 891914765c8606bee7183c065a95ab7b0822ef49 | 2026-12-24 | yes | Review of mb5-broker-end: shorter selectors in the tests |
| mb5-review-collateral-tests | 7bdd6793259cd258bb2c040d3ad033fc54fb233d | 2026-12-24 | yes | Review of mb5-collateral: attacks as tests |
| mb5-review-fd-tests | 2548532de65433afd9694f3afa0646d51dc9567e | 2026-12-24 | yes | Review of mb5-local-fd: attacks as tests |
| mb5-review-guest-by-guest-tests | e395278e97fbba9910a847ed64c25baaa9479581 | 2026-12-24 | yes | Review of broker-end guest by guest: attacks as tests |
| mb5-review-k1k2-tests | 4e4bcd44316951acb2ed81e98fc425455c2aa1aa | 2026-12-24 | yes | Review of mb5-k1k2: attacks as tests |
| mb5-review-l1l4-tests | 3e1898b42a5e80b77b72526b796edb281542b222 | 2026-12-24 | yes | Review of mb5-l1l4: attacks as tests |
| mb5-review-last-look-tests | d2cb62590da94f007723a3f4a82f4ac00bf5f8b4 | 2026-12-24 | yes | Last look at mb5-recorded-stop-2: the longer time of a recorded exit, and the first check |
| mb5-review-local | dc5c097177ed6599c0ec1bddfdff5e4afb17b873 | 2026-12-24 | no | Review of mb5: the later change of the race test |
| mb5-review-local-tests | ddaec16bc77724555ccb04d0341f850db057e4dd | 2026-12-24 | yes | Review of mb5-local: attacks as tests |
| mb5-review-n1n4-tests | d6901ff60d88197ca6d49ee498b644d4a69e4b1d | 2026-12-24 | yes | Review of N1 to N4: attacks on the stored proof as tests |
| mb5-review-recorded-stop-2-tests | add8d03236c49e50f5aec309322f5c04767d1272 | 2026-12-24 | yes | Review of mb5-recorded-stop-2: attacks as tests |
| mb5-review-recorded-stop-tests | f9d032206723cb97694e6ed4ffb59c9ca6ba638e | 2026-12-24 | yes | Review of the cures of D1 and D2: attacks as tests |
| mb5-review-step8-show-tests | ed406db3fa1c23bdcc34cf13b9c8fa22d7990f9e | 2026-12-24 | yes | Review of mb5-step8-show: attacks as tests |
| mb5-step8-show | 0683c7309d41d637bb230b44f4c1a13889076bd6 | 2026-12-24 | yes | fence: a damaged proof is not completed; another policy needs the old build (mb5) |
| mc5-design | 5e1263c2164a3a6869abad49da4f50b79631c637 | 2026-12-23 | no | mc5: design of one automatic restart after the NFS daemon was killed |
| mc5-evidence-review | e380f32d7db1ec7f75e16dd32828ad80a2b06c2f | 2026-12-26 | no | Review of mc5's evidence: what ran, and one test of normalnode that failed once |
| mc5-excl-codex-review | f9dd6375cca22e8ca23c88d1c8570d9afd2d5894 | 2026-12-26 | no | Review 8m5 exclusive creation at 8c5aadf8: PASS |
| mc5-excl-one-step | 8c5aadf8fa7f29e468c37fc46f4a2ad9bb25b5d1 | 2026-12-26 | yes | normalnode test: the intent of a CREATE with times is refused, not made without them |
| mc5-excl-review-astra | 7bfac356eff156a7547040772bb3b6c020c0246d | 2026-12-26 | no | review: report of 8m5 exclusive CREATE as one frame |
| mc5-gap-ms | 051b3bb2b7e50610ce48533cc9b15bf4067c911c | 2026-12-26 | yes | mc5: a gap of M1 lasts as long as asked for, counted in milliseconds |
| mc5-kill-inside | 9d1106c87bdbcd766de9f6097c4281197c4a0cb6 | 2026-12-26 | no | K2: what the trials with the cured server and the way back from a refusal showed |
| mc5-kill-inside-review | ddd77b56c604ae970267bacafe5f2a02ffcd3c6f | 2026-12-26 | no | Review of 8m5: what ran |
| mc5-kill-inside-review-tests | f298ff2d2d68f61eea5c7c2ef9f0eae37f0e6d5e | 2026-12-26 | no | Attacks of the review of 8m5: the report's name, no unused import |
| mc5-pair-evidence | f2037a14f0a2c9c08cbfcf0ccee89f0e127d7eba | 2026-12-26 | yes | mc5: what the evidence says and what is due before the key (review's C1, C2) |
| mc5-review-1 | 20f25016a028d06d6352192938b1a68e8adeb0fe | 2026-12-23 | no | mc5: independent review of the design restart after a kill: PASS |
| mc5-review-2 | 8b7a3befe620e539b85c094686f6593988f114ae | 2026-12-24 | no | Second look at mc5, slice 2: main has moved on |
| mc5-review-3 | 0787fa9b1bcc977b8cc14122f88e7e4d91a399d9 | 2026-12-26 | no | docs: the third review of mc5 is in the index |
| mc5-review-4 | 0283032708363747019f64d8839abaf13c33b450 | 2026-12-26 | no | Fourth review of mc5: the gap of M1 in milliseconds is right |
| mc5-review-4-tests | e4b40a8986436d6143ab81531be87b418f24d0c5 | 2026-12-26 | yes | Fifth look at mc5: attacks on the cures of D1 to D7 |
| merge/ad5-m73 | 67aa0b25a28466bd665a2b7ad3e7af53a207ba0e | 2026-12-26 | yes | Merge commit '2900d7a5' into merge/ad5-m73 |
| merge/handoff-final | 443752f44aaa05aea106e759da8a939044255027 | 2026-12-27 | yes | Record the final tested code, incomplete M1 path and handoff inventory |
| merge/ordered75 | 27b0571ec0c6d0096b30c9aee91fc79496f62884 | 2026-12-26 | no | Merge commit 'dad3f167' into merge/ordered75 |
| merge/ordered80 | 410ca9c91e9ea6bf8b8affc50b8471d1b4cde521 | 2026-12-26 | yes | Merge commit '01b95d76' into merge/ordered80 |
| merge/ordered97 | eb747de504887b5020f45a7f363ff04f294191d4 | 2026-12-27 | yes | Merge commit 'bc1eb288' into merge/ordered97 |
| merge/proof81 | cfb96c989315082014c1aedbfb6fbcd0c7cb9431 | 2026-12-26 | no | Merge branch '9b5-delivered-write' into merge/proof81 |
| merge/proof90 | 08473e92e9b62eb9ac9276247aaf4c1548ca6926 | 2026-12-27 | no | Merge commit '10a4566e' into merge/proof90 |
| merge/proof90b | 3acdb4db0ff2034c13903848de1431e8ae834c31 | 2026-12-27 | no | Merge commit '10a4566e' into merge/proof90b |
| merge/proof90c | 43ebcad422b4fbde4978d519a46af1d00df3bb3d | 2026-12-27 | yes | Merge commit '10a4566e' into merge/proof90c |
| merge/rejoin106 | 3a9f3123243a1df74714523a6239164d2f9c3dbd | 2026-12-27 | yes | Merge commit '788a83c2' into merge/rejoin106 |
| merge/replica77 | 14d8726d166f0ceca523d7cbe614f0a24928573c | 2026-12-26 | no | Merge commit 'dad3f167' into merge/replica77 |
| merge/replica78 | c926411fda8150e1bed64089a2479103a8935245 | 2026-12-26 | yes | Merge commit '0121a7a1' into merge/replica78 |
| merge/rvfinal | b781b280e41ce778f309412e65f4350082a77c5a | 2026-12-26 | yes | Use a valid position-two frontier in the mixed stream fixture |
| merge/rvreply | 69debb778dc0d214674577306a6fe088caa0964a | 2026-12-26 | yes | Track the shared serial critical section for first seal and replay |
| merge/serial71 | 7091114e464de60df0f16b751ae8a80c6cde0ddf | 2026-12-26 | yes | Integrate reviewed restart, retained grant, workspace warning and serial plan changes |
| merge/serial71b | c7a97e832e0039274395ed9fb76006166c6fed24 | 2026-12-26 | yes | Document the sequencer right guarding first seal and internal cut checks |
| merge/zb5-m74 | bdc1dfbad6f91dd839d623efc09ebff18fc965ba | 2026-12-26 | yes | Merge commit '9976726e' into merge/zb5-m74 |
| n55-review-1 | 0cea4ce1e66c6710fa2d1cc76f34dc1c1a28b57c | 2026-12-17 | no | n55 review round 5: PASS (lost-redo journal peak is 328 MiB, not 296) |
| n55-storage-design | 882c34bd58661e2ba309591b90b1ff3823ad80b0 | 2026-12-17 | yes | n55: storage core design, revision 4b: fix the round-4 findings |
| n55-storage-design | c00dc6a07bb2a7fd268658e4c4f3059bf8d102c0 | 2026-12-17 | yes | n55: round-5 fixes at merge (328 MiB peak, 5.3 rules, README) |
| n65-review-1 | 57aaafa9ab42b155eb9baab07d471fe9744fc52e | 2026-12-23 | no | n65: review round 1 report (BLOCKED: heartbeat write races the dead-man) |
| n65-review-1b | 44ee7bca0227e71c17f33c3c8c7986450e128282 | 2026-12-22 | no | n65: review round 1 report (BLOCKED: one false-pass test) |
| next-stack | debb3e4d2502ab0584b8445e0eda7eec6b7e3fa3 | 2026-12-25 | yes | normalnode tests: a stopped A gets B's acceptance before the sweep and after it, each on purpose |
| next-stack-2 | 2f85b5d5ee1aec43bad382994e5c5ca2675f9ac7 | 2026-12-25 | yes | tk5 tests: the heartbeat of the future stays in the future until look has read it |
| next-stack-3 | 27e2832113f487601102bc24f39efbb09b23d495 | 2026-12-25 | yes | Merge rare-tests-3 (the lines of the etcd watch are waited for) |
| next-stack-4 | f377421cf2be3c20b678c9a18468228f649c8a0d | 2026-12-26 | yes | Merge wk5-vms, the third look's cures (bhyve's helpers are no VM; a start judges by the list it has just read) |
| o45-d45-join | 1ae59c3a253ffab5e9ad37e2b91c4105bb4aff2b | 2026-12-17 | yes | o45 review round 1: fix the exporter ring sizes and apply the notes |
| o55-evidence-1224 | 1161d8d832d70e774a09128bd3348e92e71aeeaa | 2026-12-24 | yes | o55: the power-cut test passed, plain and with --trim, and what it does not show |
| o55-evidence-review | 6d81594b0ef0dec887b5caa7610d92371bb3ed21 | 2026-12-23 | no | o55: independent review of the power-cut evidence r2, r3 and r4 |
| o55-lab-review | 6ca958feb137ade2feb6c76fc26a4404e3404938 | 2026-12-24 | no | o55: review of the two changed rc5 tests (25ba0b01), section 7.7 |
| o55-review-1 | 95213cbbaaa3c1b561a0b52ce004382925e469de | 2026-12-23 | no | o55: short review round 3, PASS |
| o55-review-flush | 09f28e16b98577b54a718dc9f3d9b268e4561e26 | 2026-12-23 | no | o55: review of the flush disk, PASS |
| o55-synced-seq | 0f0ad872b170918b4c63d903a2162245fad02ef9 | 2026-12-23 | yes | powercut: the frame of a synced cut decides about a lost block |
| o55-tool-review | 121c32fe0c3493deaf09a22f630d1005cedaf809 | 2026-12-23 | no | o55: review of the power-cut tool, round 4 |
| o55-tool-review-tests | 113bbaef9715b8fa5886951e0ef29b0dfed2d019 | 2026-12-23 | no | o55: the mirror of a disk that leaves out syncs |
| o55-vm-reap | 4b4363e0d8005aaac1e5becde0bda18956dafb22 | 2026-12-23 | yes | o55: power-cut-vm.sh starts the VM again after a cut that is not reaped yet |
| observer-report-1225b | 1eccd30c75a35cd304b9909fe495c48f3f21054e | 2026-12-25 | yes | docs: progress report, qc5's lab run passed; estimate stays 45% |
| observer-report-1226 | de63ad07063bc40b58ae35643f7f846c30efd8e8 | 2026-12-26 | yes | docs: progress report, the canary's rehearsal passed and f3 carries r2; estimate 47% |
| old-pair-r3 | e7505b863efb20e3dcc80aba61c2c48fcdedd8b2 | 2026-12-26 | yes | Evidence of the removal on the local pair with the final start, r4: PASS (7m5 E3) |
| old-pair-r3-review | 6e66e4be003f740a0b88b00fe6742526162a04b4 | 2026-12-26 | yes | Review of the pair's runs r3 and r4 (7m5 E3): PASS with conditions; tests of their raw files |
| p15-review-1 | 3ddc9e56f9abb8da0ea37faf1945461ca7501c0d | 2026-12-22 | no | p15: review round 1, BLOCKED (drop at merge) |
| p15-review-2 | 9b43dc5c270b72af2b13baecc4a2eb9e384500cd | 2026-12-22 | no | p15: review round 2, PASS (drop at merge) |
| p45-exporter-holds | bcbd5c5a14df0e8d8d7f6fd87272276bff8a0e12 | 2026-12-17 | yes | p45 review round 1: fix the wall-time bound, the default fix and the busy floor |
| p65-review-1 | 513ec96c67c20a33c6ac4f78d1d5399accf27406 | 2026-12-23 | no | Review p65: blocked on two points, tests and fakes only |
| plan-report/20261212-recovery-split | 606e068df441f7d7378c6e4b5725ee65f63e2084 | 2026-12-12 | no | Plan report: split dr3/er3/fr3/gr3/8r3 into RC01-RC22 and W1-W4 |
| plan-report/20261212-replication-split | 05185f10ea86abcd0884ce0b7a0eedc1bb413440 | 2026-12-12 | no | Plan report: split replication chain 4r3/5r3/7r3 into 22 tasks |
| plan-report/20261213-emergency-membership-split | f0a82325f89089c3198df3d1278d0595889f261f | 2026-12-13 | no | Plan report: split lr3, mr3, rw3, nr3, rr3, pr3 into pre-zq3 tasks |
| plan-report/20261213-sim-snap-ops-split | 473f517a8e7a1beec1eb7e287c1a6aba24a90de2 | 2026-12-13 | no | Planning report: pre-zq3 split of hr3, or3, qr3, lz3, lv3, 8w3, 9w3, ur3 |
| power-cut-start-zfs | 563911aa760087eec53fae45e63468ee56432d28 | 2026-12-26 | no | powercut: cuts in a start, a clean stop and a removal of old workspaces |
| prefix-check-pace-review-tests | 9a7c5732dcb310672081cc7d5cdcb96fbb920b70 | 2026-12-25 | yes | Review of the pace of the prefix check: attacks as tests |
| prefix-check-trim-review | c23a44e29fed98b45f56f61b2cee26eec5a19b3f | 2026-12-25 | no | Review of the pace of the prefix check: result of the quick set |
| probe-close-any-step | 9fc51fac3680b32f643222143d36e7a6c70ad3d7 | 2026-12-25 | no | probe, not for merge: what is there when the trim counts as done and a released file is left (with the cure of |
| probe-close-any-step-before | 6fecf8e696ca070fcd697989a8d40c1971002ef1 | 2026-12-25 | no | probe, not for merge: what is there when the trim counts as done and a released file is left (on 8c5f3d1b, bef |
| probe-logs-1 | 5788247bfd7439297ce0ac9382bca389cef7ce36 | 2026-12-26 | no | probe logs, not for merge: the file left twice in 1180 runs, a race in the low nodes test, two reds of an etcd |
| q15-review-2 | 53daa818b1d8f064049d624851a44bf83fa1daee | 2026-12-22 | no | review q15 part 2: final, blocked on two findings |
| q15-review-3 | e77de2749b467cf60258eb8110288682e4e729c0 | 2026-12-22 | no | review q15 part 2, round 3: PASS |
| q55-review-1 | b0e9dc06ae57cd6b4cbbd91ed83958369f19b1e8 | 2026-12-18 | no | q55 review round 2: PASS |
| q65-opid-trim | d1d9bf510c697b39f54d0f337a53936a2f94f6a4 | 2026-12-22 | yes | q65: report (drop at merge) |
| q65-review-1 | bb3127af38e3b9ca407f3580bfbda2144d78a62b | 2026-12-22 | no | review q65: round 1 final, PASS |
| qc5-evidence | abc0c26367ebf08c263e6a169e9f8e153d716950 | 2026-12-25 | yes | qc5: window 2 passed on f3 (r1): conditions 2 to 6, 8 and 9 of guest_vm are met |
| qc5-review-1 | 6aa0a6cedb4c188415f2ef28e848d6f8ebf21dfd | 2026-12-23 | no | qc5: review 2: say what was not run |
| qc5-review-3 | 6ff2fdde818147b676b991b5dbcb2c3a533b1364 | 2026-12-25 | no | Review of qc5-window-2-fill: PASS with conditions (the hashes before the tag; a restart of f3 before the windo |
| qc5-review-window-2 | 95bc7d05c8e2fe4eb7835064ffed603fac5a309d | 2026-12-24 | no | qc5 window 2 review: results of the last checks |
| qc5-review-window-2-tests | e7740837ac79e77de3ec540e7fab3319fa7068a7 | 2026-12-24 | yes | qc5 window 2 review: tests of the cures |
| qk5-canary-review | b346823c7e4575526afd86a5a6cd6c9bb99ac3ea | 2026-12-24 | no | qk5 canary dataset review: the checks of the second look |
| qk5-canary-review-2-tests | 860c302450f5cbfc9a7650fc2d4e41f0bd8b1dfc | 2026-12-24 | yes | qk5 canary dataset, second look: a late destroy that outlives TERM |
| qk5-canary-review-tests | ccd0ba31ed21adc0add9d55241afab102eed8d8e | 2026-12-24 | yes | qk5 canary dataset review: drop a case that is no valid YAML |
| quickset | b0142d08bb14dc75903504f5990d0c85abaa1cfe | 2026-12-23 | yes | tools: the quick set before a merge as one script |
| r15-4d4-trim-test | 1505cffbb1f347a62eab900fbe3773877547ec1d | 2026-12-25 | yes | normalnode: the test of the trim's stop lets no pass begin before the stop is set |
| r15-5c-independent | dac4ac4a7526ea7eba38834d84e03b672d00608b | 2026-12-26 | no | r15 5c review: tests for mixed-chain checkpoint proof and the A/C mix |
| r15-5c-mixed | 056a517fd056336c09e95b0a1eab4cfe772e472b | 2026-12-26 | yes | r15 5c: recover from a proven mixed checkpoint; take an offered base only if it matches |
| r15-archive-coverage | 2fd691ad7c6c5a68333d437f77fa4f76f89f3d57 | 2026-12-26 | yes | Verify each requested mixed archive prefix against its own sealed journal |
| r15-archive-origins | 0dd56e9d97104d1380d7b6d353adb59abb67b65c | 2026-12-27 | yes | r15: exercise duplicate origins within the 32-prefix limit |
| r15-archive-proof | 7a5f2572e63b3184b0a50f1f887a505d86dc6b66 | 2026-12-26 | yes | r15 review: check an empty first end without relying on selection |
| r15-archive-reader | 2a8d4c8859b3ea1327fa61231b99220bb0d37909 | 2026-12-27 | yes | Review mixed archive reads against wrong store scope, missing origins and crossed evidence |
| r15-archive-replay | d3c00a6db5f75be6037c91ec9fcf33ff7363918c | 2026-12-26 | yes | Clarify the archive exception to full journal input |
| r15-captured-images | 884d8864f1a515cd388f53b7edc6c3795a19388c | 2026-12-26 | yes | r15: check original ordinary write receipts including newly allocated files |
| r15-checkpoint-prefix | 1d48b69732c6ee98c75617e328420bf03cb94b9a | 2026-12-26 | yes | r15: check every offered receipt under its immediate successor epoch |
| r15-fix | 207495c99c54e8b777d2f55836a5ff9379096beb | 2026-12-23 | yes | Merge remote-tracking branch 'origin/main' into r15-fix |
| r15-g09-report | 1edf949f280eb561005e22a3a47cbd7b96c8faaf | 2026-12-24 | no | r15: report, the number of open mutations and what the slot test saw |
| r15-one-order-4d | bd5d15ce120ac9d3990c620d10665904693f9b68 | 2026-12-24 | yes | One order, 4d: the text after its review (C1 to C4, C6; what C5 needs in 4d-2) |
| r15-one-order-5 | 370b07664d7bef362bf036df28ab0a166c7c1b2d | 2026-12-26 | yes | origintxn: a test that a missing journal waits at once where certificates may not stand for it |
| r15-one-order-5b0 | b7149dbfbf21559393d691041d912d403d6cda3b | 2026-12-26 | yes | Merge main (d5f805d5) into r15-one-order-5b0 |
| r15-resume-fix | 052340758bf8071702304e8ad6cc47f86281f1ba | 2026-12-23 | yes | r15: report, updated for the resume review (drop at merge) |
| r15-resume-review-1 | 8c78fe45b796b0ca863f73089be26900ef4d21b6 | 2026-12-23 | no | r15: review of the resume part, race results |
| r15-resume-review-2 | a59694162625a3866c289252cef12ce1ce0c9f0f | 2026-12-23 | no | r15: verdicts for the merge, suites with and without a result |
| r15-retained-ranges | a7d91c37eeafacf0d4863c0ffd9fa7730aae9db7 | 2026-12-26 | yes | r15 review: select a real source before comparing Through against another stream |
| r15-review-1 | 28657b277560393d4d3125dbee2eca7a8091ec2d | 2026-12-22 | no | r15: review round 1 of slice 1, BLOCKED on three findings |
| r15-review-2 | ef7e15541649efc529029f3801a1c1198ee46125 | 2026-12-23 | no | r15: review round 2 of slice 1, PASS |
| r15-review-3 | 2eecfe9f766ca2c4a2d2f03c49ea10543c5622b3 | 2026-12-24 | no | r15: third review, findings C and D are met (drop at merge) |
| r15-review-3-tests | 425120dfcdd612e8baa568b76838440af13126d9 | 2026-12-24 | yes | fsservice, verify: attacks of the third review of r15 |
| r15-review-4a | f9d8f3e26d8bc5fce416653d631297c752e26017 | 2026-12-24 | no | Review of r15 slice 4a: PASS with conditions |
| r15-review-4a-tests | 2f7cc11251f95de03c4c35d9e881d398610a6ee4 | 2026-12-24 | yes | Review of r15 slice 4a: runs under attack (three tests are red on purpose) |
| r15-review-4b | eae9faa4a57fe0631202b7b29e6c1dbfe8aeee98 | 2026-12-24 | no | Review of r15 slice 4b: PASS with one condition, due with 4d |
| r15-review-4b-tests | 8372a4717e969f46ca1bac902c802ce3e8f79c6c | 2026-12-24 | yes | Review of r15 slice 4b: an unseen write, and phase grants in a manifest |
| r15-review-4c | 6c2863c63dcb78740bc90d0f12d70a6fd6adcefc | 2026-12-24 | no | Review of r15 slice 4c: PASS with conditions, due with 4d |
| r15-review-4c-tests | 4e7a5ac34df696d145adb10d661ca9ae641729cc | 2026-12-24 | yes | Review of r15 slice 4c: attacks (two tests are red on purpose) |
| r15-review-4d | 5ce933be2885c39cee2fd940374bfe49a7155923 | 2026-12-24 | no | Review of the text of r15 slice 4d: PASS with conditions |
| r15-review-4d-tests | fb17e37d32414248a497188686abc36a3875f497 | 2026-12-24 | yes | Review of the text of r15 slice 4d: three questions to the code (one test is red on purpose) |
| r15-review-4d1 | a045f648fd69c95505344f55f28afbab180776a8 | 2026-12-24 | no | Review of r15 slice 4d-1: PASS with conditions |
| r15-review-4d1-look | 4fe84fe8517ccf4583703181986f93b13d622cb3 | 2026-12-24 | no | Second review of r15 slice 4d-1: PASS with conditions |
| r15-review-4d1-look-tests | 283eed97cbe31865137575290026375dfc172f05 | 2026-12-24 | yes | Second review of r15 slice 4d-1: attacks on the cures (five tests are red on purpose) |
| r15-review-4d1-tests | 5acd71f8d70dc2c5723184ebe56c64ec5ae8346a | 2026-12-24 | yes | Review of r15 slice 4d-1: attacks on B's word, the row and the answers (seven tests are red on purpose) |
| r15-review-4d2-look | be19841b0e59aa7e9ab8d5c16640bb60d2754633 | 2026-12-24 | no | r15 review 4d-2 (look): PASS with conditions W1 to W3 |
| r15-review-4d2-look-tests | f57ad0ff616e8f736e9f706cc245d98236d9d9fb | 2026-12-24 | yes | r15 review 4d-2: a proved outcome stays behind a stuck holder |
| r15-review-4d3-look | c8621f99ce1fe1c115be335d8f785b2f66476680 | 2026-12-25 | no | r15 review 4d-3: report, PASS with conditions X1 to X4 |
| r15-review-4d3-look-tests | 0d2d3ecac798632fb8cb076ffffc63619587ea88 | 2026-12-25 | yes | r15 review 4d-3: a transaction right behind an unpublished write |
| r15-review-4d4-look | aa82c71378d98453b69ba2a0969d9981baeeb5eb | 2026-12-25 | no | r15 review 4d-4: report, PASS with conditions G1, G2, K1, T1, Z1 |
| r15-review-4d4-look-tests | 18eacbdced864500ea4d8cfd1ec05617ee87859a | 2026-12-25 | yes | r15 review 4d-4: the switch as the linter wants it |
| r15-review-4d4b-look | a9034ba4d15b84fe4c29c1942a230e3fd61be495 | 2026-12-25 | no | review 4d-4b: PASS with conditions P1, D1, L1, C1, D2, all due in 4d-4c |
| r15-review-4d4b-look-tests | 27b38321ff69faf5876476386a4152938c341fa9 | 2026-12-25 | yes | review 4d-4b: the gate of roles without the client path's disk room asks no disk |
| r15-review-4d4c-look | a54891c26895f0faf068844f0d359ee77db446d6 | 2026-12-25 | no | review 4d-4c: PASS with conditions E1, B1, H1 |
| r15-review-4d4c-look-tests | a9b00bdf27b53e29ee461faffe056012edd733b5 | 2026-12-25 | yes | review 4d-4c: a barrier that fails, one whose word is not proved, and one that ignores its context beside an i |
| r15-review-4d4d-look | d7efb7c12acbfa59dff2eafc64492972e50a8f99 | 2026-12-25 | no | review 4d-4f: Part 3 of the report, PASS with condition T1 |
| r15-review-4d4g | 6b5bc1c4c751c7f97a1c6b22cc274e2628ea5c9a | 2026-12-26 | no | review of the text of r15 slice 5 (part 10): PASS with conditions H1, H3, H4, V1, B1, K1, K2, S1, S2 |
| r15-review-4d4g3-tests | 2a2998168075690264fd59caab700a92cf0125af | 2026-12-25 | yes | review of slice 3a: an answered own write on each disk, two own writes, a journal of A that went back, B's sea |
| r15-review-4d4g3c-p4-tests | 22a48dfb5c45673875411264e85138cd8aaa5a86 | 2026-12-25 | yes | review of 4d4g3c-p4: assert the first look's answer (errcheck) |
| r15-review-4d4g3c-tests | 652d491ed6a916ded797bcd988956b8ec17e9733 | 2026-12-25 | yes | review of slice 3c: the launches of B and the pin, a full pin that nothing of B ends, a writer at a full pin |
| r15-review-4d5-tests | 802639f2daebc92ffaab711572cd73575ac15609 | 2026-12-25 | yes | review of slice 4d-5: the choice of B, the phase look in each order, a successor that names less, a cut replac |
| r15-review-4d6-tests | 46e4640dc94d5ed74c448df900237f0d7d7ab1af | 2026-12-25 | yes | review of slice 4d-6: the pair in every order, a recorded pair read again, the whole look on a healthy chain w |
| r15-review-5a | 5860d550a72fabb53b2623b9f6d86d7cd2810119 | 2026-12-26 | no | review of r15 slice 5a: PASS with conditions O1, O2, O3 (before 5b) |
| r15-review-5a-tests | 3817ba76d48166fc8e1aa26ba429f889d5438b3c | 2026-12-26 | yes | review of slice 5a: an older disk of A without the origin's disk, the sealed disk that the survey drops, two r |
| r15-review-5b | cf84ba7ea4a1b356596b889d6fbc676589d85b9f | 2026-12-26 | no | review of slice 5b: may be merged; PASS with conditions H1, P2 (before 5c) |
| r15-review-5b-tests | 34420718048cc3a8c23c23dcc578d9f8530bb19f | 2026-12-26 | yes | review of slice 5b: the successor's view at each cut of A, and a write of another origin behind a transaction  |
| r15-review-5b0 | 9508690e9f254787a4b0df611f94cd38fc260a47 | 2026-12-26 | no | review of the cures of O1 to O3 of slice 5a: PASS with conditions P1, W1, M1, N1 (before 5b), E1 (before the k |
| r15-review-5b1 | ff4c878851a5be1aed333c1f08c76aa40e810898 | 2026-12-26 | no | review of slice 5b1: PASS with conditions V1, T1 (before 5b), R1, E2 (before the key) |
| r15-review-5b1-tests | 9df1f24d6935953f849cd4486dbdfc68f324609b | 2026-12-26 | yes | review of slice 5b1: every slot behind a place, A's disk that was gone at the first recovery, the same disks a |
| r15-review-one-order | 514ea94372232b63df09037747cd6ad4ab7127ed | 2026-12-24 | no | Review of the text "one order for ordinary and phase grants" (r15 slice 4) |
| r15-review-wire | eadb383a71b02abb634e20f99d20a89ba1214c9a | 2026-12-24 | no | r15: review of the request wire, PASS (drop at merge) |
| r15-review-wire-2 | e63ae0ff493881ca58dd74c59886ebfe638e8375 | 2026-12-24 | no | Review of r15-wire-2: PASS (r15) |
| r15-review-wire-2-tests | 26374219dad7e0a96e8d999c5245248441ff5849 | 2026-12-24 | yes | tests: attacks on the request wire decisions (r15) |
| r15-review-wire-tests | 50f1cf2232886e7c51c054af0dea4064ec349e05 | 2026-12-24 | yes | r15: review attacks on the transaction request wire |
| r15-stored-mixed | effc09e54db09b81274b80b843995971c2eccd4f | 2026-12-27 | yes | Review staged mixed identity and replay with contradictory checkpoint facts |
| r15-unique-source | fef91047d5a3e7c00d164a058afad14915738327 | 2026-12-26 | no | r15 5c: refuse repeated own journal ends before choosing the sealed cut |
| r15-v1-ordinary | 41f183c66322b526aed7b2bcba617bf82fdbb6dc | 2026-12-26 | no | r15: V1 lets A's own write mixed with C's stand behind a taken-back open transaction |
| r35-r37-cause | 8bd1afc498c1bcfd3c5e8feb3edae86a67a6316c | 2026-12-16 | yes | r35: R37-1's likely cause is the view stamp during a recall (docs only) |
| r55-review-1 | 2d654d3ccf3823d544092b65ba6131d7a575ed59 | 2026-12-17 | no | r55 review round 1: PASS (report in REVIEW-r55.md) |
| ra5-review-1b | f28a93233d928f58ff38ef14cf8ac0fed5f2921b | 2026-12-22 | no | ra5: security and exclusivity review, round 1 (report only) |
| ra5-review-2 | 4f3c9678027c29b9d020157aa4efd321ce511c12 | 2026-12-22 | no | ra5: security and exclusivity review, round 2 (report only) |
| ra5-review-3 | 5a4c4729ea58909e2d2a8d5e9d7fde9b0d1f5a97 | 2026-12-22 | no | ra5: security and exclusivity review, round 3 (report only) |
| rc5-r6-evidence | 8be720b83647c76f6820cb3564102b38f7f5aa64 | 2026-12-25 | yes | Review of r6: own check of the evidence, its rebuilt blocks and its first trims from the seeds |
| rc5-r6-review | 7641d8970c6e7d20584326309d61ce6389668834 | 2026-12-25 | no | Review of the trim window r6 (rc5): PASS with conditions, the key stays off |
| rc5-r6-review-tests | ba5909cf3ff250c1f23451fe56f048827bbb2621 | 2026-12-25 | no | Review of r6: own check of the evidence, its rebuilt blocks and its first trims from the seeds |
| rc5-review-1 | 8bf37bad0141536e38bc468c63b5cd4190651d79 | 2026-12-23 | no | rc5 review, round 3: PASS at 76388519, N7 and N8 closed, N9 is wording |
| rc5-review-reasons | 7701fe38c5400e1db9a791a8273a75955956c169 | 2026-12-26 | no | Review of rc5-daemon-reasons: PASS with conditions |
| rc5-review-reasons-tests | d09765a961cbce84310d4a8dc9640cbe46999d60 | 2026-12-25 | yes | powercut: the review's torn tail does not depend on the moment of the kill (rc5) |
| rc5-review-tests | 7c68f853c518f8877d0c306c2e0a4a33c5e4172e | 2026-12-23 | yes | rc5 review, round 3: kills around the floor's commit, the journal lock, small fills |
| rc5-window-review-1 | ea60a6a2c1b77f4e93654b33570008896fbf754b | 2026-12-24 | no | review: second look at the trim window, 21c7c9f7 (rc5) |
| review/7m5-warnings | 46313617e4635bfce099e5d9da40d43a636facd3 | 2026-12-26 | yes | 7m5 document snapshot space, evidence and timeout at remove_old_workspaces |
| review/8m5-told-fixture | 212a627676c656b060ac6f7f1c5b5fcba6150368 | 2026-12-26 | yes | 8m5: require positive reply ordering even on a timeout in the fixture |
| review/9b5-coordinated-capture | e54e72af46a1c7d884a035b43d1e93e6b4804c9c | 2026-12-27 | yes | Review coordinated captures through both books and the reopened checkpoint chain |
| review/9b5-coordinated-hold | 87208d4e156c2465d3bb2a392ac4c231ee121c60 | 2026-12-27 | yes | Review both origins one acknowledgment before coordinated release |
| review/9b5-delivered | c704e136ae1f0aa1af932eccae4614225a70e43a | 2026-12-26 | yes | 9b5: wait for precisely the frames D7 requires each sender to deliver |
| review/9b5-delivered-baseline | c99e84df76b8460a1cc083609f48275d12486791 | 2026-12-26 | yes | 9b5: distinguish delivery and baseline coverage from storage restore fixtures |
| review/9b5-delivered-write | ccb927dc3555600cdc224cf90bc5ec182a947137 | 2026-12-26 | yes | Review gated writes through Unix and handle refusals, space loss and opt-in |
| review/9b5-installed-planner | be07f7edd5a087ed99bfbb7790797f13ab3ba1a9 | 2026-12-26 | yes | Exercise installed planning across a lost binding, changed stream, role and attribute ownership |
| review/9b5-inventory | b4d10e6f07e2bc749a14ed6a7a20bbbb896925cb | 2026-12-26 | yes | 9b5 review: let the test receiver open before reading its inventory |
| review/9b5-planning | 5d11e5f78d7898c9f9f427fac0eefad2c10c38f1 | 2026-12-26 | yes | Check that in-place plan edits cannot change the delivered request compared by Exact |
| review/9b5-reserve | 44d3ecd4a3dba0be0eb5eae47d6a479d241c47b6 | 2026-12-26 | yes | 9b5 review: vary real peer membership on the rebuilt closure |
| review/9b5-survey-cost | 9937569016e9890b3cf52725b8670fbd9a990c72 | 2026-12-26 | yes | 9b5: record measured scan costs under the authority lease and their limits |
| review/9d5-activation-evidence | 206750f201aa53d9404939553274413f9fc5f3a8 | 2026-12-27 | yes | Exercise consumed replica intent, changed interior history and altered activation inventory |
| review/9d5-activation-hint | e739de2efa745f60c2b86a92ac5570bebf2ee3e3 | 2026-12-26 | yes | 9d5 review: require both sequencers and reject partial, mutable or inconsistent activations |
| review/9d5-current-check | 1d7190b98d23fc8f126cfa7da4f4aaf03f82396e | 2026-12-26 | yes | 9d5 review: check read ordering, retries and diagnostic isolation on a held install |
| review/9d5-discovery-check | ceca67a049765e18d29191c5cc42d9a93cacc7f2 | 2026-12-26 | yes | 9d5 review: check split activation, lost reply context and absent discovery |
| review/9d5-first-formation | cc275ed8f7dc4969d175742cbe5646af1673a23f | 2026-12-26 | yes | Require a fresh PREPARED vote after replacing both first voter sockets |
| review/9d5-first-startup | 25ef33df38f75a06bbfe40e0fb0e09c7571652d2 | 2026-12-26 | yes | Require a fresh first launch, renewed coordination and votes for formation |
| review/9d5-formation | 70b3bffeb932115817680f8626b72333f0e2be9e | 2026-12-26 | yes | Require the last authenticated vote on ordered daemon sessions despite complete receipts and a duplicate vote |
| review/9d5-formation-coord | 0ea236c142655dc6b2007a33fa038d003ca05d0f | 2026-12-26 | yes | Review ordered coordination before any live votes and after supersession |
| review/9d5-formation-retry | fa33b57b66587910febd5ab4ee72e6726898b939 | 2026-12-26 | yes | Replace a peer session during both ordered commit sends and check retry preconditions |
| review/9d5-gate-lists | 9c3fc080a350c23874df0e1c3db1a2d30cc93b62 | 2026-12-26 | no | 9d5 review: stop both rights on replay and drain A before barrier data |
| review/9d5-hints-final | 76fbf8f5fd543ea31b2a711ef6df0d6272576e06 | 2026-12-26 | yes | 9d5: account for the four activation partner reads in the service inventory |
| review/9d5-launch-order | e60de8d53f88a87c197b615cb685192a227e55a4 | 2026-12-26 | no | 9d5 review: distinguish resync close and check retries after short and complete writes |
| review/9d5-m1-boot | a4b4d9bfc5e50eb34523d7461173c6f9a74b9608 | 2026-12-27 | yes | 9d5 review: cross live identities and birth evidence at first formation |
| review/9d5-m1-front | 33a5cd5ee1dff407d6bb2a6d6705d847e4fd9346 | 2026-12-27 | yes | Review M1 guarded first publication, uncertainty, read boundaries and authority through reply |
| review/9d5-m1-origin | e000cd856ffd886ee0fadadbde36e70e0426381c | 2026-12-27 | yes | 9d5 check the C origin across dispatch handoff, denial, post-op replies and missing Sync |
| review/9d5-m1-wire | e5b0ec70c16527e444a6ea6c8f4889819229b47e | 2026-12-27 | yes | 9d5 review: independently encode M1 guarded calls, attributes and acknowledgements |
| review/9d5-ordered-absent | d5359af2decebb525066a27b2705cc4419612eb1 | 2026-12-27 | yes | Review ordered rejoin with the partner gone before C publishes |
| review/9d5-ordered-boot | 46349f3547008c9844b9ba66750e0230461d240a | 2026-12-26 | yes | 9d5 review: check boot write order, private history and daemon exclusions |
| review/9d5-ordered-continuation | 98261673423e83f04db40e30e32a169a49fa2382 | 2026-12-27 | yes | Review third-slot continuation against the pre-restart certificate and both journals |
| review/9d5-ordered-drain | e11be40fe3c3829e0b4b7543c40530aa9deedf6d | 2026-12-26 | yes | Exercise exclusion during a running grant dispatch and cover ordered launches without promises |
| review/9d5-ordered-draining | 12902dc2647dd7600b4a080597f9d6f1967252b2 | 2026-12-27 | yes | Exercise one sequencer redial, shared deadline, changed launches and lost STATUS replies |
| review/9d5-ordered-grant | 058e40f7f1116ff73fba6fb98c3a497c51260447 | 2026-12-26 | yes | Exercise exact P3 promise, reinstallation and failed ordered observation on B |
| review/9d5-ordered-pass | 72d9b76ff06dfb8209c1e2bc78e4fcd53bc17154 | 2026-12-26 | yes | 9d5: check ordered daemon restart through the wait for a durable seal |
| review/9d5-ordered-published | 0ca68bac4efcd034e20d12d1240c2ba042f8f8cc | 2026-12-26 | yes | Review ordered published rejoin across the report acknowledgement and changed promise floor |
| review/9d5-ordered-requests | cb84e5ff81e5b66ca75263e8cd225a643d58971a | 2026-12-26 | yes | Review ordered internal plans, grant outcomes and the held report boundary |
| review/9d5-ordered-scope | a7dcdb8b8ad0ddb1d3012afbd080dc3f422cdc36 | 2026-12-26 | yes | Review ordered restart scope before first formation and at admin status |
| review/9d5-ordered-write | aa4c8960224dbaedb2e7a95435d6be3ccdc17296 | 2026-12-27 | yes | Review ordered writes at the exact space threshold, across refusals and in the successor journals |
| review/9d5-partner-history | 168ca369475896deaa125fe90feb94bfe70abc55 | 2026-12-27 | yes | Review exact partner fragment and receipt binding with independent histories |
| review/9d5-partner-seal | 4c4cf5e26d2242a0fc19dc33c681fe98be3222fc | 2026-12-27 | yes | Review mixed partner evidence before sealing and after C reads its report |
| review/9d5-plan | 1c062316be0bb949cc1f0bf77a96e513fd0235a6 | 2026-12-26 | yes | 9d5 review: check the whole ordered plan and saved evidence again on retry |
| review/9d5-plan-readback | bc1eb288d94f34ed63b312fffb4e42906c1e724e | 2026-12-27 | yes | Review readback after cached install intent, replacement and sync faults |
| review/9d5-proof | 0c89bb7d3af17344853df83c63b9c1a84e3a6abc | 2026-12-26 | yes | 9d5 review: refuse damaged proof retries and oversized rediscovery |
| review/9d5-published-install | ae6990d5451f84b3eda52130b2e0a69772d4f68d | 2026-12-26 | yes | Review 9d5 published installation at the held readback boundary |
| review/9d5-published-seal | f045ed54ad070f99463759bf4740fd26e26d9a6d | 2026-12-26 | yes | Check published seals against the earlier result, sequencer retention, advanced coverage and queued barriers |
| review/9d5-real-seal-plan | dbfce66e952b63050ad9b641a9b46837dda5c039 | 2026-12-26 | yes | Bind the successor restart plan to the actual synced journal seal after two client writes |
| review/9d5-report-history | c1abedec4e5065233f066a07e9c904b5cb4353e3 | 2026-12-26 | no | 9d5 review: use a legal second frame and test a second report carrying Torn |
| review/9d5-report-order | 28276ce22b0201d95174da39134b28115bca4f73 | 2026-12-26 | yes | 9d5 review: verify ordering, grouping and retry through the reconciliation step |
| review/9d5-request-ids | ad3a712cb0a766e1d9cd5dd0308e10689330c540 | 2026-12-26 | yes | 9d5 review: use valid directory Sync and hold a grant across reinstall |
| review/9d5-restart-copies | 7fecbe235a5c2c2c8b3fc815ca4912da8e3f09c2 | 2026-12-26 | yes | 9d5 review: follow the copy opening with a seal |
| review/9d5-restart-intent | f906e65b2a09e314b18a43b39902d6ef06393087 | 2026-12-26 | no | 9d5 review: use the ordinary loopback listener after the first launch |
| review/9d5-restart-scan | 3d7e0438ad0379103c04b38d8388a90a88259cf6 | 2026-12-26 | yes | 9d5 review: isolate restart inventories across relists, errors and budget boundaries |
| review/9d5-restart-sync | 9b18a516332e5ba3a3cc094344c0f133f6122781 | 2026-12-26 | no | Exercise missing report sync, uncertain spool, changed replica inventory and post-sync replacement |
| review/9d5-seal-reply | f5786707f7511a968f0d80d7c82c1072a118af51 | 2026-12-26 | yes | Exercise first seal replay after readback error, changed facts and pending choice |
| review/9d5-serial-seal | 94ac437bf2da70dd05446fd4978444390e1e5527 | 2026-12-26 | no | Require A to hold its append lock through seal sync and readback |
| review/9d5-session-daemon | d30d722cc17f42fc052d521d9e582605a4c56e98 | 2026-12-26 | yes | Require A to confirm coordination independently before seal and install |
| review/9d5-session-exclusion | cdf22a87b3f4f9c6fb8cc44b0c53ca6e1529618e | 2026-12-26 | yes | Keep the three-member replica set independent of the additional origin |
| review/9d5-session-install | b5f5ba956a52ca75020a87797098d54066fae65c | 2026-12-26 | yes | Exercise first seal activation against a stopped gate, changed pin and failed tip readback |
| review/9d5-stream-inventory | fad6ef59dd4d1117036109a168cc498aab0a4505 | 2026-12-26 | no | 9d5 review: compare unchanged and changed unlisted volume epochs at equal counts |
| review/9d5-sync | cfc58ede2dee59378bc8a4b1015f2ce4122dc2f3 | 2026-12-26 | no | 9d5 review: apply no-cut read policy to fresh roots and reject unrelated fields |
| review/9d5-wait | 9d0ee6f5f86c1a465e3723d5f383ad7e6210e919 | 2026-12-26 | no | 9d5 review: isolate the delayed publication and keep margin on a loaded builder |
| review/acceptance-targets | 83dc914c9c85968fb276dd96978dfaf6b61220f2 | 2026-12-26 | no | 9d5 review acceptance history and conflicting evidence beside unavailable bytes |
| review/ad5-local-ask | 2900d7a5985434e3902285692e5140b99e3415d1 | 2026-12-26 | yes | Check a local ask across a moved reservation and cancellation at log sync |
| review/asker-local | e0f92284b0c2f093e38edb84da97bbd9b5035866 | 2026-12-26 | no | ad5 review: stop C2 at a conflict and keep unknown verdicts away from Kept |
| review/asker-second | 05d88b2cfb2a622f643e72967fc3e6fff4cc898b | 2026-12-26 | no | ad5 review: check the detached write deadline and refusal to continue after timeout |
| review/book-doubt | 6e05296f82063c310ad9581ebad06943b0f4e1ad | 2026-12-26 | no | hb5 review: isolate the analogous note replay path while the stream is still intact |
| review/book-sync | 2e6c4b57fd73cb8ef9364e71fcee6afab23df8f2 | 2026-12-26 | no | hb5 review: keep warnings unwritable across multiple clean opens before allowing repair |
| review/confirmed-copy | f8f0533b3cd4535fe357f69c1f09174d47a5b6dd | 2026-12-26 | no | 9d5 review: reverse directory enumeration on the second look at two confirmed short copies |
| review/covered-copies | 3e4e89d76b4189b93234452cd957b95035b9bd40 | 2026-12-26 | yes | 9b5 review: replace a receiver during lookup and lose a covered file after open |
| review/cw3-diagnostic | cf27a27067c7abf83f2c6a57bdc40b0608ed8954 | 2026-12-26 | no | cw3 review: isolate volume outcomes and keep removal ahead of diagnosis |
| review/formation-parents | f7428913a715c2a08c44fd7ec386e90ab41f6d73 | 2026-12-26 | no | hb5 F7 review: block child creation on failed sync and verify record retry |
| review/guard-sample | 30f905171d21804ffe9d7bd102e0d43bc2448626 | 2026-12-26 | yes | zk5: check both lock states without racing the simulated PID write |
| review/hb5-bootstrap-wiring | 9385aed9ff9da21c68957423ed00f031f4dc4bac | 2026-12-26 | yes | Bind the receiver to fsservice in normalnode to keep closure tests acyclic |
| review/hb5-confirm | dad62fde1c4662d3ee0941e33f806b66b18bded0 | 2026-12-26 | no | hb5 R2 review: pin a copy after a clean restart with its release outstanding |
| review/hb5-evidence-parents | 3f05f8489c5bbfc020246a146686f8ab196d9660 | 2026-12-26 | no | hb5 F7 review: exercise a reused prefix at quarantine and reject a shared component |
| review/hb5-other-parents | 5d8374ef5eaa73fbebd845a7288927387300216d | 2026-12-26 | no | hb5 F7 review: require durable file names on retry after failed directory sync |
| review/hb5-published-suffix | c2302eea8a2fd74bf5cd93bba5717d1e602231ed | 2026-12-26 | yes | Exercise conflicting publication positions, result coverage and decision changes during bootstrap |
| review/hb5-replica-adopt | 05b7ce4c7b510e0aac996e16505fd13e568e4c79 | 2026-12-26 | no | hb5 confirmation: preserve an accepted frame across a partial adoption retry |
| review/hb5-replica-bootstrap | f945dba9ffd2c59312d8f754f1d476eac6f95d1e | 2026-12-26 | no | Exercise late ROOT and claim loss, disk doubt and legacy handle cleanup during private restore |
| review/hb5-replica-readback | f57fe3a0d2b51bb1fa4fd8768c02c88cef78e8cb | 2026-12-26 | no | hb5 review: send the true suffix directly on the same live receiver |
| review/hb5-retry-sync | 0a749e871edc453d80dcdf5bfb15d077c9836b39 | 2026-12-26 | no | hb5 F7 confirmation: require sync of partial coverage and handle a late object close failure |
| review/hb5-slot-prefixes | 923b7232ef3fd8a44ced5258c8d6f3fe6f993e39 | 2026-12-26 | yes | Keep ordinary DECLINE replay valid without a prepared receipt |
| review/hb5-slot-prefixes-opus | f654e510ff01f385d525b356f481f2dc89434f75 | 2026-12-26 | yes | hb5: say in the spec and at the checker that a restarted node is refused |
| review/hb5-stage-room | 829a50bcdce06470ccd4acc79b35583cb4013063 | 2026-12-26 | no | hb5 review: check the final pointer budget, pinned retry and total charges |
| review/hb5-trusted-frames | eabd1347296d55bdaac56fdef087f1550af02d69 | 2026-12-26 | yes | Review hb5 grant rereads, protected result consistency and predecessor images |
| review/holder-manifest | def3e42a1ac1e1289538e4d0a2347191fc26eb7f | 2026-12-26 | yes | hb5 review: refuse every piece requested under a replacement manifest digest |
| review/install-plan | 2e1fb16a5c8a6354a7589dceeefd9af0b29abadb | 2026-12-26 | yes | 9d5 review installation retry with mixed grant decisions and differing saved records |
| review/m15-code | 5e2e535f95abc2b103a3c66fa32bfdff69c698a1 | 2026-12-26 | yes | Check a normal frame for a foreign volume and a rolling peer through bulk and control close |
| review/mb5-inventory | f5745ff0cf650bb3e08f859c8539054f6318134d | 2026-12-26 | no | mb5 review: test two edits that retain each launch word in the reviewed file |
| review/mixed-retained | c91fb972d2de984bd17819b3157c14c9e25d631c | 2026-12-26 | no | r15 review: select a real source before comparing Through against another stream |
| review/nfs7-home | 577c89510e058c8fed1c7cf80ef568d0cce02244 | 2026-12-26 | yes | 8m5: check creator and directory identity on fixture cleanup |
| review/plan-retry | be1ee9cedb1e3c9e160eed403ebfe65892c03740 | 2026-12-26 | no | 9d5 review: confirm all three fresh disks before exercising the dispatch queue |
| review/queue-room | bd9cd4f7d6b8a0486c6bcd92a3e759fe9b780c9a | 2026-12-26 | no | 9d5 review: check pre-grant timeouts across lost replies, failed sends and uncertain installs |
| review/r15-archive-origins | 9ff26913426cb576c3ebb1f60d8bc6624afa238d | 2026-12-27 | yes | Exercise shared archive replay limits, independent tails and later checkpoint checks |
| review/r15-archive-proof | 7a5f2572e63b3184b0a50f1f887a505d86dc6b66 | 2026-12-26 | yes | r15 review: check an empty first end without relying on selection |
| review/r15-archive-reader | 2a8d4c8859b3ea1327fa61231b99220bb0d37909 | 2026-12-27 | yes | Review mixed archive reads against wrong store scope, missing origins and crossed evidence |
| review/r15-archive-replay | eb228b5d4614fa6b0492015374abfbb90b12fc93 | 2026-12-26 | yes | Review r15 replay against independent disk witnesses and interleaved streams |
| review/r15-capture-confirm | 42ad74de3c611b8875db37930f4074138d37b555 | 2026-12-26 | no | r15 review: compare publication through a sequencer write and remote chmod |
| review/r15-cover | dad3f1670c3a44e656686b06fda6168cb3d618d3 | 2026-12-26 | yes | Review mixed archive boundaries across two sources, extra bytes and lost own end |
| review/r15-prefix | f37f619a40dad6fea15b3ae71433a382140009ce | 2026-12-26 | no | r15 review: a prefix without effects still owes its refusal and its proof before retention |
| review/r15-proof | 2b73f7f1a1c48be314a17cc6d9afeaf7a2d29f92 | 2026-12-26 | no | r15 review: check the final selection against an earlier sealed slot and V1 across two open claims |
| review/r15-publication | 0bd196e298c3de9307c039048f8b9dc630f0810c | 2026-12-26 | no | r15 review: read CREATE from the retained grant of the published result |
| review/r15-stored-mixed | effc09e54db09b81274b80b843995971c2eccd4f | 2026-12-27 | yes | Review staged mixed identity and replay with contradictory checkpoint facts |
| review/readdir-confirm | 6a7d22a7deff05adb74913478823aaa73c4e28bf | 2026-12-26 | no | 9d5 review: preserve nonempty legacy READDIR bytes and expire old serving cursors |
| review/readdir-second | cb07a64697f978626c18dc6de6b8dd51d13bdd9d | 2026-12-26 | no | Confirm READDIR serving UUID, mode isolation, cookie endpoints and Send deadline |
| review/replica-claims | 6d3ad437a2add7d03482279b41d8d50be8f88383 | 2026-12-26 | no | hb5 review: preserve an unverifiable claim stage and retain names across unlink errors |
| review/replica-sync | fc1c3d7b23c7f76b22db6fa41e7fd137db2f0121 | 2026-12-26 | no | hb5 confirmation: require the claim directory sync before installing an existing stage |
| review/report-bytes | d75501c4460bb248ca349f505fd8b82bac986b6c | 2026-12-26 | no | 9d5 review: reject a COMMIT outside the sealed report prefix |
| review/report-floor | e463ee4214a24c37a7987869d4008fe929df4e90 | 2026-12-26 | yes | 9d5 review the inspected report end and isolation of a later retry |
| review/restart-coverage | 5337f05f30b9b42c035e525fce996625c8fc1838 | 2026-12-26 | no | 9d5: check copy-only reseeding and replacement coverage retries after buffer reuse |
| review/restart-interlock | 9c97b2afa3df30389e9043eff7cde2f9ea28de4f | 2026-12-26 | yes | 9d5 review: check the reservation without an install and after a failed receiver start |
| review/resync-confirm | 9bab4bb52d1dbd73bc8ba08ed14660605b88c4d3 | 2026-12-26 | yes | 4m5 review: exercise sequencer reply budgets, capacity and manifest selection |
| review/saved-oracle | 9d3b4a292ad967d3c98c82cdac37b1f08b67423b | 2026-12-26 | yes | cw3 test incomplete saved counters, contradictory receipts and second-volume replay |
| review/seal-replies | ac22e9fb8a4e60616f730a7bc182385f656c2b7d | 2026-12-26 | no | 9d5 review: isolate discovery and seal submissions from adapter reuse |
| review/sealed-grants | f7f43a1150fc9cd791d394db19d2a93eaecca6b4 | 2026-12-26 | no | 9d5 review: order seals after same-stream dependencies and isolate resend pairs |
| review/serial-ledger | 154452291d35d2cfd188ffe8edb934fa7ecfa5c2 | 2026-12-26 | yes | 9d5: check serial identities, conflicting acceptance dependencies and early results |
| review/serve-pin-history | 1bc90774739af83ac7bdf3e2879af69f87c73df1 | 2026-12-26 | yes | hb5 review: lose partner history during a pin read and restart in the other role |
| review/transition | 517fe052fb8714241f4a8740604cb344d0416b64 | 2026-12-26 | no | 9b5 review: check shorter successor, omitted first selection and exact predecessor |
| review/transition-check | 38f53f79883d5966a2130a9e043242a07880f0b7 | 2026-12-26 | no | 9b5 review: restore an encoded continuation against matching and divergent journals |
| review/zb5-ca-independent | 9976726e443b1c8de9a1d35d13322f73510a7554 | 2026-12-26 | yes | Review CSI per-node CA settings, constructor outcomes and full volume lists with synthetic identities |
| review/zb5-readers | 9f2391b2c7e096759e978f5eba98fc7f8722373b | 2026-12-26 | yes | Exercise competing joins, release retry, reader identity, capacity and refusing mode |
| rfa-review-1 | 2f570cf8b00e37705db4e08e4e646895f8f14cee | 2026-12-18 | no | rfa: review round 1 (PASS) |
| rk5-review-1 | 07622fff108c77072c0794b3740819a85a28d10e | 2026-12-24 | no | Review of rk5-canary-kind e7a22722: PASS with conditions |
| rk5-review-tests | 9e9bd4a40bc5315807f007df520fcd7081ac7033 | 2026-12-24 | yes | rk5 review: attacks on the run kind canary |
| s15-review-1 | c58f00d7f4022d68e5bd2417d31f090466058764 | 2026-12-22 | no | s15: review round 1 (BLOCKED) |
| s15-review-2 | e1ed551cee7a0e2dd4d5d5022f85eac197bba8bf | 2026-12-22 | no | s15: review round 2 (PASS) |
| s4b1-review-1 | ba84c1dbd39633edd6e65e77fe771a7c2b8f35c2 | 2026-12-18 | no | review: s4b1 round 2 (m55 S4b B1-B3): PASS |
| s4b2-review-1 | 67645155ad85a1bcdec866cbcf65d61eaaa8ee0e | 2026-12-18 | no | s4b2 review round 2: PASS |
| sa5-review-1 | a58feb0354bf28993785c57549883490c86a1749 | 2026-12-22 | no | sa5: review round 1 (drop at merge) |
| sa5-review-2 | 04b3270f99fdd5c8f0d069c090cd6ceea039506c | 2026-12-22 | no | sa5: review round 2, draft |
| sa5-review-2b | 5e1d510e46d753f99c9b42f363650809beb37978 | 2026-12-22 | no | sa5: review round 2, final |
| sb5-csi-command | 3c360bfb0295bc9d1da1c9b03a976e204f9bfca1 | 2026-12-23 | yes | Merge origin/main into sb5-csi-command |
| sb5-review-1 | 1d5978d4f8c7d1b6eff0816dd5ea7493563442df | 2026-12-22 | no | sb5 security review round 1: BLOCKED on one documentation and filter rule point |
| sb5-review-2 | 3256e6d1b530f3dd607a5eb9b8cbbe90dc4e3932 | 2026-12-23 | no | sb5: security review, round 2: PASS |
| sc5-review-1 | f59fdc0e6c348f0000ad61c9d6d9b844581445b1 | 2026-12-24 | no | sc5 review: pass with conditions |
| sk5-review-1 | 4e2635403381c3a8836ab90b09ab592906335fb4 | 2026-12-25 | no | Review of sk5: the CHECK line, PASS with conditions |
| sk5-review-1-tests | b16b3ce12488f42010f3c9a35cb2e61bf3a0a069 | 2026-12-24 | yes | Review test: a second mount over the canary's mount point (sk5) |
| sk5-review-2-tests | 8730514d2e1e6017793d388bba6ba5470d4312a4 | 2026-12-24 | yes | Review tests of the cures for the canary's workload (sk5) |
| sk5-review-3-tests | 9b0bb0607cfd11fff839beb38efd5f61ffa75b8f | 2026-12-24 | yes | Review tests: what a list on NFS may show late or besides (sk5) |
| sk5-review-4-tests | 5e0f3fc6da49456d7b119fdb5c874fa4198ada3f | 2026-12-25 | yes | Review tests of the cures D1 to D7 for the canary's workload (sk5) |
| start-syncs-review | f009c8bece088b8957f10af05edf1d3c192a2f3b | 2026-12-26 | no | Review of start-syncs: 4d8bda2a may be merged, and what was run |
| start-syncs-review-tests | 1655066104dc0b8b7138d9e47f8308d951abb4aa | 2026-12-26 | yes | Review of start-syncs: the power goes after each system call of the real daemon |
| start-time-review | 8af5e6da08880d5752359449569cd92ac51e91cc | 2026-12-26 | no | Second look at start-time: 85972d37 may be merged |
| start-time-review-tests | bc01c1418e104fec4ce8e8e5ce04719165ad3996 | 2026-12-26 | yes | Review of the start-syncs proposal: question 6 needs the syncs of the replay |
| t15-review-1 | 7b74337178473c1d5f24f7c07a740be57c596c5f | 2026-12-22 | no | t15: review round 1, BLOCKED on three findings (drop at merge) |
| t15-review-2 | c7c8ffd4f9f9d9f2f060ef112f5ad210533c3862 | 2026-12-22 | no | t15: review round 2, PASS (drop at merge) |
| t25-r36-1-t7-budget | 397bbaced617368e1b3e0bb96bf6219f39a43ecf | 2026-12-15 | yes | t25 round 2: name p10-dryrun.py's new sha256 in the next-fill list |
| ta5-review-1 | ee75194b6ee83967c091124ed503b19a11f0a5d6 | 2026-12-23 | no | ta5: exclusivity and crash review, round 1 (BLOCKED; drop at merge) |
| ta5-review-2 | 0e09528e24f873b3ff826766c00129c71cc4189a | 2026-12-23 | no | ta5: review round 2, PASS |
| task-audit-1223 | dd11857ef0c2f8faac0732b0de730ccf0465ae8a | 2026-12-23 | no | Audit of the idle tasks against main 9ce81948 (drop at a merge) |
| task-audit-1226 | a29acb35b9bff2760c71fd3975e983dce5ab8490 | 2026-12-25 | no | Audit: result, table, order for the night with prompts, limits |
| tb5-review-1 | b12c9e0e0922deed83b6d4579f006ab996c8a73c | 2026-12-22 | no | tb5: add the probes of review round 1 |
| tb5-review-2 | 845897ace756c2b9b012eee4d3434d825be4d50b | 2026-12-23 | no | tb5: review round 2, result of the runner tests |
| tb5-review-3 | c5e9a1cfab5c313d3acffcf615c8a7282de70064 | 2026-12-23 | no | tb5 review 3: follow-up on ac5f098c, BLOCKED by E1 and E2 |
| test/floor-seed | f4770231ec51006e23b982ecc41fa7780271134d | 2026-12-26 | no | 9d5 use valid prior report in durable length test |
| test/holder-read | 6d0b5dcfa7cff315a1a8260e131b19c2bef534e9 | 2026-12-26 | no | hb5 check the replica transfer read after both pointer validations |
| tg5-orphans-build-review | 5de9dd68f35caa42324483cfde042e8a2d228eb7 | 2026-12-24 | no | review: tg5-orphans-build, all_origin_nameless_end as built: PASS with conditions |
| tg5-orphans-build-review-tests | 79c92de8de3b7b6b2e566f87d6dbcf25a22a39d8 | 2026-12-24 | yes | tests: attacks on all_origin_nameless_end as built (tg5) |
| tg5-orphans-review | aff1457c888fefe7bf1eae7a08797a2141e05f29 | 2026-12-24 | no | review: tg5-orphans, the space of an object without a name: PASS with conditions |
| tg5-orphans-review-tests | d68b9eaf2af319763e2d2af1fe85575d7f12c688 | 2026-12-24 | yes | tests: more attacks on the end of an object (tg5): races, transactions, editors |
| tg5-review-1 | 20799b7a715a2061578bff75d96f7e88c760df67 | 2026-12-24 | no | Durability review of tg5's first slice: PASS |
| tg5-review-1-tests | b8aaedabac8037fec1db7e8831cc18d8c0275bd5 | 2026-12-24 | yes | Tests of the durability review of tg5's first slice |
| tg5-review-2 | 58377cb1a01ba86f63924b71cdf95f0f80e7a073 | 2026-12-24 | no | Review of tg5, slice 2: PASS with one condition |
| tg5-review-2-tests | be54554ad491deae683a721af365e57574f0a6d4 | 2026-12-24 | yes | Review of tg5, slice 2: lint |
| tk5-review | 41642380c86c780bb05d3027b879b26321863e9f | 2026-12-25 | no | Review tk5: the quick set's result |
| tk5-review-2 | 93c13d6c216895eb448ffae6a9ddb1b461c0ec12 | 2026-12-25 | no | tk5 fourth look: the results of the checks |
| tk5-review-2-tests | cd7ff3b94817cbfedf5375cc7eafcec9a99d66f4 | 2026-12-25 | yes | tk5 second look: attacks on prepare, cleanup and kept |
| tk5-review-5 | 800d92f194c6c3f3ee6d40d8f32788502ce6929c | 2026-12-25 | no | Review of tk5-watcher, part 4: the cure of V1 and U1 to U3 at aefbb803, PASS |
| tk5-review-tests | 6f7ff0e1f9fb0c08d918808647a77db576d6c162 | 2026-12-25 | yes | tk5 canary driver review: attacks on plan, check and status |
| tr3-inventory | 11017df0a783049901b3feff3f66d60f7c7de69b | 2026-12-26 | yes | tr3: check the whole package inventory with ordinary go test |
| tr3-package | c022dc2e1d135aedb36e57c8652166699a24715b | 2026-12-26 | yes | tr3: document boot refusal and check the staged package inventory |
| tr3-package-review | 7851e2880217fdf9d8c89e7554bf6ba70fd44b59 | 2026-12-26 | no | tr3 review: independent boot-order and builder-refusal attacks |
| trim-red-reason | 9d1aa1eb9a8fa3cf34e826e861b5d414e1fdf558 | 2026-12-26 | yes | storagecrash: a trimmed volume that cannot be made says why its service stopped |
| u25-review-1 | 5288e1fc4c4d17716a7172446c8156c1b8b7e049 | 2026-12-15 | no | u25 review round 1: record tools/lab suite result |
| ub5-ac5-review-1 | 57b9e9d3b1dc1241b1fd483266b745235212e25d | 2026-12-23 | no | review: correct the counts of the followed advice |
| ub5-review-1 | 84627eb7c09f79cd7b8c25409c81bc496e5c5353 | 2026-12-23 | no | REVIEW-ub5: full durability review of ub5 and dc5, PASS |
| uk5-review-1 | b1ebc1888d1ed403383043ef2f2f870b5f5f4207 | 2026-12-25 | no | Second look at uk5 (CN6): PASS with conditions |
| uk5-review-1-tests | b5efada98717aec8953ad7ff0a93c1f3a464bb9a | 2026-12-25 | yes | Review tests of the canary's evaluator (uk5) and of the CHECK line (sk5) |
| uk5-review-2-tests | 297fd917c1fa7424657544793cdb4cf6df14d893 | 2026-12-25 | yes | Review tests: second look at the canary's evaluator (uk5) and at D11 (sk5) |
| v55-review-1 | 302eec970789bac287c67f10a674adc3bcd92945 | 2026-12-17 | no | v55 review 1: PASS, no blocking findings |
| va5-review-1 | 94dba3de87cad85dbb68b2864972199cc6d7f2c8 | 2026-12-22 | no | va5: review round 1: BLOCKED |
| va5-review-2 | dde12fdf29f4a8941137bb178157a7aaee24cbf0 | 2026-12-22 | no | va5: review round 2: BLOCKED |
| va5-review-3 | 0b0ee342e05126c989e6079150d6fd88d54ddbdf | 2026-12-22 | no | va5: review round 3: PASS |
| vb5-probes | 60367d9ecdbaa820a977ea7048f10d1acd69f31b | 2026-12-22 | no | vb5: keep the review probes, with the m65 U1 start refusal reproducer |
| vb5-reservations | e62d0284df20f66577bb9f85f8021bb8fd10fce9 | 2026-12-22 | yes | vb5: specify the removal of reservation files; NFS create numbers |
| vb5-review-1 | 8cadadeb4b2217d8a974c747d5fc3555855b84a8 | 2026-12-22 | no | vb5: review round 1, PASS |
| vb5-review-2 | 1f69550c10397b8c033b4f31e12621c5849bb405 | 2026-12-22 | no | vb5: review round 2 of the q65 merge and the start fix, PASS |
| vc5-zc5-review-1 | 885e80a571e38955ea8d0f978f421b2c7f2b5267 | 2026-12-24 | no | vc5/zc5 review, round 4: PASS with conditions |
| vc5-zc5-review-tests | 03116542454a64da2346c17bb0edbd2c8f3b77d9 | 2026-12-24 | yes | vc5/zc5 review, round 4: a power loss while Rocky stops |
| verify/frames-after-core | 8644388658197edf61179de5bb817548ea770536 | 2026-12-26 | no | Exercise a modified operation with an internally consistent digest before the redo check |
| verify/serial-omit | 3705d593854f734e6768b93f8617e2bae891ca21 | 2026-12-26 | yes | Require an ordinary first-restart report to cover the prefix through Last |
| vk5-gaps-look | 4eb4889fd0fa33f1452da37c0320b6cf731bd884 | 2026-12-26 | yes | lab: D1 of the third review: one free block no longer blinds ps; D2 written down as accepted |
| vk5-gaps-review | 001da6a55e997fb67d5bec4925ed26f6ef4ffcf5 | 2026-12-26 | no | Review of vk5-gaps-look at 40d02671: PASS with conditions, D1 and D2 |
| vk5-gaps-review-2-tests | 827be70e58aae8e3d8e7266d8c41f3d50fef20f7 | 2026-12-26 | yes | Review tests of vk5-gaps-look at 437af3dd: the file of a question of ps |
| vk5-gaps-review-3-tests | ee39d2c848eff649fa1f27f4e38a8ae8addeaf1f | 2026-12-26 | yes | Review tests of vk5-gaps-look at 40d02671: the fifo, a left question, a nearly full disk |
| vk5-gaps-review-tests | 1ab53778d92e224a3289d77877d60908ddffcbbd | 2026-12-26 | yes | Review tests of vk5-gaps-look: the module's own set-up |
| vk5-review-1 | 9246743271881117cc685736f37e4696728cbeef | 2026-12-25 | no | Review of vk5-alive at 082d7d90: PASS with conditions, A1 to A6 |
| vk5-review-1-tests | bd5a762d16396a7b9ace728b6d0a00e6620ab24d | 2026-12-25 | yes | Review tests of vk5: host-ended runs, the volume's lock, a start after the end line, unread lines together |
| vk5-review-2-tests | cd5e171a09182a2dd8d654bb93cfbd54ebfcd551 | 2026-12-25 | yes | Review tests of vk5, second look: the cures of W1 to W15 attacked |
| vk5-review-3-tests | d6040c456fa84a9d4a08b470bc0080c50e781ff5 | 2026-12-25 | yes | Review tests of vk5: the signal while the lock is made, now certain to come during mkdir |
| vk5-review-4-tests | 709a88f577c5ad2c09eaaa119caf2d884eb416ac | 2026-12-25 | yes | Review tests of vk5, one more look: the proof, a guard that asks again, launch and unlaunch, at 70cd6a65 |
| vk5-review-5-tests | 6fb1c14ad29b0c5e74fa8ea1ec17edfdb4229b89 | 2026-12-25 | yes | Review tests of vk5-alive: the author's tests are not loaded once more |
| w25-t11-validity | dcf2f55be5f1a1b5e5982cb6a32e4e879b06e256 | 2026-12-15 | yes | w25: fix review round 1 (README r37 line gave the superseded mark; r37 record pointer; correlate docstring) |
| wc5-review-1 | 0036712d9a1d9260db59783443b39ec817f17a2d | 2026-12-23 | no | wc5: review 2 (PASS): N1 and N2 are closed |
| wk5-review-1 | 00c6582ffc30e6f87a3d01a65ee9be0ac07f7137 | 2026-12-25 | no | Review: vms.sh with one look at every other VM, BLOCK for one line (Y1) |
| wk5-review-1-tests | cf90fc73efa7a3643c7cc3e7a2a3517730536ba0 | 2026-12-25 | yes | Test: the first review of the canary's planned failures (wk5) |
| wk5-review-2-tests | 834047dd6e45ab43716631091ecb68c1a840e5bc | 2026-12-25 | yes | Test: the list of the places that start or stop a VM reads code only |
| wk5-review-3-tests | be13a24403486ef13b36d9ae09f805936640a3e8 | 2026-12-25 | yes | Test: the third look at wk5, vms.sh on f3 |
| wk5-vms | e80131066af0c6c7e277f483aaa48103907a8f4b | 2026-12-26 | yes | vms.sh: bhyve's helpers are no VM, and a start judges by the list it has just read |
| worktree-agent-a2710ac7297690ae8 | 89784f83e84892818d0bf4c424133c59ebe806cc | 2026-12-18 | yes | a55: merge the NFS7 window tool fixes for W0 blockers B1-B3 |
| worktree-agent-aeab2868b22dab825 | 69960a226627c35bbf472c9faee8c292221c24a1 | 2026-12-18 | yes | a55: merge the refuse-all final-refusal fix (found by the NFS7 rehearsal) |
| x45-review-1 | 36642388d9af4a526a23d8d30148d62f6c0dc5ec | 2026-12-17 | no | x45 review round 1: PASS (no blocking findings) |
| x55-review-1 | 2d987c3e4073e621af00a6477f04970407d5e9d6 | 2026-12-17 | no | x55 review round 1: PASS |
| xa5-csi-integration | dc8dac1b051ea853ea1bb235cc2397364ea3b551 | 2026-12-23 | yes | tools/integration: a signal to csi-nfs.sh ends the running cases (xa5) |
| xa5-review-1 | 8ff7d0317e4ed75e3dc58d65b6c82ba0c3cb8f22 | 2026-12-23 | no | Reviews: xa5 round 2 (PASS), kc5 security review (PASS) |
| xb5-review-1 | 14753efdeb6e258a8e3a27165488df5beba14581 | 2026-12-23 | no | xb5: review 1, the tests that show the faults (three fail on purpose) |
| xb5-review-2 | d8be1d70b9a0d483653210f2a88771aed1142524 | 2026-12-23 | no | xb5: review 2, exclusivity: PASS (one review test fails on purpose) |
| xc5-read-when-full | 5659ca801391d01df632df06cbcf218f3980e2b1 | 2026-12-23 | yes | fsservice: say when a reader goes without a pin in one place (xc5) |
| xc5-review-1 | 8d05077f39b35befbf8c68f8cd47d587e16c56e9 | 2026-12-23 | no | xc5: review: correct a count |
| y35-r39-candidate | b5dce3ba565747824dd38616f02b7e223284ad69 | 2026-12-16 | yes | y35: r39 evidence: controlled_received --scenario both passed; final checks |
| yb5-review-1 | 95a509c8fdc24102fc9395e993d2c7a10e81e78b | 2026-12-23 | no | yb5 review 1: two blocking findings on the IO rule |
| yb5-review-2 | a97766308c7d5e39bc14caebfe637b9f58298571 | 2026-12-23 | no | yb5 review 2: the full test suite passed |
| z25-silent-eagain | 0aad6287f57e32400c64cde44c8e2538bff120be | 2026-12-15 | yes | z25 round 4: close(2) keeps its syscall sites; DRAIN_WRITE gets its own |
| z45-review-1 | fcbee498ebeccd11c8f850196ace568864186d1d | 2026-12-17 | no | Merge default-path review; keep both z45 round-1 reports |
| z55-review-1 | baa3394bda9f2b01c6d71c54b347c75e4902bafc | 2026-12-17 | no | z55 review round 1: PASS |
| zb5-cloud-views | 81e17c6abb9c0c40ac6c44a9fbdcdff8776344de | 2026-12-26 | yes | zb5: keep every refusal port available and report the active NFS view |
| zb5-cloud-views-review | dba88968fd275073b37e596f6b8c4ac233854cae | 2026-12-26 | no | zb5 review: independent tests for several whole-volume views |
| zb5-cloud-views-review2 | 181caa0e171636422112e970c9792a70435f238b | 2026-12-26 | no | zb5 review 2: independent tests of the round-1 blocking fixes |
| zb5-distinct-ca | 7e7070aae94531aaf65d1be876e44738db3d105f | 2026-12-26 | yes | Document distinct server CA scope and offline renewal for disposable volumes |
| zb5-effective-review | 6e6c8d56f07e2aa924076168212996c4ac645c98 | 2026-12-26 | no | zb5 review: pin effective-view digest binding and single-view bytes |
| zb5-readers | 302ba04ff48aa79a01a360731878ed45b7ad54e4 | 2026-12-26 | yes | Include independent reader contention and cold start checks |
| zb5-review-1 | 17d38b7a71685032db156cdfa8d767001e34a066 | 2026-12-23 | no | zb5: review 2 of the merge with main and of N1 to N7: PASS |
| zk5-guard-sample | 30f905171d21804ffe9d7bd102e0d43bc2448626 | 2026-12-26 | yes | zk5: check both lock states without racing the simulated PID write |
| zk5-tools-final-review | 15587a31a0d6b148acf895b128400c3df9641624 | 2026-12-26 | no | Second review tests for canary tools at 075bd9a8 |
| zk5-tools-review-codex | cec66963d9fdb6d842d9ceedae72a8973f69b6ef | 2026-12-26 | no | Independent review tests for canary tools at f2fb544b |
| zq3-r33-fill | 264fcf8942584b0acddc71c3aca41148ddb7789e | 2026-12-13 | yes | zq3 r33 fill: r32 fill re-pinned after Rocky's reboot into 741.34.1 (for review) |
| zq3-r33-fill-review-1 | 80ae37f104bcf421b7ca6bd0b2d40a27658ff687 | 2026-12-13 | yes | zq3-r33 fill review round 1: GO-READY |
| zq3-r34-fill | adc15c62d1995bdcebd33390a70da38998712f10 | 2026-12-14 | yes | zq3-r34 fill review round 1: fix B1 (run-day diff and step 4), N1-N4 |
| zq3-r34-fill-review-1 | 90ea855d5ac734ffd96dbfb1d04b99468ee626ff | 2026-12-13 | no | zq3-r34 fill review round 1: BLOCKED |
| zq3-r34-fill-review-2 | 2c1806a9d0494b0229c40cf5a44949487fb514fe | 2026-12-14 | yes | zq3-r34 fill review round 2: GO-READY |
| zq3-r35-fill1 | 57cc3b67d07f71f86d793f4438f44267150eaa09 | 2026-12-14 | yes | zq3 r35 fill: record the Fable 5.2 fill review (GO after B1, fixed in 0d6b09c5) |
| zq3-r35-fill2 | 3eff894918a6f3eb4effd16a530b3dd7a9f594e3 | 2026-12-15 | yes | zq3 r35 refresh: record the Fable 5.2 refresh review (GO-READY) |
| zq3-r35-record | 040f1bd0e57b75c07a36a7fe938e54fb10c7f8b4 | 2026-12-15 | yes | zq3 r35 record: stopped in Phase 3 before stop-rocky (R35-1, T7 podman argv) |
| zq3-r36-fill1 | e475fdebef0fa45084af41ea73a3da6d01f08573 | 2026-12-15 | yes | zq3-r36 fill: record the Fable 5.2 fill review (GO after B1/B2; delta PASS, GO-READY) |
| zq3-r36-record | 35e2c56b1de68e0b7e594bf7cad13090cb9187be | 2026-12-15 | yes | zq3-r36 run record: T1-T4, T6, T8 pass; T9 classified, T10 FENCED, T11 K04 refusal; T7 unrun (guard budget), T |
| zq3-r37-fill1 | b09e1a1d3fbb78601e0d0d286756121a78012232 | 2026-12-15 | yes | zq3-r37 fill: record the Fable 5.2 fill review (GO after B1; delta PASS, GO-READY); fix the Phase 2 daemon sen |
| zq3-r37-record | e4038ce864e77903ca2fa47d2ebd5725b60c9483 | 2026-12-15 | yes | zq3-r37 run record: READY and usable in live mode, T1 failed with a guest EAGAIN (R37-1) |
| zq3-r38-fill1 | 8c3e5d33972ebc2a6cb8e82bcbdd0ccfa59e1c26 | 2026-12-16 | yes | zq3-r38 fill review: round 1 GO after B1 (T9 read line), round 2 GO-READY (Fable 5.2, effort medium) |
| zq3-r38-record | ab2d97b3c6dcc9f3a5bba10aa7e7a541bea48c28 | 2026-12-16 | yes | zq3-r38 record review round 1: README's zq3 matrix and z25/r38-candidate paragraphs updated for r38 (stale 'T7 |
| zq3-r39-fill1 | e4e08fa2357eb91a8b8927f188bff01399648dc8 | 2026-12-16 | yes | zq3-r39 fill review: round 1 GO after B1 (README R3 omitted cgroup/BPF), round 2 GO-READY (Fable 5.2, effort m |
| zq3-r39-record | 023e664715663d9be957034ba27069b8f023d0a2 | 2026-12-16 | yes | zq3-r39 record review round 2: w35's header says it ran on f3 in zq3-r39 with the fence not exercised; T11 wor |
| zq3-r40-fill1 | 2ab23b4c1077dff8f314bceed3f4dcc0fdee6c88 | 2026-12-16 | yes | zq3-r40 fill: review round 1 B1, B2, N1, N2 (text only) |
| zq3-r40-record | 86b11ded10bdf2f56617118c625be5f4ffc6fa3f | 2026-12-16 | yes | zq3-r40 record: the r36 Milestones entry states its mark in past tense |
| zq3-rehearsal-20261214 | 185f7072c4a573b58e659d957556a0655a3a32cb | 2026-12-14 | yes | 025/525: first standalone pre-window rehearsal on stock Rocky, SELinux facts |
