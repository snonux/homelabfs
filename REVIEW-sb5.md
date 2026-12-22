# Security review sb5: the command homelabfs-csi

> **What:** independent security review of task `sb5`, round 1; drop at the merge.
> **When:** before branch `sb5-csi-command` is merged.
> **Sections:** state, first findings.

**State: in progress, no verdict yet.** Reviewed: `3250cf47` to `fd253bff`.

## First findings

- The gap that the report names is real. With exactly the specified rules, in private
  network namespaces with real packets, an unprivileged process in the guest's own
  network namespace reaches the host through a Service. A pod does not, neither
  directly nor through the Service. `docs/Security.md` does not state what remains.
- The driver accepts any path of the guest as staging or target path. Whoever reaches
  its socket, the registrar container included, can use that.
