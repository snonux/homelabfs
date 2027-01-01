# Runbook 09: the canary on three nodes, by `hfs-lab canary-*`

> **What:** deployment, takeover from a cut-off owner, power-off and start, backup and restore, and removal of a disposable volume on real hosts, with one tool instead of the commands of 06, 07 and 08.
> **When:** for `pv3`, once runbooks 06, 07 and 08 passed by hand; for an agent that has only this repository.
> **Sections:** State; What you need; Write the site; The run; When it stops; Evidence and report.
> This summary is not normative; the text below decides, and for the tool [its page](../../Canary-exercises.md) decides.

Read [01, before every run](01-before-every-run.md) and [the page of the tool](../../Canary-exercises.md) first. They are not repeated here.

## State

**Nothing of it ran on a real host.** In VMs `TestLabCanaryVMs` and `TestLabCanaryPowerVMs` do the whole of it. Run both first on a machine with KVM: the head of `tools/cloud/canary.sh` says how.

| Block | What removes it |
|---|---|
| All that blocks [runbook 06](06-takeover.md#state-blocked) | The same |
| For `restore`: a store apart from the hosts, as in [runbook 07](07-backup-and-restore.md) | Paul names it |
| For the power-off: what blocks [runbook 08](08-power-off-and-on.md) | The same |

## What you need

- Paul's word for the hosts and the day. **Never f3 while it carries `r2`.**
- Three FreeBSD guests that **no fence broker ever stopped** (`new_guests`). If one did, the tool is the wrong way: do runbook 06 by hand, as a person has to bring the floors.
- For both `fence` and the power-off: a second set of three such guests, as each of the two has A's guest stopped.
- For `restore`: a sealer, which is no node and has a `homelabfs` of this commit for its own system; and a store with FreeBSD 15, root, without HomelabFS, apart from all hosts.
- etcd on other machines than the three guests, with roles for the daemon, the controller and the operator ([Static cluster](../../spec/Static-cluster.md)).
- One Linux client, root, with `nfs-utils` and `python3`. It is ended by nobody; one of its mounts is given up by force behind the takeover.
- A machine for the tool that is neither a guest nor their host, with ssh to all, and `hfs-lab` of the commit of the daemons: `go build -o bin/hfs-lab ./cmd/hfs-lab`.
- The person who approves, carries asks and answers, and gives the grant for A's guest.

On each guest, by a person, before the first call:

1. The program under the name `homelabfs` at a place that every user can run, such as `/usr/local/bin/homelabfs`, from the package. `homelabfs_enable=NO`.
2. The directory of the run on no dataset of the run: `mkdir -m 700 /hfsdata0/canary-1`. In it, root's and 0600: the certificates and keys of `daemon` and `controller`, the CA; on A also those of the operator.
3. The fence directory (0700) with the allowlist of the broker, and the service `homelabfs_launch` on ([runbook 06, section 2](06-takeover.md#2-the-order-from-nothing-to-a-first-takeover), steps to the allowlist). Choose the three node IDs here, as the allowlist has them: `uuidgen`.
4. For `restore`: the recovery administrator, one group of the same name, and the two directories:
   `pw useradd hfsrec -u 1100 -d /nonexistent -s /usr/sbin/nologin`, `install -d -o root -g hfsrec -m 750 /var/db/hfs-recovery`, `install -d -o hfsrec -m 700 /var/db/hfs-recovery-ask`.

## Write the site

One JSON file on the machine of the tool, fields in [the page](../../Canary-exercises.md#the-site). Begin with what the VM test writes: run it with `-v` on a machine with KVM, or read `writesSite`.

- New UUIDs for `run`, `cluster`, `volume`, `promise_generation`. Never one of an earlier run.
- `keep`: each of the 13 roles of the [bundle](../../spec/Backup-policy/07-recovery-bundle.md) but `config`, `trust` and `oracle` needs a file or a reason.
- `login` with an ssh configuration of this run, listed under `files`, that pins each host key, no agent forwarding, `BatchMode yes`, `ConnectTimeout 10`, `ServerAliveInterval 15`.
- `power` has to be right **before** `deploy`: a site cannot change any more behind it. The scripts for guests and etcd are those of [runbook 08](08-power-off-and-on.md#the-commands-of-the-manifest).
- Two sites with six guests, if both `fence` and the power-off are wanted.

## The run

For each exercise: `canary-plan`, and **a second person reads every script of it** against the sheet and writes the SHA-256 onto it. Then `canary-run` with that hash.

1. `deploy`. At `operator-gone` it waits until somebody has removed the operator's certificate **and** key from A.
2. The inventory and the enrolment of the three guests, while the daemons run ([runbook 06, section 2, steps 10 and 11](06-takeover.md#2-the-order-from-nothing-to-a-first-takeover)). **Not before 1, and not later than 3.**
3. `restore`, if the site has `keep`. The volume has 64 KiB in all, of which each attempt takes about 20. No other client: the list of the client is only right if nobody writes until the set is held.
   Do not interrupt it between `barrier` and `acknowledge`: the writes wait there, and the set is lost after two minutes. That is a FAIL, and then `remove` is closed too.
4. Then one of the two:
   - `fence`. At `approved` the approvals, and **not before the call says `TO DO`**, as the tool looks first what the cut-off owner does: steps 4 to 6 of [runbook 06, section 3](06-takeover.md#3-one-takeover). **One stop, of A's guest.** At `a-runs` the grant and the start of that guest, and its launch file; no daemon. Then the enrolment once more, for the new launch.
   - `load`, at once `canary-power-manifest >manifest.json`, and [runbook 08, the run](08-power-off-and-on.md#the-run), from step 1. Do not wait for days between: the client writes all the time, and a small volume fills.
5. `canary-report`. Copy it into the evidence as it is. What is `NOT_RUN` stays so.
6. `remove`, only once the evidence is copied away. It leaves the directories with logs and configurations, the empty datasets `POOL/ROLE` and `hfs-run-K` above those of the run, the authority in etcd, and the kept set with its key.

## When it stops

- Read the last lines: the step, the machine, what it said. Give the same call again; it goes on there.
- A limit that is too short does no harm. A call that ended by it is given again.
- `-again STEP` only once you have looked on the machine.
- **FAIL: stop.** Change nothing, on no machine. Copy the state directory, without `kept/packs-*`, `kept/shelf` and `kept/files`, which have the files of the volume in clear. Nothing is removed; a new run needs new UUIDs and directories.
- To give an exercise up that will not end: `canary-give-up`. That is a FAIL too.
- In `fence`, between `cut` and `approved`, all writes of the volume wait. To go back instead of on: end the attempt with `takeover-end` at C and restart A's guest by [runbook 06](06-takeover.md), and give the exercise up.

## Evidence and report

Raw files stay outside of the repository ([01, evidence](01-before-every-run.md)); only a copy without addresses, logins and paths of Paul's hosts goes into it.

- The site, each plan with its SHA-256, `canary.json`, the report, what the tool said with its times, `power.json` and the manifest.
- From each node the logs in the directory of the run (`log.*`), from the client the files `*.said`.
- No key, no certificate, and nothing of `kept/` but the list of the client.
- One dated line in `docs/todo-notes/pv3.md`, and the line of the table in [Runbooks](../Runbooks.md).
