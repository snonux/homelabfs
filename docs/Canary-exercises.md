# Canary exercises on three nodes: `hfs-lab canary-*`

> **What:** the tool of `ov3`: it deploys a disposable volume on three nodes, cuts its owner off below a client, powers all of it off and on, keeps a snapshot set apart and brings it back elsewhere, and removes it.
> **When:** before you use or change it, or write a site. For a run on real hosts: [runbook 09](lab/Runbooks/09-canary-exercises.md).
> **Sections:** State; What it does; The site; How a call ends; The rules; What the report may say; Decided; Not shown.

## State

Built 2027-01-01 (`internal/labrunner/canary`). Nothing calls it by itself, no daemon knows of it, and it needs a site, so it is off by default. In VMs all of it passed (2027-01-01, three FreeBSD nodes, a store that never knew the volume, a Rocky client; emulated, no KVM), with calls that were ended in the middle and given again. `TestLabCanaryVMs`: `deploy` 3 min, `restore` 3, `fence` 13 of which the takeover took 7, `remove` 1; 28 min with the start of the VMs. `TestLabCanaryPowerVMs`: `deploy`, `load`, power-off and power-on with the generated manifest, `remove`, 23 min. Both: `tools/cloud/canary.sh`. Nothing of it ran on a real host.

## What it does

It runs on a machine that is no node, and keeps its state there. One site is one run: one volume with its own UUIDs, datasets and directories.

```
hfs-lab canary-plan   -site FILE -exercise NAME [-attempt N]                 every script of the exercise, and the SHA-256 of that; touches nothing
hfs-lab canary-run    -site FILE -exercise NAME [-attempt N] -sha256 HASH    does it, or goes on with it. [-again STEP]
hfs-lab canary-give-up -site FILE -exercise NAME [-attempt N]                ends an attempt as FAIL; touches no machine
hfs-lab canary-report -site FILE                                             what the run has shown, and what not
hfs-lab canary-power-manifest -site FILE                                     the manifest for hfs-lab power-off and power-on
hfs-lab canary-join   -site FILE                                             a command of that manifest, for A's return
```

| Exercise | What it does | PASS is |
|---|---|---|
| `deploy` | Looks whether each node is prepared and has nothing of this run. Three datasets on each, the daemon with the [first formation](spec/Static-cluster.md) for a volume that can be taken over, one authority, the floors | A takeover would not be blocked, and a client reads at C what it wrote at A, and the other way round |
| `restore` | [Runbook 07](lab/Runbooks/07-backup-and-restore.md) without its last row: a set is held while all runs, sealed away from the nodes, brought to the store with its bundle, forgotten by A, and opened there | The store has every name as the client saw it, and no more. A changed package and another signer were refused |
| `load` | A client begins to write at C, and goes on | It wrote five rounds. What becomes of them the power-off says |
| `fence` | Row F01: a filter in A's guest cuts it from B, C and etcd. Its client keeps the way to it, with files open, locked and mapped. C takes over, and A comes back | See [the client below the cut](#the-client-below-the-cut) |
| `join` | The two files of `takeover-base` go to A | They are there |
| `remove` | Ends the daemons by SIGTERM, and destroys the datasets and snapshots that this run made | Nothing of the run is mounted, runs or is a dataset |

**Order:** `deploy` first. Then `restore`, as often as wanted. Then either `fence`, or `load` and the power-off: each of the two gives the volume to another owner, and the plans of a run name the first one. `remove` comes last.
**For both, deploy twice,** with two sites. The second one needs three guests that no fence broker ever stopped (`new_guests`), so other ones, as A's guest is stopped in each of the two.

**Power:** `load`, then `canary-power-manifest` and [`power-off` and `power-on`](Power-cycle-harness.md) with it. The manifest has the commands for daemons and client from the site; how a guest and etcd are seen and started is in the site's `power`.

### The client below the cut

Three programs on A's client write into an open and locked file, store into a mapped one and flush it, and read past their own cache, once a second. None opens anything again. What A confirmed to them they say with the time. Meanwhile another client writes at C. It is a PASS if

- each of the three had a call confirmed right before the cut, and a later one that got no answer, or an error: a client that had ended before shows nothing;
- for 20 seconds behind the stop of the pair, before anybody approves, nobody has a write confirmed;
- A's client never has a write confirmed behind that stop, nor a read behind the end of the takeover, however long A goes on running;
- no read gives less than what A had confirmed before it was sent;
- C has the last number that was confirmed to each of them, or a later one that was sent, and no torn file;
- C's client goes on with the same mount, without an error, and each of its changes is there once;
- the one stop that the takeover asks for is that of A's guest, in the launch from before the cut;
- A's guest comes back in another launch, B and C owe it nothing, its gate is open, and nothing of the above is different then.

The daemon of A may end by itself once it is cut off. That is no failure, but then nobody saw what it would have confirmed later, and the report says so. It says so too if A's guest was stopped before the tool had looked: approve nothing before the call says `TO DO`.

## The site

Strict JSON, one file. An unknown field is an error, and a changed site does not fit the state any more. `internal/labrunner/canary/site.go` has each field with a word about it; the VM test writes a whole one (`writesSite` in `internal/daemoncli/canary_vms_linux_test.go`).

| Part | Holds |
|---|---|
| `run`, `cluster`, `volume`, `promise_generation`, `run_k` | New UUIDs for each run, and the number in the names of datasets and snapshots |
| `nodes` | A, B, C in this order: name, node ID (the broker's allowlist has it too), address, login, pool, the directory of the run, the directory for the fence broker, the launch file |
| `client` | A Linux machine: name, address, login, a directory that is not there yet |
| `etcd` | Endpoints by address, outside of the three nodes, and where a person put the certificates. Those of the operator are at A only |
| `limits` | Seconds: one command, something that comes by itself, a takeover with its approvals, a guest that a person starts |
| `keep` | For `restore`: the sealer, which has the key; the store; the recovery administrator; the files of the bundle with their SHA-256, and a reason for each role without one. Leave it out and the daemons have no entrance for that administrator |
| `power` | For the manifest: state directory, guests, etcd, limits. Checked with the site, as a deployed volume cannot have another one |
| `files` | Each program on this machine outside of `/bin`, `/sbin`, `/usr/bin` and `/usr/sbin` that a login or `power` runs, with its SHA-256; compared before each use |

A login is a program with its arguments, such as `/usr/bin/ssh -F FILE NAME`; the script comes as its last argument. `ssh` needs `-F` with a whole path. That file, and any other one in a login, has to be under `files` too: a changed one could lead to another machine. A private key belongs into the configuration of ssh and not into a login, as the tool reads what `files` names. Everything that goes into a script consists of letters, digits and `/._:,@+=-`.

**Prepared by a person, and never by the tool:** each node's directory (root, 0700), the program, the certificates, the fence directory with the allowlist, the service that writes the launch file, the recovery administrator with the two directories, the package for the bundle.

## How a call ends

It prints the attempt with each step. Exit code 0 only for PASS.

| Result | Then |
|---|---|
| `INCOMPLETE`, `WAITING` | A person has something to do; the line `TO DO by a person` says what. Do it, and give the same call again |
| `INCOMPLETE`, another reason | Give the same call again: it goes on with the step that has no end. A step whose effect must not be had twice looks first whether it is there. After three failures it wants `-again STEP` from a person who looked |
| `FAIL` | A judgement. This attempt never passes, and `remove` refuses from now on. Look, and keep everything |
| `NOT_RUN` | Nobody began it |

An exercise can be done again with `-attempt 2` to `9`, in files of its own; `deploy` and `fence` have one try for a run. If a `restore` ended behind `install`, the next one finds the package on the store and refuses it: take it away by hand (`pkg delete homelabfs-lab`), once the evidence is copied.
The state (`canary.json`) is written before and behind each step. What the tool kept is in `kept/`. `packs-*`, `shelf` and `files` there have the files of the volume in clear. They go once `restore` compared them, and stay if it failed.
What a script reads comes with its SHA-256 in the script, so an end that came too early leaves no half file under a final name.

## The rules

- It approves nothing, signs nothing, gives no grant, starts no guest, and runs no fence broker. It waits for the person who does, and ends as FAIL if a takeover asks for the stop of any guest but A's.
- It never has a private key of etcd or of the broker. The key of a set is made on the sealer and stays there.
- No daemon and no guest is ended by force. Two things on the test client are, behind a takeover: the program that hangs at the dead server, and its mount.
- `remove` needs a deployment that passed, and looks for the configuration of this very run in the directory of each node before it stops or destroys anything there. A daemon is known by its process number **and** that configuration in its arguments. So remove with the build that deployed: a later one may write another configuration, and then refuses.
- Names are exact. Datasets go by their name **and** the GUID of their making, one by one, never with what is below.
- It refuses a site that is not marked disposable, a login that names `r2` or `rocky`, guests that a broker may have stopped before (`new_guests`), and a node that is no virtual machine.
- It removes nothing as long as an exercise or the power-off failed or has no end.

## What the report may say

`canary-report` has a line for each attempt of `deploy`, `restore`, `load` and `fence`, and one for `power`, each with what it shows and what it does not. A later PASS hides no earlier FAIL. A power-off counts only with the manifest that the tool wrote. Two lines are always `NOT_RUN`, as no script here does them, and no run of this tool stands for them:

- `K01-K05`, Kubernetes: [`tools/cloud/csi_vms.py` and runbook 03](lab/Runbooks/03-csi.md).
- `host-loss`, the loss of a physical host: the tool cuts no power. What the loss of a guest shows is in [runbook 06, section 4](lab/Runbooks/06-takeover.md).

## Decided

1. A **plan** with every script, and its hash in the call, instead of an adapter with verbs: whoever reads it reads all that is ever sent.
2. The cut is made **in A's guest**. A rule on a host, or a pulled cable, would be a fault of a production host. What a guest does with a dead network card of its host is not shown.
3. Node IDs come from the site, as the broker's allowlist needs them before the first start.
4. A failed deployment is not repaired. New UUIDs and directories cost nothing, and one cluster ID takes one first authority.
5. Whether the store is apart from the hosts a person says; the tool only looks that it is no node, has no HomelabFS and is FreeBSD.
6. The program for the recovery administrator is the daemon's own, so it has to lie where that user can run it, and its name is `homelabfs`.
7. The store gets the package of the bundle, and loses it again at the end, so the next `restore` finds it bare.

## Not shown

Real hosts; a real loss of power; more than one volume; transactions; a second takeover in one run; what A answers once its cut is gone, as its guest is stopped below it; the preferred owner (a later version); an old page that a client of A has in its own cache: it may read that until it lets go of the mount.
