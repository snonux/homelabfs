# zq3-r38 follow-up: T7 harness fixes for R38-1 and R38-2 (task v35, 2026-12-16)

This note belongs to the [zq3-r38 record](README.md), "Next steps" items 1
and 2. It is a separate file because the record itself was still on its
own branch (`zq3-r38-record`) when v35 was written from `main`. No lab
access was used: this is a local harness change with local tests only.
It is not a run result and no acceptance.

## Next step 1 (R38-1): done in the harness, not yet shown on the lab

- `pod_fixture.py` starts `w0` with `--ipc=shareable` (was
  `--ipc=private`). `w1` still joins with `--ipc=container:<w0>`.
- The 025 preflight (`pod_fixture.py preflight`, Phase 3, stock Rocky)
  now starts **both** containers: `preflight-w0` is held on stdin while
  `preflight-w1` joins its network, IPC, UTS and PID namespaces. r38's
  "non-shareable IPC" refusal would now fail Phase 3, before
  `stop-rocky`. The sheet's lines and `pgrant` fields are unchanged.

## Next step 2 (R38-2): the default was taken, no kernel rebuild

- **Config check, from the repository's inputs:** the fragment
  `tools/integration/artifacts/kernel.config` has `CONFIG_IPV6=y` and no
  `IPV6_SIT` line. `kernel.py` runs `allnoconfig`, appends the fragment
  and runs `olddefconfig`, which gives `IPV6_SIT` its Kconfig default,
  `y`. **Confirmed afterwards** by the orchestrator in the r38 package's
  resolved `linux/config` (`799539e5…`, not in the repository):
  `CONFIG_IPV6_SIT=y`, `# CONFIG_IPV6_SIT_6RD is not set`,
  `CONFIG_IKCONFIG_PROC=y`.
- **Decision (Paul's rule "always assume the default"; recorded here
  instead of asking):** the kernel is not rebuilt. The fixture accepts
  exactly `lo` plus `sit0`, and only if the booted kernel's own
  `/proc/config.gz` says `CONFIG_IPV6_SIT=y` or `=m`, `sit0` is not UP,
  and the outside view of the namespace shows only loopback addresses on
  `lo`. The run's verdict records the config value
  (`baseline.kernel_config`), the addresses (`outside.ROLE.net`) and the
  exception (`accepted_links`). Anything else stays a failure.
- So the run itself now answers the open config question: T7's verdict
  carries the `IPV6_SIT` value read from the booted kernel.

## For the next fill

- `pod_fixture.py`'s digest moves: re-pin it in `pins.json` and in every
  pod request's `fixture_sha256`. `pod_workload.py` (`c714370f…`), the
  request shape and the rootfs manifest are unchanged.
- The candidate is unchanged by v35, so the z15 resume rule in the
  record's next step 4 is not affected by this task.
- Record at D3 (read-only): `preflight.json`'s `podman.w0`/`w1`, and
  T7's `baseline.kernel_config`, `outside.*.net` and `accepted_links`.

## Gaps

- Not run on the lab: podman 5.8.5-6 accepting the join with a shareable
  donor under enforcing SELinux, and the r38 kernel's `/proc/config.gz`,
  `/proc/PID/net/if_inet6` and `/proc/PID/net/fib_trie` reading as the
  local tests assume. If one does not, T7 fails closed with
  `sit0 not accepted: <reason>`.
- R38-3 (T9/T10) is not touched by this task.

Details: [run plan, v35](../../zq3-run-plan.md#t7-shareable-ipc-the-two-container-preflight-and-sit0-v35-r38-1-r38-2).
