# Emergency activation, admission and exit

> **What:** the emergency activation, admission and exit protocol
> (unimplemented design contract): scope, operator interface, durable control,
> activation, local-only commit, peer admission, exit and retention. **When:**
> before touching internal/emergency or the emergency admin interface; the
> byte format is Emergency-format.md. **Parts:** 3, in the table below; every
> old section link lands in the section map at the end. This summary is not
> normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

Status: design contract for `kr3`, 2026-10-28. This protocol, its administrative
interface and its emergency journal encoding are **unimplemented**. It applies
only to disposable lab/canary volumes and synthetic data. It establishes no
runtime evidence, production authority or permission to execute an emergency.

Paul delegated routine design choices, including operator UX. The concrete UX
below uses that delegation. The acceptable initial fence is the already approved
[native-vm-stop-v1](Takeover.md#approved-isolated-fence-policy-native-vm-stop-v1),
without expanding its action set. Each actual activation, loss selection,
infrastructure installation and disruptive VM window retains its explicit approval
requirement. Approval of this design is not approval of those actions.

Read [Takeover](Takeover.md), [Power lifecycle](Power-lifecycle.md),
[Durability](Durability.md), [Transactions](Transactions.md),
[Journal format](Journal-format.md), [Backing store](Backing-store.md) and
[Security](../Security.md) together. Normal recovery uses Takeover; losing a
partner, etcd quorum or a shutdown deadline never enters this protocol.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `ef4ac25b`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Emergency.md` proves it. Line numbers
cited elsewhere refer to the old single file: find them in the last column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Composition, scope, operator interface and control](Emergency/01-scope-interface-control.md) | All-origin normal-history composition (gz3); Scope, authority and irreversible outcomes; Concrete operator interface; Independent durable control and restart | 21-306 |
| [2. Activation, local-only commit and peer admission](Emergency/02-activation-commit-admission.md) | Activation sequence and fencing evidence; Local-only commit and visibility; Recovery-only admission of one named peer | 307-611 |
| [3. Exit, retention, gates and validation](Emergency/03-exit-retention-gates.md) | Final barrier, coordination and explicit exit; Retention, archive and stop-writes policy; Format and implementation gates; Planned validation and interruption outcomes | 612-919 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="all-origin-normal-history-composition-gz3"></a>[All-origin normal-history composition (gz3)](Emergency/01-scope-interface-control.md#all-origin-normal-history-composition-gz3)
- <a id="scope-authority-and-irreversible-outcomes"></a>[Scope, authority and irreversible outcomes](Emergency/01-scope-interface-control.md#scope-authority-and-irreversible-outcomes)
- <a id="concrete-operator-interface"></a>[Concrete operator interface](Emergency/01-scope-interface-control.md#concrete-operator-interface)
- <a id="independent-durable-control-and-restart"></a>[Independent durable control and restart](Emergency/01-scope-interface-control.md#independent-durable-control-and-restart)
- <a id="activation-sequence-and-fencing-evidence"></a>[Activation sequence and fencing evidence](Emergency/02-activation-commit-admission.md#activation-sequence-and-fencing-evidence)
- <a id="local-only-commit-and-visibility"></a>[Local-only commit and visibility](Emergency/02-activation-commit-admission.md#local-only-commit-and-visibility)
- <a id="recovery-only-admission-of-one-named-peer"></a>[Recovery-only admission of one named peer](Emergency/02-activation-commit-admission.md#recovery-only-admission-of-one-named-peer)
- <a id="final-barrier-coordination-and-explicit-exit"></a>[Final barrier, coordination and explicit exit](Emergency/03-exit-retention-gates.md#final-barrier-coordination-and-explicit-exit)
- <a id="retention-archive-and-stop-writes-policy"></a>[Retention, archive and stop-writes policy](Emergency/03-exit-retention-gates.md#retention-archive-and-stop-writes-policy)
- <a id="format-and-implementation-gates"></a>[Format and implementation gates](Emergency/03-exit-retention-gates.md#format-and-implementation-gates)
- <a id="planned-validation-and-interruption-outcomes"></a>[Planned validation and interruption outcomes](Emergency/03-exit-retention-gates.md#planned-validation-and-interruption-outcomes)
