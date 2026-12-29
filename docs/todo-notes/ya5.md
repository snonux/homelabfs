# ya5: notes

CSI 11: isolated live acceptance of K01-K05 with disposable volumes

Entry with the state and the next step: [TODO.md](../../TODO.md). Below is every note of the
task database until 2026-12-27, oldest first. An older note can be outdated by a newer one.

- Created 2026-12-22, priority M, tags agent, csi, lab, phase5
- Depended on: b55, wa5, xa5

- **2026-12-22** Spec: CSI.md K01-K05; docs/Deployment-tests.md; docs/Test-automation.md. Needs a reviewed plan and fill, an isolated target, and evidence under docs/lab/results. K02 must end blocked (D5a). Never the three guests with Rocky, never force-kill Rocky, no production PVs or consumers. An untested profile is recorded as untested, not passed.
- **2026-12-22** Context: AGENTS.md; docs/spec/CSI.md (ur3, NFS version; decisions D1-D8 are in force); docs/NFS-guest-path.md. Split from vr3. Everything is off by default with the default daemon path proven unchanged; synthetic data only; no use on shared hosts or canaries before b55. If the code shows a spec gap, correct CSI.md in the same change.
- **2026-12-22** Agent workflow: follow ~/.agents/skills/agent-task-management/references/card-worker.md. ask takes fixed subcommands only, never free text.
- **2026-12-23** see C1 in [common notes](common.md)
- **2026-12-27** Plan written ([part 10](../design/Canary-plan/10-csi-cases.md)) and rehearsed in four VMs with k3s, [results](../lab/results/20261229-csi-vms/about.txt). K02 stayed blocked for the whole partition, and the volume moved only after the old worker's own unstage. Two review rounds with BLOCK (a tool that could pass a wrong product), the third PASS. Left: the lab step, described in the plan for Paul; it needs two isolated worker VMs, and f3 carries production.
- **2026-12-27** Defaults taken: "stays blocked" is at least three refusals over two minutes; the first case that is not PASS ends a run; after a mistake in the tool the run goes on from that case, and passed cases are not repeated (Paul's test rule).
- **2026-12-27** Seen in VMs without KVM: kubelet needs up to a minute for a new driver pod; busybox `sync FILE` syncs nothing by name, so a test writes with `dd conv=fsync`; the volumes outlive each case, so a test file is named by the pod's UID.
