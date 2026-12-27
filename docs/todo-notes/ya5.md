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
