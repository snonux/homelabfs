# Owned retained-9p guest integration (`tz3`)

> **Frozen since 2026-12-17:** the guest path is now [local NFS](../../../docs/NFS-guest-path.md). This code stays
> unchanged as the way back and is removed after the NFS gate has passed (task `d55`).

This directory maintains the Linux guest component of the selected
[retained-9p bridge](../../../docs/spec/Retained-9p-protocol.md). It contains
five patches against **upstream Linux 6.1.190**, reproducible source/build
inputs, and tests that compile the actual C codec and identity/metadata helpers.
It does not install a kernel, publish a filesystem, or admit a canary.

The fourth patch contains the `vz3` fault/page_mkwrite, metadata-view, physical
recall, frozen-drain and stopped-installation components described in
[MMAP.md](MMAP.md). Its corrected final4 objects and narrow R2 component review
passed after the dirty-aops and clean-release fixes. Earlier development1,
final2 and final3 receipts retain their original source/configuration scope.
The fifth patch adds the controlled-local provider described below.

The builder enables and asserts THP, SHMEM and read-only filesystem THP for
`--mm-objects`; the preserved first final attempt failed that configuration check.
Object checks select `mm/memory.o`, `mm/gup.o`, `mm/mremap.o` and
`mm/huge_memory.o`, alongside guest/network objects. These component inputs do
not supply an installed profile or compatibility acceptance.

`source.json` pins upstream commit
`79807e970724c1f90cee1316361d61b80db4eef6`, annotated tag object
`9ad12a4c0c7a36f365c13ea17d88499618440a7b`, the exact source archive and every
patch/output digest. The tag was independently resolved with `git ls-remote`;
the verified archive's pax commit comment matches that commit. This upstream
source is **not a proven binding to the installed ELRepo kernel source, ABI or
running bytes**. It is not a signed release manifest. Packaging/admission and
actual guest acceptance remain `xz3`/`zq3` work.

## Component behavior

The profile remains Linux kernel 9p → virtio → lib9p → real FreeBSD FUSE. There
is no guest daemon, Linux FUSE replacement, alternate RPC client or stock-fid
fallback. `CONFIG_9P_FS_HOMELABFS` defaults off and depends on tracepoints.
When built, exact `version=9P2000.L.hfs1,trans=virtio,msize=65536` or
`version=9P2000.L.hfs1.1,trans=virtio,msize=65536` selection uses separate inode/file/super operations inside the 9p filesystem.
Since `g64` the hfs mount also requires exactly one `cache=mmap` (see below). The network
client accepts only exact version/msize replies, sends only Tbridge after
Tversion, and reserves independent ordinary/control/wait tag classes. Raw
bridge bytes do not acquire a stock counted-data prefix. The assigned private
message types exceed signed 8-bit range, so size dispatch explicitly treats
them as unsigned wire bytes. No stock Tflush cancels an admitted claim.

Every authorization callback captures an immutable reference to **current VFS
credentials**, maps filesystem UID/GID and every supplementary group to initial
namespace numbers, and calls the admitted mapping provider. Unmapped/reserved
IDs, mapper errors, overridden worker credentials and more than 1024 input groups
are refused. The canonical complete set is sorted and deduplicated without
truncation. Retained kernel TGID objects distinguish process incarnations from
reused PID numbers. Captures with unchanged complete numeric credentials,
namespace and idmap reuse one revision; observed snapshot changes advance it
monotonically, including A→B→A changes. Earlier request bytes never change when a
later capture changes credentials. Process-exit assertions use a typed actual kernel exit
tracepoint and preallocated work, rather than proc polling or inferred host exit.

Each lowered operation owns an immutable claim, operation UUID, original Context,
canonical intent and credentials before dispatch. A lost/uncertain response
retains its exact candidate/donor state and blocks new ordinary work. Reserved
control work remains available for reconciliation and drains. Pending snapshots
are never rewritten: subsequent QUERY uses another cell. RELEASE_CELL selects
its exact same-session response/hash and inherits its existing credit. Definitive
SEND capacity refusal at any chunk yields the framing writer while retrying
the identical encoded frame, cell, chunk and immutable claim/body. Only exact
COPIED advances the chunk. Retries share the original transport deadline,
including time spent yielding or reacquiring the writer; malformed refusals and
AGAIN fail closed.
Both local credit classes and mandatory aggregate credit admission are bounded.
Retained claims have separate ordinary/control ceilings (4096/13312), so ordinary
exhaustion or uncertain work cannot consume the control claim reserve. These
are distinct from the protocol's 64/16 active snapshot-cell credits.

ROOT/PATH/DESCRIPTION grants are checked against exact Context and object IDs.
Dentry capabilities retain their own ancestry; replacing an alias grant and
copying its immutable bytes are serialized by the dentry lock. Path permissions
are rechecked under current credentials, not a grant's old credential hash.
Descriptor rights instead retain their issuing grants across chmod, unlink,
dup/fork and descriptor transfer. Final release and evicted lookup FORGET work
use those issued snapshots, never root writeback or worker credentials. Failed
local grant adoption remains attached to its exact retained result; equal result
hashes cannot alias different claims. Same-mount POSIX/flock behavior uses Linux's
local inode domain; no distributed lock operation is added.

Creates/mkdir/symlink install complete committed attributes without
`inode_init_owner`, create-then-chown, or a later mode repair. Final creator UID,
logical parent GID, full `07777` mode, type and object identities come from one
validated host result. Local inode numbers are never reused and directory
entries use the same object-number ledger. Each directory description preallocates
and charges a bounded 4096-entry cookie ledger before OPEN. Nonzero seek restores
the exact prior raw-name cursor and revision, including older pages; rewind never
evicts or reassigns old positions. The complete outer directory attributes and
every entry's identity, type and metadata are validated before any entry is emitted.
Setattr preserves full supported mode
bits; unsupported combined size/ownership/mode requests fail before CALL.
The VFS's ATTR_KILL_* bits are consumed first (`vf4`, below): the host clears
the setuid/setgid bits on ownership changes and non-root writes/truncates.
The guest does not invent host Unix policy or overwrite committed parent GID.

The Linux VFS already applies guest umask/capability restrictions to creation
mode before the filesystem callback, so the lowered CREATE/MKDIR carries that
mode and umask zero. To preserve native DAC/LSM ordering, a fresh negative lookup
uses an exclusive CREATE primitive. A protected Exists result may resolve by a
fresh lookup and the existing-open path; unknown effects are never retried under
another claim. Existing opens return through normal VFS `may_open` and
`security_file_open`; their OPEN omits truncation so normal `handle_truncate`
runs the path LSM hook before the atomic TRUNCATE callback. Claims identify each
lowered bridge operation, including pathname lookup primitives; no promise is
made that an arbitrary multi-callback Linux syscall is a filesystem transaction.
No LSM hooks are disabled and no security policy is enabled or installed.

WRITE additionally captures `max_end`, the minimum of the current RLIMIT_FSIZE,
non-LFS and filesystem end bounds. Native `generic_write_checks` runs before
CALL and the host must cap the prefix at its authoritative ordered append offset
or return FileTooLarge before effects. A permitted short append consumes only
its acknowledged iterator prefix and uses its exact selected Attr.size as the
file position, even if another thread has installed newer cached attributes.
Native synchronous-write checks subsequently invoke the explicit sync callback.
Per-call RWF_APPEND that differs from the opened description's append grant
remains unsupported before CALL; the ordinary O_APPEND contract is supported.

## Mandatory providers and withheld claims

`fs/9p/hfs.h` defines a mandatory, kernel-owned provider interface. There is no
provider implementation in this series. With the guest component enabled,
absence of a complete provider refuses the profile before transport creation.
A missing mandatory callback or a feature mask outside exact `255`, `2047`,
`4095` and `8191` cannot register. The extension masks require target/event/view
retirement callbacks; the legacy mask requires its mmap callback. Controlled
successors additionally require CONTROLLED_LOCAL enrollment.
Providers must implement and actually prove:

- authenticated enrollment/Context and exact immutable namespace mapping;
- all-domain view entry/leave, physical cache/metadata/PTE/TLB/pin quiescence,
  mmap provenance, positive stop/drain/install and drain-progress reservations;
- aggregate memory/control credits across mounts, including retained requests;
- verified publication, original-origin/source/result binding, protected claim
  gap resolution, retirement proofs and reconciled session retirement;
- retained session ownership and recovery, without deleting uncertain state.

The low-level control entry supports the frozen guest operations, including
VIEW_WAIT's reserved tag and operation-selected recall FETCH channel 3/frame
kind 3. Ordinary/control responses, including RELEASE_CELL, use channel 2/kind
2. Providers own the full recall/recovery state machines
and validation of their corresponding unions. Guest H9B flags remain zero.
Native endpoint-global cell translation, native lane/reclaim flags and the
12 MiB replacement workspace belong to the backend/host components.

For the separately controlled base fixture (`f04`), an explicitly admitted
provider may validate a local-only/null Publication under that fixture's policy.
That proves no normal publication or all-origin guarantee and introduces no
normal runtime dependency into the pre-replication `zq3` base gate. A normal
provider still requires the separately versioned public-binding/source proof.
The callback remains mandatory for both scopes; there is no permissive default.

In particular `vz3` must integrate every cached observation and actual physical
MM/VFS hook; returning success from a callback is not that proof. The current
normal 3.0 codec still lacks the public anchored bridge binding. Its separately
versioned successor/proof provider is mandatory; this series does not place
public requests in v1 or the internal normal 3.0 union. Neither provider pointers
nor a build flag certify installed runtime behavior. Normal daemon publication
remains closed. Cached/mmap compatibility, arbitrary mutable workload/LSM
behavior and all-origin durability have **not** been exercised on this stack.

CALL rejection before reservation, or a locally unissued allocated number,
requires protected no-effect gap resolution before a retirement floor can pass
it. The guest retains those bytes. A timeout, CANCEL, exit, close, fresh UUID or
local assertion cannot mint that evidence. Retained session destruction requires
all claims/candidates reconciled and independently verified protected session
retirement; failed resources remain owned.

## Reproduce without installation

Use a fresh explicitly task-owned root outside the repository. Python 3.12+
(with tar extraction filters), GCC/make/binutils, bison/flex/bc, OpenSSL,
pkg-config, libelf development inputs and Perl must already be available.
No package installation is performed. For example, with absolute owned paths:

```sh
python3 tools/integration/linux9p/prepare.py \
  --destination /owned/run/linux \
  --archive /owned/run/linux-pinned.tar.gz
python3 tools/integration/linux9p/build.py \
  --source /owned/run/linux --output /owned/run/object-check \
  --budget-root /owned/run --module-objects
python3 tools/integration/linux9p/tests/codec/run.py \
  --source /owned/run/linux --output /owned/run/codec-check --sanitize
python3 tools/integration/linux9p/tests/policy/run.py \
  --source /owned/run/linux --output /owned/run/policy-check --sanitize
python3 tools/integration/linux9p/tests/cursor/run.py \
  --source /owned/run/linux --output /owned/run/cursor-check --sanitize
python3 tools/integration/linux9p/tests/transport/run.py \
  --source /owned/run/linux --output /owned/run/transport-check --sanitize
python3 tools/integration/linux9p/tests/setattr/run.py \
  --source /owned/run/linux --output /owned/run/setattr-check --sanitize
python3 tools/integration/linux9p/tests/controlled_provider/run.py \
  --source /owned/run/linux --output /owned/run/provider-check \
  --budget-root /owned/run --kernel-headers /owned/run/object-check \
  --fixture internal/controlledruntime/testdata/guest-artifacts.json
```

Run `controlled_provider` for every guest-patch change, next to the other
harnesses a change touches: it extracts `struct hfs_session` verbatim from
`hfs.h`, so a new session field of a kernel type it does not shim breaks its
compile (hh4's `abandon_work` and 6m4's `atomic_t` went unnoticed until
`im4`). It needs the `--module-objects` tree above for its kernel TU checks.

Omit `--archive` to fetch only the pinned primary archive. Existing destinations
and build outputs are refused. Preparation checks lengths/digests, extraction
bounds, exact commit comment, fuzz-zero patch application and every resulting
source file/symlink. Each build re-verifies the complete source inventory.
`export.py` is for editing only the55 maintained paths in a separately owned
source checkout; it regenerates patches and `source.json` against the verified
archive, without Git commits or incidental vendor modifications.

The builder uses a fresh x86-64 defconfig, explicit selected symbols, fixed
build identity/timestamp, path normalization and `-j2` on two CPUs. It limits
per-process address space and polls aggregate process-group RSS against 2 GiB,
allocated-root disk against 8 GiB, and each stage against 20 minutes. It only
terminates its own process group on exceedance. Polling can miss transient
overshoot; nominal intervals and actual maximum RSS sampling gaps are recorded.
Failed evidence is preserved. Earlier builder revisions summed logical file
lengths (`st_size`) despite describing the disk measure as allocated space.
Their historical receipts are unchanged and must not be treated as allocation
measurements. The `vz3` development builder instead sums `st_blocks * 512` for
the owned root and every owned file, directory and symlink; filesystem metadata
outside those entries is excluded. The new input receipt records that measure.
`--module-objects` builds two passes. The module pass (`9P_FS=m`) cannot
select `9P_FS_HOMELABFS_CONTROLLED`, which needs `9P_FS=y` and
`NET_9P_VIRTIO=y`, so since `dn4` a second, built-in pass in its own
`O=<output>/controlled` directory enables `CONTROLLED` and compiles `fs/9p/`
and `net/9p/` again (stages `controlled-*`). That pass covers
`hfs_controlled.c`, the other controlled-only objects and every
`CONFIG_9P_FS_HOMELABFS_CONTROLLED` branch. It refuses on any `warning:` line
in its object log and on any missing controlled object. The module pass, its
`.config`, its object hashes and the `--kernel-headers` tree are unchanged. Its
objects appear in the receipt as `controlled/...` artifacts beside
`controlled_config_sha256` (null without `--module-objects`). The operator key
stays empty: this is a compile check, not the candidate kernel configuration
(`tools/integration/artifacts/kernel.py`). `test_build.py` (plain `python3
tools/integration/linux9p/test_build.py`) pins both passes' config argv and,
with a fake kernel tree and fake processes (no make, compiler or Linux
source), the controlled pass's refusals (missing `CONTROLLED` symbol,
warnings, missing objects) and `controlled/` artifact keys, plus `main()`'s
refusals, stage names and argv, and its inputs, config-binding, stages and
receipt files. With a stubbed clock, `os.killpg` and RSS/disk samplers it
also drives the RSS, disk (sampled every 5 s) and 20-minute limits: each
records its `limit_reason`, sends SIGTERM to the stage's process group
(SIGKILL if it is still alive 5 s later), keeps the stage log and
`stages.json`, and refuses with the retained-evidence message.
The output receipt identifies config, commands,
tool versions and object hashes. It compiles and combines kernel objects;
it does **not** perform complete module modpost/link, build a bootable kernel,
prove an ELRepo ABI, establish a hermetic toolchain, or prove cross-builder
bit-for-bit reproducibility.

The same-source C tests use a userspace allocation/hash shim only at the kernel
primitive boundary. They exercise the production parser/encoder and pure
identity/metadata decoder and directory-cookie state. They cover literal golden frames, malformed framing,
canonical/schema/type limits, deterministic arbitrary/truncated inputs,
allocation failure cleanup, operation-selected recall/result channels and frame
kinds with cross-kind/session/cell/hash negatives, 1024/1025 groups, mapping refusal and full committed
metadata including asymmetric creator UID/parent GID and `07777`, captured
write-end limits, independent ordinary/control admission and exact old directory
cookie restoration. These are the actual pure helpers used by the kernel
callbacks; the VFS wiring is also source-reviewed and compiled. They do not
execute Linux current-credential capture, process scheduling/exit, VFS attribute
application, LSM policy, virtio, lib9p or FreeBSD FUSE.

The transport suite compiles the complete production `hfs_transport` function
verbatim with the real codec/policy helpers and substitutes only p9 I/O, mutex
and clock primitives. It verifies exact retries at chunk 0, 1 and the final
chunk, writer yielding, original deadline expiry (including clock wrap),
malformed replies and transport errors, with result channel 2 and recall channel
3. Its simulated control progress proves the lock is released at that boundary;
it does not execute kernel scheduling or an actual control exchange.

See [i04 evidence](evidence/i04/evidence.json) for the capacity correction and
current source receipts. See [h04 evidence](evidence/h04/evidence.json) for the current recall-channel
correction inputs and receipts. The original [tz3 evidence](evidence.json)
retains its historical source and validation scope. Kernel-object compilation and these regressions are component evidence;
actual source/package/running-byte binding, syscall/guest behavior, physical
recall, native FUSE transport, signing, recovery and release admission remain
separate gates. This work performed no SSH, mount, VM, install, production or
received-sink operation.

## Retained view candidate checks

The owned source contract and required platform gates are described in
[MMAP.md](MMAP.md). Run every command in a separate fresh output directory;
`SOURCE` names an owned prepared kernel tree and `HOST_REPO` a checkout with j04.
These are component checks, not a mounted-filesystem acceptance batch.

```sh
python3 tools/integration/linux9p/tests/capture/run.py \
  --source "$SOURCE" --output "$RUN/capture"
python3 tools/integration/linux9p/tests/view/run.py \
  --source "$SOURCE" --output "$RUN/view" --sanitize
python3 tools/integration/linux9p/tests/view/run.py --pressure \
  --source "$SOURCE" --output "$RUN/pressure" --sanitize
python3 tools/integration/linux9p/tests/dirty/run.py \
  --source "$SOURCE" --output "$RUN/dirty" \
  --fixture "$HOST_REPO/docs/spec/retained9p-fixtures/views.json"
python3 tools/integration/linux9p/tests/dirty/host_codec.py \
  --repo "$HOST_REPO" --vectors "$RUN/dirty" --output "$RUN/dirty-host"
python3 tools/integration/linux9p/tests/requests/run.py \
  --source "$SOURCE" --output "$RUN/requests"
python3 tools/integration/linux9p/tests/root/run.py \
  --source "$SOURCE" --output "$RUN/root"
python3 tools/integration/linux9p/tests/huge/run.py \
  --source "$SOURCE" --output "$RUN/huge"
python3 tools/integration/linux9p/tests/leases/bounds.py --output "$RUN/bounds"
python3 tools/integration/linux9p/tests/dirty/host_codec.py --mode bounds \
  --repo "$HOST_REPO" --vectors "$RUN/bounds" --output "$RUN/bounds-host"
```

The bounded Go overlay checks run only the named interoperability tests with
one package build job and two CPUs. They hash host source and record actual exit,
sampled group RSS, maximum sampling gap and unchanged source. The closed-union
calculator includes full 1024-group credentials, nested Context/capabilities,
maximum page bytes and number widths; it supplies resource arithmetic, not an
actual memory-placement or enrollment proof. Existing manifest/ACK/control
frames keep their one-MiB bound outside the smaller ticket-operation arena.

See [vz3 component evidence](evidence/vz3/evidence.json) for the exact final
source/config/compiler/object bindings, preserved failed batch, current primitive
checks and scope limits. Neither object compilation nor those helpers supplies a
runtime native provider or proves actual physical recall on an installed kernel.

## Controlled successor forwarding (`o04`)

Explicit `9P2000.L.hfs1.2` and `9P2000.L.hfs1.3` selections use their exact
minor2/schema3/features4095 and minor3/schema4/features8191 tuples. Providers
must select the matching complete feature mask and CONTROLLED_LOCAL enrollment;
those older selections do not use the registered minor4 controlled provider.
Closed older selections cannot carry
ALLOCATE/GAP_RESOLVE or the minor3-only READDIR_CLEANUP. The owned codec and
lib9p retain the successor response `verification` field byte for byte.

Before an ordinary CALL, production request code retains the full original
Claim, intent hash, Context and credentials, then sends the exact full Call in
ALLOCATE through the ordinary lane. Only its exact ALLOCATED acknowledgment
permits CALL. An uncertain allocation keeps its original transport cell,
canonical command, donor and local issuance owner. Retry sends those same
bytes; subsequent ordinary/control claims and dirty earmarks cannot issue a
later number. Typed dirty reservations own their original no-hash number and
hold the same issuance gate until the existing reservation decoder verifies
its protected binding or its exact CANCELLED-ticket closure. DRAIN_WRITE never
uses ordinary ALLOCATE. GAP_RESOLVE retains the complete original and its exact
component proof; mandatory runtime retirement verification remains separate.
A lost GAP reply retries that original Call in another reserved control cell;
the unknown earlier transport candidate and blocked session remain owned for
C9 reconciliation. It does not resume ordinary issuance automatically.
The request retains its complete terminal QUERY and GAP response envelopes;
the mandatory retirement callback receives the complete borrowed RETIRE
envelope for exact controlled1.4 private floor-receipt verification. Receipt retention grants no
verification authority. Successor RETIRE sends original full credentials and a contiguous prefix owned
by that issuer, without replacing existing provider floor verification.

The backend translates guest cells, reclaim hashes and VIEW_WAIT poll commands
into native endpoint coordinates. It preserves the host's exact native receipt;
that signature does not authenticate rewritten guest coordinates. The current
`hfs_json.native_cell` field records the guest translated cell, not the
endpoint-global native cell. The separately negotiated1.4 mapping (`y04`)
authenticates the original guest/native coordinates and complete poll chain.
The controlled provider below consumes this through its private received path;
a public transported flag or preserved signature cannot create that authority.
Complete runtime construction and positive terminal session handoff remain
separate work. Primitive tests do not establish native FUSE identity,
physical observation, installed kernel behavior or deployment.

Run the composed controlled fixture with a new output under an explicitly owned
budget root:

```sh
python3 tools/integration/linux9p/tests/controlled/run.py \
  --source "$SOURCE" --output "$RUN/controlled" --budget-root "$RUN"
```

It builds actual guest issuance/control/framing plus the owned backend and real
local backend ledger, then runs the real host Transport/Service/provider/journal
through a Go test overlay. It does not manually allocate host claims. The kernel
and native fd observations remain primitives; result publication deliberately
refuses without C6. Kernel typed-earmark interleaving is distinct from the
separate production DIRTY_RESERVE decoder check using literal controller bytes,
with binding/copy-failure negatives. It does not instantiate a live host dirty
controller or establish source/physical authority. See [o04 evidence](evidence/o04/evidence.json)
for exact frozen inputs, bounded checks, preserved failed attempts and limits.

The same composed fixture covers the closed minor0/1 selections. Their
Enrollment.Protocol remains nil; the fixture explicitly issues the ROOT claim
with the real legacy Provider.Allocate API because these wire versions have no
ALLOCATE command. This is synthetic fixture issuance, not guest pre-send
allocation or native/source/publication authority. Both ordinary and locally
reserved ROOT requests send ordinary CALLs; QUERY uses control cells and HELLO
uses ordinary cells. DRAIN_WRITE alone uses a control CALL. Existing corpus
arguments with an unissued drain claim reach the real host and are refused.
Result publication still refuses without its mandatory verifier. The backend's
same-class donor restriction is unchanged. [z04 evidence](evidence/z04/evidence.json)
records the original composed failures and the focused checks.

## Controlled guest provider (`s04`)

The fifth patch supplies a default-off, built-in controlled-local provider for
exact1.4/schema5/features16383. Its [local admission artifacts](../../../docs/spec/Retained-9p-guest-admission.md)
install a complete signed grouped local inventory before observer admission,
then bind each actual host controller once. Enrolled device/client/superblock,
initial namespace/idmap and all lane identities stay private and immutable.
Prepared/unbound sessions permit only the exact bootstrap HELLO and grant no
source or ordinary rights. Failed/uncertain sessions retain consumed identities.

`/sys/kernel/homelabfs/admission_v1` is root-readable0400. Each open reserves one
of four128KiB immutable snapshots, including stopped/uncertain domains and exact
protocols/phase/event/ACK hashes. Root-only provision/bind endpoints accept one
complete bounded signed artifact. There is no reset or replacement interface.
The approved configuration delta is `9P_FS=y`, `NET_9P_VIRTIO=y`, `SYSCTL=y`,
`SYSFS=y`, `CC_IS_GCC=y`, `9P_FS_HOMELABFS=y`,
`9P_FS_HOMELABFS_CONTROLLED=y` and a pinned nonempty
`9P_FS_HOMELABFS_OPERATOR_KEY`; legacy profiles are unchanged. Crypto wrappers
require the explicitly pinned GCC whole-program elimination flags.

Actual transport completion alone creates the private received owner. Detached
JSON, copied diagnostic flags, signatures and source hashes cannot create it.
Exact descendant capabilities/targets retain that owner independently of the
existing request lifetime. Nonnull publication refuses. SOURCE/EVENT verifies
actual original request/evidence, signed enrollment and actual physical state;
real host C5 verification continues to own journal/catalog/payload byte checks.
C6 charges retained admission/snapshot/staging ownership against control bytes,
then supplies finite byte/slot/cookie/received caps and conservative retain.
One accepted root administrative open uses actual kernfs preallocation to
serialize same-fd copies; generic pre-admission syscalls/allocator overhead remain
outside the signed requested-allocation budget.
C7 precharges actual request/ticket completion packages and independent session
event/floor lanes before exposure. Native reserved scheduling does not classify
resource ownership: ordinary QUERY/view-query data and descendants stay ordinary,
while exact preowned cleanup can consume its already funded capacity while closing
or globally saturated. The event6/floor2 Received-slot split follows the actual
pending[3]/last-event/reposted-WAIT/ACK and retained-cut lifetimes. HELLO retains its
actual carrier through complete JSON destruction without creating Received
authority. See the [admission contract](../../../docs/spec/Retained-9p-guest-admission.md)
for computed byte/slot bounds and the installer-versus-SB admission distinction.

C7 partitions ordinary and funded control bytes/slots across mounts and retains
per-session ownership. Its typed closing path permits only exact preowned cleanup,
including bound DRAIN_WRITE and parent READDIR cleanup; generic control CALL
refuses. Actual full protected FLOOR/VIEW_FLOOR replies authorize same-issuer
contiguous retirement; actual GAP and QUERY envelopes retain no-effect coverage.
Uncertain candidates and ordinary/per-family retirement attempts keep their exact
original bytes, issuer, cut and any full reply until consumption or definite
BLOCKED. A late result borrower keeps the accepted old cut available for replay.
No timeout, stop fence or empty local list supplies retirement authority.

The C7 component scenarios exercise two-session ordinary-cookie saturation with
real hfs_call refusal while funded STOP/FROZEN and a nonempty4096-byte drain
progress, busy-pin refusal, strict full-credential A/B/A floors, lost GAP/FLOOR
replies, prepared/effected refusal, and later-request/ticket interleavings. The
actual closed1.4 QUERY exposes protected DECLINED/null only under its exact
private request/native binding; direct/CANCEL and older protocols retain the
conservative projection. Final guest/native cells, unknown candidates and
session/module/physical/source ownership remain bounded and retained.
Positive terminal closure belongs to task614 under the separately negotiated
[session contract](../../../docs/spec/Retained-9p-session-retirement.md), a C9
prerequisite; C7 does not reinterpret RELEASE_CELL or implement its new tuple.

The `controlled_crypto` tests run unchanged Monocypher4.0.3 Ed25519 through owned
canonical prime-subgroup checks, real RFC/Go/OpenSSL signatures and encoding
negatives. `controlled_provider` tests run the actual signed transactional
installer and immutable sysfs serializer, including distinct volumes/journals,
allocation failures, exact independent inventory/phase oracles and overflow.
`controlled_received` joins the actual registered provider, private transport
factory, view/lease/STOP/install/ACK helpers, net9p exchange and C carrier to the
real Go Transport/Producer/controller/source. Its actual C snapshot drives the
host observer, including a nonnull original WAIT Ack across multiple polls.
A changed original journal byte suppresses a fresh source response/adoption.
Kernel credentials, MM/PTE primitives, native FUSE identity and virtio device
objects remain explicit OS substitutions in these component tests. Actual
kernel translation-unit/frame/link checks do not prove installed PTE/TLB,
native deployment, terminal closure or normal/distributed publication.

## Mount HELLO ordering regression (`r54`)

The first real lab mount (zq3-r2, R2-4) returned EPROTO: the mount built HELLO
from the still-zero features before enrollment, so it carried the features 16383
default and the controlled pre-send check refused it for a features 32767
enrollment. The reply check also accepted only that default selection.
The `controlled_received` harness builds its own HELLO after enrollment and
uses only the mount's failure tail (now `hfs_mount_fail`), so it could not
see this.

```sh
python3 tools/integration/linux9p/tests/mount_hello/run.py \
  --source "$SOURCE" --output "$RUN/mount-hello" --sanitize
```

It compiles the complete production `v9fs_hfs_mount` with its helpers, the
enrollment validators and `hfs_controlled_before_send` verbatim. Kernel/VFS, p9 client,
transport binding and controlled registry lookups are substituted; the native
exchange echoes the sent HELLO as the runtime does. Cases: features 16383 and
32767 mount; a default echo for 32767 and a terminal echo for 16383 refuse with
EPROTO after one HELLO; an unselected mask refuses before any HELLO or client.
Each case runs in its own child. The pre-r54 source fails the 32767 cases and
crashes on the unselected mask.

## Failed bind_super close and slot floor (`w54`)

The second lab mount (zq3-r3, R3-1) had an accepted HELLO, then failed
`hfs_fill_super` at its first step. The lab provisioned `reservations` 32, so
each partition (control and ordinary) held at most 16 credits, while one
completion package needs 17 (parent plus `HFS_COMPLETION_SLOTS`). bind_super's
first progress lane returned ENOSPC before ROOT. The offline harness provisions
8192 and could not see this. `mount_nodev` then ran kill_sb.
`v9fs_hfs_kill_super` → `hfs_controlled_begin_close` passed the never-created
terminal lane to `hfs_completion_reserve`, which read `->closed` at offset
0xbd and oopsed.

Patch 0005 now refuses that state. `begin_close` returns ESTALE without a
terminal lane, and kill_sb fences the retained session as blocked.
`hfs_completion_reserve` also refuses a NULL lane. The other close and
retirement paths already tolerate absent lanes (`hfs_completion_close`,
`_idle`, `_owns_credit`, the terminal inventory/publish checks and
`hfs_controlled_progress_reserve`). The failed bind keeps `mount->claimed` and
`mount->session` on purpose: the accepted HELLO consumed a native cell under
that enrollment, kill_sb retains the session, and registry rows are never
re-enrolled. Recovery is a fresh boot and provision.

Provisioning now also refuses a slot budget below the mount floor
(`hfs_controlled_slot_floor`, derived in `hfs_controlled_internal.h`). The floor
is what stays charged while every mount is bound, bootstrapped and serving one
first operation. A package is 17 slots; an owner (request or ticket reservation
plus its package) is 18:

| Per mount | Control credits | Ordinary credits |
|---|---|---|
| bind_super progress lanes | 3 × 17 (32767) or 2 × 17 (16383) | |
| process identity, view, mmap actor, bootstrap cleanup | 4 | |
| ROOT request | | 18 |
| discovery lease: ticket owner + family | 19 (release) | 19 (acquire) |
| first `hfs_begin_cap` from a new process | 21: identity, observation cleanup, release ticket owner, family | 38: cookie, acquire ticket owner, family, request owner |
| et4 cleanup overflow pool (bind_super), counted as a full owner | | 18 |
| et4 cleanup units: 2 PROCESS_EXIT, a worst-case CREATE's token and 2 description units | | 5 × 7 = 35 |
| total | 95 (32767) or 78 (16383) | 128 |

Received slots per mount are 15 (or 14) control and 25 ordinary: event lane 6,
retirement 2, terminal 1 and 3 per ticket or request package; since et4 also 3
for the overflow pool and 2 per cleanup unit (12 + 3 + 5 × 2). Both partition
counters are global, so `reservations / 2` must cover the larger summed
partition, and `received / 2` likewise. Since et4 the ordinary partition is the
larger, so the lab's two 32767 mounts need **reservations ≥ 2 × 2 × 128 = 512**
and **received ≥ 2 × 2 × 25 = 100** (before et4: 380 and 60).
The HELLO carrier is freed before bind_super and does not add to the peak.
More concurrent operations, open descriptions, mapped pages and discovery
retries (18 + 18 per retry until the bootstrap cleanup retires them) are not
in the floor; budgets need a margin. Since `reservations` is at most 8192,
a registry with more than 43 terminal mounts can no longer be provisioned.

Bytes are not part of the provisioning floor; they depend on kernel struct
sizes and remain checked at reserve time. The actual accounting in the
`controlled_received` harness charged 80,962,137 control bytes per 32767
bind_super, 36,559,105 ordinary bytes per request owner and 26,802,997 bytes
per lease ticket owner in each partition. That is about 132 MiB control and
121 MiB ordinary per mount, plus a 9 MiB control base for two mounts; et4 adds
the pool (counted as one request owner) and five 3,085,789-byte units, 171 MiB
ordinary per mount. zq3-r3's 128 MiB control budget could not even bind both
mounts.
`hfs-runtime-prep generate` refuses specs below both floors
([`internal/runtimeprep/guestfloor.go`](../../../internal/runtimeprep/guestfloor.go)).

The `controlled_received` startup runs the regressions in disposable children
after the actual accepted HELLO. Any scenario runs them, and a 32767 scenario
reaches the terminal close path:

```sh
python3 tools/integration/linux9p/tests/controlled_received/run.py \
  --source "$SOURCE" --output "$RUN/w54" --budget-root "$RUN" \
  --host-tree "$PWD" --scenario terminal-smoke
```

`failed-bind-kill-sb` runs the actual `hfs_fill_super` with reservations 32,
which returns ENOSPC with every lane credit returned. It then runs the actual
`v9fs_hfs_kill_super` and checks the retained, fenced and still-claimed
session. `provision-slot-floor` runs `hfs_controlled_base_charge` with an
independent oracle of the floor: 32 and floor − 1 are refused, the exact floor
is accepted. The startup also checks the floor's units against the actual
accounting: bind_super charges exactly its lane packages, a new process one
credit, each `hfs_call` request and each lease exactly one owner per class
plus new families. On the pre-w54 source the terminal scenario reproduces
the lab oops (ASan SEGV at 0xbd in `hfs_completion_reserve` ←
`hfs_controlled_begin_close` ← `v9fs_hfs_kill_super`), and the provisioning
case accepts 32.

## Fixed-tag reuse (`964`)

In the fifth lab mount (zq3-r5, R5-1) the guest accepted the RECALL. It sent
STOPPED and INSTALLED_DRAIN, and the daemon ACCEPTED both. The guest then
never fetched the INSTALLED_DRAIN reply and never sent DRAINED, while the
release loop kept polling VIEW_QUERY (PENDING). Both exchanges use fixed tag
65533. `p9_client_hfs_exchange` released the per-tag mutex before its
`p9_req_put`, and `p9_client_cb` drops the receive reference only after
`wake_up`. The next owner of the tag could therefore call `p9_tag_alloc` while
the old request still held the idr slot. `idr_alloc` then returned ENOSPC,
which became ENOMEM. `hfs_control` treated that as a transport fault and marked
the session blocked for good, so capture, view entry and new mmaps refuse from
then on. The event worker retries only EAGAIN/EBUSY, so it stopped silently,
and DRAINED was never sent. Reserved VIEW_QUERY bypasses the blocked check, so
the release loop kept running.

Patch 0001 now waits, bounded at one second and under the per-tag mutex, until
the fixed tag's previous request is fully released (`p9_client_hfs_tag_idle`).
It drops its own reference before unlocking. Nothing is sent while it waits.
Expiry returns EBUSY, and a disconnecting client returns EIO first. EBUSY from
the exchange always means "not sent": with the tag idle under its mutex,
`p9_tag_alloc` cannot find it busy, and any other EBUSY from the RPC is
reported as EIO. Dynamic tags stay in 0..65532, so only the mutex holder can
take a free fixed slot. The fix is in the exchange, so it covers every
fixed-tag user: all reserved/RELEASE_CELL control traffic on 65533, the
VIEW_WAIT poll worker on 65534, and each SEND followed at once by its FETCH on
the same tag.

Patch 0003's `hfs_transport` treats that EBUSY like a refused packet. A SEND is
retried with the exact frame of the same cell and chunk after yielding the
writer, and a FETCH polls again. Both stay under the command's existing
30-second deadline, which ends in ETIMEDOUT. The error never reaches the
`hfs_control` fault path, so no uncertain candidate is kept and the session is
not blocked. The view event worker needs no resend of its own. Patch 0004 only
makes `hfs_mmap_fail` log the errno (`pr_warn_ratelimited`) whenever the view
control worker stops.

```sh
python3 tools/integration/linux9p/tests/tag/run.py \
  --source "$SOURCE" --output "$RUN/tag" --sanitize
```

It compiles the tag allocator, request lifetime, `p9_client_cb`, the RPC wait
and the hfs exchange verbatim from `net/9p/client.c`. Only the idr, slab, wait
queue, locks, PDU marshalling and a virtio-like receive thread are substituted.
The receive thread holds its last reference after `wake_up` until another owner
probes a tag, as a preempted vCPU would. The cases are:

* a VIEW_QUERY loop and a VIEW_ACK worker on 65533;
* back-to-back VIEW_WAIT on 65534;
* a never-released reference, which must return EBUSY after about one second
  without sending;
* the same stuck tag on a disconnected client, which must return EIO at once.

On the pre-964 source the first three fail: both owners and the poll get
ENOMEM at once, and the stuck tag gets ENOMEM after 0 ms.

The transport suite also returns EBUSY at a SEND (the retry must carry the
identical frame) and at two FETCHes; pre-964 `hfs_transport` returns EBUSY
instead. The `controlled_received` terminal-smoke scenario arms `BUSY_TAG` on
the second session. The next QUERY's SEND and FETCH each first get the bounded
EBUSY from the substituted idle wait, before any native byte. The actual
`hfs_control`/`hfs_transport` then complete the ROOT request on the same native
QUERY cells as a plain request. `BUSY_TAG_CHECK` asserts that the session is
not blocked and has no uncertain candidate, and a further request succeeds.

The same task fixed the GCC 16 `-Wunused-parameter` error in the
`hfs_received_exclusive` stub of `hfs_received.h`, which stopped the codec,
policy, transport and other harnesses from compiling (part of s54). The codec
harness still fails its pre-existing `test.c:366` assertion (s54).

## Explicit terminal tuple (`614`)

The maintained provider also supports explicitly enrolled features32767 with
the same hfs1.4 token/schema. Features16383 remains unchanged.
`v9fs_hfs_mount` builds its HELLO from the enrolled features only after
`provider->enroll`, `hfs_enrollment_validate` and `hfs_enrollment_lanes`
succeed, and accepts only a selection equal to that enrolled tuple. An
enrolled mask without a selected tuple refuses before any native bytes. SESSION_RETIRE
uses a preowned completion package, the actual complete known-Ack set, immutable
read-only terminal observation, and private SESSION_RETIRED receipt validation.
The exact candidate/cell/full credentials survive pre-send uncertainty and lost
replies. Physical/claim/view obligations must finish before acceptance; no
fresh ordinary CALL is admitted after closing.

The32767 cleanup admission slots for DESCRIPTION_RELEASE and FORGET retain
control scheduling while spending ordinary bytes; since et4 that is the cleanup
profile (a 128 KiB request and a 5-slot package), prepaid by the object at grant
time, not a full normal response profile. An already admitted, never-planned original cleanup may resume through
its authenticated QUERY using an expiring provider-owned continuation; full
original credentials, binding, scope and live native identity remain checked.
Other operations and old tuples receive no such exception. Completed consumed
dirty earmarks close through their exact terminal drain claim and protected
floor; the unused-earmark cancellation flag is not fabricated for them.

For this tuple the control actor charges its actual persistent poll/ACK buffers
in addition to the provider's already charged event/transport/Received parents,
instead of duplicating the legacy32MiB envelope reservation. Final inventory
enumerates completed process/family identity credits, reconciles real class and
Received counters, and retains them until their normal destructors run. An
unknown reservation or external Received alias still refuses closure.

Successful private consumption frees guest owners and leaves the original
charged kernel registry/device tombstone, plus one exporter/C8 native cell.
Other sessions remain usable. The [614 evidence](evidence/614/evidence.json)
separates the real dirty-session lifetime test from the80-cell exporter/host
composition with a substituted OS observer. Neither establishes an installed
kernel, native PTE/TLB exclusion, deployed ABI acceptance or C9 restoration.

## Mount options, cache mode and blocked-session log (`g64`)

zq3-r7 showed two silent guest gaps. `hfs_super_ops` had no `.show_options`,
so mountinfo showed only `rw` and `guest.py` refused the mount tuple (R7-1).
A session marked blocked after a QUERY timeout then refused every operation
with EACCES, and dmesg said nothing (R7-2).

- **Super options.** Patch 0003 adds `hfs_show_options`. It prints
  `,cache=mmap` and then calls `p9_show_client_options` on the live client,
  which prints the transport and the negotiated version. Patch 0001 now
  prints msize for hfs clients even when it equals `DEFAULT_MSIZE`; stock 9p
  still omits it. For the zq3 options
  `trans=virtio,version=9P2000.L.hfs1.4,cache=mmap,msize=65536` the super
  options are
  `rw,cache=mmap,msize=65536,trans=virtio,version=9P2000.L.hfs1.4`.
- **Cache mode.** hfs implements the stock `cache=mmap` contract, and only
  that. read/write always go over the bridge, dentries are never kept,
  attributes are refreshed for every permission check, and the only guest
  page cache is the retained-view mmap cache. `v9fs_hfs_mount` now requires
  exactly one `cache=mmap` and refuses, with EINVAL before enrollment, a
  missing or repeated `cache=`, any other mode, and the legacy cache options
  `loose`, `fscache`, `mmap` and `cachetag=`. Before g64 the options went
  unparsed to `p9_client_create`, which ignores `cache=`. The lab tools
  already pass `cache=mmap`, so they need no change.
- **Blocked log.** `hfs_session_block` sets `blocked` and logs the first
  block of each session once (`pr_warn_ratelimited` behind a per-session
  bit). The log gives the session UUID, the reason, the operation and the
  errno, for example `blocked by QUERY timeout on GETATTR (-110)`. It covers
  the core paths in patch 0003: the QUERY/CALL `retained:` path, the
  control-transport fault, PROCESS_EXIT, FORGET, DESCRIPTION_RELEASE, and the
  CREATE, namespace and READDIR result checks. Teardown fences (kill_sb, a
  failed mount), the sequence-wrap guards and the 0004/0005 view, lease and
  controlled-stop paths still set the flag directly. `hfs_mmap_fail` already
  logs its errno. (m64 routes the view, lease and controlled-stop paths too
  and drops the ratelimit; see below.)
- **Sources floor hook.** Patch 0005's `hfs_go_bounds` now names its
  `Sources` lower bound `HFS_GO_SOURCES_MIN`. The value is still 2, with a
  `TODO(i64)`: it must mirror the derived floor that viewcontrol validation
  defines. Choosing a different number here alone would let the guest and
  the host validators disagree. (m64 replaced it with that floor.)
- **Mount split.** `v9fs_hfs_mount` is split into `hfs_session_new`,
  `hfs_mount_enroll`, `hfs_trace_register`, `hfs_mount_client`,
  `hfs_mount_hello` and `hfs_mount_fail`, in the same order. The
  `controlled_received` failure regression now compiles `hfs_mount_fail`
  directly.

The `mount_hello` harness (command above) now also covers this work. Mounts
use the zq3 option string. After each successful mount it compares the
verbatim `hfs_show_options`/`p9_show_client_options` output exactly. It also
checks that the guest.py `check_tuple` set is a subset of `rw` plus that
output, and that msize 131072 (the default) is still printed. Eleven
refusal cases must fail with EINVAL before enroll, with no session, HELLO or
client. A stock-client case checks that the default msize is still omitted
there, and a direct `hfs_session_block` case checks one log line per
session. The pre-g64 source fails extraction (`hfs_session_block`,
`hfs_cache_option` and `hfs_show_options` are absent).

The series was regenerated with `export.py --task g64`; 0002 and 0004 are
byte-identical. A fresh `prepare.py` tree applies it with fuzz zero. The
touched objects compile without warnings under the candidate configuration
(`tools/integration/artifacts/kernel.py configure`, which includes
`HOMELABFS_CONTROLLED`, plus `make fs/9p/ net/9p/ drivers/char/random.o`).
`build.py --module-objects` fails in `hfs_session.c` on its non-controlled
configuration (`hfs_controlled_owns` undeclared), the same as before g64.
On GCC 16, policy, cursor, transport, tag, mount_hello, requests,
readdir_cleanup, huge and controlled_received `terminal-smoke` pass. codec
(`test.c:366`), capture, root, reclaim and view fail exactly as they did
before g64 (s54). No candidate was rebuilt or admitted.

## Sources floor and the remaining blocked sites (`m64`)

- **Sources floor.** Patch 0005's `hfs_go_bounds` now takes the enrolled
  domain count and refuses `Bounds.Sources` outside
  `[2 * domains + 4, 128]`, exactly `viewcontrol.CheckSourceFloor`
  (`MinSources` in `internal/viewcontrol/source_floor.go`, i64). The guest
  previously accepted any Sources from 2, so a signed enrollment the daemon
  refuses could still provision. `hfs_signed_enrollment_decode` therefore
  counts Domains before it checks Bounds; the decode is split into
  `hfs_go_header`, `hfs_go_domains` and `hfs_go_profile_hash`. The other
  `hfs_go_bounds` limits already matched `viewcontrol.validBounds`; o64
  changed spec values, not bound rules. The zq3 spec (2 sessions, Sources 10)
  and the controlledruntime guest artifacts (3-domain groups, Sources 10, the
  exact floor) are accepted.
- **Blocked sites.** The remaining silent `session->blocked` sites now go
  through `hfs_session_block` with a reason: in patch 0004 the VIEW_QUERY /
  VIEW_CANCEL reply checks, the uncertain view ticket in
  `hfs_view_exchange` (the operation is VIEW_QUERY once the initial command
  was admitted), VIEW_ACQUIRE, both VIEW_RELEASE checks, a busy ticket at
  VIEW_RETIRE, DIRTY_RESERVE and DIRTY_FREEZE. In patch 0005 the controlled
  stop and retain fences use `hfs_session_fence`. kill_sb sets
  `session->unmounting` first, so a clean unmount fences silently (zq3 run
  sheets collect dmesg as evidence, and a warn line there would read as a
  fault). kill_sb itself logs a failed controlled close
  (`failed controlled close on UNMOUNT`) or a failed provider stop
  (`failed provider stop on STOP`); a retain after a failed mount logs
  `controlled retain on RETAIN (0)`. Blocking semantics are unchanged. Only
  a failed mount and the close/release sequence-wrap guards still set the
  flag directly.
- **Log reliability.** The once-per-session line is a plain `pr_warn`. With
  `pr_warn_ratelimited`, a drop inside a printk burst still set the once
  bit, so that session could never explain itself. The bit bounds the output
  to one line per session, and only root mounts create sessions.

`mount_hello` adds three cases. `enrollment-sources-floor` runs the verbatim
`hfs_go_bounds` against the daemon's constants, which `run.py` reads from
`source_floor.go` (it fails if the `MinSources` formula changes), and the real
Bounds of the zq3 spec and guest artifacts. It accepts each signed Bounds,
then checks floor - 1 refused, floor, 128 accepted and 129 refused for 1, 2,
3, 62 and 63 domains. `session-block-ratelimit` blocks while the ratelimit
substitute drops every line and requires the line anyway.
`unmount-fence-log` runs the verbatim `v9fs_hfs_kill_super` with the real
`hfs_controlled_stop` and `hfs_controlled_retain`: a clean unmount logs
nothing, a failed stop or close logs one warn line, and a retain outside
kill_sb logs. The pre-m64 source fails to compile the
harness (`hfs_go_bounds` takes two arguments). `controlled_received` gains a `pr_warn`
substitute and compiles `hfs_session_fence`.

The series was regenerated with `export.py --task m64` (0001 and 0002
unchanged). A fresh `prepare.py` tree applies it with fuzz zero and the
touched objects compile without warnings under `kernel.py configure`
(`make fs/9p/ net/9p/ drivers/char/random.o`). On GCC 16 policy, cursor,
transport, tag, mount_hello, requests, readdir_cleanup, huge and
controlled_received `terminal-smoke` pass. codec (`test.c:366`), capture,
root, reclaim and view fail with the same errors on the pre-m64 tree (s54);
`p84` later repaired view (both modes).
controlled_provider also fails before running, on both trees, in its own
struct extraction (`struct hfs_terminal_ack` incomplete in
`session_struct.inc`). No candidate was rebuilt or admitted.

## Pressure and in-flight requests (`p84`)

zq3-r9 R9-1: when an ordinary-lane exchange waits more than 50 ms,
`hfs_transport` (patch 0003) calls `hfs_mmap_progress`, which queues
`hfs_mmap_pressure` (patch 0004). Pressure releases one lease, and any release
recalls the domain. The recall moves the view under every request still in
flight: that request's first host admission can be refused behind the recall,
and its stamped `hfs_view_enter` in `hfs_attr_install` can return ESTALE (the
r9 refusal cause is not proven; the ESTALE comes from the 984 model). R9 most
likely released the GETATTR's own DOMAIN observation lease.

- **Observation leases are never selected.** Every entry on
  `view->observations` belongs to a request still in flight;
  `hfs_mmap_end` removes it and its cleanup packet releases the lease, as
  before.
- **Background passes hold while observing, for at most 5 s.**
  `hfs_mmap_pressure` takes a `background` flag. The transport-triggered pass
  (`hfs_mmap_pressure_work`) releases no cache lease while
  `view->nr_observations` is nonzero, for at most `HFS_PRESSURE_HOLD_MS`
  (5000, `hfs_view.h`) since the first held pass. A cache-page release there
  would move the view under the in-flight requests just like an observation
  release, and a 50 ms wait does not show that it would help the waiting
  request. After the bound one cache lease is released and the hold restarts,
  so a busy view pays at most one such recall per 5 s; the hold also ends when
  the last observation does. With no observation in flight the background
  pass releases at once. A held pass still advances `pressure_after`, which
  only rate-limits the next pass.
- **Capacity callers are unchanged.** The 129th clean page
  (`hfs_mmap_fault_error` on ENOSPC), read-first `page_mkwrite` and dirty
  `hfs_mmap_sync` pass `background == false` and release a cache lease even
  while a request is in flight; they cannot progress otherwise. That
  residual cost is accepted and documented in `hfs_mmap.c`.

Limiting the transport pass to acquisition-lane waits instead was rejected:
an observation's own VIEW_ACQUIRE wait would still release a cache lease
under another thread's in-flight request.

Why the hold must be bounded: recalls never depend on a guest release (the
host starts the recall a conflict needs itself in `viewcontrol` admission
and acquisition, `hfs_view_stop` revokes observation leases without waiting
for their requests, and the host deactivates leases at STOPPED). Host
acquisition capacity does depend on it. A held cache lease pins its ticket
family's retirement floor (`hfs_lease.c`, `viewcontrol` `identityCapacity`),
so once identities are exhausted `grantLease` answers BLOCKED until a lease
is released, and the background pass may be the only caller. `read()` and
`write()` copy user buffers inside their own observation, so a fault on an
uncached HFS `MAP_SHARED` buffer acquires while that observation is in
flight. An unbounded hold could outlast the guest's 30 s acquisition
window, and that timeout leaves an uncertain ticket that pins the floor for
good. Five seconds covers a slow in-flight request (ordinary requests take
milliseconds, a scoped clean recall well under a second) and leaves 25 s of
the window for the release, its recall and a retried acquisition.

The fault's own BLOCKED (`-EAGAIN`) is deliberately not made a capacity
caller. BLOCKED also answers an expected-target mismatch after its recall and
RETIRED_ID, so releasing a cache lease on every such retry would add a recall
per stale fault; that path stays as before p84 and relies on the bounded
background pass.

Residual: two observations of the same lineage (domain, access, credentials,
mode) share one host lease, so the normal end-path release of one still
recalls under a concurrent one. A background pass that found no observation
is exposed to one that begins after that check, until the guest processes
the resulting STOP. The capacity callers and the bounded release can still
move the view under an in-flight request.

`view --pressure` adds the cases: an in-flight observation with no cache
lease is never released (fails on the pre-p84 source); with 128 clean pages
the background pass releases nothing while the observation is in flight,
still one jiffy before the bound (fails on the first p84 commit); ENOSPC
pressure still releases a cache lease and the recall revokes, but does not
release or wait for, the observation; at the bound the held pass releases one
cache lease, never the observation lease; read-first mkwrite runs with the
observation in flight, so a background flag there would fail; with no
observation the background pass releases a cache lease. The `view`
session shim gained `bridge_minor` (u16), `closing` and `blocked`, and the
pressure build includes `hfs_received.h`, so both modes compile again; the
fixtures keep `bridge_minor == 0`, so the minor4 gate is not exercised.

The series was regenerated with `export.py --task p84` (only 0004 changes;
round 2 adds two `struct hfs_view` fields and `HFS_PRESSURE_HOLD_MS` in
`hfs_view.h`).
A fresh `prepare.py` tree applies it with fuzz zero and `fs/9p/`, `net/9p/`
and `random.o` compile without warnings under `kernel.py configure`. view,
view --pressure, mount_hello, tag (all `--sanitize`) and controlled_received
`terminal-smoke` pass. No candidate was rebuilt or admitted.

## Pending-allocation wait and the unmount stop (`x84`, `z84`)

zq3-r10 R10-1 (x84, patch 0003): a request may not be numbered while
another request's ALLOCATE is unacknowledged (`session->allocation_pending`).
`hfs_call` used to answer that with an immediate local `-EAGAIN`. No VFS
caller retries it: userspace saw a spurious EAGAIN, and `hfs_release`,
`hfs_flush` and the FORGET and PROCESS_EXIT workers treat any error as
uncertain and block the session. At process exit the PROCESS_EXIT work
(queued from `do_exit` before `exit_files`) holds the fence while the
exiting task's final `fput` sends DESCRIPTION_RELEASE, which is how r10's T1
blocked its session without the release ever reaching the host.

- **Wait while the fence is still clearing.** `hfs_call` sleeps on
  `session->allocation_wait` for at most 30 s (`HFS_ALLOCATION_WAIT_MS` in
  `hfs.h`, the guest's request window) and then returns the old `-EAGAIN`.
  Every place the fence clears or becomes non-clearing bumps
  `allocation_epoch` under `session->lock` and wakes the queue: the end of
  each ALLOCATE attempt (acknowledged, failed or uncertain), earmark
  admission and cancellation, retirement of the owner (defensive, for
  minor < 4), a waiter leaving the queue, and kill_sb's closing.
- **FIFO.** Waiters queue on `session->allocation_waiters`
  (`struct hfs_allocation_waiter` on the caller's stack); with the fence free
  only the queue head may number, and new earmarks also yield to a non-empty
  queue (the fault path retries their `-EAGAIN`). A stream of new callers
  therefore cannot starve an `hfs_call` waiter. Only `hfs_call` waiters are
  starvation-free: under sustained ordinary `hfs_call` load an earmark can
  keep losing, and its fault retries via `VM_FAULT_NOPAGE` indefinitely
  (slow, not a deadlock). The head keeps its place through request
  preparation. Two callers that both found the fence free and the queue
  empty prepare concurrently, and the second's re-check routinely loses to
  the first's numbering; it then drops the reservation and view stamp,
  takes its queue place and waits again.
- **Not for an allocation nothing will clear.** An uncertain ALLOCATE
  (`allocation_uncertain`) still refuses at once, so cleanup callers still
  block the session on it. A failed ALLOCATE (new
  `hfs_request.allocation_failed`; nobody retries it) and a closing session
  also refuse at once.
- **Ordinary opcodes wait only for an ordinary owner** (or a free fence with
  an earlier queued caller). That owner's window is the ALLOCATE exchange
  `hfs_request_run` starts at once: one host round trip that takes no VFS,
  page or mmap lock, waits on no workqueue and is not parked behind recalls
  (`guestbridge` skips `ViewProtocol.CheckRequest` for ALLOCATE), so a
  waiter holding `i_rwsem` or `mmap_lock` cannot stall it. An earmark
  (`hfs_dirty_reserve`) holds the fence across DIRTY_RESERVE and, after a
  refusal, until the mmap cleanup worker resumes or cancels it, which
  depends on recalls and view STOP; ordinary callers keep the immediate
  `-EAGAIN` there. The four cleanup opcodes also wait for an earmark: their
  callers (`__fput`, `filp_close`, the control workqueue; READDIR's FORGET
  holds only the directory's shared `i_rwsem`) hold nothing an earmark
  needs.
- **Signals.** Ordinary callers sleep killable and return the old `-EAGAIN`
  on a fatal signal; cleanup callers sleep uninterruptibly (they cannot
  retry). Neither sleep is freezable and the freezer does not wake them,
  so a suspend during such a wait can fail (the default 20 s freeze timeout
  is below the 30 s bound; irrelevant on the lab guests). A syscall can now
  take up to 30 s of
  fence wait plus its own 30 s request window (docs/Test-automation.md).
- **No lasting deadlock.** The wait is bounded and then fails as before.
  An ordinary owner is a running thread past its admission check, never a
  work item queued behind the waiter, so a waiter on the control workqueue
  (max_active 2) cannot hold back its own owner; earmarks are resolved by
  the faulting thread or `cleanup_queue`, never `session->control`.
  `hfs_call` is never entered with `session->lock` or `session->writer`
  held, and the waiter holds neither while it sleeps.

`hfs_call` was split into `hfs_call_admit[_locked]`, `hfs_call_sleep`,
`hfs_call_dequeue`, `hfs_call_reserve`, `hfs_call_prepare`,
`hfs_call_number_locked` and `hfs_call_once`; the request setup itself is
unchanged. Reservation failures are not fence waits. (Since et4 a prepaid
cleanup reserves nothing at call time: a full lane refuses its object's grant
instead, CALLERS_UNFUNDED became CALLERS_PREPAID, and an x84 retry keeps the
unit, which is of no use to the fence owner.) Waiting widens a pre-existing race:
`hfs_flush` takes its `close_sequence` before `hfs_call`, so two concurrent
closes of one description can reach the host out of sequence order.

Host dependency (task 194): the daemon's ALLOCATE admitted credentials with
`allowExited` only for GAP_RESOLVE (`internal/guestbridge/controlled_protocol.go`
`allocation`), while the CALL accepts an exited issuer for
DESCRIPTION_RELEASE and FORGET (`originalCleanup`). At exit the waiting
release normally *loses* that race: PROCESS_EXIT's CALL runs first on the
host's single ordinary-lane worker, `finishLifetime` records the process as
exited, and the release's ALLOCATE then gets Stale. The same holds for a
FORGET queued later from `hfs_evict_inode` and for an fd inherited by a
child that outlives its opener. Without 194 such a release or FORGET still
blocks the session; x84 only removes the guest-local refusal.
controlled_received `--scenario exit-cleanup`
(`TestControlledReceivedActualExitThenCleanup`) runs PROCESS_EXIT, then
the same process's DESCRIPTION_RELEASE and FORGET through the production
callers against the real host, and requires both to succeed without
blocking. It requires host task 194 (merged in 10b76df) and passes on
main.

DESCRIPTION_CLOSE after PROCESS_EXIT (194 refuses it with STALE at
ALLOCATE): `hfs_process_exit` marks the process exited before queueing
PROCESS_EXIT (`hfs_session.c` sched_process_exit hook, `atomic_cmpxchg` on
`process->exited`), and `hfs_capture_owned` then refuses that process with
`-ESTALE`, so a later `hfs_flush` sends nothing (`hfs_file.c`, the
`hfs_capture` call); the last exiting thread skips the close (`PF_EXITING`
with `signal->live == 0`), and a child closing an inherited fd uses its own
live process. A thread in an uninterruptible cleanup wait cannot let its
process's `live` count reach zero. Residual: a non-last thread with its own
file table (CLONE_THREAD without CLONE_FILES, or `unshare(CLONE_FILES)`)
that captured before the exit mark can send its close after PROCESS_EXIT.
The host then refuses its ALLOCATE; like any refused ALLOCATE today that
leaves the fence held (failed or uncertain): close(2) gets the error and
later requests on the mount refuse with `-EAGAIN`. Not exercised here.

zq3-r10 R10-2 (z84, patches 0003, 0004 and 0005): `hfs_controlled_stop`
accepted only an UNBOUND or quiescent view, but a recall's REOPEN leaves the
view LIVE with `quiescent` false, and `v9fs_hfs_kill_super` ran the stop
before `kill_anon_super` and the control flush. Every clean unmount of a
once-reopened mount logged `blocked by failed provider stop on STOP (-16)`.

- kill_sb now sets closing/blocked (waking fence waiters), tears the
  superblock down, flushes the control workqueue, settles the view
  (`hfs_mmap_settle`, patch 0004) and only then stops.
- `hfs_mmap_settle` is best-effort. It flushes the mmap `cleanup_queue`
  once, which sends the lease releases the last I/O queued (observation
  ends are released asynchronously there), then waits at most
  `HFS_UNMOUNT_SETTLE_MS` (2 s) while a recall or remaining owner is
  visible. The host may start a release's recall only after it returns;
  that is harmless, since no physical owner remains and the stop's verdict
  only decides whether kill_sb logs. A FENCED view ends the wait at once
  (it never settles); the recall phases (STOPPED, drains, FINAL) still
  progress to LIVE and are waited for. Cleanup work takes no superblock or
  inode lock and the flush is bounded by the releases' own exchange
  timeouts. A cleanup that requeues itself (a refused release retried
  every 10 ms) is not chased.
- `hfs_controlled_view_idle` accepts, besides the old cases, a LIVE hfs1.4
  view with zero active, dirty, cached, observation and mapping counts and
  no cookies. Zero is final because no inode, file, mapping or page of the
  superblock survives `kill_anon_super` to take a new token, page or
  observation. Any remaining owner, RECALLING (a recall still running after
  the settle bound) and the drain phases still refuse and log.

Tests:

- controlled_received `x84_test.inc` (every scenario): the decision matrix
  including FIFO order; the bounded wait (admits after a concurrent clear,
  leaves the queue at its deadline, refuses uncertainty at once); a failed
  ALLOCATE through the actual `hfs_request_allocate` wakes a waiter, which
  returns at once (removing `allocation_failed = true` makes it sleep to its
  deadline and fail); the unchanged `hfs_release` against a concurrent
  owner (waits, then numbers), a fence injected between `hfs_call`'s two
  checks (retries once and numbers after the clear; removing the retry
  fails it) and an uncertain owner (refuses at once, blocks); after the
  process is marked exited `hfs_flush` sends nothing (-ESTALE, or 0 for the
  last thread) and the session stays usable. A no-wait mutant fails the
  matrix.
- `--scenario cleanup`: every production cleanup caller waits for a pending
  ALLOCATE and still reaches the host exactly once (run with a 900 s
  timeout, see its README). `--scenario exit-cleanup`: see above.
- mount_hello `unmount-reopened-view`: an idle LIVE view and one whose clean
  pages the teardown releases stop silently, a surviving cached page, an
  active token and RECALLING still log, and kill_sb must stop after the
  teardown, flush and settle; reverting the order, the LIVE acceptance or
  the `nr_cached` check each fails it.
- The rotted tests/controlled harness (s54) gained the extraction span and
  wait stubs; it still fails to build on its pre-existing errors.

The series was regenerated with `export.py --task x84-z84` (0003, 0004 and
0005 change). A fresh `prepare.py` tree applies it with fuzz zero and
`fs/9p/`, `net/9p/` and `random.o` compile without warnings under
`kernel.py configure`. mount_hello, tag, view and view --pressure (plain and
`--sanitize`), controlled_received `terminal-smoke` and `cleanup`, requests,
readdir_cleanup, transport, huge, policy and cursor pass; root, capture,
reclaim and codec fail as on the unchanged tree (s54). No candidate was
rebuilt or admitted.

## Bounded view entry and the worker-stop log (`1a4`)

zq3-r11 R11-2 (patch 0004, `hfs_view.c`): `hfs_view_enter(wait=true)` slept
in `wait_event_killable` until the view was LIVE, FENCED or its hfs1.4
session closing or blocked, with no time bound. In r11 the host's recall
stayed in WAIT_DRAINED for about nine minutes and never finished, so m1's
stat stayed in D and the umount of m1 hung (umount(8) stats the mount point
first); the guest poweroff took about 530 s.

- **Bounded wait.** The wait now ends after `HFS_VIEW_ENTER_WAIT_MS` (30 s,
  `hfs_view.h`; the guest's request window and x84's
  `HFS_ALLOCATION_WAIT_MS`) with `-ETIMEDOUT`. The deadline is fixed at
  entry, so intermediate recall phases that wake the waiter do not extend
  it; a view that settles exactly at the deadline is still admitted. A
  fatal signal still ends the wait with `-ERESTARTSYS`. A clean recall
  takes well under a second, so the bound only fires on a stuck one.
- **Callers.** No caller blocks the session on the timeout. Observation
  begin (`hfs_mmap_begin`, i.e. getattr, lookup, readdir, open, read/write
  and the other requests through `hfs_begin`) returns it to userspace
  before anything is sent; a page fault raises SIGBUS
  (`hfs_mmap_fault_error`; retrying it with `VM_FAULT_NOPAGE` would
  restore the unbounded wait); page-less fork and mremap entry
  (`hfs_view_page_enter`) fail the fork or the move.
- **Committed but not adopted.** One waiting caller runs after the host
  committed: `hfs_attr_install`'s initial install of a new inode from
  CREATE, MKDIR or SYMLINK. On a timeout the object exists on the host but
  the guest neither installs nor adopts it: `iget_failed` sends no FORGET,
  `hfs_create` discards its description locally and `hfs_result_adopt`
  never runs, so the request stays terminal and unadopted, its result is
  retained and it pins its retirement floor; userspace gets ETIMEDOUT
  although the object exists. The session is not blocked. That path logs
  (ratelimited) `9p-hfs: session <uuid> MKDIR committed but its initial
  attributes timed out behind a recall (-ETIMEDOUT); result retained
  unadopted, retirement floor pinned`, the opcode taken from the request's
  intent (`hfs_attr_timeout_warn`).
- **Total syscall bound.** The view wait is one of several 30 s windows: a
  getattr can pay the view wait, its observation's VIEW_ACQUIRE exchange
  (`hfs_view_exchange`), x84's allocation wait and its own request window,
  about 90-120 s in the worst case. read()/write() into an hfs `MAP_SHARED`
  buffer pays more: the fault inside its observation pays another view wait
  and its exchanges.
- **Faults that cannot succeed (pre-existing, same liveness class).**
  `hfs_mmap_fault_error` retried -ESTALE, -EAGAIN and -ERESTARTSYS with
  `VM_FAULT_NOPAGE` even when no retry could succeed. After `hfs_mmap_fail`
  fenced the view, every fault on an uncached page retried forever, and a
  kernel uaccess fault (read(2) into an hfs mapping) looped unkillably
  (x86 checks signals only on `VM_FAULT_RETRY`). It now returns SIGBUS when
  the view is FENCED, the session closing or blocked, or a fatal signal is
  pending (`hfs_mmap_fault_final`); transient refusals still retry.
- **Unmount.** umount(2) enters no view (`hfs_d_revalidate` is local and the
  mount point walk calls no hfs operation); umount(8)'s stat of the mount
  point now returns ETIMEDOUT after 30 s instead of hanging (not verified:
  what util-linux umount does after such a stat; `umount -c` skips the
  canonicalizing stat). kill_sb is
  unchanged and bounded as before (z84's settle waits at most 2 s); the
  settle now also wakes any parked entrant, which then sees `closing` and
  refuses at once instead of at its bound. Normally none is parked, since a
  syscall holds the mount busy until it returns.

`hfs_mmap_fail` (patch 0004): the ratelimited `view control worker stopped,
error -116` named neither the session nor what failed. It now logs once per
session, as m64's `hfs_session_block` (plain `pr_warn`, own once bit
`HFS_REPORTED_VIEW_STOP` in `hfs.h`):

```
9p-hfs: session <uuid> view control worker stopped, error -116, at DRAINED (event INSTALL_DRAIN, ack DRAINED, host status STALE, view phase INSTALLED_DRAIN, recall <uuid>); later operations on this mount fail
```

The step is VIEW_WAIT, EVENT, DRAINED, DRAIN_WRITE or CLEANUP. The event
executor (`hfs_mmap_events`, `hfs_mmap_drained`; one item at a time on its
max_active-1 queue) records the event phase it is processing, the ACK it
sent and the host's reply status in `struct hfs_mmap_control`; "-" means
none (an ACK that got no reply, e.g. a transport timeout, has status "-").
Only `[A-Z_]` words are copied from host replies (`hfs_mmap_word`). The once
bit is independent of `hfs_session_block`'s: a later independent block of
the same session (a QUERY timeout, a failed FORGET) still logs its own line,
and a session that already logged a block still logs the stop. The recall
is printed for event executor failures only (other workers would race with
its writer); otherwise it is "-".

Tests:

- `view`: a STOPPED view that never reopens times out after exactly
  `HFS_VIEW_ENTER_WAIT_MS` (also across a jiffies wrap, holding no module,
  kref or active token afterwards); intermediate phase changes do not extend
  the deadline; a reopen one jiffy before and exactly at the bound is
  admitted; FENCED during the wait gives `-ESTALE`; a fatal signal gives
  `-ERESTARTSYS` at once. The view compat gained a settable `jiffies`
  (moved from the pressure harness) and a `wait_event_killable_timeout`
  substitute that advances it. The pre-1a4 untimed wait aborts the case
  (`untimed wait_event_killable`), and so does a deadline restarted on
  every wake-up (`unbounded wait`).
- `view --pressure`: `hfs_mmap_fault_error(-ETIMEDOUT)` is SIGBUS (fails if
  the fault retries it); the worker-stop line for r11's case is checked
  byte for byte, with the actual `hfs_mmap_note_event`/`hfs_mmap_word`
  filling the record, once per session, bit 0 untouched, a VIEW_WAIT stop
  without a reply printing "-" (also for the recall), and non-word host
  text replaced by "?". Dropping the once bit or the word filter fails it.
  Review round 1 adds: the committed-result line names the session and
  MKDIR from the intent and does not block the session ("?" for a non-word
  opcode); `hfs_mmap_fault_error` returns SIGBUS for -ESTALE/-EAGAIN/
  -ERESTARTSYS/-ENOSPC once the view is FENCED, the session closing or
  blocked, or a fatal signal is pending (no pressure release then), and
  still NOPAGE for a transient -ESTALE/-EAGAIN.
- controlled_received `build.py` extracts the new helpers and struct.

The series was regenerated with `export.py --task 1a4` (0003 and 0004
change: `hfs.h`, `hfs_session.c` comment, `hfs_inode.c`; `hfs_view.[ch]`,
`hfs_mmap.c`); review round 1 regenerated it again.
A fresh `prepare.py` tree applies it with fuzz zero and `fs/9p/`, `net/9p/`
and `random.o` compile without warnings under `kernel.py configure`.
view and view --pressure (plain and `--sanitize`), mount_hello and tag
(`--sanitize`), controlled_received `terminal-smoke`, `cleanup` and
`exit-cleanup`, requests, huge, transport, policy and cursor pass. No
candidate was rebuilt or admitted.

## Exporter ERROR reasons and blocked retries (`oc4`)

zq3-r12 R12-1: the host runtime's guest transport failed, the exporter
answered both sessions' outstanding VIEW_WAIT FETCHes with ERROR, and the
guest mapped that, like every non-FRAME reply, to `-EPROTO` (-71). The
session was then blocked, but mount-1 hung for the full 30 s, because
`hfs_transport`'s retry loops ignored `session->blocked`.

- **ERROR reasons.** `hfs_bridge_error_reason` (0002, `hfs_policy.c`) reads
  the u16 reason of a well-formed ERROR reply (0 otherwise), and
  `hfs_bridge_error` maps it: RETIRED_CELL (4) is `-ESTALE`, the new
  UNAVAILABLE (5, the exporter's EHOSTDOWN, task `pc4`) is `-EHOSTDOWN`,
  everything else stays `-EPROTO`. Both SEND (`hfs_send_reply`, CAPACITY is
  still the only retried reason) and FETCH use it. The values are
  `HFS_ERROR_*` in `hfs_policy.h`, matching the exporter's `HFS9P_ERROR_*`
  (the trees share no header). Callers that block only on `-EPROTO` (view
  ticket and dirty reservation replies) see no change in practice: a failed
  transport already blocks the session in `hfs_control`.
- **Raw reason in the log.** A failed exchange records its reason in
  `session->exporter_error` (`hfs_transport_note`). `hfs_session_block`
  now prints `blocked by <reason> on <op> (<errno>), exporter ERROR <n>;`
  and `hfs_mmap_fail` `error <errno>, exporter ERROR <n>, at <step>`, with
  `-` when the session never got an ERROR. It is the session's latest
  ERROR, normally the exchange that caused the block.
- **Blocked retries.** `hfs_transport` was split into
  `hfs_transport_send`, `hfs_transport_fetch`, `hfs_transport_chunk` and
  `hfs_transport_collect` (plus `hfs_transport_note` and
  `hfs_transport_stop`). Both retry loops, the VIEW_QUERY polls of
  `hfs_view_exchange` and the CALL->QUERY polls of `hfs_request_run` stop
  with `-EHOSTDOWN` once the session is blocked (`hfs_session_poll_halt`).
  Exempt is only traffic that a blocked session still needs:
  `hfs_after_block_operation` lists RETIRE, CANCEL, RELEASE_CELL,
  SESSION_RETIRE, VIEW_RELEASE, VIEW_CANCEL, VIEW_RETIRE, READDIR_CLEANUP and
  the cleanup CALL opcodes FORGET, DESCRIPTION_CLOSE, DESCRIPTION_RELEASE and
  PROCESS_EXIT, and since `dh4` the reserved drain and reconciliation work
  DRAIN_WRITE and GAP_RESOLVE. Polls inherit the exemption of the operation they serve
  (`hfs_control_flagged`; plain `hfs_control` passes the operation's own).
  `hfs_control_flagged` decides the exemption under `session->lock` at
  admission, also exempting a session in teardown (`closing`,
  `unmounting`). A session in teardown is exempt at every check too:
  kill_sb and `hfs_mount_fail` order `unmounting`/`closing` before
  `blocked` with `smp_wmb()`, paired with `smp_rmb()` in
  `hfs_session_poll_halt`. Review round 1 replaced the first version, which
  exempted any exchange that started on an already blocked session: a
  session blocked between two polls still ran the full 30 s, and a block
  between admission and that read was mistaken for an exemption. (Halting
  every exchange broke `controlled_received terminal-smoke` with -112, which
  is why retirement traffic is exempt.) The FETCH loop checks after its
  sleep, so a block raised then sends no further FETCH.
- **ALLOCATE keeps -EPROTO** for RETIRED_CELL: its session is not blocked
  (only `allocation_uncertain`), and a VFS caller seeing `-ESTALE` could
  retry once and replay the uncertain allocation.
- **Unmount stays bounded when the host is gone (zq3-r13).** After the
  host runtime was stopped, m0's umount (its session not blocked) hung
  > 270 s in `hfs_control`: each exempt teardown exchange retried to its
  own 30 s deadline. An exchange that hits its deadline without an answer
  (`hfs_transport_stop`) or gets ERROR UNAVAILABLE (`hfs_transport_note`)
  now sets `session->transport_failed`, and `hfs_session_poll_halt` then
  stops every later retry or poll at its first retry, exempt and teardown
  traffic included. An unmount after the host is gone therefore waits at
  most one deadline. Retries that reach the deadline (30 s of CAPACITY
  or FETCH AGAIN) set it too, also against a live but refusing exporter.
  That is acceptable: after host loss the exporter pins the refused native
  write and answers AGAIN forever, so the deadline is the only signal of
  that loss, and a session that waited 30 s is blocked by `hfs_control`
  anyway. Only a refusal whose own reply crosses the deadline does not set
  it. ALLOCATE's deadline never does (review round 2,
  `HFS_TRANSPORT_ALLOCATE`): it only sets `allocation_uncertain`, and a
  healthy session must keep working after it. ERROR 5, a 9p reply-wait
  timeout and a failed endpoint still set it for ALLOCATE. The flag is
  never cleared within a session, by design: a session that lost its host
  is blocked and retained, not resumed; a new mount gets a new session.
- **Bounded reply wait (zq3-r13 R13-1).** The hfs wait in
  `p9_client_rpc_v` (0001, `net/9p/client.c`) was an unbounded
  `wait_event`: when the exporter sent no reply, virtio dropped bhyve's
  empty completion and the sender hung while holding `session->writer`, so
  umount's `hfs_control` hung behind it in D state. The wait is now
  `wait_event_timeout(..., 30 * HZ)` (still not killable: no Tflush may
  cancel an admitted claim). On expiry the exchange returns `-ETIMEDOUT`,
  the request stays allocated (a fixed tag then stays busy and later
  exchanges on it get the bounded `-EBUSY`), and `hfs_transport` sets
  `transport_failed`. The transport still owns that request's reply
  buffer, and its callback reference is dropped only if a late reply
  arrives. So `p9_client_destroy` keeps an hfs client whose idr still holds
  requests (`p9_client_hfs_owned`, review round 2): it neither frees them
  nor closes the transport (virtio's channel stays `inuse`, so no later
  mount takes it), and leaks the client until reboot. Freeing them let a
  late reply write freed memory and run `p9_client_cb` on a freed request. The exporter (pc4) now always replies to a
  well-formed exchange, so this is the backstop.

Tests:

- `transport`: an injected ERROR reply to the FETCH of a VIEW_WAIT (tag
  65534, recall channel 3) and of a VIEW_QUERY (tag 65533, result channel 2)
  gives `-EHOSTDOWN` (5), `-ESTALE` (4) or `-EPROTO` (1, 2, 3, a high byte,
  malformed lengths), records the raw reason (none for malformed replies)
  and sends no further FETCH; a SEND ERROR 5 or 4 likewise. A block raised
  in the third SEND CAPACITY retry or the fourth FETCH AGAIN poll stops the
  exchange there with `-EHOSTDOWN`, and an exchange started on an already
  blocked session stops at its first retry; unmounting, closing or exempt
  traffic keeps retrying (to the deadline, or to the reply), unless an
  earlier exchange timed out or got UNAVAILABLE (`transport_failed`): then
  even exempt unmount traffic stops at its first retry. Making
  `hfs_transport_halt` never halt fails it. `run.py` now extracts from
  `hfs_transport_note` to `hfs_transport`.
- `mount_hello`: the block line carries `exporter ERROR -` and, for a
  session whose last ERROR was UNAVAILABLE, `(-112), exporter ERROR 5`.
- `view --pressure`: the worker-stop lines carry `exporter ERROR -`, and an
  UNAVAILABLE session prints `error -112, exporter ERROR 5`.
- `dirty`: a session blocked while the first DIRTY_FREEZE reply (PENDING)
  is out sends no VIEW_QUERY round and returns `-EHOSTDOWN` with the ticket
  uncertain; disabling the poll check fails it. The harness did not
  compile before (missing `hfs_received_copy`, `hfs_session_block` and
  policy compat) and its fixture never set `family.anchor`; both are fixed,
  and its earlier cases pass again.
- `tag`: a request whose reply never arrives (`drop_next`, as virtio drops
  an empty completion) returns `-ETIMEDOUT` after the bounded wait (300 ms
  in the harness, which defines `P9_HFS_REPLY_WAIT` itself).
- `transport`: an exchange that times out, gets UNAVAILABLE or no 9p reply
  sets `transport_failed`; afterwards exempt unmounting traffic stops at
  its first retry. A refusal whose own reply crosses the deadline and an
  ALLOCATE that reaches it do not set it.
- `tag`: after the silent request times out, `p9_client_hfs_owned` keeps
  the client; a late reply then completes and frees the request, and the
  client is no longer owned.
- controlled_received `build.py` extracts the new helpers and
  `hfs_control_flagged`.

The series was regenerated with `export.py --task oc4` (0002, 0003 and
0004 change: `hfs_policy.[ch]`; `hfs.h`, `hfs_session.c`; `hfs_mmap.c`, and since review round 1 `hfs_lease.c`;
the zq3-r13 fix also changes 0001, `net/9p/client.c`).
A fresh `prepare.py` tree applies it with fuzz zero and `fs/9p/`, `net/9p/`
and `random.o` compile without warnings under `kernel.py configure`.
transport, policy, cursor, tag, mount_hello, view and view --pressure
(`--sanitize`), requests, huge, dirty and controlled_received `terminal-smoke`,
`cleanup` and `exit-cleanup` pass. codec (`test.c:366`), capture, root and
reclaim fail as before (s54). No candidate was rebuilt or admitted.

## Observation re-check retry (`ie4`)

zq3-r15 R15-1: T1's `os.fstat` of the m0 root failed with `ESTALE` before
its GETATTR was numbered. `hfs_mmap_begin` (patch 0004) captured the view
stamp, took its DOMAIN READ lease with VIEW_ACQUIRE (PENDING while a recall
ran, most likely the scoped recall started by the open's own lease release),
and then re-checked the stamp. The recall had reinstalled the same cut, so
the host granted the lease at the expected target, but the view revision
had moved and the re-check returned `-ESTALE` without a log line.

Patch 0004, `hfs_mmap_begin`, now split into `hfs_mmap_observation_new`,
`hfs_mmap_observe`, `hfs_mmap_publish` and `hfs_mmap_retry_allowed`
(review round 1 applied):

- **View moved past a held lease** (revision or generation changed, not
  LIVE, or another target): acquire again, and release the old lease only
  after that acquisition (`-EXDEV` path). The lease is never re-stamped
  (review round 1): the host deactivates every lease of a recall
  participant at STOPPED, published or not (`quiesceParticipants`,
  `internal/viewcontrol/recall.go`), the guest's STOPPED revokes only
  published ones, and an equal target cannot tell a grant after the recall
  from one before it. Publishing under a quiesced lease would let a peer's
  write pass the conflict check without a recall.
- **No self-recall loop:** if the old lease is still active (granted after
  the recall, the R15-1 case), the new acquisition shares it
  (`grantLease` → `shareLease`) and the old release only returns a holder
  (`releaseLease` → `releaseHolder`). If a recall quiesced it, the new
  lease has the advanced fence, another lineage (`sameLineage` compares
  `Fence`), so the old release finds no active sibling
  (`releaseNeedsRecall`) and is RELEASED without a recall. Every packet is
  queued exactly once, so nothing leaks and nothing is released twice. A
  held lease is never published, so recall ACKs neither wait for nor revoke
  it.
- **Mutation** (no lease): a moved stamp or a view that is not LIVE captures
  the view again.
- **Host BLOCKED** (or RETIRED_ID): the acquisition's own `-EAGAIN`, without
  a lease, is returned at once as before ie4; it is not a re-check and is
  never retried back to back (final review). Since re4 a BLOCKED is retried
  after retirement progress instead (see below); RETIRED_ID still returns
  at once.
- **Refused:** a FENCED view or a closing or blocked hfs1.4 session
  (`hfs_view_refused`, now shared with `hfs_view_try_enter_locked`) keeps
  `-ESTALE`. A retry also stops on `transport_failed` (oc4; `-ESTALE`) or a
  fatal signal (`-EINTR`).
- **Bound:** the retries share one `HFS_VIEW_ENTER_WAIT_MS` (30 s) deadline
  from the call's start (`hfs_view_enter_until` takes it; 1a4's
  `hfs_view_enter` is now its wrapper). Exhaustion is `-ETIMEDOUT`.
- **Logs:** each failed re-check logs a rate-limited `pr_info` line
  (`observation re-check failed (<reason>); <action>`), and exhaustion a
  rate-limited `pr_warn` (`observation retries exhausted after <n> failed
  re-checks (-ETIMEDOUT)`).

Patch 0003, `hfs_attr_install`: a cache observation (GETATTR, LOOKUP,
READDIR, READLINK, STATFS) whose request stamp no longer admits it, on a view
that is not refused, waits for a LIVE view (`hfs_attr_restamp`, its own
30 s: it has no handle on the observation's deadline, see `hfs_view.h`) and
installs if the view still has the target the request was stamped at
(`hfs_request.view_target`, taken by `hfs_view_snapshot_target` in
`hfs_call_prepare`). A moved target (a peer's pinning LOOKUP, FORGET or
DESCRIPTION_RELEASE moves the cut) answers the kernel-internal
`-HFS_ETARGET_MOVED`: `hfs_getattr`, `hfs_refresh` and `hfs_lookup` re-issue
their GETATTR or LOOKUP (`hfs_reissue`) within a 30 s deadline from the
syscall's start, stopping on a fatal signal, `transport_failed` or the
deadline (`-ETIMEDOUT`, one line). READDIR, whose cursor positions are
already recorded, turns it into `-ESTALE`. Each failed check logs a
rate-limited line. A moved LOOKUP's first result is not dropped (final
review): `hfs_inode_get_fail` links its forget record (count 1) like a
successful lookup's, so eviction sends its FORGET (at once for a new inode
that `iget_failed` evicts, else with the existing inode), and
`hfs_lookup_once` adopts the result; the host lookup count stays balanced
and the request pins no retirement floor. `hfs_attr_install`'s view entry
moved to `hfs_attr_enter`.

Tests (`view --pressure`, which now extracts `hfs_mmap_begin` through
`hfs_mmap_end`, `struct hfs_cache_cleanup`, `hfs_attr_restamp`,
`hfs_reissue`, `hfs_attr_enter`, `HFS_ETARGET_MOVED`, `struct hfs_forget`,
`hfs_inode_link_forget`, `hfs_inode_get_fail` and `hfs_evict_inode`). The acquisition and release follow a
model of the host controller: a recall deactivates the domain's leases and
advances its fence, a grant shares the active lease of the same lineage (fence
and target), a
non-last holder's release returns a reference, any other release of an
active lineage starts a recall that runs during the next VIEW_ACQUIRE:

- a recall completes while VIEW_ACQUIRE is PENDING (R15-1): a second
  acquisition shares the lease, the published lease is active, and the old
  release starts no recall;
- a recall between the grant and the re-check quiesces the unpublished
  lease: it is not published, a new lease at the next fence is, and the old
  release starts no recall (fails on round 0's re-stamp);
- self-recall loop: each operation's release recall runs during the next
  operation's acquisition; three operations, no release recall inside any
  of them;
- a grant at another target: a second acquisition, a new lineage, while the
  first lease is still held; the stale lease's release comes after the
  publication;
- a fence, a blocked hfs1.4 session and `transport_failed`: `-ESTALE`, one
  acquisition, its lease released once;
- the host answers BLOCKED: `-EAGAIN` after one acquisition, no re-check
  line (fails when the acquisition's `-EAGAIN` is retried);
- a moved LOOKUP's forget record: a new inode's eviction sends its FORGET,
  an existing inode keeps it and its eviction sends both, other failures
  free the unlinked seed (fails when the moved record is dropped);
  `hfs_attr_enter` skips a mutation's stale delayed result;
- deadline: three stale grants 10 s apart, and a recall that never ends,
  give `-ETIMEDOUT` with the exhaustion line and every packet queued once;
- every case ends with no lease, packet, credit or control reference left;
- `hfs_attr_restamp`: same target re-stamps, a moved target asks for a
  re-issue with no entry held, a fenced view is `-ESTALE` without a line;
  `hfs_reissue` re-issues only `-HFS_ETARGET_MOVED` and stops on
  `transport_failed`, a fatal signal and the deadline.

On the pre-ie4 re-check (a moved stamp is `-ESTALE`) the first case fails;
with round 0's re-stamp the published lease is not the one the re-check
should have demanded, and releasing the stale lease before the retry's
acquisition starts a release recall; both fail.

The series was regenerated with `export.py --task ie4` (0003: `hfs.h`,
`hfs_session.c`, `hfs_inode.c`; 0004: `hfs_view.[ch]`, `hfs_mmap.c`).
A fresh `prepare.py` tree applies it with fuzz zero and `fs/9p/`, `net/9p/`
and `random.o` compile without warnings under `kernel.py configure`.
transport, policy, cursor, tag, mount_hello, view and view --pressure
(`--sanitize`), requests, huge, dirty and controlled_received `terminal-smoke`,
`cleanup` and `exit-cleanup` pass. codec, capture, root and reclaim were not
run (broken before, s54). No candidate was rebuilt or admitted.

## BLOCKED observation back-off (`re4`)

zq3-r16 R16-1: T1's m1 root OPEN failed with `EAGAIN`. The host answered
BLOCKED to m1's ie4 re-acquire because the shared `ControlTickets` budget (8)
was full: unretired VIEW_RELEASE tickets (the guest offered retirement only at
the end of a cleanup packet and dropped a BLOCKED VIEW_RETIRE), the holders of
m0's shared lease and the lease ie4 still held. ie4 returned that BLOCKED as
`-EAGAIN` at once.

Patch 0004:

- `hfs_lease_acquire_ex` (`hfs_lease_acquire` is its wrapper) reports the
  host's terminal BLOCKED (`*blocked`) apart from RETIRED_ID and local
  `-EAGAIN`. The host gives no reason with BLOCKED.
- `hfs_mmap_begin` (split into `hfs_mmap_attempt`, `hfs_mmap_moved` and
  `hfs_mmap_release_held`): on a BLOCKED observation acquisition the held
  lease (ie4's stale lease, if any) is released at once, before the next
  try, and its packet queued. `hfs_mmap_blocked_backoff` pauses 50 ms
  (doubling), runs `hfs_view_retire_try` (a `mutex_trylock`) and retries
  **only after progress**: the held release completed, or any floor advanced
  since before the acquisition. Final review: the BLOCKED attempt's own
  packet reaches the cleanup worker during the pause and its retirement
  usually frees the tickets first, so the back-off's own try finds nothing
  left or the mutex busy. `view->retire_progress` counts every floor
  advance (`hfs_view_retire`, under `session->retirement`) and is read before
  each acquisition; a changed counter is progress, and a busy try without it
  pauses again (against the cap). Several threads may retry on one advance;
  each stays within its own cap (since 1h4 a busy mutex is waited for
  instead; see below). Review round 1:
  every BLOCKED acquisition still takes a host ticket number and an identity
  until it is retired, and retirement is refused while a recall runs or the
  same credentials hold an active lease, so a blind 30 s loop could spend
  the 16-ticket budget, end in an uncertain NoSpace ticket and stall the
  family. Retries are therefore capped at `HFS_BLOCKED_RETRIES_MAX` (3; at
  most 4 ticket numbers per syscall). No progress, the cap or an exhausted
  deadline (also when the retirement round ran past it) return the host's
  `-EAGAIN` at once with one rate-limited `pr_warn` (`observation
  VIEW_ACQUIRE BLOCKED, <reason> after <n> attempts (-EAGAIN)`); each pause
  logs a rate-limited `pr_info`. It stops on a refused view (FENCED, a
  closing or blocked hfs1.4 session) or `transport_failed` (`-ESTALE`) and a
  fatal signal (`-EINTR`). RETIRED_ID still returns `-EAGAIN` at once;
  without BLOCKED, ie4's acquire-before-release stays.
- `hfs_view_retire` records whether its pass saw a BLOCKED VIEW_RETIRE
  (`view->retire_blocked`, under `session->retirement`; a complete pass
  replaces it). `hfs_mmap_retire_kick` queues `control->retire`
  (`hfs_mmap_retire_work` on `cleanup_queue`, holding a control reference)
  when it is set: forced after a recall's REOPENED ACK (`hfs_mmap_process`;
  the host ends the recall at that ACK), and at the start of an observation
  at most once per `HFS_RETIRE_KICK_MS` (1 s). `hfs_mmap_quiesce_control`
  cancels a queued work and drops its reference.

The fault path (`hfs_mmap_fault`) is unchanged: its `-EAGAIN` already
re-faults (`VM_FAULT_NOPAGE`), and its packet's cleanup retires.

Tests (`view --pressure`). The fixture host charges every acquisition,
BLOCKED included, one of 16 ticket numbers until a retirement passes it
(asserted at every acquisition), answers BLOCKED while its tickets are full,
and refuses VIEW_RETIRE while a recall runs or is pending or a lease with
holders is active, as `retirementBlocked`:

- BLOCKED once for tickets: one 50 ms pause, one retirement, the second
  acquisition is published (fails pre-re4: `-EAGAIN`);
- R16-1's shape: the held stale lease is released at once (its release
  recall refuses the first retirement; the completed release is the
  progress), its packet is queued before the next acquisition, and the
  retirement after the recall lets the fourth acquisition through;
- persistent BLOCKED with advancing retirements: 4 acquisitions, 3 pauses
  (350 ms), `-EAGAIN` with the retry-limit line, every packet queued once,
  nothing leaked;
- no progress: another observation holds an active lease, or the
  retirement round runs past the deadline: `-EAGAIN` after one acquisition
  with the matching line; a mutex that stays busy pauses three times, then
  the retry-limit line, still one acquisition;
- the cleanup worker (which retires after every packet, as
  `hfs_mmap_cleanup`) retires during the pause; the back-off's own try then
  gets `-EAGAIN` or `-EBUSY`, but the advanced counter lets the retry
  through; a busy try before any progress pauses again and the next retires;
- a fatal signal, `transport_failed` and a blocked hfs1.4 session end the
  back-off before any pause or retirement;
- a BLOCKED retirement during a recall is re-sent by the forced REOPENED
  kick (a second kick drops its reference), after which the next observation
  is granted; unforced kicks are rate-limited; a stopping control drops the
  work's reference without an RPC; the next observation kicks it first;
- RETIRED_ID returns at once; the ie4 cases are unchanged.

Mutations (no progress check, no cap, a blocking retirement, no kick rate
limit, no early held release, no progress counter, `-EBUSY` as a give-up, no
counter snapshot) each fail a case. The flag itself is set by
the production `hfs_view_retire`, which the pressure harness replaces with a
host model; that wiring and the REOPENED kick in `hfs_mmap_process` are
compiled by controlled_received (`build.py` extracts the two new functions;
its `compat.h` gains `mutex_trylock`) and source-reviewed, not executed against a host recall.

The series was regenerated with `export.py --task re4` (0004:
`hfs_view.h`, `hfs_lease.[ch]`, `hfs_mmap.c`). A fresh `prepare.py` tree
applies it with fuzz zero and `fs/9p/`, `net/9p/` and `random.o` compile
without warnings under `kernel.py configure`. transport, policy, cursor, tag,
mount_hello, view and view --pressure (`--sanitize`), requests, huge, dirty
and controlled_received `terminal-smoke`, `cleanup` and `exit-cleanup` pass.
No candidate was rebuilt or admitted.

## Lease grant before the fence raise (`2f4`)

zq3-r17 R17-1: T1's m1 root `fstat` failed with `EKEYREJECTED` and the guest
blocked the session (`uncertain view ticket on VIEW_QUERY (-129)`). The host
grants a PENDING VIEW_ACQUIRE lazily, on the first VIEW_QUERY after the recall
(`queryOrCancelTicket` → `readmit`, `internal/viewcontrol/tickets.go`), right
after it accepted the mount's REOPENED ACK. The guest raises its
`current_fence` only when that ACK's reply arrives
(`hfs_controlled_after_ack`), so the host's correct, verified GRANTED at the
new fence (or one captured at the revision before the REOPEN) was not current
at receipt. `hfs_received_new` kept it as a raw outcome and
`hfs_received_source` reported it as unverified.

Patch 0005:

- A verified SOURCE that is not current at receipt is kept as its own state
  (`owner->stale`, only when its lease target matches the receipt evidence);
  its kind stays raw and its target unset, so no other gate adopts it.
- `hfs_received_source_ex(..., &not_current)` (`hfs_received_source` is its
  wrapper) returns `-ESTALE` with `not_current` for a verified SOURCE that is
  not current at receipt or at consumption; `-EKEYREJECTED` again means only
  "not verified" (no owner, another session/channel/frame, another token, never
  a verified SOURCE). `hfs_controlled.h` gains the uncontrolled
  `hfs_controlled_current_fence` stub.

Patch 0004:

- `hfs_view_exchange` (helpers `hfs_view_exchange_source`,
  `hfs_view_grant_settle`, `hfs_view_grant_look`): only a lease VIEW_ACQUIRE
  GRANTED that is verified but not current waits. Within the exchange's 30 s
  deadline it waits event-driven (`hfs_view_reopen_wait` on `view->wait`,
  woken by `hfs_view_reopen_acked` after each accepted REOPENED ACK in
  `hfs_mmap_ack`; `view->reopen_acks` is read before each look) until the view
  is LIVE (or UNBOUND) and the mount's fence equals the lease's, then sends
  VIEW_QUERY again. The host returns the stored GRANTED (no new ticket,
  identity or lease) and the fresh capture validates it. A re-query is sent
  only after progress (another REOPENED ACK or a new view revision); a reply
  that stays not current at a settled view is `-EPROTO` and blocks as before.
- A lease fence behind the mount's (a later recall passed it) is `-EXDEV`;
  the wait's stops are the deadline (`-ETIMEDOUT`), a fatal signal
  (`-EINTR`), a refused view (FENCED, closing or blocked), a halted session or
  a mount no longer admissible (all `-EHOSTDOWN`; not `-ESTALE`, which
  `hfs_lease_acquire_ex` blocks on as a stale grant). None blocks. In every
  one the exchange returns the GRANTED as its response with the ticket
  terminal, not uncertain, because the host holds that lease and its
  reserved release credit (review 1). `hfs_lease_acquire_ex` then builds it
  **unadopted** (`lease->unadopted`): decoded without the provider's target
  check (`hfs_controlled_target` → `hfs_received_selected` refuses a
  not-current reply by design; before review 1 that made the `-EXDEV` path
  fail with `EKEYREJECTED` and leak the lease), no verified visibility, and
  refused by `hfs_view_bind_initial`, `hfs_view_page_lease`,
  `hfs_view_page_grant` and `hfs_mmap_publish`, so it can only be released.
  It is returned in `*out` with the error. The ie4 observation path
  (`hfs_mmap_observe`) holds an `-EXDEV` lease unpublished and acquires again
  (ie4's acquire-before-release, so its release starts no recall); any other
  error's lease goes to the attempt's cleanup packet, as in the fault path
  and the bootstrap discovery loop (which releases an `-EXDEV` lease and
  retries). `hfs_lease_acquire_ex` blocks on `-ESTALE` only from decoding the
  grant itself.
- DIRTY_RESERVE/DIRTY_FREEZE replies (current only while QUIESCENT/STOPPED)
  and unverified replies still block the session at once; the not-current
  DIRTY case now logs `-ESTALE` instead of `-EKEYREJECTED`.
- Rate-limited lines: `VIEW_ACQUIRE GRANTED at fence F is not current (mount
  fence M, view P); querying again once the view settles`, `... was passed by
  a later recall; releasing it and acquiring again (-EXDEV)` and `... view did
  not settle before the exchange deadline (-ETIMEDOUT)`.

ie4/re4/oc4/1a4 invariants hold: no held lease is re-stamped, every wait is
bounded by the exchange deadline, and no lease, packet, credit or control
reference leaks.

Tests:

- `view --pressure` compiles the actual `hfs_view_exchange` with its helpers
  (transport, ticket reply, session block/poll halt, fence and a model of
  0005's receipt are fixtures; `view_wait_hook` plays the REOPENED ACK reply):
  R17-1's shape (PENDING, GRANTED at fence 6 while the mount is at 5) waits
  for the ACK and re-queries to success (pre-2f4: blocked); a GRANTED
  captured before the REOPEN re-queries at once; a reply that a recall made
  not current at consumption and whose ACK passed the lease returns `-EXDEV`
  (also without waiting when the mount is already past it); deadline,
  signal, blocked session and failed transport stop without a block and
  still hand out the GRANTED (ticket terminal); an unverified, a
  never-current and a not-current DIRTY_RESERVE reply block, a current
  DIRTY_RESERVE passes; an unadopted lease is refused by the initial bind and
  the page lease. `retry_grant_passed`: an observation whose acquisition
  returns `-EXDEV` with an unadopted lease re-acquires at the new fence, then
  releases it without a recall. Twelve mutants (no settle, re-query before
  the fence, DIRTY waits, no `-EXDEV`, no progress check, no ACK count, stops
  block, stops left uncertain, refusal as `-ESTALE`, refusal ignored,
  unadopted bindable, unadopted page lease) each fail a case. dirty's harness extracts the new helpers with aborting
  view fixtures (its minor-0 cases never reach them).
- controlled_received: the actual 0005 receipt on a real host GRANTED: the
  unverified cases keep `-EKEYREJECTED` without `not_current`; after the
  initial bind the lease is `-ESTALE` with `not_current` at consumption; a
  VIEW_QUERY answered while the mount's fence is raised is stale at receipt
  (`-ESTALE`, `not_current`; pre-2f4 `-EKEYREJECTED`), is adopted by no target
  gate and stays stale. These run in the `provider` and `corruption`
  scenarios, which still fail later at their own pre-existing points
  (multipoll EVENT receipt; corrupted-source `IO`), as on the unchanged
  baseline; a mutant that never marks a stale receipt aborts at the ACQUIRE.
- controlled_received `passed-grant` (`TestControlledReceivedActualPassedGrant`,
  review 1): the actual `hfs_lease_acquire_ex` with the real 0005 provider.
  With the mount's fence raised past the held lease's, a second DOMAIN READ
  acquisition (shared by the host) returns `-EXDEV` with an unadopted lease,
  blocks nothing, is refused by the initial bind, and its release completes.
  Decoding it through the provider target instead (the pre-review code)
  returns `-129` there.
- `internal/viewcontrol` `TestPendingAcquireGrantedLazilyAndStable`: a
  PENDING acquisition is still PENDING after its recall completed (fence
  advanced), the first VIEW_QUERY grants at the new fence, and repeated
  queries return the stored GRANTED byte for byte without changing the
  active leases.

The series was regenerated with `export.py --task 2f4` (0004: `hfs_view.[ch]`,
`hfs_lease.[ch]`, `hfs_mmap.c`; 0005: `hfs_received.{h,inc}`,
`hfs_controlled.h`). A fresh `prepare.py` tree applies it with fuzz zero and
`fs/9p/`, `net/9p/` and `random.o` compile without warnings under `kernel.py
configure`. transport, policy, cursor, tag, mount_hello, view and view
--pressure (`--sanitize`), requests, huge, dirty and controlled_received
`terminal-smoke`, `cleanup`, `exit-cleanup` and `passed-grant` pass. No
candidate was rebuilt or admitted.

## Setattr kill bits and dentry operations set once (`vf4`)

zq3-r18 R18-1: T1's `fchown(fd, 41002, 42002)` of a fresh regular file failed
with `EOPNOTSUPP` before any CALL. `chown_common` (`fs/open.c`) adds
`ATTR_KILL_SUID | ATTR_KILL_PRIV` (and `ATTR_KILL_SGID` when needed) for every
non-directory, `notify_change` (`fs/attr.c`) passes them down, and
`hfs_setattr` refused every bit outside its supported set.

Patch 0003 (`hfs_setattr` split into `hfs_setattr_sent`,
`hfs_setattr_supported`, `hfs_truncate_args` and `hfs_setattr_args`; the
request bytes are unchanged):

- `hfs_setattr_sent` computes what is sent: without the kill bits and without
  the MODE `notify_change` derived from them. `notify_change` turns a kill
  bit whose mode bit is set into `ATTR_MODE` (the cached mode without it) and
  BUG()s on a caller's own MODE next to `ATTR_KILL_S*ID`, so that MODE is
  always derived. It is never sent: the host clears 06000 itself where Linux
  asks for it, and the cached mode may be stale (nothing refreshes it before
  fchown), so sending it could overwrite the host's permission bits.
  `ATTR_KILL_PRIV` needs nothing: hfs has no xattr handlers, so
  `security_inode_need_killpriv` is 0 and `notify_change` drops it anyway.
- The support check runs on the sent request. `setattr_prepare` still checks
  the request as the VFS built it, derived MODE included (review 1), so a
  chown of a setuid/setgid file still needs `inode_owner_or_capable`: a
  non-owner with `CAP_CHOWN` but without `CAP_FOWNER` gets `EPERM`, as in
  Linux.
- chown/fchown: only UID/GID are sent; the host clears 06000 on any UID or GID
  change (`attributes`, `internal/fsservice/mutation.go`). An explicit MODE
  with setuid/setgid next to UID/GID stays refused, as the host refuses it.
- `chown(-1, -1)`: a setuid/setgid file is left with only `ATTR_CTIME`, like
  any other file, and gets `EOPNOTSUPP` (there is no ctime-only host
  SETATTR, also before vf4). Linux would clear the bits there; review 1
  chose this over sending a possibly stale cached mode.
- `do_truncate` by a caller without `CAP_FSETID` (truncate, ftruncate,
  open with `O_TRUNC`) of a setuid/setgid file: TRUNCATE clears 06000 for a
  non-root caller (`mutation.go`). An explicit MODE next to SIZE stays refused.
- `__remove_privs` (`file_remove_privs`, `file_modified`) leaves only
  `ATTR_FORCE` (never `ATTR_CTIME`): a local no-op, because WRITE clears
  06000 for a non-root caller (`mutation.go`). `hfs_write_iter` does not call
  it today; this keeps a future caller from failing a write. Before vf4 a lone
  `ATTR_FORCE` sent an empty SETATTR that the host refuses as invalid.
- The host checks uid 0 where Linux checks `CAP_FSETID`. A root caller
  without `CAP_FSETID` therefore keeps its 06000 bits on the host on
  truncate/write. The host's result is the mode the inode installs.

G2 (same rebuild): `hfs_dentry_attach` sets `hfs_dops` only on a dentry
without operations (other operations `WARN_ON_ONCE`, review 1) and replaces
its path grant under `d_lock`, freeing any grant it replaces. `hfs_lookup`,
`hfs_create_install` (CREATE) and `hfs_namespace_install` (MKDIR/SYMLINK) use
it. Before, CREATE/MKDIR/SYMLINK set the operations a second time on the
negative dentry `hfs_lookup` had already set up, and `d_set_d_op` WARNed
(`fs/dcache.c:1924/1925`, a `W` taint since tz3). The replaced grant is NULL
on those paths, because the dentry was negative and `hfs_d_revalidate` makes
every walk look up a fresh dentry, so `d_fsdata` ownership is unchanged.

Review 1, `d_splice_alias` BUG: `d_splice_alias` starts with
`BUG_ON(!d_unhashed(dentry))` (`fs/dcache.c:3150`), and `__d_add` hashes the
dentry of every successful `hfs_lookup`. Two paths looked up an
already-hashed negative dentry a second time:

- `hfs_link`: `filename_create` → `lookup_one_qstr_excl` → `hfs_lookup`
  hashes the target before `vfs_link`, so every successful link(2) would have
  BUGged the guest (T4 `namespace` calls `os.link`). This has existed since
  tz3; no run reached it.
- `hfs_atomic_open`'s CREATE that lost to EEXIST without `O_EXCL`: its first
  `hfs_lookup` already hashed the in-lookup dentry.

Both now use `hfs_relookup`, which `d_drop`s the dentry first, as
`nfs_add_or_obtain` does. The parent's `i_rwsem` is held exclusively
(`filename_create`; `open_last_lookups` for `O_CREAT`), so no parallel lookup
can add another dentry for the name meanwhile, and `d_splice_alias` hashes
it again on success. `finish_no_open` already passes a lookup error through.

Review 1 also splits `hfs_atomic_open` into `hfs_atomic_open`, `hfs_create`,
`hfs_create_args`, `hfs_create_exists`, `hfs_create_inode` and
`hfs_create_install`, and `hfs_namespace` into `hfs_namespace`,
`hfs_namespace_args` and `hfs_namespace_install`. Behaviour and request bytes
are unchanged.

Tests (`tests/setattr`, new): the actual setattr functions, `hfs_setattr`,
`hfs_dentry_attach` with `hfs_dops` and its callbacks, `hfs_lookup`,
`hfs_relookup`, `hfs_link`, `hfs_create_exists`, `hfs_dcap_write`,
`hfs_cap_write`, `hfs_cap_free`, `hfs_args_init` and the kernel's `ATTR_*`
values, with the real `hfs_protocol.c` buffer and parser. `test.c` models
`chown_common`, `do_truncate`, `__remove_privs` and `notify_change`'s
kill-bit conversion, and `setattr_prepare`'s owner check for ATTR_MODE;
`hfs_call` records the exact request bytes; `d_splice_alias` fails the test
where the kernel BUGs:

- chown/fchown of a 0640 file (R18-1's call; pre-vf4 `EOPNOTSUPP`) and of
  04755, 02755, 06755, 06740 and 02740 files sends SETATTR with uid/gid and
  `"mode":null`, after `setattr_prepare` saw the derived MODE; a surviving
  `ATTR_KILL_PRIV` is accepted; chgrp from outside the group of a 02740 file
  likewise;
- a non-owner (no `CAP_FOWNER`) chown of a 04755 file is `EPERM` with no CALL;
  of a 0755 file it succeeds;
- `chown(-1, -1)` of 04755 and 0644 files: `EOPNOTSUPP` without
  `setattr_prepare`;
- unchanged: directory chown, chmod 04755, utimensat bytes;
- kept refusals: explicit MODE 04755 with UID, MODE with SIZE;
- ftruncate of 0644/04755/06755/02750 (with and without `CAP_FSETID`),
  truncate(path) and open(`O_TRUNC`) send the exact TRUNCATE bytes;
- `file_remove_privs` of 04755/02755/06755 files, a lone `ATTR_KILL_PRIV` and
  `ATTR_FORCE` alone: no `setattr_prepare`, no CALL;
- `hfs_dentry_attach`: one `d_set_d_op` (the substitute fails where the
  kernel would WARN), each replaced grant freed (ASan leak check);
- link(2) after the negative lookup: LINK bytes, the target relooked up and
  instantiated with the source inode, operations set once; a name resolving
  to another object is `ESTALE`; the EEXIST open relooks up the hashed
  dentry and returns a lookup error (`EAGAIN`) as is;
- `run.py` requires that `hfs_inode.c` calls `d_set_d_op` only inside
  `hfs_dentry_attach`, that the three creators attach through it, and that
  `hfs_lookup` is called only for the in-lookup open and by `hfs_relookup`.

Mutants each fail a case: the derived MODE kept, `setattr_prepare` after
dropping it, kill bits left in the request, no `ATTR_FORCE` no-op,
unconditional `d_set_d_op`, and `hfs_relookup` without `d_drop` (the source
check, and with it disabled the `d_splice_alias` BUG model).

The series was regenerated with `export.py --task vf4` (0003: `hfs_inode.c`).
A fresh `prepare.py` tree applies it with fuzz zero and `fs/9p/`, `net/9p/`
and `random.o` compile without warnings under `kernel.py configure`.
transport, policy, cursor, tag, mount_hello, view and view --pressure,
setattr (`--sanitize`), requests, huge, dirty and controlled_received
`terminal-smoke`, `cleanup` and `exit-cleanup` pass. No candidate was
rebuilt, booted or admitted, so the WARN's absence, link(2) and T1's fchown
are not yet observed in a guest (zq3-r19).

## BLOCKED re-check after a reinstall, busy retirement waited for (`1h4`)

zq3-r19 R19-1: T1's `credentials_groups` access child got `EAGAIN` on its
open of `group`. The host answered BLOCKED as designed: the child's ticket
carried the target from before the fchown, the host started an
EXPECTED_TARGET recall and answered PENDING, and after the REOPENED ACK
re-admission still mismatched the old expectation (`tickets.go`
`expectedMismatch`; "BLOCKED for the old expectation"). re4's back-off then
retried only after retirement progress. Its retirement try found
`session->retirement` held by the round the REOPENED ACK forces
(`hfs_mmap_retire_kick(view, true)`), counted the `-EBUSY` as an attempt and
paused again. After 4 local loops in about 0.43 s it returned `-EAGAIN`,
with no host round trip after the first answer.

Patch 0004:

- `hfs_mmap_observe` reads `view->reopen_acks` into `attempts->acks` just
  before each capture. On a host BLOCKED, `hfs_mmap_attempt` asks
  `hfs_mmap_reinstalled` (under `view->lock`) whether an ACK arrived or the
  stamp moved since then; a reinstall raises the revision, so a new target
  always counts. If so, `hfs_mmap_blocked_recheck` treats the answer as a
  failed re-check (`hfs_mmap_recheck_note`, `attempts->rechecks`) and
  acquires again at once. There is no pause, no retirement try and no
  progress requirement, and the answer is not counted in
  `attempts->blocked`. It is bounded by the deadline, the stop checks and
  the ticket cap. A BLOCKED on an unchanged view keeps re4's progress rule.
- The ticket bound is unchanged: `attempts->blocked + attempts->reinstalled`
  (the BLOCKED tickets of the call) is capped by `HFS_BLOCKED_RETRIES_MAX`,
  so at most 4 host tickets go to BLOCKED answers per syscall.
- A retirement mutex held by another holder waits instead of counting.
  `hfs_view_retire_try(session, &ran)` now says whether a round ran:
  `-EBUSY` with `!ran` is the held mutex. `hfs_mmap_retire_offer` then calls
  `hfs_mmap_retire_busy`, which calls `hfs_view_retire_wait` (new,
  `hfs_view.c`). That wait is killable, event-driven on `view->wait` and
  bounded by one `HFS_RETIRE_BUSY_SLICE_MS` (200 ms) slice within the
  deadline. It ends when `view->retirement_releases` changes (read before
  the try), when `view->retire_progress` changes, or when the view refuses
  or the transport fails. An expired slice is no host answer either: the
  stops are checked and the offer tries again, uncounted, and only the first
  wait of an offer logs. Before 5f4 a session block or `transport_failed`
  alone did not wake it; those were seen at the next wake-up or the
  deadline, as for `hfs_view_reopen_wait`. Since 5f4 both wake
  `session->stop_wait`, which this wait watches too. After a wake the stop checks run
  first (a refused view or failed transport returns `-ESTALE` without
  another round), then progress retries the acquisition. Otherwise this
  call tries again: a round that freed nothing is followed by its own try,
  and a still-held mutex waits again.
- Every holder of `session->retirement` releases it through
  `hfs_retirement_unlock` (`hfs_view.c`). The holders are the view rounds
  (`hfs_view_retire_mode`), ordinary request retirement (`hfs_retire`, e.g.
  from `hfs_call_reserve` on `-ENOSPC`/`-EAGAIN`) and `hfs_session_destroy`,
  at all 8 of its exits. The helper does `mutex_unlock`, then takes the
  session's view (`hfs_view_get`; no view, no waiter), increments
  `atomic_long_t view->retirement_releases`, wakes `view->wait` and puts
  the view.
- How a waiter sees the release: an observation reads the count before its
  trylock. A failed trylock means the holder had not unlocked yet, so had
  not counted yet, and its count changes the value the observation waits
  on. This holds only for holders that release through the helper and
  while the view is still `session->view`. A view leaving it is fenced
  first, which is a stop. The counter is atomic because the increments run
  outside the mutex.
- Review round 2 found that `hfs_retire` and `hfs_session_destroy` used a
  plain `mutex_unlock`. A waiter whose trylock lost against them slept to
  its 30 s deadline and returned `-EAGAIN`.
- Two guards against a future plain unlock: `view/run.py --pressure`
  refuses a source tree where any `mutex_unlock` of a `->retirement` mutex
  in `fs/9p` is outside `hfs_retirement_unlock`, and the wait slice limits
  a missed release to 200 ms. `hfs_view_retire_mode` also wakes
  `view->wait` at each floor advance.
- A round of this call that ran and itself returned `-EBUSY` (the hfs1.4
  in-use check, or the WARN path) is counted and paused again, as in re4.
  Only a host BLOCKED answer or such a round pauses, and each pauses once.
- Separate rate-limited lines: `observation VIEW_ACQUIRE BLOCKED by the
  host (attempt N); retiring, then retrying after M ms ...` (host answer),
  `observation VIEW_ACQUIRE BLOCKED (attempt N): local retirement mutex
  busy; waiting for its holder (up to M ms)` (local wait) and `observation
  re-check failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall);
  acquiring again at once`. The give-up line counts the capped attempts.
- A REOPENED ACK that lands between the read and the capture costs at most
  one spare re-check ticket, within the cap. Without the host's BLOCKED
  reason (2h4), a capacity BLOCKED right after a recall is also re-checked
  once.

Tests (`view --pressure`, `--sanitize`). The fixture's busy retirement is
now another thread's rounds (`retire_busy`, `busy_start`), which hold the
real `session->retirement` mutex. The try's trylock fails while they run,
`busy_round_end` (as `view_wait_hook`, one per 100 ms wake-up) ends one,
and a blocking `hfs_view_retire` waits them out. Every round ends through
the actual `hfs_retirement_unlock` (`hfs_view.c` is compiled whole). The
rest of `hfs_view_retire_mode` (the exchanges, the `ran`
flag and the in-use `-EBUSY`) is still the host model (`retire_ran_busy`
plays the in-use case), so its wiring is compiled by the kernel build and
controlled_received and reviewed in the source, not executed here.
`hfs_retire` and `hfs_session_destroy` are not executed here either; the
source guard checks that they release through the helper. The
fixture asserts fewer than 1000 retirement calls per case, so a back-off
that loops on rounds fails instead of spinning.

- `retry_blocked_reinstalled`: R19-1's shape (`HOOK_REINSTALL_BLOCKED`: a
  recall reinstalls another target with its REOPENED ACK, the answer is
  BLOCKED). Retirement stays busy for 500 ms, yet the call succeeds with
  exactly 2 host tickets, no pause and no retirement try. A view reinstalled
  before every answer stops at 4 BLOCKED tickets.
- `retry_blocked_busy_capacity`: a capacity BLOCKED on an unchanged view
  still needs progress. Two busy rounds free nothing and the call's own try
  is refused, so it returns `-EAGAIN` "no retirement progress" after one
  acquisition and one pause, with the local-busy line apart from the host
  line and no re-check.
- `retry_blocked_busy_rounds`: 5 busy rounds, the fifth advancing a floor,
  end granted on the second acquisition after one pause (550 ms).
- `retry_blocked_busy_deadline`: a round that never ends returns `-EAGAIN`
  "deadline exhausted" at the 30 s deadline, after one acquisition. It
  makes one uncounted try per 200 ms slice (150 tries) and logs one
  local-busy line.
- Review round 1: `retire_unlock_order` checks, in the actual
  `hfs_retirement_unlock`, that a thread whose trylock fails just before
  the unlock (`test_mutex_unlocking` probe) read the old count and the count
  then changes. `retry_blocked_ran_busy`: a round that ran and returned
  `-EBUSY` pauses 3 times and stops at the retry limit, with no local-busy
  line. `retry_blocked_busy_stop`: the busy round ends while the transport
  fails, so the result is `-ESTALE` after one retirement try.
- Review round 2: `retry_blocked_foreign_holder`. The mutex is held by a
  holder that is not a view round, standing in for `hfs_retire`; it releases
  through `hfs_retirement_unlock` 100 ms in. The waiter wakes then (150 ms
  after the call's start, not at its slice end), and its own round frees
  the tickets. A holder that releases with a plain unlock is picked up at
  the slice end (250 ms), not at the deadline.
- Updated: the R16-1 held case (the recall its release starts runs during
  the third acquisition, which is now re-checked: 5 acquisitions, 2 pauses),
  and the worker case's busy try (waited for, 1 pause instead of 2). The old
  "busy mutex pauses three times" assertion became
  `retry_blocked_busy_deadline`.

Each of the first four new cases and both updated ones failed on the re4
`hfs_mmap.c` (run alone, with 1h4's `hfs_view.h` for the new field, before
review round 1 changed the fixture's signatures). Mutants each fail a case:
always re-check, never re-check, a re-check without the ticket cap, a held
mutex counted (re4), a held mutex as a give-up, a re-check on the ACK count
only, and from review round 1: the count incremented before the unlock, a
round that ran with `-EBUSY` treated as a held mutex (the round-0 loop), no
stop check after a wake, and no progress check after a wake. From review
round 2: the helper without the count (no wake for the waiter), no wait
slice, and a plain `mutex_unlock` in `hfs_retire`; the last is refused by
the source guard.

The series was regenerated with `export.py --task 1h4` (0004: `hfs_view.[ch]`,
`hfs_lease.[ch]`, `hfs_mmap.c`; 0003 since review round 2: `hfs_session.c`).
A fresh `prepare.py` tree applies it with
fuzz zero, and `fs/9p/`, `net/9p/` and `random.o` compile without warnings
under `kernel.py configure`. transport, policy, cursor, tag, mount_hello,
view and view --pressure, setattr (`--sanitize`), requests, huge, dirty and
controlled_received `terminal-smoke`, `cleanup` and `exit-cleanup` pass.
requests' and controlled_received's `compat.h` gain `atomic_long_t`.
requests compiles `hfs_retire` without `hfs_view.c`, so its `test.c` supplies
`hfs_retirement_unlock` and asserts that a retirement releases through it. reclaim
still fails at its pre-existing compile errors, as on the unchanged tree. No
candidate was rebuilt, booted or admitted.

## Guest-requested view advance (`xf4` step B, `4h4`)

zq3-r18 R18-1 and zq3-r19 R19-1: nearly every guest observation after the
guest's own mutation or pinning LOOKUP named a stale expected target, so the
host ran a full EXPECTED_TARGET recall (about 5-7 s scoped, 13-15 s
all-domain) and T1 ran out of its 240 s deadline. For a view with no
target-bound state that recall's only guest-side effect is "target :=
current cut, revision++". Design: `docs/design/xf4-view-advance.md`; the
host side is task 3h4, which grants a Targeted DOMAIN READ lease on its
current cut to a request carrying `"advance": true`.

Patch 0002 (codec policy):

- `hfs_view_advance_field`: the optional `advance` field of a VIEW_ACQUIRE
  payload. Absent means today's bytes; present it must be the literal `true`
  on a READ DOMAIN request with a CONTROLLED_LOCAL expected target, so
  `false`, `"true"` or an EXCLUSIVE_DIRTY/null-target request is `-EPROTO`
  (as guestbridge `validateAdvance`).
- `hfs_view_advance_compatible`: guestbridge `AdvanceCompatible`. Both
  targets are CONTROLLED_LOCAL with the same enrollment, profile and context
  hashes, journal incarnation, epoch and visibility generation; the granted
  position is not behind; an equal position needs the same journal hash.
- `hfs_mapped_acquire_original` (split out of `hfs_mapped_source`): a lease
  target that differs from the expected one is accepted only with advance
  and only when compatible; without advance it stays `-ESTALE`. A
  VIEW_QUERY reply has no original request here (and the bridge does not
  check its target either), so the kernel's own classification below is
  its only gate.

Patch 0003: `struct hfs_provider` gains `advance_target`. NULL means the
provider cannot verify an advance, and such a session never requests one.

Patch 0005: `hfs_received_advance` is the receipt gate of an advance
candidate. The token must be exactly the lease target of a verified SOURCE
reply that was not current at receipt (`owner->stale`, lease as the source,
so its target equals the receipt evidence's), on the result channel of this
session. The lease must be at the mount's current fence, the receipt must
have captured the LIVE view at its current revision, and the view must
still be LIVE and installed at exactly the request's expected target, which
differs from the granted one. It never makes the target current.
`hfs_controlled_advance_target` adds the enrollment metadata checks
(`hfs_controlled_target_metadata`).

Patch 0004:

- `hfs_view_capture_ex` returns a cacheless hint under `view->lock`
  (`hfs_view_cacheless_locked`): no cached page, mapping, dirty page or dirty
  package (DIRTY_RESERVE reservations), PAGE grant, admitted token, and no
  published observation. The last is stricter than the design's send
  condition: an advance with another observation published can never be
  adopted, so such a capture keeps today's request. `view->reservation` is
  the view's own memory credit, not a dirty reservation.
- `hfs_mmap_observe_lease` sends advance only when the capture was
  cacheless, `hfs_view_advance_supported` holds (hfs1.4 and
  `provider->advance_target`) and no earlier acquisition of the same
  `hfs_mmap_begin` refused one (`attempts->no_advance`). A view with mmap
  pages or mappings never sends it.
- `hfs_lease_acquire_ex` takes `advance` (only for READ DOMAIN with an
  expected target, else `-EINVAL`); `hfs_lease_acquire_payload` puts
  `"advance":true` right after `access`, and never sends `false`. The ticket
  records it (`ticket->advance`).
- `hfs_view_exchange_source`: an advance ticket's not-current GRANTED whose
  lease target differs from the bound payload's expected target
  (`hfs_view_grant_moved`) is handed out at once, without the 2f4 settle
  wait (which could only end in `-EPROTO` and a blocked session). If the
  bound payload cannot be parsed (memory), it is handed out with `-EXDEV`,
  built unadopted and released (review round 1: never dropped unreleased).
  Without advance such a reply still settles and fails closed.
- `hfs_lease_decode_target` (split out of `hfs_lease_decode`) classifies a
  moved lease target. Without advance it is `-ESTALE`, as before. With
  advance it is an advance candidate when `hfs_view_advance_target` verifies
  it (codec, compatibility, `provider->advance_target`):
  `lease->advance`. Failing that it is an ordinary verified lease when the
  view already holds exactly that target and the reply is current for it
  (`hfs_view_target`). That is a replay after the adoption, or annotation
  (b): a readmitted PENDING ticket whose recall reinstalled the view at the
  granted cut. The observation's stamp predates that move, so
  `hfs_mmap_publish` refuses it and it is held and released after the next
  acquisition, as ie4 does for any grant the view moved past. Otherwise it is
  built unadopted and `hfs_lease_acquire_ex` returns `-EXDEV`; nothing blocks.
- `hfs_view_advance` verifies the target natively again first, outside every
  view lock (the provider sleeps), as `hfs_mmap_install` verifies an event's
  target. It then takes `view->transitions`, so no STOP or install runs
  between re-check and switch, but bounded (`hfs_view_transitions_bounded`,
  review round 1): a view that left LIVE or is refused ends the wait at once
  with `-EXDEV` (a STOP sets RECALLING before it joins tokens without a
  deadline), and any other holder is waited for one killable jiffy at a time
  until the observation's deadline (`-ETIMEDOUT`) or a fatal signal
  (`-EINTR`); the lease is then unadopted and the cleanup packet releases
  it. Under `view->lock`,
  `hfs_view_advance_allowed` re-checks that the view is unrefused and LIVE at
  the capture's revision and generation, still holds the captured expected
  target, is cacheless with our observation not yet published, keeps the
  visibility generation, and that the lease is an unpublished candidate with
  the verified hash. Then the target switches, `revision++` (no fence or
  sequence moves), and the observation's stamp and target are re-stamped
  before `hfs_mmap_publish`. Any refusal marks the lease unadopted and returns
  `-EXDEV`: the observation holds it, acquires again without advance and then
  releases it. `hfs_mmap_publish` also refuses a lease still marked
  `advance`.
- Annotation (a): nothing is served under an unadopted or not yet adopted
  lease. It is never published, bound or page-leased, on the `-EXDEV` path
  too, and the view it leaves behind is the cacheless one it captured.

Tests (each fails on the pre-4h4 tree: the new API does not compile there,
and a mutation run of 13 guards killed every mutant):

- `view/test.c` `advance_checks` (actual `hfs_view.c`): the adoption
  (target switch, revision + 1, re-stamp, the old stamp refused at entry);
  the cacheless hint and the re-check refuse a cached page, a mapping, dirty
  pages, dirty packages, grants, an admitted token and a published
  observation; a moved revision, another generation, another expected
  target, another visibility generation, a refused native check, a hash
  mismatch, a non-candidate, RECALLING and FENCED are refused with the view
  untouched and the lease unadopted. Ordering against STOP: a STOP that
  completes during the native check refuses the adoption; a STOP that holds
  `transitions` first (RECALLING, joining an admitted token) makes the
  adoption return `-EXDEV` at once while the STOP still waits
  (`advance_stop_order_checks`). Another holder of `transitions` on a LIVE
  view ends the adoption at its deadline (`-ETIMEDOUT`, exactly 25 jiffies)
  or at a fatal signal (`-EINTR`) (`advance_bounded_checks`).
- `view --pressure` (actual `hfs_mmap.c` observation path, `hfs_view_exchange`
  and `hfs_lease_decode_target`): a cacheless view requests advance and
  adopts it in one acquisition (`retry_advance_adopted`); a readmitted grant
  after a recall to another target is unadopted, `-EXDEV`, then no advance
  (since `3q4`: the retry after such a reinstall requests advance again and
  adopts; since `5q4` also after a refusal on a view that left LIVE; only a
  refusal on a LIVE, unmoved view sets `no_advance`);
  after a recall to the same target the stamp check refuses it; after a
  recall to the granted cut it is a current ordinary lease, held
  (`retry_advance_refused`). A mapped view, a mapped cached page and an
  unsupported provider never request advance (`retry_advance_never`; this is
  the mapped/ case of the design, which the receipt-only mapped/ harness
  does not compile). Exchange: a moved advance grant is handed out without
  settle (`xq_advance_moved`), an unreadable expected target hands it out
  with `-EXDEV` (`xq_advance_unreadable`), an advance ticket granted its expected target
  still settles, and a moved target without advance still blocks.
  `decode_checks`: the classification including a replay after the adoption
  (accepted) and after a further move (unadopted), and a candidate never
  published before adoption.
- `controlled_received/policy_cases.py`: 13 advance codec cases (3 accepted,
  10 refused).
- `controlled_received --scenario advance`
  (`TestControlledReceivedActualViewAdvance`, consumer `ADVANCE`,
  `ADVANCE_REPLAY`, `ADVANCE_RELEASE`, `ADVANCE_STALE`): with the real 0005
  provider and the xf4 host (task 3h4) after a CREATE moved the cut, the
  advance grant is classified and adopted, its VIEW_QUERY replay is an
  accepted ordinary lease, and after a release (no recall), a further CREATE
  and a second advance the first stored reply is unadopted (`-EXDEV`) with no
  block, while the same reply without advance is the `-ESTALE` that blocks.
  It needs 3h4's host, merged on main. `--scenario both` runs it too, as
  one of its per-scenario stages (bh4, see
  `tests/controlled_received/README.md`).

Review round 1 (4h4) found no safety issue. It led to the bounded
`transitions` wait, the unreadable-payload release and the comment fix
described above. Two functions were split without a behaviour change:
`hfs_lease_acquire_ex` (now also `hfs_lease_acquire_valid` and
`hfs_lease_acquire_grant`) and `hfs_view_target_decode` (now also
`hfs_view_local_target` and `hfs_view_target_journal`).

## Cacheless means no mmapped inode, not no registered inode (`tj4`)

zq3-r20 (`docs/lab/results/20261122-zq3-r20/README.md`, "xf4's advance never
fired"): the guest never sent `"advance": true`. `hfs_view_cacheless_locked`
required `nr_mappings == 0` and an empty `view->mappings`, but
`hfs_inode_get` registers every inode of a bridge session there
(`hfs_view_register_inode`), so the mount root alone kept every live view
non-cacheless.

Patch 0003 (`hfs.h`): `struct hfs_inode` gains `view_mmapped`, set and
cleared under `view->lock`.

Patch 0004:

- `hfs_view.h`: `view->nr_mmapped` counts registered inodes with
  `view_mmapped`. `nr_mappings` and `view->mappings` stay the STOP/recall
  inventory (STOP zap, install invalidation, dirty mapping errors, retire and
  unmount settle), exactly as before.
- `hfs_view.c`: `hfs_view_register` (via `hfs_view_link_locked`) registers
  an inode and, for `hfs_view_mmap_inode`, marks it mmapped once, in the same
  critical section. `hfs_view_unregister_inode` (eviction, the only path that
  ends a registration) clears the mark and decrements `nr_mmapped` with
  `nr_mappings`. The mark is only set on a registered inode, so
  `nr_mmapped <= nr_mappings` and the count cannot be unbalanced. It is
  sticky until eviction; a munmap keeps it, which only withholds advance.
- `hfs_view_cacheless_locked` uses `!nr_mmapped` instead of the
  `nr_mappings`/`mappings` terms. `hfs_view_advance_allowed` re-checks it
  under `view->lock`, so it covers `nr_mmapped` too.
- `hfs_mmap.c`: `hfs_mmap_file` calls `hfs_view_mmap_inode` before it
  installs `hfs_mmap_ops`.

Safety: a registered, never-mmapped inode holds no state bound to the view
target. `read_iter`/`write_iter` go over the bridge (`hfs_io`, `hfs_file.c`);
`hfs_cache_aops` has no `read_folio`, and `hfs_file_fops` has no
`splice_read`, so no generic path fills its page cache. The only page-cache
insertion (`add_to_page_cache_lru` in the fault path), every PTE and every
PAGE grant (`hfs_view_page_grant`) come from `hfs_mmap_ops`, which only
`hfs_mmap_file` installs, after the mark. No generic path can put a page into
an hfs inode's page cache (no `read_folio`, readahead, splice,
`copy_file_range` or `direct_IO`), so the fault path is the only source of
cached pages. An mmap racing an adoption is serialised by
`view->lock`: either the mark is first, and the adoption's re-check refuses
(`-EXDEV`, lease unadopted), or the switch is first, and the new VMA's faults
are stamped with the new revision and target. A live VMA pins its inode, so
a mapped inode is evicted, and its mark cleared, only once no mapping remains.

Tests:

- `view/test.c` `advance_mapping_checks`: a registered, never-mmapped inode
  keeps the capture hint cacheless and is adopted (revision + 1); once
  mmapped (twice: counted once) both the hint and the adoption refuse;
  unregistering clears the mark and the count; an mmap of an unregistered
  inode registers and marks it. This replaces the old assertion that a
  registered inode means "not cacheless".
- `view --pressure`: the main inode now stays registered, never mmapped,
  throughout the advance cases (as the mount root does), and
  `retry_advance_adopted` sends advance and adopts it; `decode_checks` runs
  with it registered. `retry_advance_never` marks it mmapped
  (`hfs_view_mmap_inode`), which alone withholds advance, then evicts it.
- `view/run.py` `mmap_mark_guard`: `hfs_mmap_file` (not compiled by the
  harness) must call `hfs_view_mmap_inode` before installing `hfs_mmap_ops`,
  and `hfs_mmap.c` must not call `hfs_view_register_inode`.
- Mutants, each killed: the old `nr_mappings` term, no mmapped term, no clear
  at unregister, a double count of a repeated mmap, and `hfs_mmap_file`
  registering without the mark (refused by the guard).

The series was regenerated with `export.py --task tj4` (0003: `hfs.h`; 0004:
`hfs_view.[ch]`, `hfs_mmap.c`). No candidate was rebuilt, booted or admitted.

## Blocked sessions keep their drains and gap reconciliation (`dh4`)

s54 (2026-11-21) found `tests/controlled` failing by timing alone:
`consumer.c` expected the legacy control DRAIN_WRITE to end in the host's
`-EACCES` (unissued claim) and got `-EHOSTDOWN` (-112), and the `gap=true`
case's second `hfs_request_resolve_gap` failed the same way. The first
refusal (legacy ROOT, or the lost first GAP reply) blocks the session.
DRAIN_WRITE and GAP_RESOLVE are reserved control work, so a blocked session
still admits and sends them (`hfs_request_admit`, reserved cells), but since
`oc4` the FETCH AGAIN loop (`hfs_transport_stop`) and the CALL->QUERY poll of
`hfs_request_run` halted them with `-EHOSTDOWN` (`hfs_session_poll_halt`):
neither was in `hfs_after_block_operation`. Whether the reply came on the
first FETCH decided the result.

Decision: exempt exactly DRAIN_WRITE and GAP_RESOLVE; every other operation,
including ordinary CALL opcodes, ALLOCATE, QUERY, VIEW_QUERY, VIEW_WAIT and
DIRTY_FREEZE, still halts at its first retry or poll. This is what the
blocked-session rules above already promise: a lost or uncertain response
"blocks new ordinary work", while "reserved control work remains available
for reconciliation and drains"; a bound DRAIN_WRITE is an immutable byte
obligation (`hfs_request_bind_drain`, the minor >= 2 earmarked drain); and a lost GAP reply "retries that
original Call in another reserved control cell" on the blocked session
(`o04`). Admitting them and then killing them at the first poll kept
neither promise. The exemption covers both forms of DRAIN_WRITE: the legacy
opcode-classified control CALL and the minor >= 2 earmarked dirty drain
(`hfs_request_drain`), whose CALL and QUERY polls pass the opcode. The
byte-obligation argument covers only the earmarked drain; the exemption is
also safe for the legacy control DRAIN_WRITE because exempting it reissues
nothing (it only lets the one admitted exchange finish polling), and it has
no kernel caller apart from the test (`tests/controlled`). Exempt traffic is
still bounded: it runs to its reply or its 30 s deadline, and
`transport_failed` (host gone: a deadline or ERROR UNAVAILABLE) halts it at
its first retry like every exempt exchange (`zq3-r13`). An exempt
DRAIN_WRITE that reaches its 30 s deadline on a stalled exporter therefore
sets `transport_failed`, and later retirement traffic on that session halts
at its first retry, as on a non-blocked session and as before `oc4`.

The QUERY that `hfs_controlled_resolve_gap` (0005,
`hfs_controlled_lifetime.inc`) sends right after GAP_RESOLVE serves that
GAP_RESOLVE, so it inherits its exemption at the call site
(`hfs_control_flagged(..., "QUERY", ..., true,
hfs_after_block_operation("GAP_RESOLVE"), ...)`), the way other polls
inherit theirs. QUERY is not exempt by name. Without it the QUERY still
halted at its first FETCH AGAIN on a blocked session outside teardown, then
blocked the session again and kept another uncertain candidate; `hfs_retire`
reaches it outside teardown (from `hfs_call_reserve`'s exhaustion path and from
`hfs_mmap.c`).

- Patch 0002 (`hfs_policy.c`): `hfs_after_block_operation` lists
  DRAIN_WRITE and GAP_RESOLVE; the `hfs_policy.h` comment says why.
- Patch 0005 (`hfs_controlled_lifetime.inc`): the gap QUERY passes the
  GAP_RESOLVE exemption.
- Patch 0003 (`hfs_session.c`): the `hfs_session_poll_halt` comment names
  the new exemptions. `hfs_terminal_candidate` called `hfs_controlled_owns`
  outside `#ifdef CONFIG_9P_FS_HOMELABFS_CONTROLLED`, but
  `hfs_controlled.h` declares it only under that option, so a build with
  the option off failed (implicit declaration, since `614` (e199627)). The check moved
  into `hfs_terminal_controlled_mismatch`, which is false without the
  option (no session is controlled then). A header stub was not used: the
  controlled fixtures define their own `hfs_controlled_owns`.

Tests:

- `transport`: `hfs_after_block_operation` accepts DRAIN_WRITE and
  GAP_RESOLVE and still refuses ROOT, WRITE and ALLOCATE.
- `controlled`: all six cases (gap=false, gap=true, legacy0/1 and their
  control variants) pass on five consecutive runs; before, every case but
  gap=false failed with -112.
- `controlled_received/build.py` extracts the new helper with
  `hfs_terminal_candidate`.
- `controlled_received gap` (`TestControlledReceivedActualGapLostReplies`):
  after the lost GAP reply has blocked the session, the new consumer action
  `AGAIN GAP_RESOLVE,QUERY 3` answers three local AGAINs to the FETCHes of
  the retried GAP_RESOLVE and of its QUERY. `RESOLVE_GAP` must succeed,
  `AGAIN_CHECK` sees all six served with the session still blocked and not
  `transport_failed`, and the unknown-candidate count stays 2.
- `fs/9p`, `net/9p` and `random.o` build with 0 warnings with
  `CONFIG_9P_FS_HOMELABFS_CONTROLLED` on and off.

The series was regenerated with `export.py --task dh4` (0002:
`hfs_policy.[ch]`; 0003: `hfs_session.c`; 0005:
`hfs_controlled_lifetime.inc`). No candidate was rebuilt, booted
or admitted.

## Touch, advance error mapping and the mmapped-mark guards (`tg4`, `ch4`, `wj4`)

Three small follow-ups, done together (worktree `kn1`).

`tg4` (vf4 round-2 review), patch 0003 `hfs_inode.c`:

- `hfs_setattr_supported` accepts `ATTR_TOUCH`. `utimensat(NULL)`,
  `futimens(fd, NULL)` and a pair of `UTIME_NOW` (plain `touch`) all reach
  `vfs_utimes` as `ATIME|MTIME|CTIME|TOUCH`, which got `EOPNOTSUPP` before any
  CALL. `ATTR_TOUCH` is only a VFS permission hint, already enforced by
  `may_setattr` in `notify_change` (owner, or write permission). The request
  is sent as host-current atime and mtime (`atime_now`/`mtime_now`).
- The `hfs_relookup` comment now names the two outcomes besides a positive
  dentry. A directory alias makes `hfs_create_exists`' O_CREAT open fail with
  `EISDIR`, and `hfs_link` returns `ESTALE` and drops the alias. A negative
  race (the name is gone again) makes `atomic_open` fail with `ENOENT`, and
  `hfs_link` returns `ESTALE`.
- `hfs_atomic_open` moved below `hfs_create`, so the forward declaration is
  gone. The missing blank lines after `hfs_create` and `hfs_namespace` are
  back.
- `tests/setattr`: `model.inc` adds `vfs_utimes` (fs/utimes.c), and
  `test_touch` covers NULL times, both `UTIME_NOW` (`ATTR_TOUCH`, host-now
  times) and an explicit pair (unchanged). On the pre-tg4 source the NULL
  case fails (`vfs_utimes(&f, NULL) == 0`).

`ch4` (4h4 round-2 review), patch 0004 `hfs_view.c`:

- `hfs_view_advance` passes `-ETIMEDOUT`/`-EINTR` through only from
  `hfs_view_transitions_bounded`. Any failure of the native target check is
  a refusal (`-EXDEV`), even an `-ETIMEDOUT` or `-EINTR` from the provider.
  The lease is unadopted either way.
- The `hfs_view_transitions_bounded` comment lists the actual LIVE-phase
  holders of `view->transitions`. Each one holds it only for a check under
  `view->lock`: the REOPENED ACK check (`hfs_controlled_before_ack`, which
  also takes `hfs_controlled_lock`), a STOP until it sets RECALLING, a seal,
  `finish_drained` or install that refuses LIVE, the initial bind of a LIVE
  view, an exact REOPEN replay, and a concurrent adoption's switch.
- `view/test.c` `advance_release_checks`:
  - a holder releases `transitions` after 7 jiffies and the adoption then
    switches the target (revision + 1);
  - the same with jiffies wrapping during the wait;
  - a holder that never releases, with the deadline past a jiffies wrap,
    ends with `-ETIMEDOUT` exactly 25 jiffies later;
  - the provider check returning `-ETIMEDOUT` or `-EINTR` gives `-EXDEV`.
    On the pre-ch4 source this case fails.
- `view --pressure` `xq_advance_unreadable_acquire` runs the unreadable
  expected target through the actual `hfs_lease_acquire_ex`. The harness now
  compiles `hfs_lease.c` from `hfs_json_hash_fields` up to
  `hfs_lease_acquire_ex`, renamed `actual_hfs_lease_acquire_ex` because the
  observation cases keep the host-model fixture. It also compiles the actual
  `hfs_cap_write`. `hfs_lease_own` and the ticket prepare/activate are
  fixtures. The host answers a complete GRANTED lease (its id is the actual
  `hfs_json_hash_fields`) on another target, and the bound payload is
  truncated after binding. Result: `-EXDEV` with the lease decoded,
  unadopted, not a candidate and not verified by the provider, owned for
  release and holding the terminal ticket; no settle and no block. A mutant
  that does not pass `unadopted` to `hfs_lease_decode` is killed. The
  compat `struct hfs_cap` gains `json`/`rights` and `struct hfs_session`
  gains `domain`/`enrollment.context`.
- README nits: the `controlled_received/README.md` advance paragraph is
  rewrapped. The 4h4 section no longer says `--scenario both` simply
  includes the advance scenario: `both` fails on main (bh4). The review-round
  sentence is reworded.

`wj4` (tj4 review follow-ups), partly done:

- (2) `hfs_view_release` also warns on `view->nr_mmapped` (a tripwire:
  `nr_mmapped <= nr_mappings` and both drop together on unregister).
- (3) `view/run.py` `mmap_mark_guard` now runs with and without
  `--pressure`. It requires:
  - in `hfs_mmap_file`, the `if (!err) {` that directly follows the
    `hfs_view_mmap_inode(inode)` result, with `hfs_mmap_ops` installed once
    and only inside that block;
  - exactly one `vm_ops = &hfs_mmap_ops` in `fs/9p`, with `hfs_mmap_ops`
    static to `hfs_mmap.c`;
  - `hfs_file_fops`' `.mmap` is `hfs_mmap`, which sends a bridge session to
    `hfs_mmap_file`.

  Each of these mutants is refused: ops before the mark, ops unconditional,
  no mark, an extra install in `hfs_file.c`, a route to `generic_file_mmap`,
  another `.mmap`, and registration without the mark.
- (4) `hfs_inode_layout_guard` (both modes) compares the members of
  `tests/view/compat.h`'s hand-copied `struct hfs_inode` with
  `fs/9p/hfs.h`, by name and order. A swapped pair is refused.
- (1) Clearing the mark when the last VMA closes and no pages remain is
  **deferred**. It stands on two points:
  - A new lock order. A per-inode VMA count means adding `.open` and
    `.close` to `hfs_mmap_ops`, and `->close` runs under `mmap_write_lock`.
    To reach the view it would take `session->lock` (`hfs_view_get`) and
    then `view->lock`, so `mmap_lock -> session->lock` would be new; all 50
    `session->lock` sites would first need an audit showing that none
    touches user memory or takes `mmap_lock`. Pinning the view from the VMA
    instead changes view lifetime across retire and unmount.
  - The VMA lifecycle is untestable here. The count is only as good as the
    pairing of `->open` and `->close` on every duplication and removal path
    (`dup_mmap`, `__split_vma` and its failure path, `copy_vma`,
    `remove_vma`). Once `->close` exists, `vma_merge` refuses such
    neighbours, so the merge paths that free a VMA without `->close`
    (including `__mmap_region`'s post-`->mmap` merge) do not apply. But the
    harness compiles neither `hfs_mmap_file` nor any VMA lifecycle, and no
    guest kernel was booted, so none of this can be exercised.

  The sticky mark only withholds advance (it never permits a wrong one), so
  leaving it is the safe default. wj4 stays open for (1).

  Done later; see "The mmapped mark ends with the last VMA (`wj4`)" below.
  The first point did not hold: `hfs_mmap_file` (under `mmap_write_lock`)
  and the fault path (under `mmap_read_lock`) already take
  `session->lock` through `hfs_view_get`, so that order is not new; the
  final design takes no lock in `->open` or `->close` at all.

The series was regenerated with `export.py --task kn1` (0003:
`hfs_inode.c`; 0004: `hfs_view.c`). No candidate was rebuilt, booted or
admitted.

## Split view/lease functions and stop wake-ups (`5f4`)

Follow-ups from the 2f4 and 1h4 reviews (worktree `5f4`).

The comments on `hfs_lease_acquire_ex`, `hfs_lease_acquire_grant`,
`lease->unadopted` (`hfs_lease.h`) and the two mmap callers name one more
case of an error with `*out` set. `hfs_view_exchange` can copy a GRANTED into
the caller's response and then fail to keep it as the ticket's Current
(`-ENOMEM`; the ticket is then not terminal). `hfs_lease_acquire_grant`
already built that lease unadopted for release; only the comments missed it.

Functions split per the 50-line rule, without behaviour changes (same lock
order, error paths, unlocks and frees; the original control flow is kept
call for call):

| Before | After (lines) |
| --- | --- |
| `hfs_view_exchange` (174) | `hfs_view_exchange` (38), `hfs_view_round_query` (7), `hfs_view_exchange_bind` (39), `hfs_view_exchange_send` (34), `hfs_view_terminal_status` (8), `hfs_view_exchange_terminal` (35), `hfs_view_exchange_pending` (20), `hfs_view_exchange_poll` (22), `hfs_view_exchange_round` (33); state in `struct hfs_view_round` |
| `hfs_lease_acquire_ex` (49; 105 before ch4) | `hfs_lease_acquire_ex` (42), `hfs_lease_acquire_request` (19) |
| `hfs_mmap_bootstrap` (83) | `hfs_mmap_bootstrap` (38), `hfs_mmap_bootstrap_packet` (26), `hfs_mmap_bootstrap_bind` (41) |
| `hfs_view_retire_mode` (208, the 1h4 round-2 note) | `hfs_view_retire_mode` (38), `hfs_view_retire_families` (11), `hfs_view_retire_payload` (35), `hfs_view_retire_send` (14), `hfs_view_retire_verify` (24), `hfs_view_retire_busy` (14), `hfs_view_retire_take` (21), `hfs_view_retire_free` (20), `hfs_view_retire_advance` (27), `hfs_view_retire_family` (44); state in `struct hfs_retire_round` |

`view/run.py --pressure` keeps its ranges: the exchange helpers sit between
`struct hfs_grant_settle` and `hfs_lease_own`, and
`hfs_lease_acquire_request` between the `hfs_lease_acquire_ex` arguments and
`hfs_lease_acquire`, so both extractions compile them unchanged.

Stop wake-ups (patches 0003 and 0004):

- `hfs_view_reopen_wait` sleeps on `view->wait` until a REOPENED ACK, a
  refused view (`hfs_view_refused`: FENCED, or a closing or blocked hfs1.4
  session) or a failed transport. Only the ACK and the view's own stop and
  fence paths woke `view->wait`. A session block, a close or a failed
  transport is set by code that has no view, so the settle wait slept on to
  the exchange's 30 s deadline.
- `hfs_session_block` cannot take the view itself: it runs under
  `session->lock` (`hfs_view_retire_take`'s WARN path), and `hfs_view_get`
  takes that mutex.
- `struct hfs_session` gains `stop_wait`. Every write of `blocked`,
  `closing` or `transport_failed` is followed by `hfs_session_stop_wake`:
  `hfs_session_mark_blocked` (`hfs_session_block`, the silent
  `hfs_session_fence`, `hfs_mmap_fail`, the close/release sequence guards),
  `hfs_transport_failed` (all four transport sites), and explicit wakes in
  `hfs_mount_fail` and kill_sb. `wake_up_all` is safe under any lock but
  the queue's own.
- `hfs_view_watch_stops` adds a wait entry for the current task to
  `session->stop_wait` around the `wait_event_killable_timeout` on
  `view->wait`. A stop wakes the task; the `wait_event` loop re-checks its
  condition and returns. The entry is removed before the waiter returns.
  `hfs_view_retire_wait` and `hfs_view_enter_until` have the same stops in
  their conditions and now watch the queue too (the 1h4 section said a
  block did not wake the retire wait).
- Conditions checked: the reopen wait's ACK count is woken by
  `hfs_view_reopen_acked`; FENCED by the view's fence path on `view->wait`;
  blocked, closing and transport_failed by `stop_wait`. The settle look
  (`hfs_view_grant_look`) stops on exactly those (refused, then the poll
  halt), so a wake-up cannot spin: a block during teardown is still a
  refusal.

Tests (`view`, `view --pressure`, with and without `--sanitize`):

- `view/compat.h` counts wake-ups per queue and models watched queues
  (`add_wait_queue`). With `view_wait_wakes` set, a simulated sleep that
  no hook woke runs to its timeout, as in the kernel. Without it, each
  step re-checks the condition, as before.
- `xq_stop_wakes`: an admitted VIEW_ACQUIRE gets a GRANTED at fence 6
  while the mount is at 5 and parks in the settle wait. During the first
  sleep another path blocks the session through the actual
  `hfs_session_block` (compiled from `hfs_session.c` as
  `actual_hfs_session_block`, with `hfs_session_mark_blocked` and
  `hfs_session_stop_wake`). The wait ends after that one 10-jiffy step, and
  the GRANTED is handed out with `-EHOSTDOWN`, the ticket terminal, no block
  by the exchange and no watch left behind. A failed transport wakes it
  the same way. A silent write of `blocked` (no wake-up) sleeps to the
  30 s deadline, so the model catches a missing wake-up. A blocked session
  also wakes a parked `hfs_view_enter_until` (`-ESTALE`) and
  `hfs_view_retire_wait`.
- Mutants killed: a `hfs_view_watch_stops` that adds no entry fails
  `xq_stop_wake_case` (`jiffies-start==10`). A `hfs_session_block` that only
  writes `blocked` is refused by the new `stop_wake_guard`, which runs in
  both modes: every write of true to `->blocked`, `->closing` or
  `->transport_failed` in `fs/9p`, through any pointer name (review 1), must
  be followed by `hfs_session_stop_wake` within four lines. The retire
  round's own flag is therefore `host_blocked`.

Other harnesses that compile slices of the changed files follow the new
helpers:

- `transport` starts its slice at `hfs_transport_failed`, and a counting
  `hfs_session_stop_wake` fixture checks that every exchange that set
  `transport_failed` woke the queue.
- `mount_hello` compiles the actual `hfs_session_stop_wake` and
  `hfs_session_mark_blocked`. Its wait queues count wake-ups: every
  `hfs_session_block` (logged or not) and kill_sb wake `stop_wait`.
- `controlled_received` selects the new `hfs_session.c` helpers. Its
  `release_prepare.inc` prefix of `hfs_view_exchange` now ends before the
  first round (`if (ticket->admitted)`). It initializes `stop_wait` and has
  inert `add_wait_queue`/`remove_wait_queue`, since its waits poll.
- `controlled` compiles `hfs_transport_failed` (inside its
  `hfs_reply_scope` span) and gains an `hfs_session_stop_wake` fixture,
  which its `hfs_session_block` fixture also calls.

`hfs_view_query` (60 lines) and other long functions outside this task's
list are unchanged.

The series was regenerated with `export.py --task 5f4` (0003: `hfs.h`,
`hfs_session.c`, `hfs_file.c`; 0004: `hfs_lease.h`, `hfs_lease.c`,
`hfs_view.c`, `hfs_mmap.c`). No candidate was rebuilt, booted or admitted.

## fstat/fchmod/fchown/futimens through the open description (`s64`)

GETATTR and SETATTR carried only the PATH grant, and the host re-walks a
path grant's ancestry. So after a rename (by any client) or an unlink,
fstat, fchmod, fchown and futimens on the open file got ESTALE. The host
(157a132) accepts a second shape with the fd's DESCRIPTION grant. Patch 0003
now sends it, following
[docs/design/s64-fd-attr.md](../../../docs/design/s64-fd-attr.md):

- **Mount option `hfs_fdattr`** (`hfs_cache_option`, `session->fd_attr`).
  Without it the guest sends exactly the pre-s64 bytes. It is explicit
  configuration, not negotiation: an old forwarder or host refuses the
  described shape. A repeated option or a value (`hfs_fdattr=...`) is
  EINVAL before enroll. `hfs_show_options` prints `,hfs_fdattr` after
  `,cache=mmap`. A stock (non-hfs) 9p mount naming it is EINVAL
  (`v9fs_hfs_only_option` in `vfs_super.c`), where stock 9p would ignore
  it.
- **When the described form is used** (`hfs_getattr_once`,
  `hfs_setattr_attributes`): with ATTR_FILE and no ATTR_SIZE, the file's own
  description. With an unlinked inode (i_nlink 0), a borrowed description
  at once. Otherwise the path form, and after a host Stale (not a failed
  transport, not a blocked session) borrowed descriptions. Keys are
  canonical: `attributes`, `description`, `object`. TRUNCATE (ftruncate,
  r64) is unchanged.
- **Borrowing** (`hfs_args_listed_description`): a description of the same
  object from `session->descriptions`, with its cap copied under
  `session->lock`. `hfs_description_publish` now sets `description->cap`
  there for OPEN and CREATE, and `hfs_description_discard` unlinks there
  before it frees. Tokens already tried in this syscall are skipped, at
  most `HFS_FD_ATTR_TRIES` (8) per syscall. -EACCES or -ESTALE from a
  described call means a dead description (another process closed it), so
  the walk moves on. The fd caller's own description stays listed while it
  holds the file.
- **Owner refusals stay real** (`hfs_setattr_borrowed`): after a SETATTR
  -EACCES, a GETATTR through the same description (`HFS_ATTR_LAST`) tells
  a dead description from the host's owner rule. On an owner refusal,
  `hfs_setattr_refusal` reruns `setattr_prepare` on the fresh attributes
  (-EPERM for a non-owner chmod or chown, as on a local filesystem). For
  current times without write access it keeps the host's -EACCES.
- **End of the walk** (`hfs_fd_attr_result`): nothing left is the path
  form's -ESTALE (`-HFS_ENODESC`, kernel-internal 601). -EPROTO or -EINVAL
  on a minor-0/1 session clears `fd_attr` once (old peer, one rate-limited
  line). On a controlled session it is returned as it is.
- **Invariant** (comment on `hfs_d_revalidate`): the Stale fallback relies
  on no dentry outliving a walk.

Tests:

- `tests/setattr` adds `fdattr.inc`, the actual s64 helpers and
  `hfs_getattr_once`, and `fdattr_cases.inc`. `hfs_call` logs every CALL
  and takes scripted results. The design doc lists the cases. The mutants
  "never skip a tried token" and "fallback ignores
  transport_failed/blocked" both fail it.
- `tests/mount_hello` adds the `fdattr*` mount cases and
  `stock-fdattr-refused`.

The lab tooling (`tools/lab/retained9p`, bl4) sets `hfs_fdattr` only for a
candidate in `controller.py` `FD_ATTR`, whose guest, lib9p and host inputs
are all s64; that set is empty until such a candidate is admitted. No guest
run covers this yet.

The series was regenerated with `export.py --task s64` (0003: `vfs_super.c`,
`hfs.h`, `hfs_session.c`, `hfs_inode.c`, `hfs_file.c`). No candidate was
rebuilt, booted or admitted.

bl4 (comments only, 0003 `hfs_inode.c`): `hfs_args_listed_description` now
names `hfs_description_publish` (called by `hfs_description_bind` and
`hfs_create_inode`) as the code that sets `description->cap` under
`session->lock`. `hfs_fd_attr_result` records two accepted edges of the
direct nlink-0 path, which sends no path form first: on a minor-0/1
session a real host Invalid (-EINVAL) also clears `fd_attr` and the call
returns -ESTALE; and if the object's PATH grant is not live, every
described try gets -EACCES, the walk runs out and the call returns -ESTALE
where the path form would return -EACCES. Regenerated with `export.py
--task bl4`; a fresh `prepare.py` tree applied it with fuzz zero, `make -j2
fs/9p/ net/9p/` (`build.py --module-objects`) compiled and `tests/setattr
--sanitize` passed.

## `controlled_received --scenario both`: three scenarios fixed, timeout split (`bh4`)

Three scenarios had failed on main since mid-November, and `both` hit its
180 s Go timeout. After this change, 18 of the 19 stages pass; `effected`
still fails (see the end of this section). Each failure came from a host merge, or from timing,
rather than from a guest patch. The series is unchanged.

- SourceCorruption: z54 (merge `a20aca1`, commit `e968a64`) answers a read
  of a blocked cell with `fsapi.IO` instead of WouldBlock. The harness
  treated any read error other than WouldBlock as fatal (`IO`). It now
  answers `ERROR`. The consumer turns a FETCH that got EIO into the Rbridge
  ERROR (reason INVALID) that lib9p sends, so the actual guest returns
  `-EPROTO` at once (it used to wait out its `-ETIMEDOUT` deadline).
  Last passing first-parent commit: `8f2a860`.
- FundedDirty and RetainedResultPressure: 784 (merge `2843e1c`; its tests
  first compile again at `dc672e7`) scopes a clean READ release's recall to
  the releasing domain. Session 1's PAGE READ release no longer gives
  session 0, which holds the dirty page, an event (`PHASE STOPPED = -129`, no
  receipt). The scenario now releases session 0's EXCLUSIVE_DIRTY lease
  through the production `hfs_lease_release`; that recall stays all-domain.
  Last passing: `d5093ed`.
- ProviderProducer: lib9p ends one VIEW_WAIT after 1 s, and the release
  nested in that WAIT took 0.3-0.7 s under `-race`/ASan load. The test fails
  even at `ff866c5`, where it passed on 2026-11-09 on an idle host. By 784's
  rule (from the code; not run on its own), the nested release of session 1's
  lease could not produce session 0's event after that merge anyway. The
  nested release is now session 0's own lease. A WAIT that misses the window
  finishes its recall, releases the lease, runs `VIEW_RETIRE` and acquires
  a fresh lease, then retries, at most four attempts in all. Review 1 found
  that without the retirement the fourth ACQUIRE failed with `-ENOSPC`.
  The harness has no background retirement, so released tickets kept
  holding capacity. Up to three misses are now tolerated with the committed bound of
  four (six forced misses passed with the bound temporarily raised to eight). Session 1's
  recall runs afterwards and involves session 1 only. The retries alone were
  not enough: see `aq4` at the end of this file.
- `run.py --scenario both` runs one stage per scenario (19 stages that
  together select every test once), each under its own Go timeout. The
  default timeout is now 600 s; `cleanup` and `exit-cleanup` keep 900 s.
  It keeps going after a failed stage and names every failed scenario.

Still failing, and outside this change: `effected`
(`TestControlledReceivedActualEffectedGapRefusal`). The old `both` run
never reached it because of the timeout. It broke twice. z54 (`a20aca1`)
turned its read into a fatal `IO`; the harness now passes that read on as
ERROR. Then oc4+pc4 (merge `942614a`, guest patch) stopped non-exempt
polls on a blocked session. The lost CREATE reply retains and blocks the
session, so the test's plain QUERY of the effected claim halts with
`-EHOSTDOWN` (-112) at its first AGAIN. Evidence: it fails at `afe34fb`
(`IO`) and with -112 at `942614a` and at `157a132`; it last passed at
w54 (2026-11-09). Whether a blocked session may QUERY a retained,
non-exempt claim is a guest-protocol decision. The fix is either a
guest exemption or a different way for the test to observe the effect.
fl4 (below) took the second way.

## Abandon of stranded claims (`hh4`)

A blocked session keeps a claim the host left RESERVED/UNPREPARED (or
ALLOCATED and never called) retained, and the host keeps it charged: nothing
it sees proves the guest gave up. The host (33a7dfa) accepts ABANDON, a
session-bound list of claims the guest gives up on; patches 0002, 0003 and
0005 now send it, following
[docs/design/hh4-abandon.md](../../../docs/design/hh4-abandon.md) (its "As
built" notes list where the build differs from the specification):

- **Trigger** (`hfs_session_abandon_queue`): the first `hfs_session_block`
  of a minor >= 2 session that has its control queue queues
  `session->abandon_work` once (`HFS_ABANDON_QUEUED` in `block_reported`).
  Nothing is sent from `hfs_session_block` itself. kill_sb runs one more
  pass synchronously after `flush_workqueue(session->control)`, so a silent
  block and requests the worker missed are covered.
- **Pass** (`hfs_session_abandon`): batches of at most 64 eligible requests
  (allocated; not terminal, gap, abandoning, earmarked, control or held; no
  users and no exchange in flight), marked `abandoning` and copied under
  `session->lock`, sent as one reserved ABANDON each (`hfs_abandon_exchange`: one resend only for an
  uncertain failure). The closed reply is checked (`hfs_abandon_check`):
  verification null, one outcome per number in order, a proof exactly on
  ABANDONED. ABANDONED makes the request a gap, which `hfs_retire` retires
  through GAP_RESOLVE; KEPT, RETIRED_ID and UNKNOWN keep it retained.
- **Promise**: `hfs_request_run` sends its CALL and QUERYs through
  `hfs_control_request` (`hfs_control_flagged` with the request), which
  refuses an abandoning request at admission under `session->lock` and
  counts admitted exchanges in `request->exchanges`; the pass never lists a
  request with one in flight. `hfs_request_resolve_gap` refuses one the host
  kept.
- **Policy** (0002): ABANDON is exempt from the blocked-session halt, like
  GAP_RESOLVE (dh4). **0005**: it is cleanup for the controlled pre-send
  gate, because kill_sb sends it on a closing session.

Tests: `transport` (exempt; red first), `mount_hello`
(`session-block-abandon`, the kill_sb pass), `controlled` modes `abandon`,
`abandon-query` (a request listed at its QUERY's admission after its
admitted CALL ended: no QUERY; red first in review 1) and `abandon-old` (the
latter against the exporter without ABANDON, built
with `build.py --old-exporter`), and `controlled_received --scenario
abandon` (`TestControlledReceivedActualAbandon`; also a stage of `--scenario both`, which now has 20 stages). The design doc lists what
each case checks. `view/compat.h` stubs `hfs_session_abandon_queue` for the
actual `hfs_session_block` of `view --pressure`.

The series was regenerated with `export.py --task hh4` (0002:
`hfs_policy.[ch]`; 0003: `hfs.h`, `hfs_session.c`; 0005: `hfs_controlled.c`).
No candidate was rebuilt, booted or admitted.

## `effected` observes the CREATE on the host (`fl4`)

Since oc4+pc4 (merge `942614a`) the lost CREATE reply in
`TestControlledReceivedActualEffectedGapRefusal` blocks the session, and a
blocked session polls only exempt operations (DRAIN_WRITE, GAP_RESOLVE and
the gap QUERY, dh4). The guest rule stays. The test changes instead:

- It no longer QUERYs the effected claim from the guest (that halted with
  `-EHOSTDOWN`, -112). `requireHostCreateEffect` reads the claim from the
  host's real claim ledger (`Provider.Resolve` with the peer's scope) and
  requires TERMINAL with an OK result that carries capabilities. The lookup
  is read-only and sends no command. The host runs a CALL before it writes
  the reply the guest loses, so the effect is already there; a short
  bounded poll covers a ledger that is not TERMINAL yet.
- The exempt GAP_RESOLVE still reaches the host. The host refuses the
  effected claim (`ResolveOriginalGap`: a prepared claim is `Unavailable`)
  and publishes no response. Since z54 that cell reads as a definitive
  EIO, which the harness passes on as ERROR (bh4), so `RESOLVE_GAP` now
  fails with -EPROTO (-71) at once instead of waiting out -ETIMEDOUT
  (-110). `requireUnansweredGap` checks that GAP_RESOLVE was sent for
  exactly that claim, that none of its cells got a response, and that a
  native read error was answered. The guest keeps ownership as before
  (floor 0, 2 requests, 2 unknown candidates).

Red first: `--scenario effected` failed with `C6 RUN session0 1 QUERY =
-112 want0`. The series and the guest patches are unchanged.

Results (owned prepared tree, this host, another kernel build running):
`--scenario effected` passes (42.6 s). `--scenario both` (20 stages):
19 pass, including `effected` (50 s); `terminal-kernel80` failed once
with `REPLAY_CONTROL ... VIEW_ACQUIRE = -110` (an uncertain control
deadline under load) and passed when rerun alone (88 s). That test does
not touch the changed code; its flakiness is not investigated here (see
k84 below).

## The mmapped mark ends with the last VMA (`wj4`)

Since tj4, `hfs_mmap_file` marks an inode `view_mmapped` and the mark kept
the view non-cacheless (no xf4 advance) until the inode was evicted. One
exec or shared library mapped from the mount therefore withheld advance for
as long as its inode stayed cached. Now the mark is dropped once the inode
has no VMA left and its page cache is empty.

Design (patches 0003 `hfs.h`, `hfs_inode.c`; 0004 `hfs_view.[ch]`,
`hfs_mmap.c`):

- **VMA count.** `hfs_inode.view_vmas` (atomic) counts the VMAs that carry
  `hfs_mmap_ops`:
  - `hfs_view_mmap_inode` adds 1 under `view->lock`, in the critical
    section that sets the mark. `hfs_mmap_file` installs `hfs_mmap_ops`
    only after that succeeds, and a failure counts nothing.
  - The new `->open` (`hfs_mmap_open` -> `hfs_view_vma_open`) adds 1 for
    each copy of a live VMA: `dup_mmap` (fork), `__split_vma` and
    `copy_vma` (mremap).
  - The new `->close` (`hfs_mmap_close` -> `hfs_view_vma_close`) subtracts
    1 in `remove_vma` (munmap, exit, the old range of a mremap), on the
    failure paths of `__split_vma`, and in `copy_vma`'s `out_vma_link`
    (its `vma_link` failed). Each failure path balances that copy's own
    `->open`. In 6.1 `vma_close` calls it at most once per VMA.

  A copy always comes from a live VMA, so the only 0 -> 1 step is
  `hfs_view_mmap_inode`, under `view->lock`.
- **VMA lifecycle (6.1.190 as pinned).** With `->close` set,
  `is_mergeable_vma` refuses these VMAs, so `vma_merge` and
  `__mmap_region`'s `vma_expand` never free or grow one without
  `->open`/`->close`. mremap's in-place growth uses `vma_adjust` when
  `->close` is set (no new VMA). `__mmap_region` has no failure path after
  a successful `->mmap`. Its post-`->mmap` re-merge (taken because
  `hfs_mmap_file` sets `VM_NOHUGEPAGE`) would free the new VMA without
  `->close`, but it needs a mergeable neighbour of the same `struct file`,
  i.e. another hfs VMA, which is refused. If such a path were ever taken,
  the count would only stay high and the mark would stay (the safe side).
  A negative count (a pairing bug) warns and never reads as 0.
- **Unmarking.** `hfs_view_cacheless_locked` (the capture hint and the
  advance re-check, both under `view->lock`) first checks every other term.
  Only if they are all clean and `nr_mmapped` is set does it walk
  `view->mmapped` (the marked inodes, `view_mmap_list`; not all of
  `view->mappings`, up to 4096) with `hfs_view_unmark_idle_locked`. That
  drops each mark whose inode has `view_vmas == 0` (acquire, paired with
  the release decrement in `->close`) and `i_mapping->nrpages == 0`.
  The drop and the adoption's re-check and switch share one critical
  section.
- **Pages after munmap.** A page left in the page cache keeps the mark until
  it leaves (truncate, reclaim, a recall), even when no `hfs_cache_page`
  counts it any more (`hfs_cache_invalidate` detaches the entry before
  the folio leaves the mapping). The tj4 argument that a never-mmapped
  inode is cacheless rests on its page cache being empty: no generic path
  (`read_folio`, readahead, splice, `copy_file_range`, `direct_IO`) fills
  it, and the only insertion is the `hfs_mmap_ops` fault, which needs a
  VMA. An unmarked inode must look exactly like that. Eviction still clears
  the mark, as before (`hfs_view_unregister_inode`).
- **Racing mmap.** A new VMA comes only from `hfs_view_mmap_inode`, which
  re-marks the inode under `view->lock`. Either the unmarking sees the new
  count and keeps the mark, or the mmap comes after the drop (and after any
  adoption in that critical section) and marks the inode again, its faults
  stamped with the new revision. A fault cannot outlive its VMA's
  `->close`: munmap detaches the VMA under `mmap_write_lock`, which
  excludes the fault's `mmap_read_lock` (no per-VMA locks in 6.1).
- **Lock order.** `->open` and `->close` take no lock (atomics only), so
  no `mmap_lock -> session->lock` or `mmap_lock -> view->lock` order is
  added. The kn1 deferral note called that order new, but it already
  exists: `hfs_mmap_file` (under `mmap_write_lock`) and
  `hfs_mmap_fault`/`hfs_mmap_mkwrite` (under `mmap_read_lock`) take
  `session->lock` through `hfs_view_get`. The walk runs under the
  `view->lock` spinlock with interrupts off and reads only atomics and
  `nrpages` (no `i_pages` lock), at most `nr_mmapped` entries, and only
  when the view is otherwise cacheless.

Tests:

- `view/test.c`:
  - `advance_unmark_checks`, one helper per scenario:
    - `unmark_last_close`: the last `->close` with no page drops the mark
      at the next cacheless test; the still registered inode keeps the
      view cacheless, and advance is adopted.
    - `unmark_second_vma`: a second VMA (`->open`: fork, split, mremap)
      keeps the mark until it closes too; the mmap after the earlier drop
      marks the inode again.
    - `unmark_page_left`: a page left after munmap (`nrpages = 1`) keeps
      it until `nrpages` is 0.
    - `unmark_two_inodes`: of two marked inodes only the idle one is
      dropped, and eviction of a marked inode clears it.
  - `advance_unmark_race`: a mapper thread runs 2000 mmap/`->open`/
    `->close` rounds, checking under `view->lock` that its mark is set and
    `view->revision` did not move while its VMA lived. Meanwhile the main
    thread captures and adopts advances whenever the hint is cacheless; a
    development run adopted 32177 of 169396 attempts mid-race. Once the
    mapper is done the view must adopt.
  - `advance_mapping_checks` closes its VMAs before the eviction.
- `view --pressure` (`retry_advance_never`): the mark withholds advance
  while the VMA lives; the VMA closes before the eviction.
- `view/run.py` `mmap_vma_count_guard` (both modes): `hfs_mmap_ops` has
  `.open = hfs_mmap_open` and `.close = hfs_mmap_close`, which pass
  `file_inode(vma->vm_file)` to `hfs_view_vma_open`/`close`, and nothing
  else in `fs/9p` calls those. `compat.h` gains `nrpages`, `atomic_t` with
  the kernel's orderings and the new `hfs_inode` members;
  `list_for_each_entry_safe` moved there from `pressure/compat_extra.h`.
- Red first: main's source makes the guard refuse (no `.open`), and
  `test.c` cannot build (no `hfs_view_vma_open`/`close`).
- Mutants, each killed by `view` or `view --pressure`:
  - the walk never drops a mark (the old sticky behaviour);
  - pages are ignored;
  - VMAs are ignored;
  - `->open` does not count;
  - `hfs_view_mmap_inode` does not count (the underflow warning);
  - the count is taken after `view->lock` is released (the race test);
  - the unmark does not leave `view->mmapped`;
  - `hfs_mmap_ops` without `.close` (the guard).

Not exercised: no guest kernel was booted, so the VMA lifecycle (fork,
split, mremap, exit, reclaim of a leftover page) ran only as the harness
model above, against the 6.1.190 source reading described here. On a
fresh `prepare.py` tree of the exported series (fuzz zero), `fs/9p/` and
`net/9p/` build with 0 warnings with `CONFIG_9P_FS_HOMELABFS_CONTROLLED`
on and off, `build.py --module-objects` passes, and view and view
--pressure (sanitized and plain), mount_hello, transport, policy, cursor,
tag, capture, codec, requests, setattr, reclaim, root, huge, dirty, mapped
and `tests/controlled` (10 PASS) pass. controlled_received was not run. The
series was regenerated with `export.py --task wj4` (0003: `hfs.h`,
`hfs_inode.c`; 0004: `hfs_view.[ch]`, `hfs_mmap.c`). No candidate was
rebuilt, booted or admitted.

## `terminal-kernel80` re-recorded; its fill deadline (`k84`)

The kernel80 evidence in `evidence/614` and `evidence/814` predates q64
(VIEW_QUERY control fillers). `evidence/k84` re-records it on the current
harness (after q64, bh4, hh4, fl4), from an owned `prepare.py` tree.

The fl4 `-110` was a harness deadline. The single-threaded consumer issues
replays 2..80 nested in the first `REPLAY_CONTROL`'s scheduling yield, so
all 80 ran inside that request's 30 s `hfs_transport` deadline, which the
fixture's `jiffies` takes from the wall clock. That used 18.8 s at load 4.
With a temporary 400 ms delay per nested replay the test failed with the
fl4 signature (`uncertain control result on VIEW_ACQUIRE (-110)`). The test
now brackets the fill with `CLOCK_HOLD`/`CLOCK_RELEASE`, a declared
substitution that freezes the consumer's `jiffies` for the fill only (a
kernel would run the requests on separate threads), and logs the fill's
real wall time. With the delay it then passes (53 s fill). No product code
or patch series changed.

Results (`--scenario terminal-kernel80`, one run at a time, another worker
building a kernel): three final runs pass in 113.8 s, 136.5 s and 92.7 s;
their fills took 32.7 s, 42.4 s and 34.2 s of wall time, so each would
have failed under the old deadline. `--scenario allocate` passes (49.0 s)
with the changed `compat.h`. `both` was not rerun. ml4 (below) replaced
the hold.

## Nested fill time charged per request (`ml4`)

k84's `CLOCK_HOLD` froze `jiffies` for the whole kernel80 fill, so it also
froze every other bounded wait during it: each nested request's own 30 s
deadline, `wait_event_timeout` and the rest. A real stall in the fill
became a 600 s go test timeout instead of a clear error. The
controlled_received `compat.h` now takes `jiffies` as `CLOCK_MONOTONIC`
minus a nested-time offset. Between the consumer's `CLOCK_SPLIT_BEGIN` and
`CLOCK_SPLIT_END`, the scheduling-yield loop adds each nested command's
real service time to that offset once the command returns. The yielding
request's clock then resumes where it stood, and each nested request is
charged only its own time. Every deadline stays live. The trade-off is that
a stamp a nested request leaves in shared state (`retire_after`,
`pressure_after`) can lie up to its service time in the yielding request's
future. The series compares those stamps with signed
`time_before`/`time_after_eq`, so this only delays a rate-limited kick.
Outside the split the offset is 0.

Main at 3a86ab9 no longer compiled the consumer, because wj4 added
`view_vmas` atomics and `address_space.nrpages` to `hfs_view.c` but only
updated `tests/view/compat.h`. ml4 adds the same shims to controlled_received.

Proof (owned `prepare.py` tree, one run at a time; temporary test changes
not committed; `evidence/ml4`):

* Forced stall (native responses held after the 80th replay). With
  `CLOCK_HOLD` the test hung until `panic: test timed out after 10m0s`
  (603 s). With the split it fails in 84.6 s with
  `REPLAY_CONTROL ... VIEW_RELEASE = -110` (`uncertain control result on
  VIEW_RELEASE (-110)`), which names the stalled request.
* k84's 400 ms delay per nested replay passes with a 43.7 s fill. Without
  the hold or the split, k84's run with the same delay failed with `-110`.
* Final runs: `terminal-kernel80` passes twice (55.1 s and 42.5 s; fills
  18.3 s and 12.7 s), and `--scenario allocate` passes (36.7 s). `both` was
  not rerun.

`evidence/k84` now also records `error`, `peakdisk` (null, because run.py
does not record it) and `source_changes` per run, plus the committed
`allocate-1` receipt.

## Retire across mounts before failing on a completion package (`6m4`)

zq3-r21 R21-1 ([run record](../../../docs/lab/results/20261126-zq3-r21/README.md#r21-1-t1s-fchmod-of-a-second-file-fails-enospc-and-both-sessions-block-with--28))
blocked both sessions with a local `-28`. The controlled provider's ordinary
byte partition (512 MiB) is global across mounts, and it held 9 retained m0
requests and 7 unretired m0 VIEW_ACQUIRE tickets.

- **What each owner holds.**
  - A request holds its 4 MiB transport reservation and its completion
    package (about 30.9 MiB, `hfs_completion_capacity(false, HFS_BODY_MAX)`)
    until `hfs_retire` frees it.
  - A ticket holds 1 MiB plus a view package of about 24.5 MiB.
- **Bug 1: the package was never covered.** `hfs_call_reserve` retired and
  retried only when the reservation failed. The package came later, from
  `hfs_completion_new` in `hfs_call_prepare`, with no retirement.
  `hfs_view_ticket_prepare` never retired at all.
- **Bug 2: retirement was per session.** Even with a retirement, it only
  touched the caller's session. m1, which had nothing to retire, failed
  while m0's retirable requests held the bytes. m0 retires only under its
  own allocation pressure or in recall cleanup, and no recall ran.

The fix spans patch 0003 (`hfs.h`, `hfs_session.c`) and patch 0004
(`hfs_lease.c`):

- **`hfs_call_reserve`** takes the reservation and the package as one
  attempt. A failed attempt keeps neither. On ENOSPC/EAGAIN it runs
  `hfs_retire_shared` and retries once. `hfs_call_prepare` now only fills
  the buffers.
- **`hfs_view_ticket_prepare`** works the same way through
  `hfs_view_ticket_charge`: reservation, family credit and view package.
- **`hfs_retire_shared`** retires the caller's session, then every other
  session of the same provider on `hfs_sessions`:
  - each other session is pinned (`session->budget_users`, taken under
    `hfs_sessions_lock`) and retired with no lock held;
  - `v9fs_hfs_kill_super` and `hfs_mount_fail` wait on `hfs_budget_wait`
    for the pins to drop after unlisting, before a session can be retained
    or freed;
  - `hfs_retire` takes only the retired session's own retirement mutex and
    lock, so there is no cross-session lock order;
  - closing sessions are skipped.
- **When one retry is enough:** a retirement returns complete packages, but
  only for its own byte lane. A control-lane retirement returns no ordinary
  bytes, or the reverse. When nothing on the caller's lane is retirable
  anywhere, the retry fails cleanly with ENOSPC and there is no wait.

Regression: controlled_received `--scenario package`, with consumer
`PACKAGE_REQUEST` and `PACKAGE_TICKET`, both feature sets. Each call runs
with only the reservation plus 1 MiB of ordinary bytes free, and lists both
fixture sessions as mounts are listed.
- `TestControlledReceivedActualPackageRetirement`:
  - session 1, with nothing of its own, calls GETATTR while session 0 holds
    retirable ROOT/CREATE: success after exactly one RETIRE (session 0's);
  - with nothing retirable anywhere: ENOSPC, no native bytes;
  - the same, with the caller's own retirable GETATTR.
- `TestControlledReceivedActualTicketPackageRetirement` runs the same cases
  for one VIEW_ACQUIRE ticket.

Proof:
- **Red first:**
  - on the unchanged series, the first single-session request case failed
    with `C6 PACKAGE_REQUEST session0 ... = -28 want0`;
  - on the first 6m4 commit (`e3fcd13`), the cross-session cases failed with
    `C6 PACKAGE_REQUEST session1 ... = -28 want0` and
    `C6 PACKAGE_TICKET session1 = -28 want0`, for both feature sets.
- **Green:** `package` passes (185 s for the two tests).
- **Other harnesses:** `tests/controlled`, `setattr`, `requests`,
  `mount_hello`, `capture`, `view`, `dirty`, `reclaim`, `root` and
  `transport` pass. Shims were added for `hfs_retire_shared`,
  `budget_users` and `hfs_budget_wait` in `controlled`, `mount_hello` and
  `capture`.
- **Not run:**
  - the guest kernel compile (the r22 candidate build does it);
  - `controlled_provider`, `mapped`.

`im4` later repaired `controlled_provider` (it had not compiled since hh4:
`abandon_work` incomplete, and since 6m4: `atomic_t` unknown) in its own
`compat.h`/`build.py` only; it passes on the 6m4 series.

Not covered: unretired view tickets are still offered for retirement only
from recall cleanup and BLOCKED re-sends. While no recall runs (xf4
advances, vj4 self admissions), they stay charged until a retirement path
reaches them.

## A refused VIEW_RETIRE is answered BLOCKED (`km4`)

In zq3-r22 R22-1 ([run record](../../../docs/lab/results/20261126-zq3-r22/README.md#r22-1-t1s-create-of-group-tail-fails-enospc-after-33-s-and-both-sessions-block)),
T1's `create(group-tail)` returned ENOSPC after 33 s, and m0 blocked on
`uncertain control result on VIEW_RETIRE (-110)`. The owner snapshots
prove the following sequence:

- **The VIEW_RETIRE was access child 1's.** m0's cleanup worker sent it at
  the end of child 1's lease cleanup (`hfs_mmap.c`: `hfs_retire`, then
  `hfs_view_retire`). 6m4's `hfs_retire_shared` sends no VIEW_RETIRE.
- **The controller had no reason to refuse it.** Child 1's family had
  tickets 1-5 GRANTED with matching ids, child 1 held no active lease and
  no recall ran.
- **The physical check refused it without an answer.** The runtime
  `Facts.CheckPhysical` (`factsLedger.checkRetire`) refuses any retirement
  while any lease of the scope is active. Child 2's two observation leases
  and the T1 process's were active. The refusal was a bare `WouldBlock`,
  which the host transport retries in its pending ring and never answers.
  Both owner snapshots still show the cell `executing`.
- **The guest waited out its 30 s bound.** It fetched AGAIN (`exporter
  ERROR -`) until the bound expired, and then blocked m0.
- **The cleanup worker deadlocked itself.** The leases that kept the
  retirement refused could only be released by the same single-threaded
  cleanup worker that was waiting.
- **The CREATE waited on the same exchange.** Its charge failed ENOSPC, and
  6m4's retry called `hfs_retire(m0)`, which waited for
  `session->retirement`. `hfs_view_retire` holds that mutex for its whole
  round. Once the VIEW_RETIRE timed out, the session was
  `transport_failed`, so the RETIRE that followed failed at once and the
  CREATE kept its ENOSPC.

The fix is in the host daemon (`internal/viewcontrol/retirement.go`,
`internal/controlledruntime/facts.go`):

- `checkRetire` returns `viewcontrol.ErrRetirementHeld`, which still wraps
  `fsapi.WouldBlock`.
- `Controller.retire` answers it `BLOCKED` at the unchanged floor, exactly
  `retirementReply`'s fallback, so `CheckResponse` accepts it.
- The guest already handles a BLOCKED VIEW_RETIRE: it records
  `view->retire_blocked` and offers the range again later (re4). Its
  cleanup worker moves on, so it can release the leases that blocked the
  retirement.
- The domain-wide rule itself is unchanged.

The guest change is the log line only, in patch 0003 (`hfs_session.c`).
`hfs_retire_shared` now logs every round with `pr_info_ratelimited`, so the
next run shows whether 6m4's retire-and-retry ran and what it freed:

```text
9p-hfs: session <uuid> retired under charge pressure: own retire <errno> freed <n> requests, <k> of <m> other sessions freed <n>; retrying the charge once
```

If nothing was freed, the line ends with `nothing freed, the charge fails`
instead. The counts compare `nr_requests` before and after each
`hfs_retire` (`hfs_retire_counted`). View tickets are not retired on this
path. The series was regenerated with `export.py --task km4` (0003 only).

Tests:

- **Host, red first:** the recall-model test
  `TestZQ3ChildRetireBesideHeldObservation` (`internal/controlledruntime`,
  the assembled runtime with the real Facts) runs a holder's observation
  lease while child 1's cleanup retires.
  - Before the fix it failed with `m0 access child 1 cleanup VIEW_RETIRE
    NO_REPLY after 30s`.
  - Now the VIEW_RETIREs answer BLOCKED. After the holder's release, the
    next cleanup retires child 1's acquisition family (floor 1).
  - `TestFactsRetireStaysDomainWide` checks `ErrRetirementHeld` for an
    active lease and for an open reservation, and that the check passes
    once neither remains.
- **Guest, red first:** controlled_received `package` failed on the 6m4
  series with `missing retire-and-retry log line`. It now passes, and the
  line carries the exact counts.
  - The consumer's stderr is copied asynchronously, so the check waits up
    to 10 s for the line. The first `both` run failed `package` without
    that wait.
- **Other harnesses on the km4 series:**
  - a fresh `prepare.py` tree applies it with fuzz zero, and `fs/9p/` and
    `net/9p/` compile without warnings (`build.py --module-objects`);
  - `tests/controlled` and `controlled_provider` pass;
  - controlled_received `--scenario both` passes every stage.

Not covered:

- `hfs_retire` still retires only the oldest run of claims with one set of
  credentials per round. In r22 that was claims 40-41 of 40-46.
- `hfs_retire_shared` does not offer view tickets.
- A family stays charged while another process of the mount holds a lease.
  The guest offers it again only through re4's kicks and the next cleanup
  packet.
- Which lane the r22 CREATE lacked is not recorded.
- The r23 candidate needs the daemon rebuilt for the fix, and the guest
  kernel for the log line. The exporter is unchanged.

## A round that waited for a concurrent retirement retries (`9n4`)

In zq3-r23 R23-1 ([run record](../../../docs/lab/results/20261127-zq3-r23/README.md#r23-1-the-1024-group-access-childs-open-of-group-tail-fails-enospc)),
T1's 1024-group access child failed with ENOSPC. The guest log showed two
km4 rounds on m0, 62 µs apart:

```text
[166.546877] ... own retire 0 freed 5 requests, 0 of 1 other sessions freed 0; retrying the charge once
[166.546939] ... own retire -11 freed 4 requests, 0 of 1 other sessions freed 0; nothing freed, the charge fails
```

**The cause, from the evidence and the code:**

- **`hfs_retire` never returns `-EAGAIN` for a busy mutex.** It takes
  `session->retirement` with a blocking `mutex_lock`. Its `-EAGAIN` means
  "nothing retirable": no request, a first request that is held, borrowed,
  unadopted or not yet terminal, or a BLOCKED answer. An `-EAGAIN` round
  frees no request.
- **So `freed 4` next to `-11` comes from the other round.**
  `hfs_retire_counted` reads `nr_requests` before it calls `hfs_retire`.
  The second round read 5+ requests, waited on the mutex while the first
  round retired 5, and then found nothing left. The count shows the first
  round's 5 frees, less one request admitted meanwhile.
- **The second charge failed although its bytes had just come back.**
  `hfs_retire_shared` returned the second round's own `-EAGAIN`, because
  m1 had nothing to retire either. So the charge failed with ENOSPC instead
  of retrying.
- **The failing round was the child's own charge.** The record's clock
  caveat is settled by the guest `dmesg`. At 15.37 s, `sched_clock:
  Marking unstable (15327372088, 46573846)<-(15378514205, -4569135)` was
  logged. From then on, the printk clock is `CLOCK_MONOTONIC` + 46.57 ms
  (`__gtod_offset`). So the pair ran at monotonic 166.5003 s, 1.3 ms before
  the parent recorded the child's exit (166.5016 s). Both lines are in
  the log: the rate limit (10 lines per 5 s per call site) dropped nothing
  in a run with three lines. The other round was a concurrent charge on m0
  (not identifiable from the evidence; the parent was blocked in the child
  wait, so most likely a cleanup worker call).
- **Which lane ran short cannot be determined from r23's data.** The km4
  line named no lane. The guest's sysfs snapshot (`admission_v1`) and the
  host OBSERVE carry no guest byte counters, so the guest budget usage at
  the failure cannot be recorded from existing data either. The child's
  open is an ordinary call. The admitted tuples also charge cleanup calls
  to ordinary bytes (`hfs_call_control_bytes`). So the ordinary lane most
  likely ran short, but the log does not prove it. From the next run on,
  the line records the lane's usage (below).

**The fix** (patch 0003 `hfs.h`, `hfs_session.c`; patch 0004
`hfs_lease.c`; patch 0005 `hfs_controlled.h`, `hfs_controlled.c`):

- `hfs_retire` advances a global retirement generation
  (`hfs_retired_rounds`) after each round that freed requests. An
  `smp_mb__before_atomic()` orders every unreserve before the increment,
  because the unlocks before it are release-only.
- `hfs_call_reserve` and `hfs_view_ticket_charge` read it
  (`hfs_retire_generation`) before their first attempt. They pass it to
  `hfs_retire_shared(session, control, since)`.
- `hfs_retire_shared` returns 0 when nothing retired in its own round but
  the generation has moved since `since`. In that case another round freed
  requests after the caller's attempt failed. The caller still retries only
  once, so a charge with nothing freed anywhere still fails cleanly with
  ENOSPC.
- The wait is unchanged. It is `hfs_retire`'s wait for the mutex, bounded
  by the holder's exchange.
- The km4 line names the charge's lane. With the controlled provider it
  also records that lane's usage when the outcome is decided
  (`hfs_controlled_lane_usage`, a snapshot under `hfs_controlled_lock`).
  It shows the bytes used (control: including the permanent control base,
  as `hfs_controlled_reserve_owned` compares them) of the lane's byte
  limit, and the reservation slots used of the lane's slot half. Slots at
  their limit with bytes to spare mean a slot shortage. Otherwise the bytes
  ran short. The line also has a third outcome for a round that waited out
  a concurrent round:

```text
9p-hfs: session <uuid> retired under charge pressure: own retire <errno> freed <n> requests, <k> of <m> other sessions freed <n>, <ordinary|control> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; <outcome>
```

Without a controlled mount (no lane counters) the usage is left out:
`…, <lane> lane; <outcome>`.

The outcome is one of three:
- `retrying the charge once`;
- `a concurrent round freed requests, retrying the charge once` (busy,
  waited);
- `nothing freed, the charge fails`.

The series was regenerated with `export.py --task 9n4` (0003 and 0004; the
review round's lane usage also 0005).

**Tests:**

- **Guest, red first:** controlled_received `package` now also runs
  `TestControlledReceivedActualBusyRetirementRetry`. The consumer's new
  `PACKAGE_REQUEST_BUSY` works at the mutex primitive boundary
  (`primitive_mutex_lock`, `compat.h`). When the caller's own round locks
  its retirement mutex, the consumer starts a thread that runs the actual
  `hfs_retire` on the same session. Once that thread holds the mutex, the
  caller waits for the whole round, as r23's second round did.
  - On the km4 series, both feature sets failed with r23's exact line
    `own retire -11 freed 2 requests, 0 of 1 other sessions freed 0;
    nothing freed, the charge fails` and `-28`.
  - Now the call succeeds after exactly one RETIRE (the concurrent round's).
    The line ends `ordinary lane; a concurrent round freed requests,
    retrying the charge once`.
  - **Negative:** when the concurrent round has nothing to retire, the call
    still refuses with ENOSPC and no native bytes. Its line ends `nothing
    freed, the charge fails`.
  - Every log check (`loggedUsage`) matches the exact text around the
    lane and its usage. For a refusal, the lane must have had less free
    than either completion package (24 MiB) with slots to spare, so the
    bytes ran short. For a retry, it must have had at least that much free.
  - **Control lane:** `TicketPackageRetirement` ends with a control ticket
    (`PACKAGE_TICKET … control`, with pressure on the control bytes) while
    nothing is retirable. It is refused with ENOSPC, and its line names the
    `control lane used … of … bytes`.
- **`requests`:** the generation does not move for any failing
  `hfs_retire` round (held, denied, wrong floor, BLOCKED, gap), and it moves
  by one for the successful round.
- **guest.py (`tools/lab/retained9p`):**
  - a child action names each syscall step (`child_step`), and a failure's
    child reply carries `"syscall"`: `open`, `read` or `close` for
    `read_child`, and `null` before any step;
  - the group-access refusals end with `(child <syscall> errno <n>)`;
  - covered by `ChildSyscallNamingTests` (`test_guest_alarm.py`, real
    forks).
- **Other harnesses on the 9n4 series:**
  - a fresh `prepare.py` tree applies it with fuzz zero, and `fs/9p/` and
    `net/9p/` compile without warnings (`build.py --module-objects`);
  - `tests/controlled`, `controlled_provider`, `requests`, `capture`,
    `mount_hello`, `view` and `setattr` pass;
  - controlled_received `--scenario both` passes every stage;
  - the `tools/lab/retained9p` suite passes (445 tests).

Not covered:

- Only `hfs_retire` advances the generation. View-ticket retirement
  (`hfs_view_retire`) and the hh4 abandon also return bytes but do not
  count.
- The generation is global, so another session's or the other lane's
  round, which returned none of the caller's bytes, also earns the one
  retry. That retry is spurious but bounded: it fails with ENOSPC as
  before.
- The usage line counts the provider's reservation slots and lane bytes.
  It does not count a completion package's own slots
  (`HFS_COMPLETION_SLOTS`), and it is logged only when the retire path
  runs (rate-limited), not for every ENOSPC.
- The r24 candidate needs the guest kernel rebuilt. The daemon and the
  exporter are unchanged. guest.py ships with the tools.

## Release tickets charged before the grant, view tickets retired under charge pressure (`gn4`)

In zq3-r24 R24-1 ([run record](../../../docs/lab/results/20261127-zq3-r24/README.md#r24-1-r23-1-again-the-1024-group-childs-open-fails-enospc-while-the-control-lane-is-98-full-9n4s-retry-path-never-fires)),
T1's 1024-group access child 3 failed its `open` of `group-tail` with
ENOSPC again. m0 logged one km4 line: `own retire 0 freed 1 requests, 0 of
1 other sessions freed 0, control lane used 526456646 of 536870912 bytes,
368 of 512 slots; retrying the charge once`. The retry failed and logged
nothing. At the failure OBSERVE the host's view controller held 8 leases
and 22 tickets (zq3-r23: 0 and 0).

**The cause, from the controller ledger in `credentials-owner-live.tar`
(decoded with bbolt, read-only) and the code:**

- **Requests cannot free control bytes.** In both controlled tuples every
  `hfs_call` request is charged to the ordinary lane, cleanup calls
  included (`hfs_call_control_bytes`). The control lane holds the permanent
  control base, each mount's progress packages, and the control view
  tickets: every lease's VIEW_RELEASE ticket (prepared with `control`) with
  its view completion package. A numbered ticket keeps that whole charge
  until a VIEW_RETIRE moves its family's floor past it
  (`hfs_view_retire_free`). One release ticket's charge, measured in the
  controlled_received harness, is 26,786,357 bytes (25.5 MiB). So the one
  request the round freed returned ordinary bytes only, and the retry had
  to fail. 6m4 and km4 already listed that `hfs_retire_shared` offers no
  view tickets.
- **What filled m0's control lane.** All 22 host tickets were m0's: 13
  released but unretired VIEW_RELEASE tickets (child 1's family 1-5, child
  2's 1-3, the T1 process's 16-19, child 3's 1) and 9 GRANTED VIEW_ACQUIRE
  tickets (ordinary lane). No VIEW_RETIRE could succeed after the failure
  (next item), so this is the state at the failure. The 13 release tickets
  are about 348 MB, two thirds of the 512 MiB lane. The rest (about 178
  MB) is the permanent base and the two mounts' preowned packages; it was
  not decoded byte by byte.
- **Which charge failed.** Child 3 (1024 groups) had VIEW_ACQUIRE 1 and 2,
  both GRANTED the same lease `c5110c37…` at revision 1. A re-grant of a
  released lineage gets a new revision and id (child 2's lineage went to
  revision 2), so the second acquisition shared the lease that the first
  still held. The lease is still Active with a release credit but no
  release ticket: its second holder never sent a VIEW_RELEASE. That is
  `hfs_lease_own`, which charged the lease's control release ticket after
  the GRANTED. The charge failed ENOSPC, `hfs_lease_acquire_grant` freed
  the lease locally, and nothing could release it on the host again.
- **Why the host kept 22 tickets and 8 leases.** `factsLedger.checkRetire`
  refused every VIEW_RETIRE of a session while any lease of it was active
  (km4's domain-wide rule, answered BLOCKED). The stranded lease kept that
  refusal for the rest of the session. The 7 inactive leases stay as long
  as their release tickets are unretired.
- **Why the released tickets had piled up before.** The guest offers
  VIEW_RETIRE only from lease cleanup, recall cleanup and re4's BLOCKED
  re-sends, and the same domain-wide rule refused it whenever another T1
  process held an observation lease. The T1 process's release family had
  reached floor 15 of 19.
- **A guest-only fix would not have been enough.** At the failing charge
  child 3 itself held lease `c5110c37…` (the first holder). Under the
  domain-wide rule a VIEW_RETIRE from the charge path is BLOCKED, so the
  12 released tickets of the other three credential sets (about 321 MB)
  stayed charged.

**The fix:**

- **Host** (`internal/controlledruntime/facts.go`,
  `internal/viewcontrol/retirement.go`; the daemon must be rebuilt):
  - `checkRetire` refuses for an active lease only when it carries the
    retiring family's own credentials (`viewcontrol.CredentialDigest`).
    That is the rule the controller's own `retirementBlocked` applies:
    those are the only tickets a holder may still use. An open dirty
    reservation still refuses domain-wide.
  - This is the `checkRetire` half of ue4. ue4's other half, retirement
    during a recall, is not part of gn4: r24 ran no recall, and the
    controller's recall clause is unchanged.
- **Guest** (patch 0003 `hfs.h`, `hfs_session.c`; patch 0004
  `hfs_lease.c`):
  - `hfs_lease_acquire_ex` prepares the release ticket before it sends
    the VIEW_ACQUIRE. `hfs_lease_own` takes it over (`want->release`). A
    full control lane now refuses the acquisition ENOSPC before any host
    lease exists. An unused release ticket is unnumbered and is put
    locally.
  - `hfs_retire_shared` runs `hfs_view_retire` on the caller's session
    after its own `hfs_retire`. A round that advanced a family floor
    counts as progress, so the charge gets its one retry. The wait is the
    retirement mutex, as for `hfs_retire`, bounded by the holder's
    exchange. The VIEW_RETIRE itself is funded by the preowned retirement
    package, so it needs no new control charge.
  - An `hfs_view_retire` round that advanced a floor also advances 9n4's
    generation (`hfs_retire_generation_advance`, which `hfs_retire` now
    calls too).
  - Logging. The round line has the view retirement's errno, and a retry
    that fails again has a line of its own:

```text
9p-hfs: session <uuid> retired under charge pressure: own retire <errno> freed <n> requests, view retire <errno>, <k> of <m> other sessions freed <n>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; <outcome>
9p-hfs: session <uuid> charge still failed after the retry: error <errno>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; the charge fails
```

  `view retire 0` means some family's floor advanced; -11 means nothing
  was retirable or every VIEW_RETIRE was BLOCKED. The series was
  regenerated with `export.py --task gn4` (0003 and 0004).

**Tests:**

- **Host, red first:** `TestZQ3ChildRetireBesideHeldObservation`
  (recall model, assembled runtime). Child 1's families now retire at once
  beside another process's active lease, and the holder's own families
  only after its release. On the km4 rule it failed with `m0 access child
  1 cleanup VIEW_RETIRE answered BLOCKED, want RETIRED`.
  `TestFactsRetireIsPerCredentials` (replaced by hp4's
  `TestFactsRetireIsPerTicket`) replaces
  `TestFactsRetireStaysDomainWide`. It covers an active lease of other
  credentials (passes), of the same credentials (held), of the same
  credentials in another domain (passes), an open reservation (held),
  none left (passes) and an undecodable request (refused).
- **Guest, red first:** controlled_received `package`, both feature
  sets unless noted.
  - `TestControlledReceivedActualControlLaneRetirement` (mapped). On the
    9n4 series it failed with `C6 PACKAGE_TICKET session0 control = -28
    want0` while a released release ticket was retirable (`own retire
    -11 freed 0 requests, …; nothing freed, the charge fails`).
  - `TicketPackageRetirement`'s new r24 round reproduces r24's line
    (`own retire 0 freed 1 requests, …, control lane …; retrying the
    charge once`). It failed with `missing log line "charge still failed
    after the retry: error -28"`.
  - **Mutation:** with the release ticket charged after the grant again
    (gn4's order reverted, everything else kept),
    `ControlLaneRetirement` fails with `refused acquisition sent native
    bytes (a VIEW_ACQUIRE without a release ticket)`.
- **Other harnesses on the gn4 series:**
  - a fresh `prepare.py` tree applies it with fuzz zero, and `fs/9p/` and
    `net/9p/` compile without warnings in both passes
    (`build.py --module-objects`);
  - `tests/controlled`, `controlled_provider`, `requests`, `dirty`,
    `capture`, `mount_hello` and `view` pass;
  - controlled_received `--scenario both` passes all 21 stages;
  - `go vet ./...` is clean, and `golangci-lint` reports only the two
    known QF1001.
  - `go test -race ./...`: every package passes except
    `TestZQ3T1CredentialsReplay`. Both of its advance subtests failed only
    the measured budget (modelled time plus this host's work under
    `-race`: 6m08s and 4m38s against 4m). The same test on the base
    commit `ac8127f` under `-race` also fails that budget (advance, late
    cleanup: 5m34s). Without `-race`, gn4 and base pass it three times
    each with the same host work (about 1m10s). So the failure predates
    gn4 and depends on host load.
  - Shims: `requests` needed a compat body for
    `hfs_retire_generation_advance`, and `tests/controlled` and `capture`
    needed a no-op `hfs_retire_shared_failed`. The controlled_received
    build selects the new functions.
  - gn4 did not run `view --pressure`, which then failed to compile
    (`hfs_lease_own` takes the release ticket instead of the session).
    `gp4` adapted its fixtures: `hfs_view_ticket_prepare` hands out the
    control release ticket, the `hfs_lease_own` fixture checks and takes it
    over, and `hfs_view_ticket_put` accepts the NULL that is left. On a
    fresh `prepare.py` tree `view --pressure` (sanitized and plain) and
    `view` (sanitized and plain) pass.

Not covered:

- Other sessions' view tickets are not offered; the lane is global across
  mounts. In r24, m1 held none.
- An active lease of the same credentials still keeps that family's
  tickets. An open dirty reservation still keeps every family of its
  domain. When those hold the lane, the charge fails ENOSPC as before,
  now with both lines logged and with no stranded host lease.
- The charge still retries once. A round that frees less than the charge
  needs fails it.
- The guest harness has no second credential set inside one fixture
  session, so the per-credential host rule is covered by the Go tests
  only.
- The 178 MB of permanent control charge was not decoded byte by byte.
- The r25 candidate needs the guest kernel (0003/0004) and the daemon
  (facts.go, retirement.go) rebuilt. The exporter is unchanged.

## Answered releases retire beside the process's next lease (`hp4`)

In zq3-r25 R25-1 ([run record](../../../docs/lab/results/20261127-zq3-r25/README.md#r25-1-r24-1-again-on-the-control-lane-the-retention-inventorys-lstat-fails-enospc-gn4s-round-frees-nothing-on-the-control-lane-and-logs-charge-still-failed-after-the-retry)),
T1's probe syscalls all passed with gn4, but the retention inventory's
`lstat` of `setgid/created` failed ENOSPC. m0 logged:

```text
own retire 0 freed 3 requests, view retire -11, 0 of 1 other sessions freed 0, control lane used 526509074 of 536870912 bytes, 371 of 512 slots; retrying the charge once
charge still failed after the retry: error -28, control lane used 526509074 of 536870912 bytes, 371 of 512 slots; the charge fails
```

The host's view controller held 0 leases and 0 tickets at the failure
OBSERVE.

**The cause, from the controller ledger and the code.** The live
`viewcontrol-v1.db` in `credentials-owner-live.tar` keeps older copies of
the state JSON in its free pages. Four full copies were decoded read-only
(no bbolt, a JSON scan of the file).

- **What held the control lane: 13 VIEW_RELEASE tickets of the T1
  process.** The oldest copy shows both of T1's families (credential hash
  `a8d02f36…`) at floor 42 and high 55:
  - acquisitions 43-55, all GRANTED;
  - releases 43-55, all RELEASED;
  - 5 lease rows, all inactive, with no recall and no reservation.
  No other family had an unretired ticket. 13 × 26,786,357 bytes (one
  release ticket with its view package, measured in the controlled_received
  harness) is 348,222,641 bytes. Next to the permanent base of 178,286,433
  bytes, that is exactly the logged 526,509,074. r24 also logged 13 tickets'
  worth (526,456,646, base 178,234,005). The lane holds at most 13 such
  tickets beside the base, so the 14th charge fails.
  - They were view tickets, not requests: requests are charged to the
    ordinary lane (`hfs_call_control_bytes`).
  - The 13 GRANTED acquisitions (about 348 MB on the ordinary lane)
    contributed to the 304 MB and 449 MB the ordinary rounds at 246.57 s
    and 294.66 s found used (neither reading equals 348 MB: requests and
    earlier tickets came and went).
- **Why the host showed 0/0.** The next copy has the acquisition family at
  55 and the release family still at 42, which is the state between the two
  VIEW_RETIREs of one cleanup round. The current state has both at 55 with
  no ticket and no lease. So once T1 stopped (it exited about 6 s after the
  failure), the cleanup worker's VIEW_RETIREs were answered RETIRED and
  `hfs_view_retire_free` returned the guest charges. Nothing leaked, and
  the guest accounting was right. The failure OBSERVE came about 25 s later.
- **Why `view retire -11`.** `hfs_view_retire` returns -EAGAIN when no
  family's floor advanced. It takes `session->retirement` with a blocking
  `mutex_lock`, so -11 is never lock contention. It is not a family in
  flight either. Tickets 43 of both families were terminal and unused long
  before the failure (their cleanup packet released and freed lease 43), so
  the round did send VIEW_RETIREs, and the host answered BLOCKED. Of
  `retirementBlocked`'s clauses (and `factsLedger.checkRetire`'s):
  - no recall ran (the last ended at 15:47:04Z, the failure was at about
    15:47:44Z);
  - no reservation existed;
  - so the cause was gn4's per-credential lease clause: a lease of T1's
    credentials was active.
- **Why one always was.** The guest's cleanup worker releases an
  observation's lease asynchronously, after `hfs_mmap_end`, while the
  process goes on with its next syscall. In the ledger, 8 of the 13
  acquisitions (47-51 on lease `38fc1507…`, 53-55 on `63eef710…`) were
  granted the previous observation's still active lease (`shareLease`), so
  its release had not reached the host yet. Each cleanup's VIEW_RETIRE, each
  re4 kick and each charge-pressure round therefore met T1's next lease:
  - the ordinary rounds ran inside an observation, with the caller's own
    lease published;
  - the failing control round was the `lstat`'s release-ticket charge,
    before its VIEW_ACQUIRE, with the previous observation's lease still
    active.
  From floor 42 on, no VIEW_RETIRE of T1's families got a moment without a
  T1 lease. (Which earlier moment let the floor reach 42, for example a
  child wait, the ledger does not say: it keeps no timestamps.)
- **gn4's prediction is refuted.** gn4 predicted that live leases'
  up-front release tickets (about 20) would fill the lane. In fact the lane
  holds 13 tickets beside the base, and the 13 were answered releases (all
  RELEASED, all leases inactive in the ledger), with at most the newest one
  or two still live at the failure. Charging before the grant added at most
  those; the answered, unretired ones filled the lane.

**The fix** (host only; `internal/viewcontrol/retirement.go`,
`internal/controlledruntime/facts.go`; the daemon must be rebuilt):

- `retirementBlocked` no longer refuses for any active lease of the
  family's credentials. Inside its per-number loop it refuses a range only
  when one of its tickets is a GRANTED acquisition (`GrantedLeaseID`) of a
  lease that is still active. A shared lease stays active until its last
  holder released it, so each holder's acquisition waits for that.
- An answered VIEW_RELEASE names no lease, and an inactive lease is never
  used again, so neither refuses. An inactive lease (quiesced by a recall,
  or renewed) never refused before hp4 either, so the rule only got
  narrower. `compact()` still keeps every lease row an unretired ticket
  names, and never drops an active one.
- `factsLedger.checkRetire` applies the same rule to every ledger ticket of
  the retired family (scope, anchor, nonce, credentials) numbered up to
  `through`.
- The recall clause and the open-reservation clause (per credentials in
  the controller, domain-wide in the facts check) are unchanged.
- This is the per-ticket rule that qe4 deferred in `retirementBlocked`'s
  comment. It needed tests, a matching facts check and a guest that
  re-sends a BLOCKED VIEW_RETIRE; re4 is that guest.
- With it, each cleanup round retires T1's release family up to its newest
  answered release, beside T1's next lease. Its acquisitions retire up to
  the first one whose lease is still active. In r25 that would have been at
  most 6 back (the 46-51 chain).
- Guest: comments only (patch 0003 `hfs_session.c`; patch 0004
  `hfs_lease.c`, `hfs_mmap.c`), which described the per-credential rule. The
  series was regenerated with `export.py --task hp4`.

**Tests:**

- **Guest harness, red first:** controlled_received `package` runs the new
  `TestControlledReceivedActualHeldLeaseRetirement` (mapped features).
  - Setup: lease A is acquired and released through its recall, leaving a
    GRANTED acquisition and a RELEASED release ticket. Three GETATTRs are
    left retirable. Lease B, with the same credentials, is acquired and
    held.
  - Then a control `PACKAGE_TICKET` is charged. On the gn4 daemon rule it
    failed with `control ticket beside a held lease = -28 want 0`, logging
    r25's exact pair: `own retire 0 freed 3 requests, view retire -11, 0 of
    1 other sessions freed 0, control lane used 266321616 of 268435456
    bytes, 107 of 4096 slots; retrying the charge once`, then `charge still
    failed after the retry: error -28, control lane used …; the charge
    fails`.
  - Now it succeeds after a VIEW_RETIRE (`view retire 0`; the round
    returned exactly one release ticket, 26,786,357 bytes).
  - **Negative:** with only B's own tickets left, the next control
    `PACKAGE_TICKET` is refused ENOSPC with no native bytes (`own retire
    -11 freed 0 requests, view retire -11, …; nothing freed, the charge
    fails`).
- **Host, red first:**
  - `TestRetirementIsPerTicket` (viewcontrol): beside an active lease of
    the same credentials, the answered release and the released lease's
    acquisition retire, and a range with the active lease's acquisition is
    BLOCKED. With gn4's clause put back it fails `answered release beside
    the same credentials' active lease: {…"status":"BLOCKED"}`. Without the
    per-ticket clause it fails `retired the active lease's acquisition`.
  - `TestSharedLeaseAcquisitionWaitsForLastHolder` (viewcontrol, review
    round 1): two acquisitions share one DOMAIN READ lease. After the first
    holder's release its answered release retires, but its acquisition stays
    BLOCKED until the last holder released; then both acquisitions retire.
    Without the per-ticket clause it fails `retired the first acquisition
    while the shared lease is active`.
  - `TestFactsRetireIsPerTicket` replaces `TestFactsRetireIsPerCredentials`.
    On gn4's rule it failed for the answered release and for the released
    acquisition (`WOULD_BLOCK … want held false`). It also checks that the
    active lease's acquisition is held, another domain passes, an open
    reservation is held, nothing left passes, and an undecodable request is
    refused.
  - `TestZQ3HolderRetiresBesideItsNextObservation` (recall model,
    assembled runtime): T1's next observation shares the first lease, and
    the first holder's release retires its answered release (control floor
    1) while its acquisition waits for the shared lease (floor 0). Once the
    next holder released too, both families retire (floors 2 and 2). On
    gn4's rule it failed with `T1's release floor 0 beside its held
    observation, want 1`.
- `TestControlledReceivedActualFundedDirty` (`dirty`) had pinned the old
  rule. Session 1's control cut through its answered release 1, offered
  beside its second lease, was BLOCKED (five signed floors and one BLOCKED
  cut). It is now RETIRED (six floors, none BLOCKED).
  `checkReceivedViewFloorBindings` now requires the two actual release
  replies across session 1's control cuts, which end at through 2, instead
  of in one final cut.
- `TestDurableRenewReleaseRetirementCompactsOnlyClosedSources` showed why the
  rule checks `Active` and not a still-owed release credit. A renewed
  revision keeps its credit, and that test retires it after releasing only
  the renewal. An inactive lease never refused before, either.
- **Other checks on the hp4 series:**
  - a fresh `prepare.py` tree applies it with fuzz zero, and both
    `build.py --module-objects` passes are warning-free;
  - `tests/controlled`, `controlled_provider`, `requests`, `dirty`,
    `capture`, `view` and `view --pressure` (sanitized and plain) pass;
  - controlled_received `package` passes (5 tests), and `--scenario both`
    passes all 21 stages (31 tests);
  - `go vet ./...` is clean, and `golangci-lint` reports only the two known
    QF1001;
  - `go test -race ./...`: every package passes except
    `TestZQ3T1CredentialsReplay`, whose two advance subtests went over only
    the measured 4m host budget under `-race` on a host at load 20 (5m26s
    and 5m49s; the modelled time held at 22 s). gn4 recorded the same on
    its base. Without `-race` it passes.

Not covered:

- The guest still releases observation leases asynchronously. A process's
  acquisitions still wait for a chain of observations that share one lease
  (the ordinary lane, and the host's Tickets bound of 16). A chain of 16
  back-to-back sharing observations would meet the Tickets bound (BLOCKED,
  re4's back-off). In r25 the longest chain was 6.
- A charge still retries only once.
- The 178 MB permanent control base is still not decoded byte by byte.
- The harness has no second credential set in one fixture session. The
  per-ticket rule's other-credentials behaviour is covered by Go tests.
- The r26 candidate needs the daemon rebuilt (the fix) and the fdescfs
  window artifacts rebuilt and repinned (`docs/lab/zq3-fdescfs-window/pins.json`):
  the window test binary is `internal/controlledruntime` itself, which links
  `internal/viewcontrol`, and hp4 changes both. The guest patches changed in
  comments only; the candidate pins the patch source, so the kernel is
  rebuilt too, with no change in behaviour. The exporter is reused.

## A READDIR page carries the directory's attributes (`zp4`)

In zq3-r26 R26-1 ([run record](../../../docs/lab/results/20261128-zq3-r26/README.md#r26-1-new-the-retention-inventorys-listdir-fails-eacces-m0s-session-is-blocked-by-a-malformed-readdir-page)),
T1 passed every probe step and every retention `lstat`. The inventory's
`os.listdir` of the leaf, the first READDIR through an hfs mount in any zq3
run, then failed EACCES. m0 logged `blocked by malformed READDIR page on
READDIR (-71), exporter ERROR -`.

**The cause, from the reply bytes.** The forwarder's retained forwarding
log (`runtime/owner/forwarder/forwarding` in `credentials-owner-after.tar`)
keeps claim #166's QUERY reply in full. Its Result was `code OK` with four
well-formed entries (`group`, `group-tail`, `setgid` 02777, `sticky` 01777,
sorted, each with the exact `attributes,capability,name` fields and a PATH
capability), but with **`"attributes": null`**.

- `hfs_iterate` (patch 0003, `hfs_file.c`) decodes the page's top-level
  `attributes` as the listed directory's, through `hfs_attr_decode(...,
  S_IFDIR, ...)`, before it looks at any entry. It needs them: their
  revision becomes the cursor revision sent with the next page, and
  `hfs_attr_install` refreshes the directory inode from them. A null token
  fails `hfs_json_exact`, so the decode returns `-EPROTO`, and the
  `malformed` label blocks the session (m64/oc4). Later calls get EACCES.
- The host never set them. `fsservice`'s READDIR observation
  (`observeView`, `internal/fsservice/observation.go`) filled the entries
  and `DirectoryRevision` but left `Result.Attr` nil, and
  `guestbridge.result` writes `attributes` only from `Result.Attr`. Every
  host READDIR reply had `"attributes": null`. No earlier run listed a
  directory, and no harness decoded a host-built page with the guest's
  iterate checks: controlled_received's READDIR goes through the raw
  `REQUEST` action, which checks only the closure.
- The exporter only checks the READDIR args (`hfs9p.c`), so it passed the
  reply unchanged (`exporter ERROR -`). `hfs_fdattr` changes only the
  GETATTR/SETATTR args. The listed object was the T1 leaf and the caller
  was guest.py's root-credentialed parent, not the 1024-group child, so
  neither `hfs_fdattr` nor the 1024-group credentials play a part. The guest check
  is right: the spec's Result has an `attributes` slot, and without it the
  guest has no directory revision for the cursor.

**The fix** (host only; the daemon must be rebuilt):

- `observeView` sets `Result.Attr` to the listed directory's attributes from
  the same cut (`DirectoryRevision` is already their revision). Both the
  controlled provider and the logical planner use it.
- `guestbridge.result` refuses (IO, before anything is protected) a READDIR
  outcome without directory attributes, or with another object's, instead
  of encoding a page the guest must reject as malformed. Under zp4 alone the
  guest still blocked the session, but only after its 30 s QUERY deadline,
  with -110: the refused claim stayed at stage PREPARING with no plan, QUERY
  answered INDETERMINATE, and the OBSERVE claim summary kept `Open` at 1 or
  more for the rest of the run. Task `1q4` (below) makes it terminal.
- The guest patches are unchanged.

**Tests:**

- **Red first:** `TestReaddirPageCarriesDirectoryAttributes`
  (`internal/controlledvalidation`) seeds T1's four leaf names through real
  planning, runs ROOT and READDIR through the real provider and checks the
  stored page against the guest's attribute field set. Before the fix it
  failed with `attributes null are not an object, the guest rejects the
  page (-EPROTO)`.
- `TestReaddirResultCarriesDirectoryAttributes` (`internal/guestbridge`)
  checks the encoded page through the logical planner. With only the
  observation fix removed, it fails `IO` (the new refusal).
- **Negative:** `TestReaddirResultRefusesPageWithoutDirectoryAttributes`
  hands `guestbridge.result` a READDIR outcome with null directory
  attributes and one with a regular file's, and expects IO for both.
- Other checks: a fresh `prepare.py` tree applies with fuzz zero, both
  `build.py --module-objects` passes are warning-free, and
  `tests/controlled`, `controlled_provider`, controlled_received `package`
  and `--scenario both`, `requests`, `dirty` (with `host_codec.py`),
  `capture`, `view` and `view --pressure` pass.

Not covered:

- No harness runs the guest's `hfs_iterate` itself against a host-built
  page; the Go tests mirror its attribute checks.
- The r27 candidate needs the daemon rebuilt, and the fdescfs window
  artifacts rebuilt and repinned, since the window test binary
  (`internal/controlledruntime`) links `fsservice` and `guestbridge`.
- The guest patches are unchanged, but the r26 kernel (`899cc101…`) cannot
  be reused as is: yp4 changed `tools/integration/artifacts/kernel.py`, and
  `assemble.py` requires `digest(kernel.py)` to equal the kernel's recorded
  `linux.inputs.recipe_sha256` (`kernel.py` re-verifies it too). The r27
  candidate must rebuild the kernel with the current recipe; the vmlinux
  should differ only where the recipe change reaches. The exporter is
  unchanged and can be reused.

**The refusal ends the claim (`1q4`).** A code trace showed the zp4 refusal
gave the guest no answer: it came back from the protect callback
(`prepareValidationResult`) inside `controlledvalidation`'s `projectPlan`,
after `planAndProtect` had set the claim to PREPARING, so no plan was
protected; `executeCall` still answered ADMITTED/OK; `noteRefusal`, the a84
trace, hh4 ABANDON and QUERY's never-prepared resume all skip a prepared
claim; and QUERY mapped the RESERVED claim to INDETERMINATE until the guest's
deadline. Modelled on the j64 `AdmissionRefusal` path:

- `readdirEntries` now returns a typed, definite `guestbridge.ResultRefusal`
  (code IO, unwrapping to `fsapi.IO`) for the missing or foreign directory
  attributes. It is a pure function of the planned outcome and binding, and
  protect runs on a staged session copy, so nothing was taken for it.
- `projectPlan` declines it like its NoSpace projection: it substitutes a
  failed plan with the refusal's code, which `protectPlan` and
  `applyAndRecord` take through PENDING to TERMINAL with no effect (the same
  route a preparer refusal takes). QUERY then answers the guest `TERMINAL`
  with code `IO` (an error answer to the `listdir`), within the same
  CALL, so no new wait is added; replay returns the same bytes.
- Task `7q4` made the other `readdirEntries` IO refusals definite too:
  entry-count mismatch, names not strictly ascending or equal to the
  control name, and an entry object or entry attribute mismatch. They all
  live in `checkReaddirPage`, each with a precise reason, and run on the
  whole page before the parent grant is read or any entry grant is issued.
  Before `7q4` the entry checks ran inside the issuing loop, so a refusal at
  entry i followed grants for the earlier entries on the staged session
  copy; `prepareValidationResult` discarded that copy because `result`
  returned an error, so nothing leaked there. On the live `finalizeResult`
  path, though, those earlier entries' grants stayed in the session's grant
  table (the guestbridge test showed it); now nothing is issued at all.
  The listed directory's missing grant (Stale) reads the mutable grant
  table and stays uncertain, as does every `issue` error (NoSpace keeps its
  own failed-plan projection) and every other protect error.
- **Red first (`7q4`):** `TestReaddirEntryCountMismatchIsTerminal`,
  `TestReaddirEntryOrderIsTerminal`, `TestReaddirControlNameIsTerminal`,
  `TestReaddirEntryObjectMismatchIsTerminal` and
  `TestReaddirEntryAttributeMismatchIsTerminal`
  (`internal/controlledvalidation`) each rewrite the READDIR outcome at the
  protect callback; before the fix each failed with `QUERY answered
  INDETERMINATE/, want TERMINAL/IO`. At the wire encoder,
  `TestReaddirResultRefusesMalformedEntriesDefinitely`
  (`internal/guestbridge`) failed with `IO is not a definite IO refusal`
  for all five kinds and showed a live session's grant table growing by one
  on the order, control, object and attribute refusals.
- **Red first:** `TestRefusedReaddirResultIsTerminal`
  (`internal/controlledvalidation`) interposes on the bridge's protect
  callback so a READDIR outcome loses its directory attributes. Before the
  fix: `claim summary Open=1 Pending=[{Number:2 Opcode:READDIR
  Status:RESERVED Stage:PREPARING ...}]` and `QUERY answered INDETERMINATE/,
  want TERMINAL/IO`. Negative: `TestReaddirWithDirectoryAttributesUnaffected`
  (a valid READDIR and a CREATE end TERMINAL/OK) and
  `TestResultRefusalClassification` (a bare IO stays uncertain).
- A candidate after `1q4` must rebuild the daemon and the window artifacts
  (`internal/guestbridge` and `internal/controlledvalidation` changed). Its
  run sheet must describe the refusal as a TERMINAL READDIR claim with code
  IO and a failed guest `listdir`, not as a PREPARING claim and a -110
  block; the r27 filled plan still describes the pre-`1q4` behaviour. A
  candidate after `7q4` must rebuild the daemon again (`internal/guestbridge`
  changed); the run sheet need not change, since no lab outcome produces a
  malformed READDIR entry.

## An advance refused after a reinstall is requested again (`3q4`)

In zq3-r27 R27-2 ([run record](../../../docs/lab/results/20261128-zq3-r27/README.md#r27-2-one-expected_target-recall-during-t1-xf4)),
T1 paid one `EXPECTED_TARGET/VIEW_ACQUIRE` recall (5.1 s) although m0's
view was cacheless. The sequence, from the recall history and m0's printk
lines:

1. An observation captured the LIVE view and sent `"advance": true` while
   a `RELEASE/VIEW_RELEASE` recall of m0's domain ran. The host answered
   PENDING (xf4 condition 2: no advance while a recall runs).
2. The recall reinstalled the view (17:39:23.7-17:39:32.2Z). The cut moved
   again after its INSTALL_FINAL, so the readmitted ticket was granted by
   advance on a cut that was neither the request's expected target nor the
   view's new one. The guest refused it (printk 189.413, `advance not
   adopted`; `-EXDEV`, unadopted, released after the next acquisition).
   That refusal is correct: the view no longer held the expected target at
   the captured revision.
3. `hfs_mmap_observe_lease` set `attempts->no_advance`, so the retry,
   which captured the reinstalled view, went **without** advance. Its
   expected target (the recall's install) was already stale, so the host
   ran the mismatch recall (17:39:32.7Z, 5.1 s), answered BLOCKED for the
   old expectation (`controller.recalls.blocked`: one `EXPECTED_MISMATCH`
   at 17:39:37.9Z; printk 195.2, `BLOCKED for the target before a
   reinstall`), and the 1h4 re-check got a grant.

`no_advance` exists so that a persistent refusal costs one extra round
trip, never a loop of advance grants. A refusal caused by a reinstall since
the capture is not persistent: the next capture sees the new view, and the
host would have advanced it (no recall running, the same DOMAIN scope that
the recall it ran had, no PAGE/OBJECT lease). The host's own comment for
this case (`internal/viewcontrol/advance.go`, "merely one wasted grant")
assumed the retry would advance; the guest's one-shot rule made it pay the
recall that xf4 exists to avoid.

**The fix** (patch 0004, `hfs_mmap.c`): `hfs_mmap_advance_refused` leaves
`no_advance` clear when `hfs_mmap_reinstalled` reports that the view moved
since the capture (a REOPENED ACK or a new stamp), and logs `advance not
adopted (view reinstalled since the capture); releasing that lease and
acquiring again with advance`. Every other refusal sets `no_advance` with
the old line. (The original wording here, "each re-advance needs another
reinstall, i.e. another host recall", was too strong; `5q4` below states
the bound.) Nothing on the host changes.

**Tests** (`view --pressure`):

- **Red first:** `retry_advance_refused(HOOK_ADVANCE_REINSTALLED)` now
  requires the retry to request advance and adopt the host's cut. Before
  the fix it failed `acquire_calls==2 && acquire_advance[0] &&
  acquire_advance[1]`. `HOOK_ADVANCE_SAME` (the same target reinstalled,
  the adoption refuses the moved stamp) adopts on the retry too, and
  `HOOK_ADVANCE_CURRENT` is unchanged.
- **Negative:** `retry_advance_refused_unmoved`: a candidate the native
  check refuses on a view that did not move still sets `no_advance`, so
  the retry goes without advance and the old line is logged.
- The series was regenerated with `export.py --task 3q4` (only 0004
  changes). Other checks are listed in the commit.

Not covered: no harness models the host's mismatch recall for the retry;
the pressure model only records whether the retry asked for advance. The
next candidate needs the kernel rebuilt; the daemon, exporter and window
are unchanged by this task.

## An advance refused while a recall's STOP is in place is requested again (`5q4`)

The `3q4` review found a narrower form of R27-2. A refusal can arrive after
a new recall's STOP has landed and before anything is installed. STOP sets
RECALLING without raising `view->revision`, and an adoption on a view that
is not LIVE is refused with `-EXDEV` either way: by
`hfs_view_transitions_bounded` while `view->transitions` is busy (the STOP
holds it while it joins tokens), or, once the mutex is free, by the
`hfs_view_advance_allowed` re-check in `hfs_view_advance_switch` (LIVE
required). `hfs_mmap_reinstalled` (REOPENED ACK count, revision,
generation) therefore saw no move, and `no_advance` was set. The retry then
waited for LIVE and captured the recall's final install without advance. If
the cut had moved after INSTALL_FINAL, the host could again pay an
`EXPECTED_TARGET` recall.

**The fix** (patch 0004, `hfs_mmap.c`): `hfs_mmap_advance_refused` also
leaves `no_advance` clear when the view is not LIVE at the refusal. The
capture needed LIVE, so a view out of LIVE has moved since (a STOP or a
fence). `hfs_mmap_refusal_cause` reads the 3q4 move check
(`hfs_mmap_reinstalled_locked`) and the phase in one `view->lock` section
(review round 1). With two sections, a recall could install and reopen
between them, so the first would read "no move" and the second "LIVE", and
the call would fall back to `no_advance`. Every return to LIVE goes through
`hfs_view_reopen`'s revision++, so a single section sees either the old
revision outside LIVE or a new revision. It logs `advance not adopted (view left LIVE
since the capture); releasing that lease and acquiring again with advance`;
the `3q4` reinstalled line and the unmoved line are unchanged.

**Bound** (this replaces the `3q4` wording): a re-advance does not need
another host recall specifically. Any of these between a retry's capture
and its refusal counts as moved: a STOP or fence (the view left LIVE), a
reinstall, a REOPENED ACK (also one that lands between the `reopen_acks`
read and the capture), or a concurrent same-session adoption
(`hfs_view_advance_switch` raises the revision). A STOP, a reinstall, an ACK
and another advance grant all come from the host, never from the retry
itself. A fence can also be local (a failed transport stopping the worker,
an unexpected cache invalidation, a revision overflow), but a fence is
terminal: the retry's `hfs_view_enter_until` returns `-ESTALE` at once, so
the bound holds. Every retry also stays under the call's
`HFS_VIEW_ENTER_WAIT_MS` (30 s) deadline and its fatal-signal checks
(`hfs_mmap_moved`, `hfs_view_enter_until`). A refusal on a LIVE view that
did not move still sets `no_advance`.

**Tests** (`view --pressure`):

- **Red first:** `retry_advance_refused_stopped` (`HOOK_ADVANCE_STOPPED`:
  only the STOP lands before the grant; the test checks that the view is out
  of LIVE at an unchanged revision; the rest of the recall runs while the
  retry waits for LIVE). Before the fix it failed `acquire_calls==2 &&
  acquire_advance[0] && acquire_advance[1]`; now the retry requests advance
  and adopts the host's cut.
- **Negative:** `retry_advance_refused_unmoved` now also asserts that the
  view stayed LIVE and that no "acquiring again with advance" line was
  logged.
- The series was regenerated with `export.py --task 5q4` (only 0004
  changes).

Not covered: as for `3q4`, no harness models the host's mismatch recall. A
fence also counts as "left LIVE", but its retry ends at once with `-ESTALE`
in `hfs_view_enter_until`, so this changes nothing there. No test drives a
recall between the move check and the phase read: since review round 1
they share one locked section, so no such interleaving exists, and the
single-threaded pressure model has no hook inside a spinlock section. The
mutation checks cover both branches instead: with the left-LIVE branch
removed, `retry_advance_refused_stopped` fails, and with it forced true,
`retry_advance_refused_unmoved` fails. The daemon,
exporter and window are unchanged; the next candidate needs the kernel
rebuilt.

## `provider`'s nested WAIT missed lib9p's 1 s window in two ways (`aq4`)

`TestControlledReceivedActualProviderProducer` failed twice in the xz3 r28
build (see that evidence README). Both failed fixtures were still in `/tmp`,
so their own ledgers show the order of events: lib9p's ledger (saved before
every native candidate is written), the transport ledger, the view
controller's ledger and the last admission observation. Times come from
lib9p's saved deadline and the files' write times, converted with the
offset between the wall and monotonic clocks, read at 22:59 (+02:00) on
2026-11-29. The saved deadlines and the write times agree, and the kernel
log shows no suspend between the failures and that reading.

| | Combined run: "WAIT did not yield after actual backend EAGAIN" | Retry, attempt 4: "receipt missing after 4 attempts" |
|---|---|---|
| WAIT | guest cell 11, only poll 0 | guest cell 65, polls 0 and 1 |
| Release and recall | none, in any ledger page | release (guest cell 66) saved 0.39 s after the WAIT was armed, recall and its EVENT saved after 0.89 s |
| Last native request | started at least 1.71 s after arming | started at least 1.21 s after arming |

- **First failure:** poll 0's EMPTY answer was read only after the deadline,
  so lib9p ended the WAIT without a continuation poll. `nested` was false:
  no release ran, so there was no recall and no EVENT. The previous WAIT
  (guest cell 10) also got only one poll in its whole second.
- **Second failure, attempt 4:** the release nested in the WAIT made its
  EVENT durable before the deadline, but returned only after it. No poll
  was sent after poll 1 (sent before the release), so the WAIT ended with
  poll 1's EMPTY. The host still held the EVENT when the test ended. Poll 1
  was probably answered before the release, because of the queue order, but
  the ledgers do not show when it ran, and a retry can change the order.
- **Second failure, attempts 1-3:** the log shows only that each missed the
  window; their orders are not recorded. Each one's recall was then
  completed (the domain fence reached 4).
- **Common cause:** in both, lib9p's fixed 1 s deadline passed while the
  single-threaded consumer had not done its next step. The second has a
  harness cause of its own. The consumer joins lib9p's poll worker, because
  its native I/O would share the consumer's stdio. Then only the WAIT's own
  FETCH polls, and that FETCH cannot run while a nested command does. A
  real exporter's worker keeps polling. The ledgers do not show why these
  steps were slow, so host load is likely but not proven. r26 logged the
  first message too, but its order was not checked.

**What this proves about lost EVENTs and wakeups** (review 1 corrected an
earlier "neither failure lost an EVENT or wakeup"):
- **First failure (proved):** there was no release and no recall, so there
  was no EVENT or wakeup to lose.
- **Second failure, attempts 1-3 (strong inference from the code and the
  ledger, not proved):** no EVENT was permanently lost, because each recall
  completed. A wrong EMPTY or a late wakeup that delayed an EVENT is not
  ruled out.
- **Second failure, attempt 4:** the host still held the EVENT, so it was
  not lost there. The guest did not receive it before the test ended, so
  its delivery is not proved. A wrong EMPTY for poll 1 is not ruled out.
- **Why the steps were slow:** unknown. Host load is likely but not proved.

No product code changes: the kernel, daemon, exporter and window are
unchanged.

**Fix (harness only):**
- `POLL_WORKER` makes the consumer run one pass of lib9p's worker loop, with
  the real `_wait_step`, in each yield of a nested command. lib9p's clock,
  1 s limit and poll spacing are unchanged. Only these nested WAITs use it.
  It is not a real exporter's worker: passes run only at nested yields
  (about every 10 ms plus message time) and on the FETCH's thread. The real
  one is a separate thread, about every 4 ms, also when nothing is nested.
  The harness cannot test thread races or lock contention.
- A missed first yield now uses the existing four attempts. It is accepted
  only if lib9p sent exactly one poll and the WAIT lasted its full window.
- The two halves of the old check are now separate and logged for every
  attempt: `Nested` (the release ran inside the WAIT) and `Again`. `Again`
  counts only the EAGAINs on the WAIT's own recall reads; the old counter
  also counted the nested release's reads. The passing attempt needs the
  real multipoll EVENT and both proofs.
- After every miss, the last attempt included, the next WAIT must get
  exactly the release's EVENT from its only poll. A miss whose release
  never ran has no EVENT yet, so the lease is released after that WAIT. In
  both cases the release was answered `PENDING` first. The host saves the
  EVENT before that answer, and contention (`WouldBlock`) runs the same
  native poll again instead of answering it EMPTY, so a second poll means
  a wrong EMPTY. The EVENT's recall, phase, sequence and domain must match
  the controller's own recall history. Before review 1 the test checked
  only the WAIT's final status.
- The test also fails with "EVENT was lost" on any poll that gets EMPTY
  although it was sent once the host had published its answer to the
  nested release (`Late`, checked when each poll reaches the host), even if
  a later poll gets the EVENT. An EMPTY before the window ends also fails.
- **Blind spot:** `Late` goes by when a poll is sent, not when it runs. A
  wrong EMPTY stays unseen for any nested-WAIT poll sent before the
  release's answer is published, whenever that poll runs, if a later poll
  or the next WAIT gets the EVENT. It can also use up the window, and the
  attempt then counts as a miss. Rejecting every poll numbered after the
  release would be wrong: if the release is refused and retried, such a
  poll can run before the recall, and its EMPTY is right. Two orders inside
  the blind spot are forced, see below; the others are not.
- A miss that a test does not force now keeps the fixture, even if the
  test passes.
- Each attempt logs a timeline, which no check uses: when each native cell
  reached the host, when its answer's header and body had been read, the
  poll worker passes, and the longest gap between consumer messages. The
  times include the harness's own work, so they cannot always tell a slow
  host from a slow harness.

**The order "sent before, runs after":** a poll that reaches the host while
the release is still running must wait behind it on their one worker, and
runs after its answer is published. `ActualWaitQueuedPoll` forces that, in
the mapped protocol (minor 4) that the guest uses.
- The release is paused on its worker, in the controller's existing failure
  hook (nil in production), after its second save. The recall and its
  `PENDING` reply are saved, the controller's lock is held and no answer is
  published. The test reads the EVENT from a copy of the ledger file.
- The WAIT's next real poll is accepted while the release is unanswered
  (checked just before and just after). Then the release goes on.
- The controller's and transport's own stages must show this order: the
  release's two saves, the pause, the accepted poll, the release's
  published answer, and only then the poll's start. The two are consecutive
  native cells, so the first answer is the release's and the next job is
  the poll. Nothing else is sent meanwhile. The poll may start more than
  once before its own answer: the host retries a refused (`WouldBlock`)
  attempt of the same cell. A first version required exactly one start and
  failed under a host that delayed the EVENT with such refusals.
- That poll's own answer must be exactly the saved EVENT, also if a later
  poll gets the EVENT. If lib9p sends no such poll before the WAIT's
  deadline, the order was not forced. That is a miss, within the usual four
  attempts and with the same next-WAIT rule, and never a pass.
- Real: the consumer's guest code, lib9p's `_wait_step`, the host
  transport, its queue and worker, the controller, its ledger and the
  signing. Not real: the pause, the in-process calls instead of FUSE, the
  substituted guest OS, and lib9p's worker thread. It does not cover a poll
  that runs before the release, a refused and retried release, other
  timings, or a restart.

**The order "runs between saving the recall and publishing the answer"**
(a smaller part of the blind spot): VIEW_RELEASE and VIEW_POLL share the
host's one control worker, which takes a command from execution to
publication without a switch.
- Normally no poll runs in between at all. The release also holds the
  controller's lock across both of its saves (the recall, then its reply),
  so even a poll on another worker would get WouldBlock and be retried.
- A poll can run after the saves and before publication only if the release
  is refused in between and retried. `CheckResponse` and `ReceiptEvidence`
  (which signs a mapped answer) can refuse it with WouldBlock when the
  controller's lock is busy.
- `TestTransportPollBeforeReleaseAnswerGetsEvent` (`internal/viewcontrol`)
  forces the `CheckResponse` case with the real controller, durable
  transport and worker, and no timing. The rig's facts double takes the
  controller's lock, so the real `CheckResponse` refuses the release once;
  the double then refuses its retries until the poll is answered. The
  recall is on disk and the release unanswered when the poll runs; the poll
  must return exactly the saved EVENT, and again after the release's
  PENDING. A host that answers that first poll EMPTY fails the test. If the
  test fails while the double holds the controller's lock, its cleanup
  gives the lock back before `Controller.Close`, which used to hang
  (`TestReleaseGateStopLetsControllerClose`).
- Read in the code, not tested: the controller keeps the EVENT until the
  guest has acknowledged that phase, answers any poll below its sequence
  with it, and drops it early only when it fences the session (polls then
  get an error). lib9p polls until the WAIT's window ends. The guest sends
  a new WAIT 10 ms after an EMPTY and moves `after_sequence` only when it
  takes an EVENT. So a single wrong EMPTY could only delay an EVENT until
  the next poll or WAIT. Losing it or delaying it forever would need
  wrong EMPTYs every time, or a wrong `after_sequence`, and no path to
  either was found.
- Not covered: the same gap with the mapped protocol (minor 4, which the
  guest uses) and a `ReceiptEvidence` refusal. `TestMappedWaitRetryReusesProtectedBase`
  (`internal/guestbridge`) covers that retry only for a poll, with a
  substituted producer and view provider. Also not covered are the guest
  side of the gap, and a host crash or restart in it (`Recovery` answers
  polls with an error, never EMPTY).

**Tests** (`--scenario wait-window`, also a stage of `both`): besides
`ActualWaitQueuedPoll`, the forced orders delay when real answers are
delivered, or wait until the host has answered something. No message is
dropped or faked, and no load is added.
- Red first, with the old checks and no worker pass, at load about 4:
  `ActualWaitFirstYieldMissed` failed with the first message, and
  `ActualWaitReleaseOverrun` with three misses and the second message. Their
  ledgers have the same pattern as the r28 ones, with the same guest cells,
  polls and recall state. For the second, the test also has poll 1 answered
  before the release, which the r28 ledgers do not show.
- Negative cases: no nested release (four misses, each followed by a
  release whose EVENT the next WAIT receives), no backend EAGAIN, no poll
  worker (the second order misses four times and the next WAIT returns the
  EVENT each time), and an EVENT that is never delivered (the WAITs ask for
  a later sequence, so the real host answers EMPTY), with and without the
  poll worker. Each fails within four attempts. After the worker-off case,
  a WAIT with the right sequence still gets the EVENT.
- **Late polls on the real host:** in the last negative case, each poll
  after the release waits, within a limit, until the host has published
  that release's answer. Only then is it sent, so it must fail with exactly
  "a poll sent once the host had answered the nested release got EMPTY".
  The test also checks the release, its own `PENDING` answer, and that the
  late polls are exactly this WAIT's later polls, each answered EMPTY. If
  lib9p sends no such poll in time, the order was not forced and the case
  is repeated, at most four attempts in all. Before review 1 this case
  accepted any "EVENT was lost", so it passed even when the late count was
  removed.
- A late EMPTY followed by its EVENT in the same WAIT cannot be forced on
  the real host. All polls of a WAIT send the same `after_sequence`, so the
  host would need a newer event for session 0 meanwhile, which needs the
  guest's ACK of the first. `WaitOutcome` covers it in a table.
  `WaitOutcomeNextWait` covers the one-poll rule and the exact-EVENT check,
  whose errors a correct host never causes.

**Review round 1 findings, reproduced first** (harness runs alone, nice 10):
- With a host that answers one poll per recall wrongly EMPTY (`poll()` in
  phase `RECALL`), the round 1 `ActualProviderProducer`,
  `ActualWaitFirstYieldMissed` and `ActualWaitReleaseOverrun` all passed
  (nested WAITs `Polls:4 Late:1`). This was a deliberately broken host, not
  a failing production test.
- With the late count removed from `noteLate`, the round 1
  `ActualWaitNegatives` still passed, because its last case accepted any
  "EVENT was lost".
- A failure while viewcontrol's gate held the controller's lock hung
  `Controller.Close` until the go test timeout (20 s in the check).

**Mutations** (counted runs only; each run alone, no suspend). Product
changes are only in scratch copies.
- Host, caught: one wrong EMPTY per recall (`ActualWaitQueuedPoll`: "a poll
  sent before and run after the release's published answer got EMPTY";
  `ActualWaitFirstYieldMissed`: "the next WAIT needed 2 polls"); three
  wrong EMPTYs (same, "needed 4 polls"); no RECALL event at all ("EVENT was
  lost"); a skipped sequence in the saved event ("wrong EVENT"). A changed
  sequence, recall or domain in a poll's answer, and the previous recall's
  event (stale), fail as `IO`: the host's own signing refuses an event that
  is not its saved one.
- Host, not caught, and what that hides: one wrong EMPTY per recall in
  `ActualProviderProducer` and `ActualWaitReleaseOverrun`, whose polls are
  sent before the release's answer (the blind spot above; it hides a
  delayed EVENT). An EVENT delayed by 300 ms of refusals before it is
  answered, within the window, passes `ActualProviderProducer` and
  `ActualWaitFirstYieldMissed`: a delay without a wrong EMPTY is allowed,
  and no test bounds it. That run's `ActualWaitQueuedPoll` failed on a
  first, too strict order check, since fixed to allow retries of the same
  poll.
- Test checks, in tables: every rule of `judge` (late, EAGAIN, nested,
  window, reply, yield; also a 500 ms window), the one-poll rule (0, 2 and
  more polls, EMPTY) and the exact-EVENT check (recall, phase, sequence,
  domain, command, session) are each caught when removed or changed. The
  attempt limit and the window are now written literally in the tests.
- viewcontrol: without the gate's unlock, `TestReleaseGateStopLetsControllerClose`
  fails at its 5 s limit; with it, five forced failures end in 0.98 s. The
  gap test fails ("EMPTY null, want the saved EVENT") against the host
  above.
- Not run yet, because other sessions' guest harnesses kept the harness
  slot busy: a duplicated event and a 3 s delay (both first stopped by
  `run.py`'s memory floor), lib9p deadlines of 500 ms and 2 s, and the
  harness changes (no late count, no `noteLate`, no poll worker, `Again`
  counting all reads, no next-WAIT rule on the last attempt, attempt limits
  3 and 5, a gate that never pauses or opens early).

**Runs on the round 2 files:** the unchanged host passed the whole
`wait-window` scenario (266 s, load about 5). `ActualWaitQueuedPoll` forced
its order on the first attempt. The late-poll case failed with exactly the
`Late` error (`Late:2`). The gap and gate tests passed five times and once
with `-race`, the decision tables and `go vet` passed, and
`internal/viewcontrol` passed (353 s). Runs that overlapped another
harness, hit a limit, or were cut short by the session stops of
2026-11-30 and 2026-12-04 do not count.

**Still open:** a miss can still happen with the worker on. One `provider`
run, made before the timeline existed (load about 4), passed after its first
attempt missed the window: only polls 0 and 1 were sent, both before the
release, and the WAIT took 1.94 s. The next WAIT received the EVENT. Why
poll 2 was not sent in time is unknown, because a passing run deletes its
fixture. The timeline was added afterwards and cannot explain that miss. In
review 1, one `provider` run (`provider-1`) missed twice with the worker on
and passed on its third attempt. Two of the reviewer's harnesses overlapped
then, so that run is only a lead: it is neither a pass nor a failure, and
it does not explain the original miss. Four misses in a row would still
fail the test.

## A closed completion package returns its unused slots (`8r4`)

In zq3-r28 R28-1 ([run record](../../../docs/lab/results/20261130-zq3-r28/README.md#r28-1-m0-blocked-in-t6-after-an-ordinary-lane-charge-failed-at-501-of-512-slots)),
an ordinary charge failed during T6 at 501 of 512 slots, with about 35 of 512
MiB used. A DESCRIPTION_RELEASE then failed -28 and blocked m0. This section fixes
the main slot cost. **It does not reserve cleanup capacity before a grant.**
That question is open (see the end).

**Why 501, not 512 (proved from the code):** no 11 slots are reserved.
- A completion package is charged as 17 credits: its parent and
  `HFS_COMPLETION_SLOTS` (16) children. A request adds its own reservation:
  18 in all. A view ticket adds its reservation and a family credit: 19 (review
  1). A family record, description, cookie or cached page is 1. An attempt
  that cannot get all its credits gives back the ones it got.
- So any request fails from 495 used slots up (501 + 18 = 519 > 512), a view
  ticket from 494, and the line logs the usage after that attempt was undone.
- Most changes between the first 12 lines are within a slot or two of a
  multiple of 17 (34, 35, 16, 17, 18, 35). At 1184.048 s, 501 became 500 and exactly 80 bytes were returned: one
  admissibility cookie (32 bytes plus its 48-byte credit). Only operations
  that go through `hfs_begin` take a cookie; cleanup calls never do.

**What held the slots.** The ledger files in `t6-owner-live.tar` (saved about
45 s after the block) were copied and their JSON read from the pages, not
through bbolt, so an older page copy cannot be ruled out by structure. The
m0 copy used has all the grants up to the flock reopen. `t6-owner-after.tar`
was listed but not read. The ledgers count grants and families, not guest
slots; the guest numbers below are derived from them.

| 500 slots after the first failure | Slots | Status |
|---|---|---|
| m0: 15 packages, from its 17 live grants (ROOT and DOMAIN in one reply; root, leaf and 3 `flock.lock` descriptions; 4 `posix.lock`, 5 `flock.lock` and 1 leaf PATH; one CREATE reply carried a PATH and a DESCRIPTION) | 255 | ledger proved; one package per reply from the code |
| m1: 7 packages, from its 8 live grants (ROOT/DOMAIN; 3 PATH in T1's tree and 3 in T3's) | 119 | same |
| 4 more packages (442 = 26 x 17, less the 22 above) | 68 | **likely** the dentries of the leaf directories T1 to T4 removed |
| view families: 35 ordinary, half of the controller's 70 | 35 | 70 proved; the half is from the code (one family per lane) |
| m0's 5 descriptions | 5 | proved |
| one unretired acquisition ticket | 18 | likely: 36,852,877 used bytes less one ticket's 26,786,357 leaves 10,066,520. The replay's 7.15 MB plus two directory cursors (2.29 MB) and 35 families (0.58 MB) is within 50 KB of that. An older controller ledger copy has a family at High 11, Floor 10; review 1 read it as transaction 3372, and the last one, 3373, has it retired (Floor 11). Nothing links either copy to the failure |

- **Host claims are not guest slots.** All 783 m0 claims were retired, but
  each package lives as long as any capability parsed from its reply.
- **T1 to T4 helped (proved for m1).** m1 held 6 grants from T1 and T3, whose
  names were already gone; they alone held 102 slots. The 4 m0 packages are
  inferred. Each case removed one leaf with `rmdir` and never looked its name
  up again (`guest.py release`). `d_delete` then keeps a negative dentry, and
  `d_fsdata` still holds its capability (`hfs_d_release` frees it only with
  the dentry). No log names those dentries. Most of the 35 families are from
  T1 to T4's processes; the ledger does not date them.
- **T6 added the rest.** `hfs_d_revalidate` keeps no dentry, so every walk is
  a new LOOKUP. While the inode is in use, it keeps one PATH token (a forget
  record and a dentry capability) per LOOKUP. The spec requires that. The
  probe's lock calls are VFS-local, with no RPC. Its opens added 4
  `posix.lock` and 5 `flock.lock` tokens (one CREATE each, the rest LOOKUPs).
  `posix.lock` kept its 4 after its last close because the unused dentry
  stays cached.
- **Why retirement freed little.** In the 12 rounds before the failure, 8
  retried after their own round (or m1's, in the first) freed something, and
  4 after a concurrent round (9n4). No failure line follows the first 11
  rounds. The 12th retry still needed 18 slots at 501. Before this fix, a
  LOOKUP, OPEN, CREATE or MKDIR whose capability was still held gave back
  only its 1-slot reservation. Its 17-slot package stayed. A round with `own
  retire -11` found nothing retirable (or got BLOCKED) when it ran; a freed
  count beside it is another round's. `view retire -11` means no family
  floor advanced: nothing was retirable, or the host answered BLOCKED. The
  log does not say which. The last six rounds freed nothing. The derived
  holders are live capabilities, families, descriptions and one ticket, none
  of which `hfs_retire` can free. Retirement takes blocking mutexes, so -11
  is never lock contention. Nothing shows a leaked object, but the logs
  cannot rule one out or name what stopped a given round.
- **What failed first.** The last host claim, 783, is the flock holder's
  reopen OPEN. The probe's next call is an fstat (GETATTR), and the 80 bytes
  show the first failing call held a cookie. So it was **likely** that
  fstat. The log does not name it. The probe then failed and cleaned up, and
  the release that blocked m0 was one of that cleanup's calls.

**Cause:** `hfs_retire` closes a retired request's package. The admission
spec lets the close return unused capacity and has descendants keep their
*actual* charges. `hfs_completion_close` returned the unused bytes but kept
all 16 child slots, with their 3 Received slots, until the last child went.
One held capability therefore kept 17 ordinary slots and 3 Received slots.
R21-1 ran out of bytes, not slots, so this is not shown to explain it.

**The fix** (patch 0005, `hfs_completion.inc`):
- A definite close also returns every slot credit that no child uses. It
  keeps one credit per live child, and its own parent credit. A Received
  child keeps a Received slot. A plain child keeps a plain slot, or a
  Received slot once the 13 plain ones are used. An uncertain package keeps
  all 16, as it keeps its bytes.
- **Locking and exactly once:** the credits are detached (their entry
  becomes NULL) under `hfs_controlled_lock`, in the same section that sets
  `closed`. They are released after the unlock, while the caller's reference
  still holds the package. A closed package refuses new children
  (`-ESTALE`). A reservation that passed its first check before the close is
  already counted, so its slot stays; its second section then sees `closed`
  and undoes it. `hfs_completion_destroy` releases only the remaining
  entries. There is no new wait or lock order. Review round 1 added tests
  for each of these (below).
- A held LOOKUP or MKDIR now keeps 4 slots and 1 Received slot, not 17 and
  3. No limit, budget or package size changes.
- A child released after the close does not return its slot at once: the
  package keeps it until its last child goes (as before for bytes).
- **Received can now run out before slots** (found by review 1). A closed
  package keeps one Received slot for each Received child, and each new
  request needs 3 Received slots besides its 18. Packages with 1 Received and
  1 plain child each are refused at 380 of 512 slots with 126 of 128
  Received in use. The charge-pressure line reports only slots and bytes, so
  such a refusal shows neither short. It is still a bounded `-ENOSPC`
  refusal with nothing charged.

**Tests** (controlled_received `--scenario slots`, a new stage of `both`),
all with r28's guest budget (1024 reservations, 256 Received):
- **Red first:** `ClosedPackageSlots` (both feature sets) failed with `a
  retired LOOKUP's held grant keeps 17 slots and 3 Received slots, want 4
  and 1`. It also checks:
  - releasing both copies, and six lookup/open/close/forget cycles, each
    return to the exact baseline (slots, Received and bytes);
  - the ledger for 11 close cases (no, plain, Received and more plain
    children than plain slots, and uncertain packages);
  - (review 1) per credit, not only in totals: after the close exactly
    `kept` slot entries are left, each still on the ledger, and every
    detached one is off it. Each of the 16 original credits is freed exactly
    once by the end, counted through the consumer's `primitive_free`. ASan's
    quarantine keeps a freed address from being reused during the case;
  - (review 2) no stale second release. Round 1's checks above could not see
    one: once a credit is off the ledger, releasing it again finds nothing,
    so no counter and no free count moves. In the kernel, SLUB may already
    have reused the address for a new credit of the same session, which the
    stale release would then free. The harness's `build.py` copies
    `hfs_controlled.c` with a test-only rewrite (`release_miss_hook`): when
    `hfs_controlled_unreserve` or `hfs_controlled_received_release` finds no
    matching credit for a non-NULL pointer, it calls `primitive_release_miss`.
    Every credit leaves the ledger through `hfs_controlled_unreserve` (the
    only `list_del` on the credit list); `hfs_controlled_received_release`
    calls it, and the other `kfree` calls free records never on the ledger or
    no credit at all. `slot_close_case` fails if any credit it watches has a
    miss, during the close or when the children go. Other tests' releases
    are not counted. The production files are unchanged;
  - (review 1) the two lock windows, forced with a one-shot hook after the
    Nth provider unlock (`slot_hook`): a close inside a reserve's first
    unlock (the reserve fails -ESTALE, the lane holds parent + 1 meanwhile
    and returns to its baseline), and a reserve inside the close's unlock
    (-ESTALE);
  - a genuinely full lane (one slot short) refuses a request with -28: no
    native bytes, no charge, no block. It works again once the slots return.
- **Red first:** `LockProbeSlots` repeats T6's grant and release calls up to
  the holder's reopen. With the r28 leftovers (the 4 dentry grants, m1's 6
  PATH grants, 35 family credits and, after the reopen, one 18-slot ticket),
  the unfixed guest is at **exactly 500 slots after the reopen**. The fstat
  (GETATTR) fails -28, and so does the final release, which logs `blocked
  by DESCRIPTION_RELEASE failure on DESCRIPTION_RELEASE (-28)`. With the fix
  both calls succeed.
  - A first version held the ticket from the start. It failed earlier, at
    the flock close-other with 501 slots. That run was not counted as r28's
    failure; the ledger shows r28 had passed that point.
- **Lane use, after the reopen and at its peak** (review 1). Round 1 reported
  only the first two columns. Those are lane readings after the holder's
  reopen, once every request has retired; they are not peaks. The peak is
  the highest ordinary slot and Received use at any provider unlock, from
  before T6 to after the last call. `LANE` reports it (`slot_peak_note`), and
  the test asserts the fixed guest's peaks. Each call in flight adds its
  request's 18 slots and 3 Received slots.

  | Replay | After the reopen, unfixed → fixed | Peak, unfixed → fixed (slots / Received) |
  |---|---|---|
  | Clean start | 277 → 67 | 296 / 51 → **85 / 19** |
  | r28 leftovers | 500 → 160 | 512 / 81 (the refused charge) → **178 / 29** |

  These are the replay's numbers. It leaves out the dcache, the cookie,
  `hfs_flush`'s DESCRIPTION_CLOSE, leases and separate processes, so they
  **do not predict a real T6 run**.
- **Mutations:** slot trimming without the Received preference, on
  uncertain packages, or keeping no slot or too few for live children, each
  fails `CLOSE_CASES`.
- **Review round 1** found three mutations that passed round 1's tests. Each
  now fails `CLOSE_CASES` for its own reason, with both feature sets:
  - `twice` (a detached entry not set to NULL, so `destroy` releases it
    again): `completion->slots[i]==slot_watch[i]&&slot_listed(...)` fails
    for a credit that is already off the ledger. Round 1's ASan catch
    depended on its address being reused, and the reviewer's run passed.
  - `closed_late` (`closed` set in a later lock section than the detach): the
    reserve inside the close's unlock window succeeds (`slot_race_err ==
    -ESTALE` fails). Its child would have had no slot.
  - `late_child_2nd` (the reserve's second section no longer checks
    `closed`): the reserve around which the close ran succeeds (`== -ESTALE`
    fails).
  - With only `hfs_completion.inc` back at c3b8193 (its hash checked), the
    close cases fail on the kept count, and `LockProbeSlots` fails on its
    peaks and, with the leftovers, on both -28s.
- **Review round 2** found that `extra_release` (`hfs_completion_release_slots`
  called twice at the end of the close) passed: the second release found
  each credit already off the ledger and changed nothing visible. With the
  test-only `release_miss_hook`, it and a variant that reserves a new credit
  of the same session before the stale release (`stale_after_reserve`) both
  fail `!slot_misses[i]`, with both feature sets. The earlier mutations
  still fail for their own reasons: `twice` and a `wrong_credit` that
  releases a neighbouring slot's credit also hit the miss check;
  `detached_not_freed` fails the free count; `closed_late` and
  `late_child_2nd` fail their interleavings; and with `hfs_completion.inc` back
  at c3b8193 the kept count fails. The real code passes. The production
  files, the patch and `source.json` are unchanged.

**Not modelled:** the probe's separate processes and credential sets, its
dcache, `hfs_flush`'s DESCRIPTION_CLOSE, observation leases and cookies
(r28's 501st slot), and the m1 release timing. The family and ticket slots are plain one-slot credits. The
controlled_received harness does not run `hfs_lookup`, `hfs_open` or
`d_delete`; `TOKEN`, `OPENED` and `DENTRY_DROP` hold the same objects. The
4-dentry part of the leftovers is inferred, as above.

**Other growth this fix does not end** (found while tracing; not changed):
- **Cleanup still needs fresh ordinary capacity** (resolved by et4, below:
  each object now prepays a 7-slot cleanup unit at grant time). In both controlled
  tuples, DESCRIPTION_RELEASE, DESCRIPTION_CLOSE, FORGET and PROCESS_EXIT
  each need 18 free ordinary slots and about 35 MiB when they run.
  No grant pays for its own cleanup first, unlike gn4's view releases. On a
  full lane, a refused release, FORGET or PROCESS_EXIT blocks the session.
  Its description, grant or process record stays, and later host calls get
  EACCES or EHOSTDOWN. A refused DESCRIPTION_CLOSE only returns ENOSPC to
  `close(2)`. After r28's block, no lock or lease was left: the probe's locks
  are VFS-local, and `__fput` removes them before it calls `->release`. The
  host had 0 leases, reservations and tickets at OBSERVE 12, but still held
  m0's 17 grants, including 5 descriptions. 614 and x84 document this contract, and `CleanupByteFunding` requires a refusal
  with no native bytes. The same full package for each grant would allow at
  most 14 such grants on both mounts (512 MiB / about 35 MiB), and r28 had
  21. This needs a decision, so this change leaves it alone.
- **Every LOOKUP of an inode in use adds a token** that lasts until the
  inode goes (required by the protocol spec). It now costs 4 slots, not
  17, but still has no limit. A long-open file that is repeatedly
  looked up can still fill the lane, at 4 slots per lookup.
- **Cached and negative dentries** keep their capabilities until memory
  pressure, or until their name is looked up again (measured and ended by
  bt4, [below](#an-unused-dentry-is-not-kept-bt4): an unused dentry is no
  longer kept).
- **View families** (1 ordinary and 1 control slot per credential set,
  including the process) are freed only at session teardown. They never
  return under pressure, and the 4096-family limit is far above 512 slots.

The next candidate needs the guest kernel rebuilt (0005). The daemon, the
exporter and the window are unchanged by 8r4.

## Prepaid cleanup units and the claim window (`et4`)

zq3-r28 R28-1, after 8r4: a cleanup call (DESCRIPTION_CLOSE,
DESCRIPTION_RELEASE, FORGET, PROCESS_EXIT) took a fresh full ordinary request
when it ran, 18 slots, 3 Received slots and 36.6 MB. On a full lane the
charge was refused, and a refused release, FORGET or PROCESS_EXIT blocked the
mount. kt4 implements the approved design
[et4](../../../docs/design/et4-cleanup-reserves.md) (Paul, 2026-12-04, D1 to
D16 as recommended). Only patches 0003 and 0005 change; the daemon, the
exporter, the window and the wire are unchanged.

- **The cleanup profile.** Every request with a cleanup opcode uses a
  128 KiB request record and a cleanup package (`hfs_completion_new_cleanup`):
  its own limit of 5 child slots, 2 of them Received, a 12 KiB reply cap and
  a 37,888-byte command cap (`HFS_CLEANUP_*`, `hfs_controlled.h`). The
  payload buffer and the gap scratch shrink to 32 KiB. A cleanup's result
  must have the closed shape (`hfs_result_closed`, D8), and its ALLOCATE
  receipt, which nothing reads, is freed once validated (D4).
- **The per-package slot limit.** `struct hfs_completion.slot_limit`:
  create reserves exactly that many credits, reserve refuses at it, and the
  close (8r4's `take_unused`) and the release walk only those positions.
  Every pre-et4 package passes 16 and is unchanged.
- **Prepaid units (G1).** A unit (`struct hfs_cleanup_unit`) is one request
  record plus one cleanup package: 7 slots, 2 Received slots and 3,085,797
  bytes (the design's 3,085,789 with the old 192-byte package struct), plus one
  claim-window slot. It is charged before the grant is numbered: a LOOKUP,
  CREATE, MKDIR or SYMLINK charges its PATH token's FORGET unit, an OPEN or
  CREATE the description's CLOSE and RELEASE units
  (`hfs_description_prepare`), a process's first capture its PROCESS_EXIT unit.
  A full lane or window refuses the grant with ENOSPC, sending nothing. The
  cleanup takes its object's unit as its whole request charge, only when it
  is numbered (`hfs_call_cleanup`), so any failure before numbering leaves the
  unit with its object; an x84 retry keeps it. Only a description's first
  close is prepaid (D12): a later close charges the profile fresh and can fail
  only `close(2)`. A cleanup on a closing or blocked session is refused before
  numbering.
- **Put sites (G7).** An unused unit returns at P1 (refused grant), P2 and P3
  (`hfs_inode_get`), P4 (`hfs_inode_get_fail`), P5 (`hfs_evict_inode`, never
  `hfs_free_inode`, which only WARNs), P6 and P7 (`hfs_description_discard`),
  P8 (a capture's losing candidate), P9 and P10 (`hfs_session_free`), and P11
  (a flush refused before numbering gives it back). A used unit returns with
  its request at `hfs_retire` or `hfs_session_free`.
- **The claim window (G11, D11).** `nr_requests + window_units` never
  exceeds `HFS_CLAIM_WINDOW` (48) on a controlled session. A unit charge
  needs room for its units plus its grant's own request, every other
  numbering one slot (an ordinary call retires its own session once and then
  fails ENOSPC; a dirty earmark fails ENOSPC at once, never EAGAIN and with no
  `hfs_retire` in fault context), and a prepaid cleanup's numbering moves its
  unit's slot. The host keeps one claim more (its bridge snapshot owner), so
  `hfs-runtime-prep` refuses a domain window below 49; zq3's is 52.
- **The overflow pool (D1, D2).** `hfs_controlled_bind_super` creates one
  ordinary package per mount (`session->cleanup_overflow`, 17 slots and
  3 Received). A cleanup package that is full borrows one child from it
  (gap resolution, a second uncertain exchange, a Received copy). It is never
  a request, holds no window slot and closes at `hfs_session_free`.
- **The floor.** Per mount 128 ordinary slots and 25 ordinary Received slots
  (w54 table above); two terminal mounts need reservations ≥ 512 and received
  ≥ 100, and `runtimeprep` 171 MiB of ordinary bytes per mount. The
  admission spec's four-mount positive was raised to 2048/512 (D15).
- **Terminal close.** The terminal inventory accepts the idle overflow pool
  and the unused PROCESS_EXIT unit of a process that never exited as known
  owners (closing refuses its PROCESS_EXIT; the unit returns at
  `hfs_session_free`).

Tests: controlled_received's `et4_test.inc` (unit charge, T13, closed
results for D8, admission matrix, T2, put sites), `--scenario cleanup` (T1,
T8), `--scenario window` (T12, real `controlledvalidation` with zq3's
Providers), `--scenario blocked-retire` (T3) and `--scenario
unclear-cleanup` (T5, the unit inside the uncertain request); `capture` (P8
race); `view --pressure` (P4, P5); `provision-slot-floor` and runtimeprep
(T10). The harness's default ordinary budget rose from 256 to 512 MiB: two
mounts' pools and units no longer fit 256 MiB beside the dirty scenario's
two leases. See the
[harness README](tests/controlled_received/README.md#prepaid-cleanup-units-and-the-claim-window-et4-kt4)
for what each checks and what is not covered.

The next candidate needs the guest kernel (0003, 0005) and `hfs-runtime-prep`
rebuilt; the daemon, the exporter and the window are unchanged unless the
window's generation reruns `runtimeprep`.

## A walk dentry's death forgets its PATH token (`at4`)

`hfs_d_revalidate` returns 0, so every walk of a name is a new LOOKUP, and
each LOOKUP issues a new PATH token. `hfs_inode_get` chained every token on
the inode until eviction. For an inode in use (an open file, a cwd, the
parent of an open file) that had no limit, and since et4 each token also held
its prepaid FORGET unit (7 slots, 2 Received) and a claim-window slot.

**Measured on main `a88a666`** (controlled_received `--scenario
path-tokens`, the actual `hfs_lookup_once` and inode lifetime code, the real
host, zq3's host window of 52), a file held open and stat'ed:

| Guest budget | Stats that succeeded | First refusal | Tokens on the inode |
|---|---|---|---|
| harness default (8,192 reservations) | 42 | ENOSPC, **claim window** (47 units) | 43 |
| r28's lab budget (1,024 reservations, 256 Received, 512 MiB) | 35 | ENOSPC, **ordinary lane**, Received 126 of 128 | 36 |

So with the lab's budget the lane's Received slots bind before the window.
Both refusals are clean (no block), but `stat` fails.

**The bound and the spec behind it.** The protocol spec
([Retained-9p-protocol.md](../../../docs/spec/Retained-9p-protocol.md)):
"Each issued PATH token owns one reference. `FORGET` closes that exact token
with `count=1`; it never aggregates other tokens for the same object", and
"Inode aliases retain each issued path token separately until their last
local reference disappears." So tokens may be neither merged nor reused, and
the guest may not refuse to keep one. What the spec ties a token's life to
is its last local reference. A walk's token is carried by exactly one
dentry (`d_fsdata`), but readers copy it under `d_lock` (`hfs_dcap_write`:
LOOKUP, CREATE, MKDIR and SYMLINK parents, LINK, RENAME, GETATTR, SETATTR,
TRUNCATE, OPEN, READLINK) and send the copy after unlocking; each such
in-flight copy is a local reference too. The inode's own grant
(`HFS_I(inode)->object`, the first lookup's) is also held by the inode,
which sends it for GETATTR and the other inode calls.

**The fix** (patches 0002 and 0003, `hfs_protocol.[ch]`, `hfs.h`,
`hfs_inode.c`):
- **Dentry death:** a new `d_iput` operation, `hfs_d_iput`. When a positive
  dentry loses its inode (`__dentry_kill`, or `d_delete` after unlink), it
  takes its token's forget record off the inode's chain under `i_lock`
  (`hfs_inode_unlink_forget`) and retires it (below), then calls `iput`.
  The inode's own grant is never taken; it goes at eviction as before.
- **Alias replacement:** `hfs_lookup`'s directory-alias branch, which
  replaces the alias's grant with the new lookup's, retires the old token
  the same way (`hfs_dentry_forget`). It is never deferred to the alias's
  death: a cwd walked again and again would otherwise grow without limit.
- **In-flight readers** (round 2, the review's race): `hfs_dcap_write`
  takes a reader reference on the dentry grant it copies (`readers` on the
  dentry's `struct hfs_cap`, under `hfs_grant_lock`, which nests inside
  `d_lock`) and records it in the argument buffer; `hfs_buf_free` drops it
  (`hfs_grant_put`). Every reader frees its arguments after `hfs_call`
  returned, so after the host answered the request, or it failed numbered
  or never went out. `hfs_grant_retire` queues the FORGET at once when no
  reader holds the grant, and otherwise parks the record on the grant;
  the last reader's drop queues it. The grant itself is freed by the last
  of its dentry letting it go (`hfs_grant_detach`, from `d_release`, the
  alias branch and `hfs_dentry_attach`) and its last reader. Without this,
  a reader that copied T_old before a walk replaced it was numbered after
  FORGET(T_old) and refused (the red-first run below).
- `hfs_inode_link_forget` now sets the record's session before linking it.

- **The bound:** an inode holds its own grant, one token per live dentry
  carrying one, and the replaced tokens whose copies are still in flight
  (each until that request is answered). A held-open file stat'ed
  repeatedly holds 2, a cwd walked repeatedly also 2 (measured).
- **Exactly once:** a record leaves the chain under `i_lock` once, so
  eviction never sees it again. It is then queued by exactly one of
  `hfs_grant_retire` (no readers) or the drop that takes the reader count
  to 0 (it clears the parked record under `hfs_grant_lock`). Each token has
  one record, and a second forget of the same token finds nothing. FORGET
  count stays 1. A reader pins the dentry it copied from (and with it the
  inode and the mount), so the parked record, the grant and the session
  outlive every reference.
- **Units and window:** the FORGET runs on the record's own prepaid unit,
  as at eviction (et4); a refusal before numbering keeps the unit on the
  record for `hfs_session_free` (P9), also as before.
- No protocol, host, daemon, exporter or window change. `d_revalidate` is
  unchanged: revalidating a cached dentry instead would need the s64 Stale
  fallback limited to fd callers first, and would keep more cached tokens.

**Tests** (controlled_received `--scenario path-tokens`, a new stage of
`both`; see the [harness README](tests/controlled_received/README.md#path-tokens-of-repeated-lookups-at4)):
- **Red first:** `RepeatLookupTokens` failed on main as in the table above.
  With the fix all 130 stats succeed on both budgets, the inode holds at
  most 2 tokens, every issued token has exactly one FORGET CALL, and the
  window and the lane end at their exact baseline.
- `RepeatLookupCases`: a different inode, two live dentries of one inode,
  the object dentry dying first, the alias replacement (the actual
  `hfs_lookup` branch, on a modelled `d_splice_alias` that returns the
  alias), a lookup inside `d_iput`, a lookup after the last reference, and
  a rename and an unlink between lookups.
- `RepeatLookupAlias` (round 2, `PATH_TOKEN_ALIAS`): a directory in use (a
  cwd) walked 60 times through the actual `hfs_lookup` alias branch holds
  at most 2 tokens; then two readers copy the cwd's token with the actual
  `hfs_dcap_write`, a walk replaces it, the session's worker runs, and only
  then do the readers send. Both GETATTRs must succeed; the first reader's
  `hfs_buf_free` queues nothing, the second queues FORGET(T_old) once.
  63 tokens, 63 LOOKUP and 63 FORGET CALLs, window and lane back at
  baseline. **Red first:** on the round-1 commit `6821514` the 60 walks
  pass, but the first reader is answered -13 after the replacement had
  queued FORGET(T_old).
- **Mutations** (each killed by `Alias` or `Cases`): the alias branch
  without its forget; `hfs_grant_retire` forgetting while readers hold the
  grant; the last reader's drop never queueing the parked record; and,
  redone on the round-2 code, `d_iput` without its forget, the object
  grant taken, any token taken, the record left on the chain, and
  `hfs_grant_retire` never queueing.

**Other harnesses.** `view` and `reclaim` copy `hfs_inode.c` by text
range; their ranges now skip `hfs_inode_unlink_forget`, the `hfs_grant_*`
reader references and `hfs_dentry_forget`, and take `hfs_forget_queue`,
which eviction calls. `setattr` compiles `hfs_d_iput` (in its `hfs_dops`
range), `hfs_lookup`, and the actual `hfs_dcap_write`, `hfs_grant_put` and
`hfs_grant_detach` (its requests take and drop reader references through
the real `hfs_buf_free`), with an `hfs_dentry_forget` and
`hfs_forget_queue` that fail the test if called. `view --pressure` and
`setattr` pass. `reclaim` already
failed to compile at `a88a666`, on et4's `hfs_call_cleanup` and
`hfs_cleanup_reserve_put` in `hfs_forget_work` (inferred from the errors;
not run on main), and still does.

**Not covered / not changed:** the VFS itself (`d_invalidate`,
`d_splice_alias`, the dcache) is modelled, not run. The race test's readers
are GETATTRs; the other readers share `hfs_dcap_write` and free their
arguments after `hfs_call` (checked by reading every call site, not run
concurrently). The interleaving is driven deterministically, not by real
threads. An ie4 LOOKUP whose view
target moved on an existing inode still links its token until eviction
(`hfs_inode_get_fail`); it has no dentry. Cached positive dentries of
distinct names each keep their inode, token and unit until memory pressure
(bt4's growth, now with a unit for positive ones; ended by bt4,
[below](#an-unused-dentry-is-not-kept-bt4)).

The next candidate needs the guest kernel rebuilt (0003). The daemon, the
exporter, the window and `hfs-runtime-prep` are unchanged by at4.

## The guest poll worker, tested on its actual code (`er4`)

aq4 only read the guest's poll worker. `view --pressure` now compiles it:
`hfs_mmap_poll` (the guest VIEW_WAIT, which the backend maps to native
VIEW_POLL), `hfs_mmap_event_check` with its helpers, and the event executor
loop `hfs_mmap_events`, plus `hfs_uuid` and `hfs_policy_uuid` for the
recall UUIDs. The fixtures are in `tests/pressure/poll.c`:

- `hfs_control` plays a script of host replies, one per exchange, and sets
  the frame metadata that the real transport sets. It records each
  after_sequence from the payload bytes sent.
- The provider's `view_event` verifier.
- `hfs_mmap_process`, which records the events it takes. It models one
  rule only: a RECALL for a recall other than the one in progress is
  refused with -ESTALE.
- The two workqueues, run one item at a time with the executor first.
  Concurrency comes from hooks that run while an exchange is in flight.

Every case uses a fresh session and view, and every run is bounded.

**Cases.**

- After EMPTY the worker polls again for the same after_sequence. It
  reposts after 10 ms, so it never spins.
- A missed EMPTY is no delivery. That covers a reply delayed by 3 s, past
  lib9p's window, while the recall moved on, and the aq4 order where the
  host answers EMPTY although it holds the event. The next poll asks after
  the same sequence and the event is taken once. A gap (3 to 7) is
  accepted, because host sequences are per controller.
- These replies stop the worker with -EPROTO and keep the reply:
  - a malformed EMPTY: a non-null event, an extra key, an unknown or
    lowercase status, or a missing key;
  - an EVENT of another session, channel, frame kind, minor or domain;
  - an untransported EVENT, or one without a native cell;
  - an EVENT with sequence 0 or a null recall.
- A refusal by the native verifier stops the worker with its own errno.
- A duplicate EVENT (also a delayed one) or an older one stops the worker
  with -ESTALE. Each event is taken once.
- After any refusal, after_sequence stays at the last accepted EVENT and
  nothing more is sent.
- An EVENT of another recall passes the poll, which does not own recall
  order. The executor refuses it and the worker stops with no further
  VIEW_WAIT.
- A transport error (-ETIMEDOUT, -EHOSTDOWN, -EPROTO, -ESTALE, -EIO,
  -EAGAIN), on the first poll or after an EVENT, stops the worker. Nothing
  is retained and nothing more is sent. Since `bu4` the fixture blocks the
  session for these, as the real `hfs_control` does after an uncertain
  exchange; the -EAGAIN refused before sending is a separate case (see
  `bu4` below).
- With three accepted events queued, the fourth poll sends nothing and is
  reposted only when the executor takes one.
- The executor retries a busy event (-EAGAIN, then -EBUSY) and takes it
  once.
- Races:
  - The executor takes event 1 while the next VIEW_WAIT is in flight;
    that poll asked after 1.
  - The executor fails while a VIEW_WAIT is in flight. An EVENT reply is
    kept but not taken, an EMPTY is dropped, and no VIEW_WAIT follows.
- Shutdown (`stopping`):
  - A poll that has not run sends nothing.
  - An EMPTY in flight is not reposted.
  - An EVENT in flight is kept for inspection and not taken.
  - Nothing is queued afterwards, and no error is recorded.

**No bug found in the poll loop; no patch changed.** Seven mutations of
`hfs_mmap.c` in a prepared tree were each run once. Six fail the new cases;
the seventh survived and the shutdown case was tightened until it failed
too:

| Mutation | Failing check |
| --- | --- |
| M1: no repost after EMPTY | `sent 1 (after 0)` |
| M2: `sequence < after` | duplicate taken twice: `taken 2 (2 2)` |
| M3: after_sequence from `completed` | `after 0 0 0 3` in the full-queue case |
| M4: `delivered` set before the sequence check | `pt_stale_event` |
| M5: EMPTY advances `delivered` | `after 0 1 2`, nothing taken |
| M6: EMPTY reposted at once | `pt_empty_repolls` delay check |
| M7: reposting after `stopping` | `pt_shutdown` |

After the mutations the file was restored and `prepare.py --verify` passed.

**Finding, not changed.** The worker stops for good on any `hfs_control`
error, -EAGAIN included. `hfs_control_request` returns -EAGAIN before
admission when no reserved cell (64 to 79) is free. Nothing is issued and
the session is not blocked. The worker still fences the view and blocks
the session. The event executor retries the same -EAGAIN from its ACK
after 10 ms. The worker cannot tell this refusal from an uncertain
exchange, which `hfs_control` has already blocked. A retry could be
limited to an unblocked session. That case is pinned as today's behaviour
and needs a decision. Reaching it needs 16 reserved commands in flight in
one session, which no lab run has shown. (Decided and changed in `bu4`,
next section.)

**Not covered:** the real `hfs_mmap_process`, which a fixture replaces, and
the transport's cell and hash matching, which belongs to the `transport`
suite. The real kernel workqueues, scheduling and lib9p are not run.

## The poll worker retries a VIEW_WAIT refused before sending (`bu4`)

er4's finding, fixed. `hfs_control` returns -EAGAIN before it sends when all
16 reserved cells (64 to 79) of the session are busy. Nothing was sent and
the session is not blocked, but `hfs_mmap_poll` stopped for good on it:
view fenced, session blocked.

**The rule** (`hfs_mmap_poll_busy`, patch 0004):

- **What is retried.** Only -EAGAIN from `hfs_control` while
  `session->blocked` is clear. A VIEW_WAIT that was sent and failed is an
  uncertain exchange, and `hfs_control` blocks the session before it
  returns. So -EAGAIN on an unblocked session means nothing was sent, and
  asking again cannot duplicate or lose an event (after_sequence is
  unchanged).
- **Never while blocked.** A blocked session gets no retry, whether this
  VIEW_WAIT or another exchange blocked it.
- **Delay.** `HFS_POLL_BUSY_RETRY_MS`, 10 ms: the event executor's retry
  delay and the poll's own delay after EMPTY.
- **Bound.** `HFS_POLL_BUSY_RETRIES_MAX`, 3000 retries in a row: about
  30 s, and more where a 10 ms delayed work is rounded up to a longer tick
  (HZ 100) or the worker is scheduled late. The event executor's retry has
  no bound; this one has. 30 s is the transport's deadline: each exchange
  that holds a reserved cell ends within it, and then frees the cell or
  blocks the session, so the 16 holders that caused the first refusal are
  gone by then. That is no guarantee of a free cell. The poll takes no turn
  among the reserved callers, so with more than 16 of them others can take
  every freed cell and the poll can starve past the bound; it then stops
  as it did before bu4. Any other outcome of `hfs_control` (a reply or
  another error) starts the count again. Both constants are in
  `hfs_view.h`.
- **At the bound.** One more refusal stops the worker as before (-EAGAIN,
  view fenced, session blocked). Its line names the step
  `VIEW_WAIT busy retries exhausted` in place of `VIEW_WAIT`:

  ```text
  9p-hfs: session <uuid> view control worker stopped, error -11, exporter ERROR -, at VIEW_WAIT busy retries exhausted (event -, ack -, host status -, view phase LIVE, recall -); later operations on this mount fail
  ```

- **Everything else is fatal at once, as before.** That includes the 30 s
  timeouts of zq3-r29 R29-4 (-110, -112), sent or not.
- `stopping` ends the retry like every other repost.

**Red first** (unchanged kernel source, new cases): `view --pressure` failed
in `pt_busy_retry`: the worker stopped with `error -11 ... at VIEW_WAIT` on
the first refusal, then `er4: sent 0 (after), taken 0 ()`.

**Tests** (`view --pressure`, `tests/pressure/poll.c`). The fixture
`hfs_control` now fails in the real one's two ways: `PT_ERROR` is an
uncertain exchange (sent, session blocked), `PT_REFUSED` a refusal before
sending (nothing recorded as sent, session untouched).

- `pt_busy_retry`: refusals on the first poll, after an EVENT and after an
  EMPTY. The worker survives without fence or log line, reposts after
  10 ms, asks after the same sequence, and takes each event once.
- `pt_busy_bounded`: 3000 refusals, a reply, and 3000 more leave the worker
  live (the count starts again). 3001 in a row stop it with the line
  above, after exactly 3001 calls.
- `pt_busy_blocked`: a refusal while another exchange blocked the session
  stops the worker at once. A refusal while `stopping` is neither reposted
  nor an error.
- `pt_transport_error` (er4's -EAGAIN case, kept): the -EAGAIN of an
  uncertain VIEW_WAIT stops the worker at once.
- `pt_refused_fatal`: -ETIMEDOUT, -EHOSTDOWN, -ENOMEM, -EBUSY, -ESTALE and
  -EIO returned before sending, on an unblocked session, each stop the
  worker at once.

**Mutants** of `hfs_mmap_poll_busy`, each run once in a prepared tree and
each failing `view --pressure`:

| Mutation | Failing case |
| --- | --- |
| No `session->blocked` check | `pt_transport_error` (-EAGAIN) |
| Bound off by one (`>` for `>=`) | `pt_busy_bounded` |
| Count never started again | `pt_busy_bounded`: `busy retries exhausted` after the reply |

The tree was restored afterwards (byte-identical to a fresh one).

**Review round 1.**

- `hfs_mmap_poll` had grown past 50 lines and was split, behaviour
  unchanged, into `hfs_mmap_poll_send` (the exchange and the retry),
  `hfs_mmap_poll_take` (EMPTY or EVENT) and `hfs_mmap_poll_failed` (the
  stop). The two constants moved to `hfs_view.h`.
- `controlled_received` no longer compiled: its `build.py` copies the
  control worker's functions from `hfs_mmap.c` one by one, by name
  (`control_names`), and did not have `hfs_mmap_poll_busy`. The first
  round had run only the view harnesses and reasoned that an unchanged
  `struct hfs_session` left the others alone; that missed extraction by
  name. The list now has the four new functions. No other harness lists
  `hfs_mmap_poll` by name (`view/run.py` takes a source range).
- What the retry does in `controlled_received`: that harness compiles the
  actual `hfs_control_request`, so a -EAGAIN there is the real refusal
  with 16 reserved cells busy. Its work queues ignore the delay and run
  one item per explicit step. A refused poll is therefore queued again and
  refused again on each step, at most 3000 times before it stops as
  before; `flush_workqueue` aborts after 128 steps. So a stuck set of
  cells cannot become an endless loop. It is quieter than before bu4,
  though: the session is no longer blocked by the first refusal, so a case
  that only checks `!blocked` after one step would not see it.

**Proof.** The series was regenerated with `export.py --task bu4` (only
0004 changes: `hfs_mmap.c`, `hfs_view.h`). A fresh `prepare.py` tree
applies it with fuzz zero. `build.py --module-objects` compiles `fs/9p/`
and `net/9p/` in both passes without a warning, and `test_build.py` passes
(31). The full sweep (`sweep.py`, 6 GiB cap, all three inputs, `--timeout
1800`) on that tree: 22 passed, 0 failed, 2 skipped (`common` and
`pressure`, which have no harness of their own), exit 0;
`controlled_received` 60.2 s, `controlled_provider` 18.9 s. `view` and `view --pressure` also pass
without `--sanitize`.

**Not covered:** as for er4. In `view --pressure` `hfs_control` and its
cell table are a fixture, and no case of `controlled_received` fills 16
real reserved cells, so the refusal is never produced by the real
admission code in a test. No lab run has shown it. No Go change.

## Why `provider` misses the 1 s window with the poll worker on (`cr4`)

After aq4, `provider` still sometimes missed lib9p's 1 s window on its
first nested WAIT, with `POLL_WORKER` on (final-provider-1: Polls 2,
1.94 s; the aq4 reviewer's provider-1: twice Polls 2, 1.62 and 1.81 s).
cr4 found the cause: the host was short of CPU. No EVENT was lost, and no
defect was found in the product or the harness. Nothing in the kernel, the
daemon, lib9p, the window or the attempt limit changed. Only the log and
the documentation did.

**What decides a miss.** lib9p's `_wait_step` checks the deadline only
when it reads an EMPTY answer. In `provider` the WAIT sends poll 0, then
poll 1; the release is nested at the first yield after poll 1 is sent;
poll 2 follows poll 1's EMPTY answer. Polls and the release share one
host control worker, so poll 2 runs after the release and gets its EVENT.
So once poll 0's answer came in time (else aq4's first failure), the WAIT
misses exactly when poll 1's EMPTY answer is read after the deadline. A
later EVENT does not matter: a forced run got the EVENT after 1.93 s,
because its poll 2 was sent in time.

**Measurements.** The timeline now also shows the host worker's job stages,
the time spent in host calls, and the CPU time used during the WAIT, by
whom, on which CPUs (see the `controlled_received` README). All runs used
the same prepared tree (fuzz 0), under the harness lock and a 6 GiB cap.

| Runs (2026-12-06) | Attempts | Misses | Poll 1's answer read at (ms) | WAIT (ms) |
| --- | --- | --- | --- | --- |
| 40 unforced, 1-minute load below 4 at the start | 40 | 0 | 214 to 619, median 300 | 447 to 997, median 594 |
| 5 forced: two busy loops pinned to CPUs 0-1 | 11 | 7 | misses 1045 to 1392; passes 673 to 824 | misses 1576 to 2283 |

- **Forced:** two `while :; do :; done` loops were pinned to CPUs 0-1,
  where run.py pins itself and the consumer (other sessions also raised
  the 1-minute load to 5 to 9 then). Each forced WAIT lost 1.8 to 3.6 s
  of CPU time on those two CPUs to other processes. h-3 failed like
  r28's second failure: "actual multipoll EVENT receipt missing after 4
  attempts", every attempt Nested, PENDING, Polls 2. After each miss the
  next WAIT got the release's EVENT from its only poll. The fixtures are
  under `/home/paul/tmp/claude/cr4/fixture-h-{3,4,5}`.
- **Unforced:** no misses. The WAIT's time follows the test process's own
  CPU time (570 to 1270 ms for the same work) and the pinned CPUs' clock
  (447 ms at 4.2 GHz, 786 to 857 ms at 2.6 to 2.9 GHz). The laptop's turbo
  clock drops when other cores are busy. The worst case, poll 1 read at
  619 ms (WAIT 997 ms), lost 420 ms of CPU to other processes.

**Where poll 1's read time goes** (ms; a typical unforced run, then the
range over the seven forced misses):

| Phase | Unforced | Forced misses | Whose |
| --- | --- | --- | --- |
| Poll 0: sent to admitted | 30 | 110 to 211 | host transport and bridge (write, queue, ledger saves, verification) |
| Poll 0: admitted to published | 49 | 205 to 346 | host controller and transport |
| Poll 0: answer read | 21 | 74 to 144 | guest FETCH cadence, host read |
| lib9p to poll 1 sent | 10 | 34 to 65 | guest, lib9p |
| Poll 1: sent to admitted | 36 | 126 to 208 | host transport and bridge |
| Poll 1: admitted to published | 60 | 276 to 388 | host controller and transport |
| Poll 1: published to header read | 29 | 71 to 163 | harness worker pass (at the release's next yield) |
| Poll 1: body read | 23 | 32 to 141 | host read |

Every phase grows about threefold, the harness's share too. The host is
the test process run with `-race`: in an unforced WAIT it uses 0.6 to 1.3 s
of CPU time on two CPUs (GC 7 to 9 %), the consumer only 20 to 60 ms. Its
synchronous host calls alone take 160 to 380 ms. So the WAIT is CPU-bound,
and anything that takes those two CPUs, uses their SMT siblings or lowers
their clock stretches it. The two earlier misses fit that, but their
CPU use was not recorded, so this is a lead, not proof. The reviewer's run
overlapped another harness, which run.py pins to the same two CPUs.
final-provider-1 ran from 10:12:18 to 10:13:16 (+02:00, 2026-11-30); by
its log's write time, another project's golangci-lint ended at 10:13:04.
On 2026-12-06 the GNOME indexer (`localsearch-3`) also used about one
whole CPU all the time.

**Harness share.** The harness's poll worker pass runs only at the nested
release's yields (aq4), so poll 1's published answer waited 20 to 70 ms
unforced and 71 to 163 ms in the forced misses. A real exporter's worker
runs every 4 ms, though it would also wait for the same host read. In two
forced
misses poll 1 was published at about 960 to 974 ms, so a real worker
might have read it in time. This only matters once the host is already
about three times slower than unforced.

**Changed later (du4).** cr4 left two harness options open: run the
provider stage without `-race`, or pick idle CPUs on distinct cores
instead of CPUs 0-1. du4 took the second: `controlled_received/run.py` now
pins to the two least busy CPUs on distinct physical cores from a 1 s
sample, and `HFS_HARNESS_CPUS` overrides the choice (see "The harness pins
to idle CPUs on distinct cores (`du4`)" below). `-race` and the 1 s window
are unchanged, so a miss means what it meant before; the retry and the
next-WAIT EVENT check still handle one.

## The charge-pressure lines show Received credits (`dt4`)

Since 8r4 a closed completion package returns its unused slots but keeps a
Received slot for each Received child (and for a plain child once the plain
slots are used up). Received can then run out before the lane's slots or
bytes, and `hfs_controlled_received_reserve` fails ENOSPC. The two
charge-pressure lines showed only bytes and slots, so that shortage was
invisible.

**Change.** `hfs_controlled_lane_usage` also takes the lane's Received
credits from the same snapshot: used (`hfs_controlled_nr_control_received`,
or the ordinary remainder) of the lane's half of `budget.received`, as
`hfs_controlled_received_reserve` compares them. `hfs_lane_text` prints
them as a last field, after the outcome, so every existing field, its
order and the `slots; <outcome>` text stay the same. Without a controlled
mount nothing is added. Old and new lines:

```text
9p-hfs: session <uuid> retired under charge pressure: own retire <errno> freed <n> requests, view retire <errno>, <k> of <m> other sessions freed <n>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; <outcome>
9p-hfs: session <uuid> charge still failed after the retry: error <errno>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; the charge fails

9p-hfs: session <uuid> retired under charge pressure: own retire <errno> freed <n> requests, view retire <errno>, <k> of <m> other sessions freed <n>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; <outcome>; Received <used> of <limit> credits
9p-hfs: session <uuid> charge still failed after the retry: error <errno>, <lane> lane used <bytes> of <limit> bytes, <slots> of <slot limit> slots; the charge fails; Received <used> of <limit> credits
```

The series was regenerated with `export.py --task dt4` (0003:
`hfs_session.c`; 0005: `hfs_controlled.[ch]`). This lands on main for a
later candidate. The r29 candidate's pinned patches and evidence are
unchanged.

**Consumers checked.** No parser in `tools/lab` or `tools/integration`
reads these lines; `tools/lab/retained9p` only mentions them in comments.
The run sheets (zq3-r23 to zq3-r29 filled plans), `docs/lab/zq3-run-plan.md`
and `docs/design/et4-cleanup-reserves.md` match `charge still failed after
the retry`, `retired under charge pressure`, `<lane> lane used X of Y
bytes, S of L slots; <outcome>` and `…; the charge fails` as prefixes or
substrings, which the new lines still contain. A reader that takes the
outcome as the end of the line will see one more field.
`controlled_received`'s `loggedLine` was the only code matcher.

**Tests:**

- **Red first:** controlled_received `loggedLine` now matches each whole
  line, anchored at both ends, and requires the trailing `; Received <n>
  of <n> credits` with the limit at half the rig's Received budget (2048)
  and the used count at most that. On the unchanged series,
  `TicketPackageRetirement` failed in both feature sets with `missing log
  line "retired under charge pressure: own retire -11 freed 0 requests,
  view retire -11, 0 of 1 other sessions freed 0" ... control lane used
  ...; "nothing freed, the charge fails"; Received ...`.
- **Green:** controlled_received `--scenario package` passes all five
  tests. A checked line: `charge still failed after the retry: error -28,
  control lane used 266321592 of 268435456 bytes, 69 of 4096 slots; the
  charge fails; Received 16 of 2048 credits`.
- A fresh `prepare.py` tree applies the series with fuzz zero, and
  `build.py --module-objects` compiles `fs/9p/` and `net/9p/` in both
  passes without warnings. `controlled_provider` and `test_build.py` pass.

Not covered: no harness drives Received to its limit, so no test shows a
line with Received exhausted while slots remain. Only the controlled
provider has the field; other providers log the lane name only, as before.

## `reclaim` builds again with prepaid FORGET units (`zt4`)

`reclaim` copies `hfs_forget_work` and `hfs_evict_inode` by text range. Since
kt4 (et4) these call `hfs_call_cleanup` and `hfs_cleanup_reserve_put`, which
the harness did not provide, so it stopped compiling (at4 noted this). The
kernel source and the text ranges are unchanged. `inode_test.inc` now adds
counted stand-ins, as `capture` does. `hfs_call_cleanup` checks that it got
the record's own unit slot, then forwards to the fixture `hfs_call` with
`control` set. On success it uses the unit and clears the slot, which models
numbering. On failure the unit stays on the record. The FORGET test gives
each record a unit and checks the following:

- eviction puts no unit for a queued record;
- the successful FORGET uses its unit;
- the failed FORGET leaves its unit on the record;
- every unit is returned exactly once by teardown.

**Red first:** on main `83dd6f3`, a fresh `prepare.py` tree gave
`inode.inc:33: implicit declaration of function 'hfs_call_cleanup'` and
`inode.inc:47: ... 'hfs_cleanup_reserve_put'`. **Green:** `reclaim` passes
both with `--sanitize` and without it.

No routine test compiles the harnesses (`test_harness_compat.py`, j45,
checks two known drifts by text: positional `Hfs9pVerifier` initializers
and `controlled_received`'s f45 clock and timing names; it builds
nothing). `test_build.py` is hermetic: it fakes
the kernel tree. Every harness needs a `prepare.py` tree, and many need
their own budget root, kernel headers or fixtures. So the only thing that
catches a harness drifting from the kernel source is a sweep over a
prepared tree: `sweep.py`, see [Harness sweep (`ru4`)](#harness-sweep-ru4).

## Harness sweep (`ru4`)

`sweep.py` runs every directory under `tests/` against one prepared tree and
prints one line per harness: `PASS`, `FAIL` (exit status or timeout, and the
log path) or `SKIPPED` with the reason. It exits 1 if any line is `FAIL`,
otherwise 0. Run it after every guest-patch change, and after any change to
the lib9p `hfs9p*` sources or headers the consumers link (j45: f45's new
`Hfs9pVerifier` field broke three consumers unnoticed):

```sh
systemd-run --user --scope -q -p MemoryMax=6G -p MemorySwapMax=0 \
  python3 tools/integration/linux9p/sweep.py \
  --source /owned/run/linux --output /owned/run/sweep
```

- **Tree.** `--source` names an existing `prepare.py` tree, which is checked
  with `prepare.py --verify` first. `--no-verify` skips that check, for a tree
  under edit before `export.py`. `--prepare` (with optional `--archive`)
  creates the tree instead; `--source` must then not exist.
- **Output.** `--output` must not exist. It receives `<line>.log` (the
  harness's stdout and stderr), `<line>/` (the harness's own output
  directory, where the compiler log is) and `sweep.json` (every result).
- **Lock and memory.** The sweep takes `flock` on
  `/home/paul/tmp/claude/harness.lock` itself (`--lock PATH` to change it),
  waiting at most `--lock-wait` seconds (default 1800), so do not wrap it in
  `flock` on the same path. It sets no memory limit: run it under the 6 GiB
  cap above. A harness killed by a signal is reported as `FAIL`; a kill by
  the cap is a finding, so do not raise the cap.
- **Timeout.** `--timeout` seconds per harness (default 300). A harness that
  exceeds it is reported as `FAIL`. Its process group gets SIGTERM, 5 s to
  clean up, then SIGKILL in every case, so a child that ignores SIGTERM
  does not survive.
- **No-op runs.** A harness that exits 0 is still `FAIL` if its output or a
  `*.log` in its output directory contains Go's `no tests to run`: a `-run`
  pattern that matches nothing must not count as a pass.
- **What runs.** The `HARNESSES` table in `sweep.py` has one entry per
  directory: the script, its arguments (`--sanitize` wherever the harness
  has it) and the inputs it needs. Harnesses compile and run in one step;
  none has a compile-only mode, and the C ones take seconds, so the sweep
  adds none. `readdir_cleanup/build.py` only compiles.
- **Skips.** `controlled`, `controlled_crypto`, `controlled_provider`,
  `controlled_received` and `mapped` need a budget root, and some also a
  `build.py --module-objects` header tree or a host tree. They run only
  when `--budget-root`, `--kernel-headers` and `--host-tree` are given
  (`--output` must then lie inside the budget root); otherwise their line
  is `SKIPPED: needs --budget-root, ... (not given)`. `common` (support
  files) and `pressure` (built by `view/run.py --pressure`, line
  `view-pressure`) have no harness of their own and say so.
- **New harnesses.** A directory without a table entry is not dropped. If it
  has a `run.py`, the sweep runs it with `--source` and `--output` only and
  marks the line `unregistered`; if it has none, the line is `FAIL`. A table
  entry whose directory or script is gone is `FAIL` too.

`test_sweep.py` (plain `python3 tools/integration/linux9p/test_sweep.py`)
drives the sweep over fake harness directories: pass, fail, timeout, skip,
missing and given inputs, unregistered directories, the lock, and the
refusals. It also checks the real table against the real `tests/`
directory, so a new directory without an entry fails that test.

Not covered: the sweep does not run `dirty/host_codec.py`,
`common/runner_monitor_test.py` or the sub-scripts of the budget-root
harnesses. Each harness runs once with its default arguments, so
`controlled_received` runs only its default `provider` scenario (not
`--scenario both` or the other scenarios), `controlled_crypto` and `mapped`
run without `--race`, and `mapped` gets no `--kernel-headers`.
`controlled_provider` is the harness most exposed to drift (`im4`), so a
sweep without `--kernel-headers` does not replace running it.

**The full sweep.** The three optional inputs are made like this, with `RUN`
a fresh owned directory that holds the prepared tree `RUN/linux`:

```sh
mkdir "$RUN/budget"
# --kernel-headers: the object-check tree. build.py wants the source and its
# output inside its budget root, so RUN itself is the budget root here.
systemd-run --user --scope -q -p MemoryMax=4G -p MemorySwapMax=0 \
  python3 tools/integration/linux9p/build.py --source "$RUN/linux" \
  --output "$RUN/object-check" --budget-root "$RUN" --module-objects
# --host-tree: a repository checkout (controlled_received copies
# producer_test.go and its host_test.go.txt from it). --budget-root: an
# empty owned directory; the sweep output goes inside it.
systemd-run --user --scope -q -p MemoryMax=6G -p MemorySwapMax=0 \
  python3 tools/integration/linux9p/sweep.py --source "$RUN/linux" \
  --budget-root "$RUN/budget" --output "$RUN/budget/sweep" \
  --kernel-headers "$RUN/object-check" --host-tree "$PWD" --timeout 1800
```

`--timeout 1800` leaves room for the `-race` stages of `controlled_provider`
and `controlled_received`, whose own stage bound is 1200 s. In the run below
the slowest line took 84 s on a shared host (load average 6-16 around the
run); the default 300 s would have been enough there.

**First full run, 2026-12-09**, tree prepared from main `c8641cc`, 6 GiB
cap, all three inputs given as above (`--host-tree` the ru4 checkout, same
commit plus this tool), `--timeout 1800`: 22 passed, 0 failed, 2 skipped,
exit 0. No harness is broken on main.

| Line | Result | Time or reason |
| --- | --- | --- |
| `capture` | PASS | 6.4 s |
| `codec` | PASS | 4.0 s |
| `common` | SKIPPED | support files, no harness |
| `controlled` | PASS | 39.3 s |
| `controlled_crypto` | PASS | 4.7 s |
| `controlled_provider` | PASS | 32.5 s |
| `controlled_received` | PASS | 84.3 s (scenario `provider`) |
| `cursor` | PASS | 0.7 s |
| `dirty` | PASS | 3.0 s |
| `huge` | PASS | 0.2 s |
| `leases` | PASS | 0.1 s |
| `mapped` | PASS | 12.6 s |
| `mount_hello` | PASS | 2.4 s |
| `policy` | PASS | 1.7 s |
| `pressure` | SKIPPED | built by `view --pressure` |
| `readdir_cleanup` | PASS | 1.6 s (compile only) |
| `reclaim` | PASS | 2.2 s |
| `requests` | PASS | 2.3 s |
| `root` | PASS | 3.9 s |
| `setattr` | PASS | 3.9 s |
| `tag` | PASS | 2.7 s |
| `transport` | PASS | 2.7 s |
| `view` | PASS | 5.3 s |
| `view-pressure` | PASS | 10.5 s |

Earlier the same day, the same tree gave 17 passed, 0 failed, 7 skipped
with no optional input, and 19 passed, 0 failed, 5 skipped with only
`--budget-root`. The `build.py --module-objects` tree built under the
4 GiB cap with exit 0.

## The harness pins to idle CPUs on distinct cores (`du4`)

cr4 found that `provider` misses lib9p's 1 s window when other work takes
the two CPUs that `controlled_received/run.py` pins itself, `go test -race`
and the consumer to. Those were always the first two allowed CPUs, 0-1
from a normal shell. So every harness pinned the same way competed for
them, as did anything else running there.

**Change.** `run.py` now calls `tests/common/harness_cpus.py` before the
first stage. It reads `/proc/stat` twice, 1 s apart, and takes the online,
allowed CPUs in this order: the mean busy share of the CPU's physical core
(`topology/core_cpus_list`, so a busy SMT sibling counts against it), then
the CPU's own busy share, then its number. It takes one CPU per core, and
reuses a core only when there are fewer cores than two. The choice and its
load go to the log as one line, and to `harness-cpus.json` in the output
directory:

```text
harness cpus: pinned to 1-2 (least busy CPUs on distinct cores, from 0-7 over 1.0 s); busy % cpu1 31.6 (core 44.1), cpu2 51.5 (core 52.0)
```

`HFS_HARNESS_CPUS=<CPU list>` skips the sample and pins to that list, if
every CPU in it is allowed; otherwise run.py stops. `HFS_HARNESS_CPUS=0-1`
restores the old pinning. The list need not name two CPUs: one CPU or more
than two are accepted and pinned to as given, while `GOMAXPROCS` stays 2.
An empty value (`HFS_HARNESS_CPUS=`) is not "unset": it is a bad CPU list
and run.py stops. If no CPU's counters advanced during the sample, the
choice falls back to the lowest allowed CPU numbers and the log line ends
`; load unknown: no CPU counters advanced` (bv4).
`-race`, `GOMAXPROCS=2`, the 1 s window, the
attempt limit and cr4's CPU timeline lines are unchanged. The timeline
reads the allowed CPUs from `/proc/self/status`, so it follows the choice.

`cpuSince` in `host_test.go.txt` subtracted `uint64` readings unguarded. A
reading is 0 when `/proc` cannot be read (the consumer has exited, say), so a
failed reading after a good one wrapped to about 1.8e19 ms. `tickDelta` now
clamps each delta at 0, and the GC share too.

**Tests:**

- **Red first:** `harness_cpus_test.py` with the old rule (the first two
  allowed CPUs, moved unchanged into `choose_cpus`):
  `test_busiest_cpus_zero_and_one_are_avoided` failed with `[0, 1] != [2,
  3]`, CPUs 0-1 fully busy and the others idle. `TestControlledReceivedCPUSinceClamps`
  with the unguarded subtraction logged `consumer 18446744073709551546,
  allowed cpus busy 18446744073709548616 ...`.
- **Green:** the 15 tests in `harness_cpus_test.py` pass: idle cores win,
  a busy sibling counts against its core, only allowed and online CPUs are
  chosen, one-core and missing-topology fallbacks, the override (also
  refused outside the allowed set or malformed), list parsing, and the
  sample delta on fake `/proc` and `/sys` trees. Run them with
  `python3 tools/integration/linux9p/tests/common/harness_cpus_test.py`.
  `TestControlledReceivedCPUSinceClamps` needs no consumer; it runs with an
  overlay that maps `host_test.go.txt` to
  `internal/controlledruntime/c6_actual_received_test.go`, which
  `cpu_since_test.py` does since bv4 (below).
- **End to end** (2026-12-06, a fresh `prepare.py` tree, harness lock, 6
  GiB cap): `run.py --scenario provider` chose CPUs 1-2 and passed in 136 s.
  The laptop was loaded (1-minute load 14.5 on 8 CPUs), so no core was idle:
  attempt 1 missed the window (Polls 2, 1.72 s) and the retry got the
  EVENT. The WAIT's timeline showed `others 1850` ms of 3420 ms on the
  chosen CPUs.

**Not covered:** picking CPUs cannot help when every core is busy, as in
the run above. du4 changed only `controlled_received/run.py`; the other
runners followed in bv4 (next paragraph). The choice
is made once at start, so load that moves onto the chosen CPUs later still
slows the run. Two harnesses that start at the same moment can choose the
same CPUs.

**Every runner pins this way (bv4).** `harness_cpus.pin_harness(output)`
chooses the CPUs, pins the process, writes `harness-cpus.json` to the
output directory and prints the `harness cpus:` line. Every script under
`tests/` that pins now calls it, so `HFS_HARNESS_CPUS` works for all of
them:

- `controlled_received`: `run.py`, `compile_run.py`, `kernel_run.py`,
  `policy_run.py`
- `controlled/run.py`, `controlled_crypto/run.py`,
  `controlled_provider/run.py`, `mapped/run.py`
- `capture/run.py`, `dirty/run.py`, `dirty/host_codec.py`, `huge/run.py`,
  `reclaim/run.py`, `requests/run.py`, `root/run.py`, `root/capture.py`,
  `view/run.py`
- `controlled/build.py` and `mapped/build.py`, which print the line but
  write no `harness-cpus.json` (their output directory is the build
  product)

A process that already has no more allowed CPUs than it wants keeps them
without a sample, and the line says `every allowed CPU`. That is the case
for a `build.py` started by an already pinned `run.py`. The `affinity`
field in the receipts of `controlled/run.py`, `dirty/host_codec.py` and
`view/run.py` still lists the CPUs pinned to. Nothing else in the runners
changed.

`harness_cpus_test.py` holds the guard: it scans every `.py` and `.sh`
under `tests/` and fails if one sets or reads the CPU affinity itself
(`sched_setaffinity`, `sched_getaffinity`, `taskset` and similar), or if
the scripts calling `pin_harness` are not exactly the list above. A new
runner that pins must call `pin_harness` and be added to
`PINNING_RUNNERS` there. Red first: with `pin_harness` holding the old
rule, `test_pin_avoids_cpus_zero_and_one_when_they_are_busiest` failed
with `[(0, [0, 1])] != [(0, [2, 3])]` on fake `/proc` and `/sys` trees.

Full sweep with the change (2026-12-09, the ru4 tree and header tree, a
fresh budget root, 6 GiB cap, `--timeout 1800`): 22 passed, 0 failed, 2
skipped, exit 0, as before. 13 output directories got a
`harness-cpus.json`. The runs chose, among others, CPUs 6-7, 4-5, 1,7, 2,5
and 0,6, with the chosen cores 0 to 16 % busy; the three `build.py` runs
logged `every allowed CPU` for the pair their `run.py` had chosen.

Not changed: the kernel build tool `build.py` in this directory (not under
`tests/`) still builds on the first two allowed CPUs; `test_build.py` pins
that.

**`TestControlledReceivedCPUSinceClamps` runs from a Python test (bv4).**
`tests/controlled_received/cpu_since_test.py` runs it through the same
overlay as `run.py`; it needs Go but no prepared tree, consumer or budget
root, and is skipped with the reason when there is no `go` command. Its
second test runs a copy of `host_test.go.txt` with `tickDelta`'s clamp
removed and expects the Go test to fail with the wrapped number. Run it
with `python3 tools/integration/linux9p/tests/controlled_received/cpu_since_test.py`
(about 35 s). No `run.py` scenario selects the Go test, and the sweep
does not run `*_test.py` files, so this file must be run by name.

## Which bound gave msync its ETIMEDOUT after 40 s (`ev4`, zq3-r29 R29-4)

In R29-4 `msync(MS_SYNC)` returned ETIMEDOUT 40.0 s after its invoke, while
every guest bound on that path is 30 s. No code changed for this section.
Line numbers are those of the patch files under `patches/`.

**The bound (settled).** It is the 30 s deadline of the `VIEW_RELEASE`
exchange, `.deadline = jiffies + 30 * HZ` in `hfs_view_exchange`
(0004:3819). The path:

- `hfs_fsync` calls `hfs_mmap_sync` first (0003:7699-7702);
- `hfs_mmap_sync` finds a dirty page and calls `hfs_mmap_pressure(view,
  false)` (0004:6927-6928);
- `hfs_mmap_pressure` releases one published cache lease with
  `hfs_lease_release` (0004:6421), which sends `VIEW_RELEASE` (0004:4278);
- the host starts the recall and answers PENDING while any recall runs
  (`internal/viewcontrol/tickets.go:547-548`), so the guest polls
  `VIEW_QUERY` every 10-12 ms;
- `hfs_view_exchange_poll` returns `-ETIMEDOUT` at the deadline
  (0004:3743-3745). The ticket is marked uncertain and the session is not
  blocked, which matches the guest log: no line at the msync return;
- `hfs_mmap_sync` returns that error (`writeback ?: err`, 0004:6934), and
  `hfs_fsync` returns before it sends SYNC.

The host state agrees: in the controller ledger saved after the failure the
`VIEW_RELEASE` ticket is still PENDING. The later 30 s view wait of
`hfs_begin_cap` (`HFS_VIEW_ENTER_WAIT_MS`) was never reached. It is not the
`DRAIN_WRITE` QUERY window either: that one belongs to the drain worker and
ended 1.83 s after msync returned (dmesg 584.29 against 582.46).

**No 10 s or 40 s constant exists.** The patches have no such constant, no
retry budget on this path and no drain-write retry loop: `hfs_mmap_drains`
calls `hfs_dirty_drain` once per dirty page and fails the worker on the
first error (0004:5657-5663). The bounds near this path are 30 s
(`30 * HZ`, `HFS_VIEW_ENTER_WAIT_MS`, `HFS_ALLOCATION_WAIT_MS`,
`P9_HFS_REPLY_WAIT`), 5 s (`HFS_PRESSURE_HOLD_MS`), 2 s
(`HFS_UNMOUNT_SETTLE_MS`) and 1 s or less.

**Why 30 s took 40 s (inferred, not measured).** The deadline is counted in
jiffies, and the guest's jiffies ran slower than its clock:

- The run's kernel (6.1.190-hfs-xz3) was built with `CONFIG_HZ=250`,
  `CONFIG_HZ_PERIODIC=y` and without `CONFIG_NO_HZ` and
  `CONFIG_HIGH_RES_TIMERS` (the `.config` of the run's kernel build tree;
  the guest log's "RCU ... delay is 25 jiffies" fits HZ 250). A periodic
  kernel adds one jiffy per delivered tick, so a tick the hypervisor
  delivers late or merges is lost for jiffies. `CLOCK_MONOTONIC` reads the
  clocksource (hpet, after the guest marked tsc unstable at 15 s) and loses
  nothing.
- Arithmetic: `30 * HZ` is 7500 jiffies. msync took 582.462 - 542.417 =
  40.045 s, so jiffies advanced at 7500 / 40.045 = 187 per second, 75 % of
  250.
- Every other `30 * HZ` window of that attempt was stretched alike:

| window | start | end | length | jiffies/s |
|---|---|---|---|---|
| msync, `VIEW_RELEASE` exchange (0004:3819) | 542.42 | 582.46 | 40.0 s | 187 |
| m0 `DRAIN_WRITE` QUERY loop (0003:2793) | 18:52:54 | 18:53:33 | 39 s or more | 192 or less |
| m0 `DESCRIPTION_CLOSE` (same loop) | 582.46 | 621.77 | 39.3 s | 191 |
| m1 `DESCRIPTION_RELEASE` (same loop) | 18:54:11 | 18:54:54 | about 43 s | about 174 |

  The `DRAIN_WRITE` row needs no guest clock: its start and end are the
  host's first and last recorded refusal of claim 337 (39 refusals at most
  one per second, so no single QUERY round stalled for seconds), and
  `hfs_request_run` checks its deadline after every PENDING reply
  (0003:2890-2892). zq3-r11 recorded a 43.6 s gap for a 30 s window too.

**What would decide it.** Nothing in the evidence reads jiffies directly.
In a running guest, sample `jiffies` from `/proc/timer_list` (or the
per-CPU `LOC` counts in `/proc/interrupts`) twice, 60 s of
`CLOCK_MONOTONIC` apart, under the run's load. About 250 per second would
refute the inference, and then the only other candidate is a single
exchange round that overran the deadline by 10 s, which the per-second
refusals rule out for `DRAIN_WRITE` but not for the `VIEW_QUERY` polls,
whose times nothing recorded. About 190 per second confirms it; then every
"30 s" guest bound in this README is about 40 s of wall time on this guest,
and host-side waits sized against 30 s need that margin.

**Measured in zq3-r30 (2026-12-11): confirmed.** The tool below sampled
the guest's jiffies (`times(2)`, HZ 250) against `CLOCK_MONOTONIC`
([record](../../../docs/lab/results/20261211-zq3-r30/README.md#guest-tick-rate)):

| Sample | Interval | Ticks per second | Ratio |
|---|---|---|---|
| Before T1, idle after READY | 30.059 s | 212.248 | 0.8490 |
| After T4, idle | 30.050 s | 237.102 | 0.9484 |
| Join of both, across T1 to T4 | 991.340 s | 169.405 | 0.6776 |

So under the cases' load a "30 s" guest bound was about 44 s of wall time
in that run (30 / 0.6776), a little longer than the 40 s inferred above.
The rate depends on load: both idle samples are faster than the join. The
clocksource was `hpet`, and every CPU's tick device was `lapic` with
`tick_handle_periodic`, as expected below. The decision rule below gives
"confirmed", and its recommendation (b) is task 1y4. T2 `sync` passed in
that run with ou4's daemon fix, so the stretched windows did not fail a
case there; they are still longer than the host bounds sized against 30 s.

**Measured again in zq3-r31 (2026-12-12), on the one-shot tick kernel
(1y4): fixed.** The same three lines read 1.0000 before T1, 1.0001 after
T2 and 1.0000 over the 725.8 s between them
([record](../../../docs/lab/results/20261212-zq3-r31/README.md#guest-tick-rate-and-clocks)),
so a "30 s" guest bound is 30 s of the guest's clock again, and the
guest's clock agreed with the workstation's to 0.13 s over 695.7 s.

### Measuring it in the next lab run (`fv4`)

Measured in zq3-r30 with this tool (the note above has the three ratios):
confirmed. The decision rule below was applied and option (b) taken; the
config change and the deadline audit are in
[the 1y4 section](#the-test-kernel-computes-jiffies-from-the-clock-1y4-zq3-r30-r30-3).
zq3-r31 ran the same lines on the 1y4 kernel: ratios 1.0000, 1.0001 and
1.0000, `verdict=ok` (results in that section).
The rest of this section is as written before that run. This part adds the
tool, the run-sheet step and the decision rule, and scopes the follow-up. No
patch, kernel config or Go code changed.

**The tool.** [`tools/lab/guest-tick-rate.sh`](../../lab/guest-tick-rate.sh)
(POSIX sh, read-only, run as root in the guest) samples a tick counter
twice against `CLOCK_MONOTONIC` and prints one line: interval, jiffies
delta, HZ, ticks per second, `ratio` to nominal and `verdict` (`ok` within
0.98 to 1.02, else `slow` or `fast`), then `#` lines with the config's tick
symbols, the clocksource and every tick device's mode, clock event device
and handler. `-c FIRST LAST` joins two saved outputs into the rate across
the whole span between them.

**Which counter.** Checked against the candidate's config
(`linux/config` of the r29 package, built from
[`kernel.config`](../artifacts/kernel.config) on `allnoconfig`) and the
prepared 6.1.190 source:

| Source | In the candidate kernel? |
|---|---|
| `/proc/timer_list` `jiffies: N` | No. The file exists (`timer_list.o` is always built, `CONFIG_PROC_FS=y`, mode 0400), but `print_cpu` prints that line only under `CONFIG_TICK_ONESHOT`, which needs `NO_HZ` or `HIGH_RES_TIMERS`. The `now at N nsecs` line (`ktime_get`) and the tick device blocks are there |
| `/proc/sched_debug` | No. Since 5.13 it is `/sys/kernel/debug/sched/debug`, and the candidate has no `CONFIG_DEBUG_FS` |
| `times(2)` return value | Yes: `jiffies_64_to_clock_t(get_jiffies_64())` (`kernel/sys.c`), jiffies in `USER_HZ` steps. The tool reads it and `clock_gettime(CLOCK_MONOTONIC)` in one `python3` process. This is what the tool uses on the candidate (`source=times`) |
| `/proc/stat` `cpu0` sum, `/proc/interrupts` `LOC` | Yes (`CONFIG_TICK_CPU_ACCOUNTING=y`): ticks taken by cpu0, not jiffies. Printed as cross-checks (`cpu0_ticks_per_s`, `loc0_per_s`) and used as the last fallback (`-s stat`) |

So ev4's "sample `jiffies` from `/proc/timer_list`" does not work on this
kernel; the tool picks `timer_list` by itself on a kernel that has the line
(after option (b) below). HZ comes from `/boot/config-$(uname -r)`, else
`/proc/config.gz` (the candidate has `CONFIG_IKCONFIG_PROC`), else `-z`.

**Checked locally.**
[`tools/lab/test_guest_tick_rate.py`](../../lab/test_guest_tick_rate.py)
runs the tool on fixture trees under `sh` and `bash`: a tree shaped like the
candidate's `/proc` at 187.5 ticks per second gives `ratio=0.7500
verdict=slow`, the verdict flips exactly outside ±2 %, each source and HZ
source is read, and unusable samples refuse. One smoke run measures this
laptop for 2 s (`ratio` near 1). That proves the arithmetic and the
parsing, nothing about bhyve. No guest was booted: this directory's
harness compiles the guest sources into user-space tests and builds no
bootable kernel or guest image, so there is no local guest to run it in.

```bash
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 300 python3 -B -m unittest discover -s tools/lab -p 'test_guest_tick_rate.py' -v
```

**In the run.** The [run-sheet step](../../../docs/lab/Run-sheet-passes.md#guest-tick-rate-fv4)
runs it twice inside the window: after READY and before T1, and after the
last of T1 to T5 that runs. The second output joined with the first gives
the rate under the cases' load, which is where R29-4's windows lay.

**Decision rule.** Take the joined line (T1 to T5), with the two single
lines as a check.

- `ratio` 0.98 or more: the inference is refuted. Change nothing here;
  look for one exchange round that overran its deadline (ev4, above).
- `ratio` below 0.98: confirmed. Then either
  (a) time the guest's deadlines with ktime (`CLOCK_MONOTONIC`) instead of
  jiffies, or
  (b) change the test kernel's config: `CONFIG_NO_HZ_IDLE=y` and
  `CONFIG_HIGH_RES_TIMERS=y` (or a different clock event device or
  clocksource under bhyve).

**Recommendation: (b) first, with `NO_HZ_IDLE` and `HIGH_RES_TIMERS`.**

- On a periodic kernel jiffies are a count of delivered ticks.
  `tick_handle_periodic` adds one jiffy per interrupt and, for a clock event
  device in periodic state, never catches up (`kernel/time/tick-common.c`:
  it returns at `!clockevent_state_oneshot(dev)`). A tick that bhyve delivers
  late or merges is lost for good. With `TICK_ONESHOT` the tick computes
  how many periods passed from ktime (`tick_do_update_jiffies64`), so jiffies
  follow `CLOCK_MONOTONIC` however late an interrupt is. (b) therefore
  repairs jiffies for every user in the guest (timer wheel, workqueues, RCU,
  writeback, TCP), not only for hfs.
- (a) alone does not shorten most of the waits. Without `HIGH_RES_TIMERS`
  the timer wheel is driven by the same tick, so `wait_event_timeout`,
  `wait_event_killable_timeout`, `schedule_timeout_killable`, `msleep` and
  delayed work expire when jiffies reach their value, late by the same
  factor, whatever clock the deadline was written in. Only the loops that
  re-check a deadline after each exchange would be fixed by reading ktime;
  the sleeping waits would need hrtimer waits (`schedule_hrtimeout`,
  `wait_event_hrtimeout`) or short slices with a ktime re-check. (hrtimers
  still expire on time on this kernel: they are checked against ktime at
  each tick, which is why `usleep_range` and the guest tools' `alarm`
  are not stretched.)
- (a) changes three patches and about 25 sites (below), and the view
  tests that set `jiffies` by hand and assert exact jiffy counts (1a4,
  4h4, tg4, 5f4). (b) is two lines in `kernel.config`.
- The periodic, low-resolution config is an accident of `allnoconfig`,
  not a choice: Rocky 9's stock kernel and ELRepo's 6.1 run tickless with
  high-resolution timers, so (b) also makes the test kernel time like the
  kernels the guest code is meant for.
- Cost of (b): a new `config` and `vmlinux`/`bzImage` (and probably new
  module bytes), so a new candidate and its checks; and one-shot timers
  under bhyve are themselves unmeasured. The tool settles that in the same
  way: with `TICK_ONESHOT` it reads `jiffies:` from `/proc/timer_list`
  directly, and the `# tick-device` lines show the device and handler.
- Take (a) as well only if a run with (b) still measures below 0.98, or
  if hfs must keep its bounds on periodic kernels. The `# tick-device` and
  `# clocksource` lines of the first measurement say which device to
  change if (b)'s other branch is needed (r29: `hpet` after the guest
  marked `tsc` unstable; the per-CPU device is `lapic` in periodic mode,
  which the tool confirmed in zq3-r30, with `hpet` again).

**Scope of (a): guest sites that count time in jiffies.** Prepared source
(`prepare.py`, base 6.1.190 with the five patches), file:line.

| Bound | Sites |
|---|---|
| `30 * HZ`, re-checked after each exchange | `fs/9p/hfs_session.c:810` `hfs_transport` (checks at 629, 671; its 50 ms pressure mark 811, 684, 718), `:2078` `hfs_request_run` (QUERY loop, check 2175), `fs/9p/hfs_lease.c:1384` `hfs_view_exchange` (check 1308 in `hfs_view_exchange_poll`, 1003 in `hfs_view_grant_settle`), `fs/9p/hfs_mmap.c:2061` `hfs_mmap_bootstrap` (check 2046) |
| `P9_HFS_REPLY_WAIT` (`30 * HZ`), a sleeping wait | `net/9p/client.c:67`, `wait_event_timeout` at `:787` |
| `HZ` (1 s) | `net/9p/client.c:883` `p9_client_hfs_tag_idle` (check 895) |
| `HFS_VIEW_ENTER_WAIT_MS` (30 s) | `fs/9p/hfs_view.c:709` `hfs_view_enter` (sleeping waits at 743 `hfs_view_enter_until`, 791 `hfs_view_reopen_wait`, 847 `hfs_view_retire_wait`, 493 `hfs_view_transitions_bounded`), `fs/9p/hfs_inode.c:804` `hfs_refresh`, `:893` `hfs_lookup`, `:1563` `hfs_getattr` (check 146 `hfs_reissue`), `fs/9p/hfs_mmap.c:2858` `hfs_mmap_begin` (checks 2284, 2517; `schedule_timeout_killable` 2390; slice 2438) |
| `HFS_ALLOCATION_WAIT_MS` (30 s) | `fs/9p/hfs_session.c:3069` `hfs_call_unit` (sleeping waits 2662, 2665 in `hfs_call_sleep`, check 2686) |
| `HFS_PRESSURE_HOLD_MS` (5 s) | `fs/9p/hfs_mmap.c:1434-1437` `hfs_mmap_pressure` |
| `HFS_UNMOUNT_SETTLE_MS` (2 s) | `fs/9p/hfs_mmap.c:1517` `hfs_mmap_settle` (check 1525, `msleep(10)` 1527) |
| `HFS_RETIRE_KICK_MS` (1 s), 100 ms pressure pacing | `fs/9p/hfs_mmap.c:2146-2147`, `:1547-1548` |
| 10 ms delayed-work retries (`msecs_to_jiffies(10)`, `HFS_POLL_BUSY_RETRY_MS`) | `fs/9p/hfs_mmap.c:732, 758, 835, 887, 1269, 1322`: pacing only, no deadline |

`usleep_range` (the 10-12 ms poll pauses) is hrtimer-based and needs no
change. `net/9p/trans_virtio.c:749-750` (`msleep(250)`, `10 * HZ`) is
stock 9p code.

**Host-side bounds that assume the guest's 30 s window.** With the
window at 39 to 43 s (ratio 0.70 to 0.77):

| Bound | Assumes | At 43 s |
|---|---|---|
| `tools/lab/retained9p/bootstrap.py:160-161` `GUEST_QUERY_SECONDS = 30`, `USABLE_SETTLE_SECONDS` 40 (k64) | the guest blocks a session with a stranded claim within 30 s plus one round trip, so the final probe at 40 s runs after the block | **Broken as a timing argument:** the block now lands after the final probe. The b84 claim check still holds: the baseline OBSERVE at the settle point refuses any open claim, whatever the guest's clock |
| `bootstrap.py:166` `USABLE_CLAIM_SECONDS` 30 | a claim not TERMINAL after 30 s blocks the session anyway | Not unsafe: it can only fail a run early whose claim would have settled between 30 and 43 s |
| `tools/lab/retained9p/guest.py:99` `ADMISSION_SECONDS` 150 and `:108` `CHILD_SECONDS`, `controller.py:311`, `pod_workload.py:69` `CHILD_SECONDS` 150, `tools/lab/guest-lock-probe.py:24` case budget 150 (be4) | one worst-case hfs syscall is 90 to 120 s (up to four 30 s windows), so 150 s only catches hangs | **Margin gone in the worst case:** four windows are 160 to 172 s, so an alarm can end a slow but correct syscall as a Deadline. The alarms themselves keep real time. Three windows (120 to 129 s) still fit. A blocked syscall now returns up to about 170 s after the alarm, not 120 s, so a guest outlives its dispatch bound (request + 15 s) by more; the controller records that as uncertain, as before |
| request 180 to 240 s (`guest.py:101-102`), dispatch 255 s, `rockyt` 270 s (one getattr plus the unmount's view wait: now up to about 215 s), `STEP_SECONDS` 180 | as above | Hold |
| `internal/viewcontrol/participant_fence.go:89` `StalledParticipantBound` 60 s, "twice the guest's 30 s transport window" | a live view worker is never silent for two reply waits | Holds: its longest silence is one `P9_HFS_REPLY_WAIT`, 43 s. The margin falls from 2 to 1.4 and is gone below ratio 0.5 |
| `internal/viewcontrol/ack_reply.go:44` `BlockedACKBound` 30 s, "matches the guest's transport deadline" | nothing of the guest's clock: the guest resends a BLOCKED ACK without a limit of its own | Holds. The host gives up first, as designed |
| `internal/controlledruntime/lifecycle_control.go:70-73` (OBSERVE 30 s, RESTART 90 s), `restart_carrier.go:92` (60 s) | no guest window | Unaffected |

Nothing here is unsafe today. Two bounds lost what they were sized for:
the k64 settle (covered by b84) and the 150 s alarms (a false Deadline on
a four-window syscall). If the measurement confirms the rate and (b) is
taken, both are right again without a change; if the periodic kernel
stays, `GUEST_QUERY_SECONDS` and the be4 alarms need the factor.

## The test kernel computes jiffies from the clock (`1y4`, zq3-r30 R30-3)

**Measured in zq3-r30** (2026-12-11, candidate `3b349df5…`,
`guest-tick-rate.sh -s times -i 30`; clocksource `hpet`, every CPU's tick
device `lapic` in periodic mode with `tick_handle_periodic`, HZ 250):

| Sample | Span | Jiffies per second | Ratio |
|---|---|---|---|
| after READY, before T1 (guest idle) | 30.06 s | 212.2 | 0.8490 |
| after T4's release (guest idle) | 30.05 s | 237.1 | 0.9484 |
| joined, first sample to last (T1 to T4 between them) | 991.34 s | 169.4 | 0.6776 |

ev4's inference is confirmed. The 931 s between the two idle samples ran
at 0.663, so the rate falls with load, and shorter stretches under load
were slower than any of these figures. Nothing measured the slowest 30 s.

**Measured in zq3-r31 on the kernel built from this config** (2026-12-12,
candidate `b30c2d27…`, GNU build ID `feefd6ba…`, same tool and lines;
[record](../../../docs/lab/results/20261212-zq3-r31/README.md#guest-tick-rate-and-clocks)):

| Sample | Span | Jiffies per second | Ratio |
|---|---|---|---|
| after READY, before T1 (guest idle) | 30.061 s | 249.995 | 1.0000 |
| Phase 11 step 1c, after T2's failure | 30.038 s | 250.017 | 1.0001 |
| joined, first sample to last (T1 and T2 between them) | 725.829 s | 250.004 | 1.0000 |

All three `verdict=ok`. The guest switched as expected: every CPU's tick
device `lapic` with `mode=1` and `handler=hrtimer_interrupt`, the
broadcast device `pit` with `tick_handle_oneshot_broadcast`,
`hres_active=1` and `nohz_mode=2` on every CPU, clocksource `hpet`. The
clock check that the ratio cannot give: the workstation's two
`date +%s.%N` readings were 695.661 s apart, the guest's two `t0_ns`
695.791 s, so `hpet` under bhyve kept the workstation's time to 0.13 s
(within the lines' ssh start delay). The matrix stopped at T2, so the join
covers T1 and T2 under load, not T1 to T4. The deadline audit below was
written for the periodic kernel; at a ratio of 1.0000 every "real" column
equals the nominal one.

**Decision: option (b).**
[`kernel.config`](../artifacts/kernel.config) now sets
`CONFIG_NO_HZ_IDLE=y` and `CONFIG_HIGH_RES_TIMERS=y` and switches
`CONFIG_HZ_PERIODIC` off by name. No patch of the series changed, and HZ
stays 250. The fragment's SHA-256 changes from `692ed3fa…` to
`ae1cd44e…`; the resolved `.config` differs from the r30 candidate's in
eight lines: `TICK_ONESHOT=y`, `NO_HZ_COMMON=y`, `HZ_PERIODIC` off,
`NO_HZ_IDLE=y`, `HIGH_RES_TIMERS=y`, `SCHED_HRTICK=y`, the cpuidle governor
`MENU` instead of `LADDER` (what `CPU_IDLE` selects with `NO_HZ_IDLE`), and
`NTP_PPS` no longer offered. `kernel.py` (`TICK_REQUIRED`, part of
`REQUIRED`) refuses a resolved config without `NO_HZ_IDLE`,
`HIGH_RES_TIMERS`, `TICK_ONESHOT`, `HPET_TIMER`, `X86_LOCAL_APIC` or
`X86_TSC`, so `abi.py` and `admit.py` refuse a periodic candidate too.

**Why this repairs jiffies** (Linux 6.1.190, the pinned source; read in
the prepared tree, not from memory):

- **Periodic tick: one jiffy per delivered interrupt.**
  `tick_handle_periodic` (`kernel/time/tick-common.c`) calls `tick_periodic`,
  which does `do_timer(1)` on the CPU that owns the jiffies update. For a
  device in periodic state the handler returns right after it
  (`if (!clockevent_state_oneshot(dev)) return;`); the catch-up loop below
  that line runs only for devices without a periodic mode. Two periods
  that arrive as one interrupt are one jiffy.
- **One-shot tick: jiffies from the clock.** `HIGH_RES_TIMERS` and
  `NO_HZ_IDLE` (through `NO_HZ_COMMON`) both select `TICK_ONESHOT`
  (`kernel/time/Kconfig`). `hrtimer_run_queues` (`kernel/time/hrtimer.c`),
  called from every periodic tick, asks `tick_check_oneshot_change`
  (`kernel/time/tick-sched.c`) and switches to high-resolution mode
  (`hrtimer_switch_to_hres`, `tick_setup_sched_timer`). The tick is then
  the per-CPU hrtimer `tick_sched_timer`: it reads `now = ktime_get()` and
  calls `tick_sched_do_timer`, which calls `tick_do_update_jiffies64(now)`.
  That function adds `1 + (now - tick_next_period) / TICK_NSEC` jiffies
  ("Slow path for long idle sleep times"), so one late interrupt brings
  jiffies up to the clock. `hrtimer_forward(timer, now, TICK_NSEC)` then
  programs the next period from `now`, not from a count.
- **Other paths that keep jiffies current.** `tick_sched_do_timer` takes
  over the update when its owner sleeps, and forces one when a CPU saw
  jiffies unchanged for five ticks (`MAX_STALLED_JIFFIES`, "timekeeper in
  stop_machine() or VMEXIT'ed for several msecs"). With `NO_HZ_IDLE`,
  `tick_nohz_irq_enter` updates jiffies on any interrupt that wakes an
  idle CPU, and `tick_nohz_restart_sched_tick` on leaving idle.
  `Documentation/timers/highres.rst` describes the same design ("The
  periodic tick functionality is provided by an per-cpu hrtimer ... and
  updates jiffies").
- **Why both options.** Either alone gives the one-shot tick
  (`NO_HZ_IDLE` alone: `tick_nohz_handler`, same `tick_sched_do_timer`).
  Both together is what Rocky 9's stock kernel and ELRepo's 6.1 run, the
  kernels the guest code is meant for, and tickless idle takes the idle
  vCPUs' 250 timer interrupts per second off f3.

**What the guest needs for the switch, and has.** `tick_check_oneshot_change`
wants a clocksource valid for high resolution
(`timekeeping_valid_for_hres`) and a one-shot capable tick device
(`tick_is_oneshot_available`).

| Needs | In the resolved config | Under bhyve (r30's `#` lines) |
|---|---|---|
| clocksource with `CLOCK_SOURCE_VALID_FOR_HRES` | `HPET_TIMER=y` (x86_64 default), `X86_TSC=y`, `X86_PM_TIMER=y` | `hpet`: `CLOCK_SOURCE_IS_CONTINUOUS` (`arch/x86/kernel/hpet.c`), and as the watchdog itself it gets `VALID_FOR_HRES` in `clocksource_enqueue_watchdog` (`kernel/time/clocksource.c`). The guest marks `tsc` unstable and uses `hpet`; `acpi_pm` is the next one |
| per-CPU tick device with `CLOCK_EVT_FEAT_ONESHOT` | `X86_LOCAL_APIC=y` | `lapic`: `PERIODIC | ONESHOT | C3STOP` (`lapic_clockevent`, `arch/x86/kernel/apic/apic.c`) |
| if the lapic keeps `C3STOP` (no `X86_FEATURE_ARAT`): a one-shot capable broadcast device (`tick_broadcast_oneshot_available`) | i8253 PIT, HPET | broadcast device `pit`, registered one-shot capable (`clockevent_i8253_init(true)`, `arch/x86/kernel/i8253.c`) |

So no clocksource or clock event option had to be added. Whether bhyve's
lapic one-shot timer and the switch behave on f3 is not known before the
next run: the tool's `# tick-device` lines must then show `mode=1` and
`handler=hrtimer_interrupt`. (zq3-r31 showed exactly that, above.)

**What this does not fix.**

- **A slow or unstable clocksource.** Jiffies now follow the guest's
  `CLOCK_MONOTONIC`, whatever that is worth. The r29 windows agree with the
  host's clock (39 s between the host's first and last refusal for 7500
  jiffies, ev4), so `hpet` under bhyve kept real time there, but nothing
  compares the two clocks directly. After this change the tool's ratio
  compares jiffies with the clock they are computed from and is near 1 by
  construction; the next fill adds a workstation timestamp next to the two
  guest lines ([run-sheet passes](../../../docs/lab/Run-sheet-passes.md#guest-tick-rate-fv4)).
- **The cost of reading it.** Every `ktime_get` on `hpet` is a VM exit, and
  a high-resolution kernel reads the clock on every timer operation and
  every idle entry and exit. The guest runs slower for it; how much is
  unmeasured. The remedy would be a trusted TSC in the guest (bhyve
  settings or `tsc=reliable`), which is lab configuration, not this file.
- **Late timers.** A timer still fires only when its interrupt arrives. A
  vCPU that bhyve does not run for 50 ms fires its timers 50 ms late. The
  delay no longer accumulates: each expiry is checked against the clock.
- **A one-shot interrupt bhyve never delivers.** The periodic timer rearms
  itself in the hypervisor; a one-shot timer is rearmed by the guest after
  each interrupt. If one were dropped, not merged, that CPU's tick would
  stop until its next interrupt of any kind. r30's numbers fit merged
  interrupts (the rate falls with load, `LOC` equals the jiffy count), and
  jiffies would still advance from the other CPUs, but this is the risk to
  look for in the next run (`mode=1` and `verdict=ok` under load).
- **Jiffy granularity.** Deadlines keep their jiffy resolution: 4 ms for
  the loops that re-check after each exchange, and for the sleeping waits
  the timer wheel's rounding, which at HZ 250 is up to 2.05 s late (never
  early) for a 30 s timeout (level 3, `kernel/time/timer.c`; 0.5 s at
  Rocky's HZ 1000). That is a bounded addition, not a factor, and it is
  the same on every kernel. The deadlines need no ktime for it; option (a)
  stays unneeded unless a run on the new kernel still measures `slow`.

**Checked locally.** This directory's harness compiles the guest sources
into user-space tests; it boots nothing and does not read `kernel.config`.
So the config was built with the candidate recipe and booted in QEMU,
outside the harness (scratch scripts, not kept):

- **Build.** `kernel.py configure`, `vmlinux`, `image-modules` and
  `collect` on a fresh prepared tree of this branch (base `c625204`,
  operator `2f6d909c…`, the lab's caps: 4 GiB, two CPUs): all four pass,
  no `warning:` line in the build logs, the same five modules. `olddefconfig`
  keeps both options (the eight-line difference above; resolved config
  `1a4d2db1…`). The hfs sources themselves were already compiled with
  these options: `build.py` starts from `x86_64_defconfig`, which sets
  `NO_HZ` and `HIGH_RES_TIMERS`, so the compile checks and `sweep.py` do
  not read `kernel.config` and are unaffected.
- **Boot.** QEMU 11.1.3, 4 CPUs, 1 GiB, the `bzImage` as `-kernel` with an
  initramfs holding `sh`, `awk`, `python3` and the tool; no kvmclock, no
  TSC-deadline timer and `clocksource=hpet`, so that the clocksource is
  `hpet` and the tick device the plain `lapic` timer, as on f3. "Before" is
  the r30 candidate's `bzImage`, "after" the one built here. Each run:
  20 s idle, then 20 s with four busy loops.

| Guest | Kernel | Idle: ratio | Load: ratio | Load: cpu0 timer interrupts per second | Tick device, load |
|---|---|---|---|---|---|
| KVM | before | 0.9999 | 1.0001 | 249.0 | `lapic`, mode 0, `tick_handle_periodic` |
| KVM | after | 1.0004 | 1.0000 | 249.3 (3.5 idle) | `lapic`, mode 1, `hrtimer_interrupt` |
| TCG, QEMU held to one host CPU (`CPUQuota=100%`) | before | 0.9969 | **0.3005** | 77.0 | `lapic`, mode 0, `tick_handle_periodic` |
| TCG, same quota | after | 1.0000 | **0.9999** | 74.4 | `lapic`, mode 1, `hrtimer_interrupt` |

- **What that shows.** The throttled TCG guest reproduces the lab's
  symptom on the old kernel: with four vCPU threads sharing one host CPU,
  cpu0 took 77 of 250 timer interrupts per second and jiffies ran at 0.30.
  The new kernel took as few interrupts (74 per second) and kept jiffies
  at 0.9999. So the config works as the sources say, with the same
  clocksource and tick device as in the lab, when interrupts are merged.
  On the new kernel the tool finds `jiffies:` in `/proc/timer_list` by
  itself (`source=timer_list`), reads `hres_active=1` and `nohz_mode=2`
  for every CPU, and `-s times` gives the same ratio.
- **What it does not show.** QEMU is not bhyve, and this laptop is not
  f3. KVM lost no ticks even on the old kernel, so the KVM rows prove only
  that the kernel boots and switches. The TCG rows prove the mechanism for
  late and merged interrupts, not that bhyve's are of that kind, nor that
  bhyve's lapic one-shot timer is sound. The guest here ran no hfs code,
  no Rocky userland and no 9p. **The effect on f3 can only be measured at
  the next lab run**, with the same three sheet lines. zq3-r31 measured
  it: 1.0000 (above).

**Deadline audit: every guest deadline counted in jiffies, on the r30
kernel as it runs in the lab today.** "Real" is nominal / ratio. Sleeping
waits add the timer wheel's rounding (up to 2.05 s nominal for 30 s, so
up to 47.1 s at 0.68 and 37.7 s at 0.85). File and line are the prepared
source of `main` at this change.

| Guest deadline | Nominal | Real at 0.68 | Real at 0.85 | Host bound it must stay under | At those ratios today |
|---|---|---|---|---|---|
| `hfs_request_run` QUERY loop, `jiffies + 30 * HZ` (`fs/9p/hfs_session.c:2125`) | 30 s | 44.1 s | 35.3 s | `bootstrap.py` `GUEST_QUERY_SECONDS` 30 and `USABLE_SETTLE_SECONDS` 40: the guest has blocked a session with a stranded claim before the final probe | **Slow at 0.68** (the block lands after the 40 s probe; from ratio 0.75 down), holds at 0.85. Not unsafe: the b84 gate refuses any open claim in the baseline OBSERVE, whatever the guest's clock |
| the same | 30 s | 44.1 s | 35.3 s | `USABLE_CLAIM_SECONDS` 30: a claim still open then fails the bootstrap | Slow: a claim that would settle between 30 s and 44 s fails the run early. Fail-closed |
| `hfs_transport`, `jiffies + 30 * HZ` (`hfs_session.c:857`; its 50 ms pressure mark `:858`) | 30 s (50 ms) | 44.1 s (74 ms) | 35.3 s (59 ms) | none of its own; counts into the syscall chains below | Slow |
| `hfs_view_exchange`, `.deadline = jiffies + 30 * HZ` (`fs/9p/hfs_lease.c:1442`) | 30 s | 44.1 s | 35.3 s | none on the host: `viewcontrol` answers PENDING for as long as the recall runs. This is R29-4's msync window | Slow |
| `hfs_mmap_bootstrap`, `jiffies + 30 * HZ` (`fs/9p/hfs_mmap.c:2061`) | 30 s | 44.1 s | 35.3 s | none of its own; it runs inside the mount, under that step's bound | Slow, holds |
| `P9_HFS_REPLY_WAIT`, `wait_event_timeout(…, 30 * HZ)` (`net/9p/client.c:67`, `:787`), sleeping | 30 s | 44.1 to 47.1 s | 35.3 to 37.7 s | `viewcontrol` `StalledParticipantBound` 60 s (`participant_fence.go`): a live view worker is never silent that long | Holds; the margin of 2 is 1.3 at 0.68 and gone below ratio 0.53. A fence of a live but slow session would be permanent for that session and fail-closed; its safety rests on the recall's conditions, not on the bound ("a liveness choice") |
| the same | 30 s | 44.1 to 47.1 s | 35.3 to 37.7 s | `viewcontrol` `BlockedACKBound` 30 s (`ack_reply.go`) | Holds: the host gives up first, as designed, and assumes nothing of the guest's clock |
| `p9_client_hfs_tag_idle`, `jiffies + HZ` (`net/9p/client.c:883`) | 1 s | 1.5 s | 1.2 s | none | Slow |
| `HFS_VIEW_ENTER_WAIT_MS`: `hfs_view_enter` (`fs/9p/hfs_view.c:709`, sleeping waits `:493`, `:743`, `:791`, `:847`), `hfs_refresh`, `hfs_lookup`, `hfs_getattr` (`fs/9p/hfs_inode.c:804`, `:893`, `:1563`), `hfs_mmap_begin` (`hfs_mmap.c:2858`) | 30 s | 44.1 to 47.1 s | 35.3 to 37.7 s | none of its own; counts into the syscall chains below | Slow |
| `HFS_ALLOCATION_WAIT_MS`, `hfs_call_unit` (`hfs_session.c:3116`, sleeping waits `:2709`, `:2712`) | 30 s | 44.1 to 47.1 s | 35.3 to 37.7 s | none of its own; counts into the syscall chains below | Slow |
| one worst-case hfs syscall: up to four of the 30 s windows above in a row | 120 s | 176 s | 141 s | the 150 s alarms: `guest.py` `ADMISSION_SECONDS` and `CHILD_SECONDS`, `controller.py`, `pod_workload.py` `CHILD_SECONDS`, `guest-lock-probe.py` | **Slow at 0.68** (below ratio 0.80 the alarm ends a slow but correct four-window syscall as a Deadline; three windows, 132 s, fit), holds at 0.85 by 9 s. Not unsafe: the alarms keep real time, the syscall is killable, and the controller records an outlived dispatch as uncertain |
| one getattr plus the unmount's view wait (five windows) | 150 s | 221 s | 176 s | `rockyt` 270 s, dispatch 255 s (request 180 to 240 s) | Holds; gone below ratio 0.59 (255 s) |
| `HFS_PRESSURE_HOLD_MS`, `hfs_mmap_pressure` (`hfs_mmap.c:1437`) | 5 s | 7.4 s | 5.9 s | none: guest-internal hold before a background release | Slow |
| `HFS_UNMOUNT_SETTLE_MS`, `hfs_mmap_settle` (`hfs_mmap.c:1517`, `msleep(10)` `:1527`) | 2 s | 2.9 s | 2.4 s | the unmount's step bound, as above | Slow, holds |
| `HFS_RETIRE_KICK_MS` (`hfs_mmap.c:2147`), 100 ms pressure pacing (`:1548`), `HFS_RETIRE_BUSY_SLICE_MS` 200 ms (`:2438`), BLOCKED backoff from 50 ms (`:2385`) | 1 s, 100 ms, 200 ms, 50 ms and up | 1.5 s, 147 ms, 294 ms, 74 ms | 1.2 s, 118 ms, 235 ms, 59 ms | none: pacing; the backoff is capped by its 30 s deadline above | Slow |
| 10 ms delayed-work retries (`hfs_mmap.c:732`, `:758`, `:836`, `:887`, `:1269`, `:1322`) | 12 ms (3 jiffies) | 18 ms | 14 ms | none: pacing only, no deadline | Slow |
| not in jiffies: `usleep_range` poll pauses (hrtimers), the guest tools' `alarm` | 10 to 12 ms | unchanged | unchanged | | Unaffected |

**Verdict: no deadline is unsafe at 0.68 or 0.85; four bounds are slow at
0.68.** A stretched guest deadline only makes the guest wait longer before
it fails closed (ETIMEDOUT, a blocked session). No host decision about data
rests on the guest's clock: the claim gate reads the ledger (b84), a fence
needs its recall conditions, and an outlived dispatch is recorded as
uncertain. What the ratio costs today:

- the k64 settle's timing argument (covered by b84);
- an early bootstrap failure on a claim that needs 30 to 44 s;
- a false Deadline on a four-window syscall;
- the stalled-participant margin, which is the one to watch: the audit
  uses the 991 s mean, and a 30 s stretch at ratio 0.5 under load would
  let the host fence a session whose view worker is alive. That loses the
  session, not data.

All four are right again without a change once the lab runs a kernel from
this config and the tool reports `ok`. Until then (any rerun on the r30
candidate) they stand as listed.

## View families and process records are released before teardown (`ct4`)

Found by the 8r4 review: a view family and a process record kept their slot
credits until session teardown. A session used by many short-lived processes
(a build, a cron host) filled a lane with records of processes that were
gone. **The lanes no longer fill. One bound per session remains** (4096
families ever created); lifting it needs a host change and a decision (see
the end). Since vv4 this describes legacy mode only: see "View families in
both modes".

**Measured** (controlled_received `--scenario families`, r28's guest budget:
1024 reservations, so 512 ordinary and 512 control slots for both mounts;
unfixed main `ba32ff8`). A credential set is one process (its id is part of
the credentials) at one credential revision.

| Per credential set that takes one lease | Lane | Slots | Released before ct4 |
|---|---|---|---|
| acquisition family | ordinary | 1 | session teardown |
| release family | control | 1 | session teardown |
| process record | control | 1 | session teardown |
| the record's PROCESS_EXIT unit (et4) | ordinary | 7, and 1 claim-window slot | with its PROCESS_EXIT request |

- A live set holds 8 ordinary and 2 control slots (4 live sets: +32 and +8,
  asserted). A gone set kept 1 ordinary and 2 control slots.
- Baseline of the rig (two sessions, ROOT adopted, an unbound view): 56
  ordinary and 105 control slots, 1 process record.
- **194 sets filled the control lane**, not the ordinary one: the 195th
  release ticket was refused `-ENOSPC` at 494 of 512 control slots
  ((512 - 105 - 19) / 2 = 194; a ticket needs 19), with 389 families and 196
  records held and the ordinary lane at 258 of 512.
- The ordinary lane alone would have taken (512 - 56 - 19) / 1 = 437 sets
  (computed, not run). The task's "about 470" is that figure for a smaller
  baseline.
- Neither count limit was reached: families and process records are each
  capped at 4096 per session, and 512 slots fill first. A larger budget was
  not measured.
- Nothing returned under pressure: a retirement round frees tickets and
  requests, never a family or a record.

**The rule.**
- **A family is released** by `hfs_view_families_reap` (`hfs_lease.c`, patch
  0004) when it is idle and its process is gone.
  - Idle: no ticket names it (prepared, in an exchange, held by a lease, or
    answered and not yet retired), it has no retirement cut, no initial
    admission in flight and no prepared number, and its floor is at its last
    number.
  - Gone: the process's record is marked exited. A family whose process has
    no record is kept, as unknown.
  - A live process keeps its idle families. Its next operation uses the same
    credentials and must continue their ticket numbers.
- **When.** At the end of every view retirement round
  (`hfs_view_retire_mode`), under `session->retirement`. The cleanup worker
  runs a round after each lease release, and a refused charge runs one
  before its retry (`hfs_retire_shared`). A round that released a family
  returns 0 and advances the retirement generation, like one that advanced a
  floor, so the refused charge is retried.
- **A process record is released** once its PROCESS_EXIT was answered and
  no family names the process: its control credit, pid and credential
  references return, and it leaves the 4096 count.
  - With no such family, `hfs_process_exit_work` (`hfs_session.c`, patch
    0003) releases it at its end.
  - Otherwise the work marks it `answered` and the reap releases it with the
    last family that names it. So a record outlives its families, and the
    reap never has to guess about a process without a record.
  - A failed PROCESS_EXIT blocks the session and keeps the record for
    `hfs_session_free`, as before.
- **Why not an LRU of idle families, or a lower cap.** The host keeps each
  family's `High` and `Floor` for good and admits only `High + 1`
  (`viewcontrol` `admitNew`). A family released while its credentials can
  still be used would restart at 1 and be refused. So idleness alone is not
  enough, and no LRU over live processes is safe without a protocol change.
  A lower cap only moves the refusal earlier.

**Why a released family cannot be needed again.**
- Tickets are prepared in two ways only (`hfs_view_ticket_prepare` has four
  call sites, in `hfs_lease_acquire_ex` and `hfs_dirty_reserve`):
  - with a new `hfs_capture` snapshot: `hfs_begin_cap`, the page fault path
    and the mount. These run in a system call or fault of a thread of the
    process. The record is marked exited only when every thread has entered
    `do_exit` (`signal->live` is 0). The one capture on the exit path
    (`hfs_flush`) prepares no ticket;
  - with a lease's stored issuer (`hfs_dirty_reserve`). The lease holds its
    acquisition and its release ticket, one in each family of its
    credentials, so neither family is idle.
- A lookup and the linking of its ticket are one `session->lock` section,
  and so are the reap's check and unlink. A racing lookup is either seen as
  a ticket or finds the family already gone.
- A round keeps family pointers across its exchanges (`view->retiring`), and
  the provider walks the family list with `session->lock` dropped
  (`hfs_controlled_view_retirement`). Both run under `session->retirement`,
  which the reap also requires.
- If the argument were wrong, the host would answer the restarted number
  Stale or `RETIRED_ID`. That is a refusal, never a grant.

**Why a released record cannot be needed again.**
- `hfs_process_exit` matched it once and never queues it again.
- `hfs_capture_owned` now refuses (`-ESTALE`) a task whose whole thread group
  is exiting before it looks for a record, and again under the lock that
  publishes one. Before, the kept record's exited mark gave the same answer.
  Without this the last thread could publish a new record that no
  PROCESS_EXIT would close. The second check is for a thread that passed the
  first while another thread still lived. Since rv4 `capture` tests it (see
  the rv4 section).
- Snapshots, grants and families hold copies of the process id, never a
  pointer. Families are the one user that looks the record up again, which
  is why it waits for them.
- The record leaves the list under `session->lock` and `processes_lock`. The
  terminal inventory walks the list under the first, capture and the exit
  hook under the second.
- **One difference:** a terminal capture (unmount) is exempt from the new
  refusal. If it runs in a process whose record was already released, it
  gets a new record, as a process the session never saw always did. The
  kept record answered `-ESTALE`.

**Tests.**
- **Red first** (`TestControlledReceivedActualFamilySlots`, a new stage
  `families` of `both`): 96 credential sets one after another with the
  ordinary lane filled to 64 free slots. Unfixed: `39 of 96 ran, then error
  -28 with 494 of 512 ordinary slots and 184 control slots used, 78 families
  and 41 process records kept`. Fixed: all 96 run, no family is left, the
  ordinary lane is back at its baseline (448), and 192 families were
  created.
  - **To see it red again** (rv4 note), the current harness does not build
    against the unfixed series: `consumer.c` calls `hfs_view_families_reap`
    and `hfs_view_families_name` and reads `process->answered`, which only
    the fixed series has. Use the harness of the commit before `0629c70`
    with the test added, or shims for those three names. The mutant "the
    round never calls the reap" below gives the same red result on the
    current harness and series.
  - `HFS_CT4_MEASURE=1` runs the 600-set measurement above and asserts
    nothing.
  - Live sets (negative): 4 live processes keep 8 families, 4 records, 32
    ordinary and 8 control slots.
  - A round that released families returns 0 (96 of 96), a round of live
    sets does not (0 of 4).
  - Record release with the real host: the fixture's own process gets one
    idle family (`FAMILY_OWN`) and its PROCESS_EXIT is answered. The record
    and its control slot stay, and the unit's 7 ordinary slots return. The
    next round (`FAMILY_ROUND`) releases the family and the record.
  - `CLEANUP_CALLER PROCESS_EXIT` asserts in every scenario that the record
    is gone when no family named the process (`exit-cleanup` has that case).
    It and et4's `FLUSH_RACE`/`EXIT_RACE` and `CALLERS_PREPAID` look the
    record up instead of reading it.
- **`capture` harness** (actual capture, ticket and reap code, ASan):
  - nothing is released for live processes, with or without tickets;
  - a gone process's family stays while a ticket names it, while its floor
    is behind its last number, with a retirement cut, an initial admission
    or a prepared number; each is released once that ends, with exactly one
    credit returned;
  - a live process's idle family is kept and its next ticket continues the
    numbers (9 after 8);
  - a family whose process has no record is kept;
  - an answered record is released by the reap with the last family that
    names it (one credit and its pid reference return), not with the first
    of two; an exited record that is not answered stays;
  - a released set used again gets a new family, and the session bound
    counts it (6 created, 0 held); at 4096 a new set is refused `-ENOSPC`
    with nothing charged;
  - last put against lookup: one thread prepares and puts 2000 tickets of a
    gone process while another runs 2000 reaps. No family is freed while a
    ticket names it (ASan), and every credit returns;
  - a task whose thread group is exiting gets `-ESTALE` and no record; with
    another thread alive it is captured as before.

**A first rule was wrong for the fixtures.** It counted a process without a
record as gone. `--scenario both` then failed `wait-window` and `package`:
their fixtures use credentials that no capture published, their families
were released, and the host refused the restarted ticket numbers (the
refusal the rule's argument predicts). The rule above keeps such a family,
and keeps the record until its families are gone.

**Mutants** (each run against the test named; all killed).

| Mutant | Killed by |
|---|---|
| the round never calls the reap | `families`: 39 of 96 ran, then error -28 (the red result) |
| a round that released families still returns `-EAGAIN` | `families`: 0 of 96 rounds returned 0 |
| the reap ignores tickets that name a family | `capture`, `test.c:118` (needed a new case: the counters kept the family in every earlier one) |
| the reap ignores whether the process is gone | `capture`: a live process's idle family was released |
| the reap ignores the floor | `capture`: a family with an unretired number was released |
| a released family returns its place in the session bound | `capture`: 5 families created expected |
| the reap takes a record that is not answered | `capture`: the record must stay for `hfs_process_exit_work` |
| both exiting-group checks removed from capture | `capture`: `-ESTALE` expected |
| the exit work releases a record that a family names | `families`: the record and its control slot must stay |
| the exit work never releases a record itself | `exit-cleanup`: the record must be gone (it survived `families`, which is why `CLEANUP_CALLER` asserts it now) |

Not mutated separately: "the reap releases an answered record while another
family still names it" (the test's two-family process is not answered). The
second exiting-group check alone was not mutated in ct4 (the first shadowed
it in every test); rv4 added a test and that mutant.

**Final checks, 2026-12-10**, on a tree prepared from the series merged with
bt4 (`export.py --task ct4` on the merged tree):
- `build.py --module-objects` (4 GiB cap): no warning.
- `test_build.py`: 31 tests pass.
- Full sweep (6 GiB cap, `--timeout 1800`): 22 passed, 0 failed, 2 skipped.
  It runs the `--sanitize` variants; `capture`, `dirty` and
  `controlled_received` always build with the sanitizers.
- `controlled_received --scenario both`: every stage passes. `gap`,
  `abandon` and `package` first failed with the consumer's `cc` timing out
  (load average about 11 on 8 CPUs) and passed when run again alone.
- The harnesses were not run again without `--sanitize`.

**Not covered, and the open decision.**
- **The session bound stays, and it is a lifetime bound now.**
  `HFS_VIEW_FAMILIES_MAX` (4096) counts families ever created. Each
  lease-taking process creates two, so a session's 2049th such process is
  refused `-ENOSPC` on its first lease, however many have exited. Before ct4
  the lanes filled long before that (194 sets above), so this is strictly
  later, and the refusal no longer starves requests and cleanup of slots.
  It is not removed because the host keeps one ledger row per family for
  good and documents this guest cap as its bound
  (`internal/viewcontrol/recycling.go`). Lifting it needs the host to drop
  the families of an exited process (a host and spec change). **That needs
  a decision.** *Since vv4 this is legacy mode only:* an enrollment with a
  signed `Bounds.LiveFamilies` makes the guest count places held and the
  host drop exited processes' families; see
  [view families in both modes](#view-families-in-both-modes-legacy-and-live-sx4-vv4-step-s5).
- **A process that changes credentials** (a new revision per change, also
  when threads with different fsuids alternate) keeps the families of its
  old revisions until it exits. A thread may still hold an old snapshot, so
  they are not released earlier.
- **The sets' PROCESS_EXITs are not sent** in the `families` test. The
  rig's host admits only the credentials it was started with, so a new
  process cannot call it. Their exit is the hook's mark with the unit
  returned, and no VIEW_ACQUIRE is sent either: the families' counters are
  set as one retired ticket leaves them. A lab run with real processes is
  the missing end-to-end check. (Since ox4 the rig's host admits further
  processes and `--scenario process-families` sends both for real, see the
  ox4 section; `families` itself is unchanged.)
- A record whose PROCESS_EXIT failed stays until teardown (the session is
  blocked then).

The next candidate needs the guest kernel rebuilt (0003 and 0004). The
daemon and the exporter are unchanged.

## An unused dentry is not kept (`bt4`)

8r4 and at4 left one growth open: the dcache keeps a dentry that nobody uses
until memory pressure or the next lookup of its name, and the dentry keeps
what it carries. `hfs_d_revalidate` returns 0, so such a dentry is never
used again; it only holds.

**Measured on main `ba32ff8`** (controlled_received `--scenario
dentry-caps`: the actual `hfs_lookup`, `hfs_mkdir`, `hfs_rmdir`,
`hfs_unlink`, `hfs_d_iput`, `hfs_d_release` and inode lifetime, the real
host, r28's lab budget of 1,024 reservations, 256 Received and 512 MiB,
zq3's host window, a modelled `dput`). Each name is used once and never
looked up again. The baseline was 78 slots, 18 Received credits and 4
window units.

| Name | Its unused dentry keeps | Measured |
|---|---|---|
| Never existed (LOOKUP answered NotFound) | nothing (`d_fsdata` is NULL) | 8 names: 0 slots |
| Made and removed (`mkdir`, `rmdir`: T1 to T4's leaves) | **3 slots, 1 Received credit, 246,810 bytes**, no window unit | 20 names: 60 slots, 20 Received, 4,936,912 bytes |
| Exists, stat'ed once (an `ls -l`) | **11 slots, 3 Received credits, 1 window unit, 3,356,887 bytes** | 36 names: 396 slots, 108 Received, 36 units, 120,847,932 bytes; **the 37th stat was refused ENOSPC** (lane at 474 of 512 slots, 126 of 128 Received) |

- **What holds it.** A removed name's dentry went negative in `d_delete`:
  its inode was evicted and its token FORGOTTEN, but `d_fsdata` still held
  the capability, and that keeps the closed package of its LOOKUP reply
  (8r4: the parent credit, the child and a Received child). An existing
  name's dentry keeps its inode, so also the PATH token's prepaid FORGET
  unit (7 slots, 2 Received, 1 window unit: et4) and the inode's copy of
  the capability.
- **For how long.** Four more lookups of other names and a full retirement
  changed nothing. One repeat lookup of a removed name freed exactly that
  name's share (60 to 57 slots, 20 to 19 Received). A modelled shrinker
  pass (every unused dentry killed) returned the lane and the window to
  their exact baseline. So: until `d_release`, as 8r4 inferred.
- **What it means for a run.** The share is constant per name. With the lab
  budget, Received binds first: a request needs 3 Received credits, so
  after about 108 removed names (18 + 108 = 126 of 128) every request is
  refused. That number is computed, not run: on this rig a
  MKDIR fails after about 50 namespace changes on a mount, on main too
  (pre-existing; `lv4` traced it to the rig host's 64 KiB of `SourceBytes`,
  which removed names keep using; see the harness README; since `mv4` that
  limit always shows as ENOSPC on a mutation, never as a FORGET that
  blocks the session; a volume filled before `mv4` is the exception that
  `sv4` below handles).
  r28's four inferred leaf dentries (8r4's table) cost 12 slots and 4
  Received by this measure, not the 68 slots of before 8r4. Existing names
  are the larger cost: 36 files stat'ed once filled the lane.

**The rule.** `hfs_dops` gets the `d_delete` operation (`hfs_d_delete`,
patch 0003, `hfs_inode.c`), which returns 1. `dput` asks it when a dentry's
last user leaves (`retain_dentry`, fs/dcache.c) and then kills the dentry
instead of putting it on the LRU: `hfs_d_iput` forgets its token or the
`iput` evicts the inode, and `hfs_d_release` lets the capability go. A name
nobody uses keeps nothing.

Why this rule and not one of the others:
- **Dropping the capability when the dentry goes negative** (in `d_iput`,
  or after a successful UNLINK or RMDIR) would free the removed names but
  not the existing ones, which cost more, and it would need its own
  reasoning about readers of `d_fsdata`. Tried as a mutation (the
  capability dropped in `hfs_namespace` after a successful UNLINK or
  RMDIR), it also broke at4: `hfs_d_iput` then found no grant and the
  removed name's token was not forgotten.
- **A cap with LRU release** on unused dentries would be new state, a new
  lock and a number to choose, to keep dentries that no walk can use.
- **`d_delete` cannot release a capability in use**, and the guest code
  does not decide that: the VFS calls the operation only under `d_lock`
  with the user count at 0. An open file, a cwd, a mount point, the parent
  of a live dentry, a request that copied the grant (its caller pins the
  dentry until `hfs_buf_free`) and a walk that got the dentry from
  `d_splice_alias` all hold a count. `d_delete` (the function) on a dentry
  with a second user only unhashes it.
- No protocol, host, daemon, exporter or window change. The same FORGETs
  are sent, sooner. `hfs_d_revalidate` is unchanged, and a walk costs the
  same LOOKUP as before (a kept dentry was invalidated, never reused).
  at4's bound gets tighter: a held-open file that is stat'ed holds its own
  grant and, only during the stat, the walk's token.

**Tests** (controlled_received `--scenario dentry-caps`, a new stage of
`both`; see the [harness README](tests/controlled_received/README.md#what-an-unused-dentry-keeps-bt4)):
- **Red first** on main `ba32ff8`: `DentryCapsNames` failed with `removed:
  20 names that nobody uses still hold 60 slots, 20 Received credits, 0
  window units and 4936912 bytes in 20 unused dentries`; `DentryCapsCached`
  with `cached: name 37 of 44 was refused -28 at the lane limit`;
  `DentryCapsCases` at its first check that a walk's dentry dies at its
  `dput`.
- **Green:** all 8 + 20 + 44 names succeed, no dentry is kept, the lane and
  the window are at their exact baseline after every name, and every issued
  token has exactly one FORGET CALL.
- **Negative cases** (`DentryCapsCases`): (1) a dentry with one user left
  keeps its capability, its in-flight GETATTR and a later one succeed, and
  another walk's dentry of the same file dies alone; (2) a lookup inside
  the dying dentry's `d_iput` keeps its own token; (3) a hard-linked inode:
  a second name is made and removed while the file is open, then the open
  file's own name is removed while a third name is in use, and the inode's
  own grant outlives the open dentry for that name; (4) a rename while the
  old name's dentry is in use: it keeps its grant and token, and the
  rename's own dentries die; (5) an `rmdir` racing a walk that holds the
  directory: the actual `hfs_lookup` alias branch hands the rmdir the same
  dentry, `d_delete` only unhashes it, and it keeps its inode and grant
  after the rmdir's `dput`. A request through the grant of a name that is
  gone (unlinked, renamed, or removed while the request was in flight) is
  answered -116 by the host and blocks nothing; that is the host's rule
  for PATH tokens and unchanged here.
- `setattr` checks that `hfs_dops.d_delete` returns 1 next to
  `d_revalidate` returning 0.
- **Mutations**, all killed (table in the harness README): `hfs_d_delete`
  returning 0, not wired into `hfs_dops`, releasing only negative or only
  positive dentries; the capability dropped at removal whoever uses the
  dentry; and, in the test's model, a `dput` that kills a dentry with a
  user left.

**Not covered.** The dcache is modelled from fs/dcache.c, not run: `dput`,
`d_delete`, `__dentry_kill`, the walk's revalidation and the shrinker are a
few lines each in `bt4_test.inc`. No harness runs a real VFS, so that the
kernel calls `->d_delete` as modelled rests on reading `retain_dentry` and
`d_set_d_op` (which sets `DCACHE_OP_DELETE` because `hfs_dentry_attach`
installs `hfs_dops`). A lab run can confirm it: after T1 to T4 the
charge-pressure lines, or the lane use at T6, should no longer include the
removed leaves. The interleavings are driven one after another, not by
threads. Not changed: an ie4 LOOKUP whose view target moved on an existing
inode still links its token until eviction (it has no dentry), and view
families still last until session teardown (8r4).

**Proof.** The series was regenerated with `export.py --task bt4` (0003:
`hfs_inode.c`). A fresh `prepare.py` tree applies it with fuzz zero, and
`build.py --module-objects` compiles `fs/9p/` and `net/9p/` in both passes
without warnings (4 GiB cap). On that tree: `dentry-caps` (3 tests), `et4`
(8 tests, whose inode fixtures bt4 widened) and `setattr` with and without
`--sanitize` pass; `path-tokens` (at4's 3 tests, same fixtures) passed on
the tree before a last comment-only change to `hfs_d_delete`.
`test_build.py` and `test_sweep.py` pass. The full sweep (`sweep.py`, same
tree and object check, host tree at a473b64) reports 22 passed, 0 failed,
2 skipped (`common`, `pressure`: no harness of their own).

The next candidate needs the guest kernel rebuilt; the daemon, the
exporter, the window and `hfs-runtime-prep` are unchanged.

## A FORGET refused NoSpace by the host does not block the mount (`sv4`)

**The case.** The FORGET of an object's last lookup journals a pin release
on the host, one receipt in a catalog that only grows. Since `mv4` the host
keeps room for it, so on a volume filled under that reserve a FORGET always
fits. A volume filled before `mv4` (or one whose `SourceBytes` was lowered)
can be short: when not even the one receipt fits, the host answers the
FORGET with a TERMINAL result of code NoSpace and changes nothing. It keeps
the grant live and the pin active
(`internal/viewcontrol/source_bytes_lifetime_test.go`,
`TestForgetOnShortReserve`: the same grant is forgotten once there is room).

**Before.** `hfs_forget_work` blocked the session on every FORGET error.
NoSpace maps to -ENOSPC, so one refused FORGET turned the whole mount into
EACCES and EHOSTDOWN, although the answer was certain and nothing was lost.

**Now** (patch 0003, `hfs_inode.c`, `hfs_forget_work`). When the call
returns -ENOSPC together with a result whose code is NoSpace, the worker
logs one rate-limited line (`the host refused a FORGET with NoSpace (source
bytes); its grant stays held until the session ends`) and returns without
blocking. The token's record stays on `session->forgets`, without its
cleanup unit (the numbered request took it), and `hfs_session_free` frees
it. Why this and nothing more:

- **The record stays** because the list is the guest's account of the
  tokens the host still holds, and the host does hold this one. It is the
  state the record of a FORGET that unmount never sent is already in, so
  no new state or field is needed. Terminal session retirement reports
  busy while a record is listed (`hfs_controlled_terminal_inventory`), as
  it did for a FORGET that failed and blocked.
- **No retry.** The catalog never shrinks and `SourceBytes` is fixed in the
  session's enrollment, so a release that does not fit cannot fit later in
  that session. The unit is gone as well: a retry would charge a fresh
  request for a certain refusal.
- **The mount keeps working.** The token left its inode's chain before the
  FORGET was queued and no guest code uses it again. A new LOOKUP of the
  object takes a new grant; its FORGET is not a last one for the host,
  journals nothing and is answered OK (the host side of `sv4`: a CALL
  without effects is checked against the plain limit).
- **Only a TERMINAL NoSpace qualifies.** The guest's own -ENOSPC (a full
  claim window, `hfs_call_unit`) and a REJECTED CALL come back without a
  result, and they and every other code block as before. No protocol,
  host answer, window or daemon change.

**Not changed, on purpose.** A DESCRIPTION_RELEASE of a last handle can be
refused the same way and still blocks its session (`hfs_file.c`,
`DESCRIPTION_RELEASE failure`), as does a legacy READDIR FORGET
(`hfs_readdir_forget`, bridge minor below 3). The task named the FORGET
worker only.

**Tests** (`reclaim`, `test_forget_refusals` in `inode_test.inc`, on the
actual `hfs_forget_work`): four queued FORGETs. (1) A TERMINAL NoSpace:
the session is not blocked, the record is still listed with its capability,
its unit was used, one line was logged. (2) A TERMINAL Stale blocks. (3) An
-ENOSPC without a result (the guest's own) blocks and leaves the unit on
the record. (4) After the refusal a further FORGET succeeds and its record
is freed. **Red first** on the series of main `db20e80`:
`131: !session->blocked && warnings == 1`.

**Not covered.** No harness has a host that refuses a FORGET: the result
is a literal (`{"code":"NoSpace"}`) handed to the worker by the fixture's
`hfs_call`, so the path through `hfs_request_run` (that a TERMINAL error
result reaches the caller together with its code) rests on reading it.
`controlled_received` cannot fill a volume short of the reserve. No lab
run.

**Proof.** The series was regenerated with `export.py --task sv4` (0003:
`hfs_inode.c`). A fresh `prepare.py` tree applies it with fuzz zero, and
`build.py --module-objects` compiles `fs/9p/` and `net/9p/` in both passes
without warnings (4 GiB cap). `reclaim` passes with `--sanitize` on that
source. `test_build.py` and `test_sweep.py` pass. The full sweep
(`sweep.py`, that tree and object check, this branch as host tree) reports
22 passed, 0 failed, 2 skipped (`common`, `pressure`: no harness of their
own).

The next candidate needs the guest kernel rebuilt and the host binaries
built from this branch: the host half of `sv4` is in `internal/fsservice`
and `internal/viewcontrol`. The window and the enrolled bounds are
unchanged.

## The 4096-family session bound: analysis, not lifted (`rv4`)

*Since vv4 (option A below, built in steps S1 to S4) the 4096-family
lifetime bound and "kept for good" hold in legacy mode only, an enrollment
without `Bounds.LiveFamilies`. This section is the analysis as it stood
before; the current rules of both modes are in
[view families in both modes](#view-families-in-both-modes-legacy-and-live-sx4-vv4-step-s5).*

ct4 left one bound: `HFS_VIEW_FAMILIES_MAX` (4096) counts the view families
a session ever created. A process that takes a lease creates two, so the
2049th such process of a session gets `-ENOSPC` on its first lease, however
many have exited. **rv4 did not lift it.** Every sound way needs a change to
the durable ledger or to the protocol, and this rig cannot test the host
half. This section records what the host keeps, why, and the options. The
series and the host code are unchanged; only the `capture` test and
comments changed (see the end).

**What the host keeps per family** (all read from the code, nothing
measured):

- One `family` row in the view controller's ledger
  (`internal/viewcontrol/controller.go:224`): `High` (last admitted number),
  `Floor` (last retired number), `Scope` (the owning session's full
  context) and `Receipt` (the key of its latest VIEW_RETIRE receipt).
  - The receipt itself is one more row in `Retirements`
    (`retirement.go:84`).
  - The key is a digest of scope, full credentials, anchor and nonce
    (`tickets.go:907`). The row does not name the process.
- An estimate of the size: about 1.4 KB per retired family, most of it the
  17-field scope. 4096 families are then about 6 MB per session.

**Why it is kept for good.** The counters are the only thing that keeps a
retired ticket number retired:

- A number at or below `Floor` gets a rights-free `RETIRED_ID`
  (`tickets.go:85`), and a new number must be `High + 1` (`admitNew`,
  `tickets.go:213`).
- Since q64 the ticket rows are deleted at VIEW_RETIRE, so nothing else
  remembers a number (`recycling.go:46`, `Retained-9p-view-leases.md`,
  "Identity recycling").
- With the row gone, the family reads as `High 0, Floor 0`, and number 1 of
  it would be admitted as a new ticket.
- The terminal seal and the fenced-session retirement also rely on the
  rows: the seal snapshot lists the scope's families and wants
  `Floor == High` (`terminal.go:125`); a retired fenced session keeps each
  family as its counters "even if the tombstone were lost"
  (`fenced_retirement.go:70`, `Retained-9p-protocol.md:814`).
  `Retained-9p-guest-admission.md:406` states the rule: "Permanent family
  floors and number counters remain monotonic."

**What bounds it.** Nothing on the host counts families:

- `validateLedger` (`controller.go:828`) bounds tickets, leases,
  reservations, sources and UUIDs, not `Families`.
- The only host limit is the ledger's size. `save` (`controller.go:641`)
  marshals the whole ledger on every protected write. Above
  `Bounds.LedgerBytes` it returns NoSpace and poisons the controller, for
  every domain.
- `validBounds` (`controller.go:672`) has no family term in the
  `LedgerBytes` floor, so families use the slack. The example spec's
  `LedgerBytes` is 197 MB.
- So the guest's cap is the host's bound, as `recycling.go:49` says. A
  guest that only counted live families would let the ledger grow with
  every process that ever took a lease, until the controller fails for all
  sessions. **The guest count can become a live count only if the host
  deletes the rows.**

**Since `uv4` the host counts too** (this paragraph is newer than the
analysis above, which describes the code before it):

- The controller refuses the first ticket of a session's 4097th family
  with NoSpace (`viewcontrol.MaxSessionFamilies`, `family_bound.go`),
  before it changes anything. The session's other families and the other
  sessions keep working. A guest that keeps its own cap never sees it.
- Measured, not estimated: one retired family is 1393 ledger bytes (row
  and receipt), 5.7 MB per session at the bound.
- Decided (task 1x4, 2026-12-12): no family term in the legacy
  `LedgerBytes` floor. It would need 60 MiB of the example spec's host
  budget and only 38.8 MiB are spare (`internal/runtimeprep/README.md`,
  "Decided (legacy mode)"). So in legacy mode a ledger with little slack
  can still fill before a session reaches 4096; live mode (vv4) reserves
  the rows, and the zq3 spec runs it.
- A reopened ledger above the bound is served; it gets no further family.

**What a safe host forget needs.** ct4 showed that a released family's
credentials are never used again by the guest (the record id is random and
part of the credentials). The host still has to learn that, and to stay
safe if it is wrong:

1. **Which rows belong to an exited process.** The exit is known to the
   bridge and the provider (`guestbridge/result.go:476` sets
   `Exited[process]` when a PROCESS_EXIT result is applied), not to the
   view controller, and a family row does not name its process. This needs
   a new field in the row (a durable format change, additive like q64's)
   and a new call between the packages, or a guest message that names the
   family.
2. **A refusal that outlives the row.** After the delete, the controller
   admits number 1 of that family again. The bridge refuses VIEW_ACQUIRE,
   VIEW_RENEW and DIRTY_RESERVE of an exited process (`Stale`,
   `service.go:398`). It lets VIEW_RELEASE, DIRTY_FREEZE, QUERY, CANCEL and
   VIEW_RETIRE through while the process's credential row exists
   (`view_response.go:39`). So a replayed VIEW_RELEASE number 1 of a
   deleted release family would get a new ticket row and an identity
   charge. It grants no lease. The design must either refuse it (a
   per-process mark the view path reads) or the spec must accept it as
   harm a guest does to its own session.
3. **The last receipt.** Deleting the row with its receipt makes a replay
   of the family's last VIEW_RETIRE answer BLOCKED at floor 0. The guest
   releases a family only after RETIRED arrived, and the transport answers
   a duplicate cell from its stored reply, so this may be safe; it needs
   its own argument and test.
4. **Order.** The guest releases a family when the record is marked
   exited, which is before PROCESS_EXIT is answered. The host learns of
   the exit only with that answer. The guest's release therefore comes
   first unless the guest waits for the answer (it already keeps the
   record until then).
5. **Seal and fenced retirement.** No delete after a seal (the seal
   compares its snapshot with the ledger), and the fenced-retirement check
   in the runtime's Facts expects the reduced rows.
6. **A test with real processes.** The `families` scenario marks its sets
   exited by the hook and sends neither their VIEW_ACQUIREs nor their
   PROCESS_EXITs: the rig's host admits only the credentials it was
   started with. A red test for "the host admits more than the cap of
   exited families and the guest never holds more than the host" needs the
   rig extended first, or a lab run. (ox4 extended the rig, see its
   section.)

One more thing seen while reading, **not checked further:** the provider
drops an exited process's credential rows when its last claim is retired
(`controlledvalidation/process_credentials.go:18`, rt4), and that check
looks at claims and earmarks, not at view tickets. After it, the bridge
refuses every view operation of that process (`service.go:407`). If a
VIEW_RELEASE or VIEW_RETIRE of that process can still follow, it is refused
`Stale`. Any design here has to look at that order.

**Options.**

| | What | Cost and risk |
|---|---|---|
| A | The host retires families itself: the row names its process; the controller drops the rows of a process that the bridge reports exited once `Floor == High` and no ticket row is left (in `compact`, and when the exit is applied); the view path refuses an exited process whose rows were dropped. The guest counts live families and releases only after PROCESS_EXIT was answered. | Additive ledger field (a downgrade is unsupported, as after q64), a new interface between bridge and controller, changes in four spec files, the rig extended to real process credentials. No new message. |
| B | A new acknowledged guest message that forgets one family (or all of one process). The guest gives the place back when the answer arrives. | Protocol change with a feature bit. The simplest proof that the host frees first. One more exchange per exited process. Points 2, 3 and 5 remain. |
| C | Keep lifetime counting, raise the cap and account for it: an enrolled family bound, a family term in the `LedgerBytes` floor, and a smaller row (the session id in place of the full scope). | Changes the enrollment and the row format. It only moves the limit: 65536 families are 32768 processes, and the whole ledger is still written on every save. |
| D | Leave it. A session serves 2048 lease-taking processes; a new session starts at 0. | No change. A build or cron host reaches the limit. |

**Recommendation: A**, as its own task with a design review, in this order:
extend the `controlled_received` rig so a set's process is admitted and its
PROCESS_EXIT is sent; then the host change with its Go tests (more than
the cap of exited families admitted in sequence; live families above the
cap still refused by the guest; a replayed number of a dropped family
refused); then the guest count. B is the fallback if the bridge-to-
controller call turns out harder to prove than a message. **Points 2 and 5
need a decision** on the spec's "permanent" wording before either.

**ct4 review leftovers done here.**

- `capture` now tests the second exiting-group check of
  `hfs_capture_owned` alone: the fixture's mapper, which runs between the
  two checks, ends the task's thread group. The capture is refused
  `-ESTALE`, publishes no record and returns the candidate's credit, exit
  unit and pid reference. Mutant (second check disabled in a scratch
  tree): `test.c:186 ... ==-ESTALE && !none` fails. Unchanged series:
  passes.
- The glued comment in `tests/controlled_received/run.py` is on its own
  line.
- The ct4 section says how to reproduce its red run.

**Left as documented gaps.** Terminal capture from an exiting process still
depends on timing (`-ESTALE` or a new record, ct4 "One difference"). Whether
the exit work's credit return after it drops `session->lock` can make a
concurrent terminal inventory answer `-EBUSY` was not examined. Neither is
a one-line change.

**Checks.** `capture` passes (ASan, UBSan) on a fresh `prepare.py` tree of
this series. No sweep, kernel build or Go run: the series and the Go code
are unchanged. No lab run.

## An exited lease holder's view operations after its exit retired (`tv4`)

rv4 noted, without checking, that the rt4 credential prune looks at claims
and earmarks only. **tv4 confirmed the defect and fixed it on the host. The
kernel series is unchanged.**

**The case.** The guest sends a lease's VIEW_RELEASE with the credentials
of the process that acquired it (`hfs_lease_release_locked`: the lease
stores its issuer and its release ticket is of the issuer's family), and a
family's VIEW_RETIRE with that family's credentials. Both come from the
mount's cleanup worker, so they can follow the process's PROCESS_EXIT, and
the worker sends the claim RETIRE first (`hfs_retire`, then
`hfs_view_retire`, in `hfs_mmap_cleanup` and `hfs_retire_shared`). A
process that held a lease but no PATH or DESCRIPTION grant of its own (it
worked on an inherited descriptor, or the lease came from a page fault) had
nothing that kept its credential rows:

1. PROCESS_EXIT is answered. The host marks the process exited.
2. A claim RETIRE covers the exit. The provider drops the process's
   credential rows (rt4).
3. The process's VIEW_RELEASE or VIEW_RETIRE arrives. The bridge admits an
   exited process's view operations only against a retained row
   (`view_response.go`, `admitCredentials`) and refused `Stale`.

**Red first** (`internal/controlledruntime`,
`TestExitedLeaseHolderViewOpsAfterCredentialPrune`, the recall workload
model on the assembled runtime): after step 2 the holder had 0 rows, and
its VIEW_RELEASE failed (`mapped response unavailable: IO`; a temporary
print showed `Stale` from the bridge's credential check).

**What the host did with the refusal.** The lease stayed active, so the
holder's acquisition ticket could not retire (BLOCKED for any retry), both
tickets kept their `Identities` charge, and the two families never reached
`Floor == High`.

**How the guest maps it** (read from patches 0003 and 0004, not run). The
refusal is not a reply: the bridge's error makes the transport cell
`blocked` (`recordExecuteFailure`), and the guest's FETCH gets an exporter
ERROR instead of a frame.

- `hfs_control_request` takes its `fault` path for every failed exchange
  that is not an ALLOCATE: it **blocks the session** (`uncertain control
  result`) and keeps the command on `session->uncertain`. The errno is
  `-EPROTO`: the transport's read of a blocked cell fails with IO (seen in
  the Go test), the exporter sends every errno it does not name as ERROR
  INVALID (`_error_reason`, `lib9p/src/hfs9p.c`), and `hfs_bridge_error`
  maps that to `-EPROTO` (oc4). The `Stale` itself never reaches the guest.
- VIEW_RELEASE: `hfs_view_exchange_send` marks the release ticket
  uncertain and returns the error. `hfs_lease_release` leaves the lease
  unreleased, and the cleanup packet fails (`hfs_mmap_fail`,
  `control->error`): every later cleanup of the mount returns at once, so
  no further RETIRE or VIEW_RETIRE is sent from there.
- VIEW_RETIRE: `hfs_view_retire_send` returns the error,
  `hfs_view_retire_family` keeps the cut for a retry, and
  `hfs_view_retire_mode` **ends the round at the first error**
  (`for (...; index < nr_families && !err; ...)`), so the families after
  it are not offered in that round. The round still reaps idle families
  (ct4) and returns the error.
- Both operations are exempt from the block (`hfs_after_block_operation`),
  so a later round sends the same request again and gets the same refusal.
- ct4's reap needs `Floor == High` on the guest side; a family whose
  VIEW_RETIRE never answers RETIRED keeps its slot.

So one such process blocked its mount. That matches the guest's rule (an
unanswerable control exchange is uncertain), and no guest change can turn a
missing answer into a safe one. The fix is therefore on the host only.

**Fix** (`internal/controlledvalidation/process_credentials.go`,
`viewBusy`; `internal/viewcontrol/view_processes.go`). A process counts as
busy for the prune while the view controller lists it: an unretired view
ticket in the session, or a reservation that is not closed. An active lease
needs no clause, because its holder's GRANTED ticket cannot retire while
the lease is active. The provider asks the controller in the RETIRE
transaction, at most once, and only when some exited process would
otherwise be recycled. The controller reads its committed ledger without a
lock (as `CheckFrozenBinding` does). If it cannot answer, every process
counts as busy for that RETIRE.

**When the rows go.** At the first claim RETIRE of the session that
advances a floor after the process's last view ticket retired. The
VIEW_RETIRE itself does not drop them: the rows live in the provider's
snapshot, which only a claim RETIRE rewrites. A session that stops sending
claims keeps them, and also admits nothing new.

**Tests.**

- `controlledruntime`, `TestExitedLeaseHolderViewOpsAfterCredentialPrune`:
  the holder keeps its row through the RETIRE of its exit; its VIEW_RELEASE
  is RELEASED and both VIEW_RETIREs RETIRED at floor 1; the next claim
  RETIRE drops the row. Negative: a process without view state that exits
  beside it is recycled by the RETIRE of its exit, as before.
- `controlledvalidation`, `TestExitedCredentialsKeptWhileViewState` (a
  fixed controller answer): kept while listed, dropped at the first RETIRE
  after; a controller error keeps every exited process's rows; the
  controller is not asked by a RETIRE with no exited process.

**Gaps.**

- A replay of a family's last VIEW_RETIRE after the rows are gone is
  refused `Stale` (the claim RETIRE has `retirementCredentials` for that,
  8u4; the view path has no such case). The guest sends a VIEW_RETIRE again
  only when it has no answer, and the transport answers a repeated cell
  from its stored reply, so this needs a lost protected reply. Not tested.
- The controller's answer is its committed ledger. A view ticket admitted
  for a live process whose write is not committed when the RETIRE of that
  process's exit runs would be missed. The bridge refuses an exited
  process's VIEW_ACQUIRE, VIEW_RENEW and DIRTY_RESERVE, and the exit and
  its RETIRE each need their own answered exchanges after the acquisition,
  so no order was found that reaches this. Not tested.
- Nothing in the harnesses of this directory has a host that admits a
  second process's credentials (rv4, point 6), so no guest-side test sends
  this order. No lab run. (Closed for the harness by ox4, next section.)

## Credential sets as real processes in the rig (`ox4`, vv4 step S1)

Test rig only: no product code and no kernel patch changed. It is the base
for the family retirement tests of `docs/design/vv4-family-retirement.md`
(S3 and S4), and it pins what both sides keep today.

**What blocked it.** "The rig's host admits only the credentials it was
started with" was a rule of the test attestor, not of the product:
`guestCredentialsSetPrimitive` (`internal/controlledruntime/producer_test.go`)
compared each exchange's credentials with the captures compiled into the
consumer's start line, at most two. The bridge itself takes any credential
set its attestor admits (up to `MaxCredentialRevisions`, 4096 by default).

**What the rig can do now.**

- Host: `sourceRig.admitProcesses(n)` adds n credential sets to a set the
  attestor also reads, while the test runs. Each is the fixture's identity
  at revision 1 under a new process id (`processUUID`). Another identity:
  append to `r.processes.sets` under its mutex.
- Guest: `hfs_capture_owned` takes a new record's id (`hfs_process.id`)
  from `uuid_gen`, which `consumer.c` shims (`primitive_process_uuid`).
  `ox4_test.inc` adds three verbs on that:
  - `PROCESS_START <n> <uuid>`: a new pid is captured under the announced
    id by the actual `hfs_capture` and takes one DOMAIN READ lease by the
    actual `hfs_lease_acquire`: a real VIEW_ACQUIRE with the process's
    credentials. The lease becomes the fixture's, so the existing
    `RELEASE_START`, `PHASE` and `RELEASE_DONE` release it through a recall
    (a real VIEW_RELEASE with the lease's issuer).
  - `PROCESS_EXIT <n>`: the exit hook's mark and the actual
    `hfs_process_exit_work`: a real PROCESS_EXIT CALL.
  - `PROCESS_STATE <n>`: the record, its marks and the families that name
    the process.
- Host state, for the harness and the Go tests alike
  (`internal/controlledruntime/family_ledger_test.go`): `bridgeProcess`
  reads a process's credential rows and `Exited` marker from the provider's
  committed bridge snapshot, and `readViewLedger` the view controller's
  family, ticket and lease rows. The controller holds its ledger file
  exclusively and exports no family reader, so `readViewLedger` needs the
  controller closed: it is an end-of-test check. S3's "rows never exceed
  the bound" needs a live reader, which is product code.
- Go model: `recallModel.runLeaseProcesses(mount, k, observe)`
  (`recall_workload_families_test.go`) drives k processes through acquire,
  release, exit and retire against the real bridge, controller and
  provider, alternating the two orders below, and calls `observe` after the
  stages `stageExitRetired` and `stageViewsRetired`.

**Tests.** Both run each process in one of two orders: exit first (tv4's
order: PROCESS_EXIT while the lease is held, then the release) or views
first (release and view retirement while the process lives, then the exit).

- `--scenario process-families` (a stage of `both`;
  `TestControlledReceivedActualProcessFamilies`), 6 processes, about 110 s.
  After every stage it compares the guest's `PROCESS_STATE` and the host's
  bridge snapshot:
  - guest (ct4): an exited process's answered record stays while its two
    families exist; the round after its release releases both families and
    the record; a live process keeps its two idle families and its record.
    At the end the family and record counts and both lanes' slots equal the
    baseline, with 12 more families created;
  - host bridge (rt4, tv4): exit first, the credential row is still there
    after the claim RETIRE of the exit and after the view retirement round,
    and gone after the next claim RETIRE; views first, it is gone at the
    claim RETIRE of the exit. The `Exited` marker stays in both;
  - host view controller, after the consumer ended: no ticket row of any
    process, and 12 family rows of the session (2 per process), all with
    `Floor == High` and a stored receipt. **This is the legacy baseline:
    nothing removes them.** S3 changes this assertion.
- `controlledruntime`, `TestExitedLeaseProcessesKeepFamilyRows` (4 s): the
  same end state with 6 lease processes in the recall model: every process
  `{CredentialRows: 0, Exited: true}` and absent from
  `Controller.ViewProcesses`, and 14 family rows (2 of the mount, 12 of the
  processes), all retired with receipts.

**The assertions discriminate** (each mutation run once, then reverted):

| Mutation | `process-families` | `TestExitedLeaseProcessesKeepFamilyRows` |
| --- | --- | --- |
| the provider never treats a process as view-busy (`viewBusy`) | process 0, after its PROCESS_EXIT and a claim RETIRE: 0 credential rows, want 1 | process 1 at "exit retired": 0 rows, want 1 |
| `protectRetirement` deletes the session's other retired family rows | 1 family row, want 12 | 1 row, want 14 |
| the guest reap skips control families (scratch kernel tree) | process 0 after the round: record and 1 family kept, want none | not a guest test |
| the attestor ignores the added sets | process 0's first exchange fails (`IO`) | not used there |

**Gaps.**

- A process holds one lease, and one process holds a lease at a time (the
  fixture has one lease slot). Processes that are live together are covered
  by the Go model only (a later child exits beside the holders).
- All sets share the fixture's uid, gids and user namespace; only the
  process id differs. No credential revision above 1.
- 6 processes: far below any bound. S3's tests need more than
  `Bounds.LiveFamilies`; a process costs about 15 s here, so the bound in
  those tests must be small.
- No lab run.


## The guest counts live view families under a signed bound (`rx4`, vv4 step S4)

Step S4 of [the vv4 design](../../../docs/design/vv4-family-retirement.md)
(3.7, 3.8, 3.5, 5.3): the guest side of host-side family retirement.
**Nothing is enabled** (when rx4 landed; tx4 later set `LiveFamilies` 92
in the zq3 spec, see the tx4 section). No enrollment set `Bounds.LiveFamilies`, and an
enrollment without it behaves as before, byte for byte in what it accepts
and counts. The host drops no row before step S3, so live mode must not be
enabled before S3 and S6.

**What changed in the series.**

| Patch | Where | Change |
|---|---|---|
| 0005 | `hfs_go_bounds` (`hfs_enrollment.c`) | accepts the eight Bounds fields, or the eight plus `LiveFamilies` as the last one; stores it in `hfs_signed_enrollment.live_families` |
| 0005 | `hfs_artifact_mount` (`hfs_controlled_artifacts.c`) | copies it into each mount's `hfs_enrollment.live_families`, beside the protocol features |
| 0003 | `struct hfs_enrollment`, `struct hfs_process` (`hfs.h`) | `live_families`; `family_places` on the process record |
| 0003 | `hfs_process_places_return`, `hfs_process_exit_answered` (`hfs_session.c`) | a released record gives its places back; the end of `hfs_process_exit_work` is now its own function |
| 0004 | `hfs_view_families_bound`, `hfs_view_family_link`, `hfs_view_ticket_prepare` (`hfs_lease.c`) | the bound is `live_families` in live mode; a new family's place is recorded on its process's record |
| 0004 | `hfs_view_family_record_take` | the reap's record release gives the places back too |
| 0004 | `hfs_view_retire_send`, `hfs_view_retire_mode` | the P-G comment and `lockdep_assert_held(&session->retirement)` |

**Enrollment parsing (design 3.8).**
- Go writes `LiveFamilies` last and only when it is not 0 (`omitempty`).
  The guest accepts exactly the eight keys, or exactly the eight and
  `LiveFamilies`. The eight-key check is the unchanged first test, so an
  enrollment without the field passes the same checks as before.
- Range, as `viewcontrol.ValidLiveFamilies`: 2 to 4095
  (`HFS_VIEW_FAMILIES_MAX - 1`). A written `"LiveFamilies":0` is refused;
  Go never writes it.
- `LedgerBytes` floor, as `validBounds` with `LiveFamiliesLedgerBytes`:
  `domains × (LiveFamilies + 1) × (1536 + 1280)` more.
- Every refusal is `-EPROTO`, as for the other Bounds.
- The profile hash covers the Bounds as signed (`hfs_go_canonical` sorts
  any keys), so it follows the new field without a change.
  `live-families` below checks that guest and host agree on it.

**Live counting (design 3.7).**
- Legacy mode (`live_families == 0`): `session->nr_view_families` counts
  families ever created against `HFS_VIEW_FAMILIES_MAX`, and nothing
  returns. `family_places` stays 0.
- Live mode: `nr_view_families` counts places held against
  `live_families`.
  - A place is taken when a family is created, in the same `session->lock`
    section as the bound check and before the family's first ticket can be
    sent, and recorded on the record of the family's process.
  - Places return only when that record is released. ct4 has two release
    points, both under `session->lock`: `hfs_process_exit_answered` when no
    family names the process, and `hfs_view_family_record_take` with the
    last family that named an answered record.
  - So a place is back only when the guest holds the process's
    PROCESS_EXIT answer and the RETIRED answer of every family of the
    process. That is what makes the host's rows eligible (design 3.3).
  - A released family alone returns nothing. A record whose PROCESS_EXIT
    failed stays until teardown, and so do its places.
- **A family whose process has no record** takes a place that never
  returns before teardown. The design says so (3.7, conservative). Only
  fixtures' credentials have no record. That holds only while every
  `hfs_view_ticket_prepare` caller passes credentials it has just captured
  (`zx4`, comment at `hfs_view_family_link`).
- The refusal is `-ENOSPC` with nothing charged, in both modes.
- The check is now `nr_view_families >= bound` (it was `==`). The count
  never exceeds the bound, so legacy behaviour is the same.

**P-G and its timeout exception (design 3.5).** The comment is at
`hfs_view_retire_send`:

> Every VIEW_RETIRE of a session is sent by a holder of
> `session->retirement`, one at a time. The holder waits for its answer, or
> blocks the session before it releases the mutex.

Read in the series:
- `hfs_view_retire_send` has the only `hfs_control` call that names
  `"VIEW_RETIRE"`. The two calls that pass the operation in a variable are
  in `hfs_view_query` (VIEW_QUERY or VIEW_CANCEL) and in
  `hfs_view_exchange`'s round (`round->op`: its callers pass VIEW_ACQUIRE,
  VIEW_RELEASE, DIRTY_RESERVE and DIRTY_FREEZE, and a retry sends
  VIEW_QUERY).
- Its only caller is `hfs_view_retire_family`, called only by
  `hfs_view_retire_mode`, between taking `session->retirement` and
  `hfs_retirement_unlock`.
- `hfs_control_request` returns before it sent anything (a refused charge,
  no free cell), with the answer, or through its `fault` path. Every exit
  after `hfs_transport` was called is the success return or `goto fault`,
  and `fault` blocks the session for every operation but ALLOCATE before
  it returns. The 30 s QUERY deadline (`-ETIMEDOUT`) is one of these. So a
  VIEW_RETIRE that was sent and not answered has blocked the session before
  the round can release the mutex.

**Pinned by the harness.**
- `tests/controlled_received/build.py`, `retire_precondition`: reads the
  production text for the three points above and refuses to build the
  consumer for the changes its test lists (`test_retire_precondition.py`,
  see [`zx4`](#the-p-g-text-check-has-a-test-zx4)). It is a text check of
  three shapes, not a proof that P-G holds: it cannot see an operation name
  built at run time, a helper that releases the mutex, or a macro that
  hides a name.
- `tests/controlled_received/compat.h`: every mutex records its holder, and
  `lockdep_assert_held` aborts unless the calling thread holds the mutex.
  The kernel compiles the assertion away without lockdep. In this harness,
  and in no other, it runs on every `hfs_view_retire_send` of every
  scenario that sends one.
  A mutant that releases the mutex before the family loop and passes the
  text check (other spacing) aborts there in `--scenario dirty`. The
  default `provider` scenario does not kill it.

**Assumption A-S: true for the controlled provider** (read, not run). One
host session (`scope.Session`) has exactly one guest `hfs_session`, so
there is one `session->retirement` per host session:
- The session scope is the signed enrollment's domain `Scope`, copied
  verbatim into the mount's `enrollment.context`
  (`hfs_artifact_mount`); `enrollment.session` must equal that domain's
  `session`.
- A domain becomes a local mount only if its `guest_boot` is this boot's id
  (`hfs_artifact_group`, `hfs_controlled_boot` from `get_boot_id`). A
  rebooted guest needs a new enrollment, which is a new host scope.
- The registry is installed once per boot (`-EALREADY` after that), and
  `hfs_artifact_group` refuses a second mount with the same `session`,
  device tag or device name, across all groups.
- `hfs_controlled_enroll` gives a mount's enrollment to an `hfs_session`
  only while `mount->claimed` is false, and sets it. Nothing clears it,
  not a failed mount, not the terminal retirement (which only clears
  `mount->session`). A second mount of the same device gets `-EACCES`.
- `enroll` is called once per `hfs_session` (`hfs_mount_enroll`), and a
  session has no other way to get an `enrollment.session`.
- `guest_mount` is part of the scope text but not of the key: the guest
  keys by `session`, and sessions are distinct per mount.
- Limit: this is about the controlled provider, the only one that sets
  `live_families`. Another provider's sessions stay in legacy mode.

**Tests** (red first). On the unchanged series the committed tests do not
compile: `struct hfs_process has no member named family_places` (`capture`)
and `too many arguments to function hfs_go_bounds` (`mount_hello`). That
compile failure is their red on the unchanged series. The assertion quoted
for `capture` below is from the branch tree with the mutant "the bound
ignores `live_families`" (first row of the mutant table), not from the
unchanged series. The `mount_hello` line quoted below (`got -71`) cannot
come from the committed test on the unchanged series either, for the same
reason; `zx4` corrected this wording and did not reproduce that line.
- `capture` (ASan), red with that mutant: `rx4_live_bound: Assertion
  'hfs_view_ticket_prepare(&s,c[2],false,&ticket)==-ENOSPC ...' failed` (a
  fifth live family was admitted under `live_families` 4).
  - `rx4_live_bound`: L + 1 live families are refused `-ENOSPC` with no
    credit taken; a process that has its families still gets tickets.
  - `rx4_live_places` (L = 4): 6 sets one after another, then 6 more
    beside a live set. Half answer PROCESS_EXIT before the round, half
    after. Places return at both release points, not before the answer and
    not while a family remains. A half-released set still holds both
    places and the next set is refused. A family without a record keeps
    its place after its release. With one place left a set gets its
    acquisition family and is refused its release family.
  - `rx4_legacy_places`: the same lives without `LiveFamilies` return
    nothing and record nothing. `ct4_families` is unchanged and still stops
    at 4096.
- `mount_hello` (`enrollment-live-families`), red as recorded by rx4 (see
  above): `bounds zq3-spec domains=2 LiveFamilies=2: got -71`. It compares `hfs_go_bounds` with the
  Go constants read from `internal/viewcontrol/family_bound.go` and with
  `HFS_VIEW_FAMILIES_MAX`:
  - the zq3 spec Bounds take 92 and refuse 93 at their own `LedgerBytes`
    (524,288 bytes of slack, design 3.6), and take 2 to 4095 at 512 MiB;
    0, 1, 4096 and 65536 are refused;
  - at exactly the floor accepted, one byte below refused, for 1, 2 and 3
    domains; the stored value is the signed one, and 0 without the field;
  - a string, a negative number, `null`, a misspelt key, a tenth key after
    it and a tenth key in front of it are refused;
  - `LiveFamilies` itself not in last position (first, or before
    `LedgerBytes`; nine keys, value 92) is refused `-EPROTO` (`zx4`).
- `controlled_received --scenario live-families`
  (`TestControlledReceivedActualLiveFamilyPlaces`, verb `PLACE_SETS` in
  `rx4_test.inc`; a stage of `both`). The rig's enrollment is signed with
  `LiveFamilies` 8 (`sourceRigLiveFamilies`), so the real chain runs: the
  guest parses it, verifies cuts that carry the profile hash over it, and
  counts against it. 24 sets one after another all run and leave the
  baseline exactly (families, records, places, both lanes' slots). Then
  live sets stop after 4 with `-ENOSPC` at 8 places, nothing charged for
  the refused ticket, no block.
  - **Guest-local in one respect:** as in ct4's `families`, the sets send
    no VIEW_ACQUIRE and no PROCESS_EXIT, so the host creates no rows for
    them. Their answered exit is the actual `hfs_process_exit_answered`
    called by the fixture.
- The same scenario, `TestControlledReceivedActualLiveProcessFamilies`:
  **end to end with the real host**, on ox4's rig (`ox4_test.inc`,
  `ox4Rig`), under the same signed `LiveFamilies` 8. Four real processes
  one after another send their own VIEW_ACQUIRE, VIEW_RELEASE (through a
  recall), VIEW_RETIRE and PROCESS_EXIT, alternating tv4's order (exit
  while the lease is held) and views first. After every stage the guest
  must hold both places of the process: after its VIEW_ACQUIRE, after its
  answered PROCESS_EXIT with families left, after both families retired
  with the process live. Only the round that releases the record returns
  them. At the end the session is not blocked and the host's ledger has 8
  family rows, all retired.
  - **Stops at `LiveFamilies / 2` processes.** The design's 5.3 asks for
    more sequential sets than the bound. Before S3 the host dropped no row,
    so a session could create only `LiveFamilies + 1` rows in its life; a
    fifth process's second family would have been refused by the host. With
    S3 merged that run exists: scenario `live-bound` (5y4, below). This
    test stays as it is and now also shows that the host drops nothing
    below its bound (8 rows at the end). The design also names the
    `families` scenario for it; S1 was delivered as `process-families`, so
    this test is built on that rig and `families` (ct4) is untouched.
  - Killed by the mutant "the reap's record release returns no place"
    (`Held:2` after process 0's releasing round, want 0).
- `controlled_received --scenario families` (ct4, legacy) is unchanged and
  passes.

**Mutants** (all killed).

| Mutant | Killed by |
|---|---|
| the bound ignores `live_families` | `capture`: the red result |
| the reap's record release returns no place | `capture`, `live_life`: places after the round |
| the exit work's record release returns no place | `capture`, `live_life`: places after the answer |
| places return when the exit is answered while families remain | `capture`, `live_life`: `held+2` expected |
| a released family returns its place (live mode) | `capture`: abort from the underflow `WARN_ON_ONCE` in `hfs_process_places_return` |
| places are recorded and returned in legacy mode | `capture`, `rx4_legacy_places` |
| `LiveFamilies` may be 4096 | `mount_hello`: the kernel constants differ from Go's |
| the term counts `LiveFamilies` rows, not `LiveFamilies + 1` | `mount_hello`: 93 accepted for zq3 |
| the value is not stored | `mount_hello`: stored 0 |
| no lower range bound | `mount_hello`: a written 0 accepted |
| a second `hfs_control` or `hfs_view_exchange` names VIEW_RETIRE; the lockdep assertion removed; the unlock before the family loop (added, or moved); a plain `mutex_unlock` in the round; a second caller of `hfs_view_retire_send`; the fault path does not block; a `return` or `goto unlock` after `hfs_transport` | `retire_precondition` (ten mutants, run on the text by hand in rx4; committed since `zx4` in `test_retire_precondition.py`, with the mutants the rx4 check missed) |


## The P-G text check has a test (`zx4`)

Follow-up to the rx4 review. No behaviour of the guest changes; nothing is
enabled.

**The check and its test.** `retire_precondition`
(`tests/controlled_received/build.py`) had no committed test, and four
text mutants passed it. It now has `test_retire_precondition.py` (plain
`python3 tools/integration/linux9p/test_retire_precondition.py`, no kernel
tree or compiler). The test takes the production text from the patch
series (the `fs/9p/hfs*` files are new files there, one hunk each) and
compares each file with its digest in `source.json` first.
- The unchanged text passes.
- 25 mutants are refused, each with the message of its point: rx4's ten,
  the four from the review, four more of the same kind, six from
  review round 1 of zx4 and one from round 2.
- 11 edits that leave P-G alone still pass: a comment that names every
  function and string (`/* */` or `//`), an unrelated function, a header
  that names `"VIEW_RETIRE"`, a comment, a plain statement or `#ifdef`
  debug code without a `goto` or `return` in the fault path before the
  blocking, a comment after the `fault:` label, another lock taken in the
  round, and a declaration before the assertion, also with a braced
  initializer (`= { 0 }`).
- 8 harmless edits are refused all the same (list `TRIPPED`), see below.

**Red first.** With the rx4 check, seven mutants were not refused
(`ValueError not raised`): the review's four and three of the new ones. The
check was then tightened (it is split into `retire_sender`,
`retire_holder` and `retire_blocks`):

| Mutant the rx4 check accepted | Refused now because |
|---|---|
| (a) a second `hfs_view_retire_family` call after `hfs_retirement_unlock` | every call in the round, not only the first, must lie between the lock and the release |
| (b) `mutex_unlock( &session->retirement )` and a relock around the call | spacing is ignored; the round may name the mutex only in its `mutex_lock` and its `mutex_trylock` |
| (c) `if (0) lockdep_assert_held(...)` | the assertion must be the first statement of `hfs_view_retire_send`; only declarations without a parenthesis may precede it, and no preprocessor line (see rounds 1 and 2 below) |
| (d) `if (err == -ETIMEDOUT) goto unlock;` right after `fault:` | between `fault:` and the blocking statement there may be no `goto`, `return` or label, no open brace or unfinished `if`/`else`, and no open or switched preprocessor conditional |
| the assertion moved after the send | as (c) |
| a second caller written `hfs_view_retire_send (` | calls are counted with optional white space |
| `#if 0` around the blocking statement | as (d) |

All four review mutants are refused; none had to be left out. The mutant
"the blocking skipped by a condition" in the test was refused by the rx4
check already (the blocking text itself changes), so it does not pin the
tightening.

**Review round 1 of zx4.** The first version claimed "after declarations
only" and did not check it: any plain statement ending in `;` could
precede the assertion, so the send itself could. Red first (`ValueError not
raised`), now refused:

| Mutant | Refused now because |
|---|---|
| the `hfs_control(... "VIEW_RETIRE" ...)` line before the assertion | before the assertion only declarations may stand: statements without a parenthesis whose text before any `=` names a type and a variable |
| a helper call before the assertion | the same |
| `err = 0;` before the assertion | the same (one name before the `=`: an assignment) |
| `int early = helper(session);` before the assertion | the same (a call in the initializer) |
| review round 2: `#ifdef ZX4_DEBUG`, a declaration, the assertion, `#endif` | no preprocessor line (`#`) may stand before the assertion; `#ifdef X int unused;` used to read as one declaration, so the assertion could be compiled out |
| `goto<TAB>unlock;` between `hfs_transport` and `fault:` | any white space after `goto` |
| `; // mutex_lock(&session->retirement);` as the round's lock | `//` comments are stripped like `/* */` ones (string literals are kept whole) |

Two harmless edits were refused before and pass now: a braced initializer
before the assertion, and a comment after the `fault:` label (it used to
end in a bare `substring not found`; a missing label now gives the P-G
message). A `//` comment that names `session->retirement` in the round
passes too.

**Harmless edits the check refuses.** It compares text and does not
understand it. Every refusal message therefore ends with a pointer to the
test and to this section. Pinned in the test as `TRIPPED`:
- a second `hfs_retirement_unlock` on an early error path of the round;
- a second `lockdep_assert_held(&session->retirement)`, in the round;
- an argument check (`if (!reply) return -EINVAL;`) before the assertion;
- a declaration that needs a parenthesis before the assertion (`sizeof`,
  `__attribute__`, a function pointer);
- braces around the blocking `if`/`else`, or a comment inside it;
- a reworded block reason string;
- debug code with a `return` or `goto` before the blocking statement, also
  under `#ifdef`.

Whoever needs one of these adapts the check and its test in the same
change.

**What the check still does not see.** It is a text check of three shapes,
not a proof. It does not follow calls (a helper that releases the mutex, a
send through a function pointer), macros that hide a name, or an operation
name built at run time. It does not follow data flow either: `if (err ==
-ETIMEDOUT) allocate = true;` after `fault:` makes the timeout take the
ALLOCATE branch, which does not block, and the check accepts it. Text
inside a string literal counts as code: the round's lock only inside
`pr_debug("mutex_lock(&session->retirement);")` is accepted. The test pins
both as accepted (list `UNSEEN`). The rx4 section said it "refuses to build the
consumer when one changed"; that was stronger than the truth and now names
the test instead. The run-time assertion covers a released mutex only in
the `controlled_received` scenarios that send a VIEW_RETIRE.

**`mount_hello`.** `enrollment-live-families` now also puts `LiveFamilies`
itself in another position (first, and before `LedgerBytes`; nine keys,
value 92, everything else as accepted). Both are refused `-EPROTO`, nothing
stored. The older "key in front" case was a tenth key. Mutant: the nine-key
check also takes `LiveFamilies` first or second to last. Every older case
still passes; the new one fails with `bounds LiveFamilies before WorkBytes:
not refused -EPROTO, stored 92`. Reverted.

**Series** (`export.py --task zx4`; 0004 and 0005 change).
- 0005, `hfs_controlled_artifacts.c`: `hfs_artifact_mount` was 68 lines.
  Its field checks are now `hfs_artifact_mount_fields` (36 lines; the
  function itself is 41). Same checks in the same order, same `-EPROTO`,
  same free on failure. The harnesses include this file whole, so no
  extraction list names either function.
- 0004, `hfs_lease.c`, comments only:
  - at `hfs_view_family_link`: "only fixtures' credentials have no record"
    holds only while every `hfs_view_ticket_prepare` caller passes
    credentials it has just captured;
  - at `hfs_view_retire_send`: of the harnesses only `controlled_received`
    builds that function and checks the assertion for real.

**The rx4 red-first wording** is corrected in the rx4 section above: on the
unchanged series the committed tests fail at compile time.

**Proof**, on a tree prepared from the regenerated series:
- `test_retire_precondition.py` (5 tests after review round 1),
  `test_build.py` (31) and `test_sweep.py` (25) pass.
- After review round 1 (only the check, its test and this text changed, not
  the series): the three Python tests and `controlled_received --scenario
  dirty` pass again; the other lines below are from before that round.
- `build.py --module-objects`: both passes complete, no `warning:` line in
  either object log.
- `mount_hello --sanitize` (31 cases, 0 failures) and `capture` pass.
- `controlled_received --scenario live-families`, `process-families`,
  `dirty` and `families` pass.
- Full sweep (6 GiB cap, all three inputs, `--timeout 1800`): 22 passed, 0 failed, 2 skipped.
- `go build ./...` and `go vet ./internal/...` pass. No Go code changed, so
  no Go test or `-race` run was needed.

**Gaps.**
- The mutants in the test are text edits; none was compiled. The test shows
  what the check refuses, not that each mutant would misbehave.
- The split of `hfs_artifact_mount` is covered by the object build and by
  the harnesses that parse mounts (`controlled_provider`,
  `controlled_received`); no new test was written for it.
- No lab run. A candidate still needs the guest kernel rebuilt for S4.

## View families in both modes: legacy and live (`sx4`, vv4 step S5)

Docs only: what the series and the host do now, after vv4 steps S1 (ox4),
S2 (px4), S3 (qx4) and S4 (rx4). No patch, test or Go code changed in this
step. The signed enrollment selects the mode. Since step S6's repository
part (task tx4, section below) the zq3 spec sets `Bounds.LiveFamilies` 92,
but no candidate built from it has run yet, so **every lab run so far was
legacy mode, and live mode has never run in the lab.** Sizing `LiveFamilies` and what an operator does at a
bound:
[`internal/runtimeprep/README.md`](../../../internal/runtimeprep/README.md#view-families-legacy-and-live-mode-tasks-uv4-vv4).
Host side: [`internal/viewcontrol/README.md`](../../../internal/viewcontrol/README.md).
Design: [vv4](../../../docs/design/vv4-family-retirement.md).

**Legacy mode** (no `LiveFamilies`): as ct4, rv4 and uv4 describe.
- Guest: `nr_view_families` counts families ever created against
  `HFS_VIEW_FAMILIES_MAX` (4096; `hfs_view_families_bound` returns it when
  `enrollment.live_families` is 0). Nothing returns; `family_places` stays
  0. The 4097th family is refused `-ENOSPC` with nothing charged, so a
  session's 2049th lease-taking process is refused, however many exited.
- Host: the family rows are kept for good, 4096 per session
  (`MaxSessionFamilies`), refusal `ErrFamilyBound` (NoSpace, final for its
  cell since 6y4: the guest gets `-EPROTO` at once). The
  `LedgerBytes` floor reserves nothing for them, by decision (task 1x4:
  legacy mode keeps the overflow risk, live mode bounds it).

**Live mode** (signed `LiveFamilies` L, 2 to 4095).
- Enrollment (0005, `hfs_go_bounds`): the eight Bounds keys plus
  `LiveFamilies` as the last one; range 2 to 4095; `LedgerBytes` at least
  the old floor plus `domains × (L + 1) × (1536 + 1280)`. Every refusal is
  `-EPROTO`. An old guest accepts exactly eight keys and refuses the
  enrollment `-EPROTO`; an old host fails its operator signature.
- Guest count (0003, 0004): `nr_view_families` counts places held against
  L. A place is taken when a family is created and recorded on its
  process's record (`hfs_view_family_link`, `family_places`); the places
  return only when that record is released (`hfs_process_places_return`),
  at `hfs_process_exit_answered` (PROCESS_EXIT answered, no family names
  the process) or `hfs_view_family_record_take` (the reap of the last
  family naming an answered record). So the guest gives places back only
  when it holds the process's PROCESS_EXIT answer and the RETIRED answer of
  every family of it. A family whose process has no record keeps its place
  until teardown. The refusal at L is `-ENOSPC` with nothing charged; the
  session is not blocked.
- Host (`internal/viewcontrol`): at most L + 1 rows per session. A new
  family at L + 1 rows makes `admitNew` read the exited processes from the
  provider's protected bridge snapshot and drop the retired families of
  exited processes without ticket, lease or reservation rows, except the
  family of the session's latest protected VIEW_RETIRE (rule N, the + 1);
  only then is it refused `ErrFamilyBound`. A request of an exited process
  on a family without a row is refused `Stale` before anything is
  allocated, except a VIEW_RELEASE of its existing lease row or a
  DIRTY_FREEZE of its existing reservation row.
- P-G (0004, comment at `hfs_view_retire_send`, checked by
  `retire_precondition` and the harness's `lockdep_assert_held`): every
  VIEW_RETIRE of a session is sent by a holder of `session->retirement`,
  one at a time; the holder waits for its answer, or blocks the session
  before it releases the mutex (the 30 s QUERY deadline is that case).
  Rule N relies on it. A-S (one guest `hfs_session` per host session) was
  verified by reading for the controlled provider (rx4).

**What the guest sees at a refusal.**
- Its own bound: `-ENOSPC` for the process's lease, nothing charged, the
  session goes on. In legacy mode it is permanent for the session; in live
  mode it lasts until places come back.
- A host refusal of a view exchange (Stale from the gate, or the error of
  a failed exit read): the exchange fails, `hfs_control_request` takes its
  fault path and blocks the session. `ErrFamilyBound` (NoSpace) is the
  same since 6y4 (below): it is final for its cell, so the guest gets
  `-EPROTO` at once. Before 6y4 the host's lane worker retried it every
  10 ms like any NoSpace, so the guest got no reply, returned `-ETIMEDOUT`
  after its 30 s deadline and then blocked (found by 5y4, below). In every
  case the session blocks (read
  in rx4; every operation but ALLOCATE). A conforming guest does not meet
  `ErrFamilyBound` or the gate (design 3.7 and 3.2); a failed exit read is
  an availability failure of the provider.

**What is tested, and what is not.**
- Tested in the harness: the live bound and both place-return points
  (`capture`: `rx4_live_bound`, `rx4_live_places`, `rx4_legacy_places`),
  the enrollment parsing (`mount_hello`, `enrollment-live-families`), the
  P-G text check (`test_retire_precondition.py`), and
  `controlled_received --scenario live-families` (24 sets guest-local;
  4 real processes end to end with the real host, L = 8).
- Tested in Go: the host sweep and gate (`internal/viewcontrol`), the exit
  read and the N3 marker merge (`internal/controlledvalidation`), and more
  processes than the bound on the assembled runtime
  (`TestManyExitedLeaseProcessesBeyondLiveBound`, 20 processes at L = 8;
  `TestLiveFamiliesDropExitedLeaseProcesses`).
- Tested end to end past the bound since 5y4: `--scenario live-bound`
  (next section). **Not tested:** no lab run in live mode.

## vv4 S3 and S4 together, past the bound (`5y4`)

Test only: no product code and no patch of the series changes. qx4 (S3, the
host's sweep) and rx4 (S4, the guest's live counting) were each tested
alone; rx4's end-to-end test stops at the bound, where the host never has
to drop a row. `controlled_received --scenario live-bound` (a new stage of
`both`) runs them together past it, on ox4's rig with real process
credentials and `LiveFamilies` 8. `live-families` and `process-families`
are unchanged apart from two more place checks in `liveLife` (after the
release, before the round) and pass as before; both passed on main before
this change, too.

A sibling scenario, not an extension of `live-families`: that scenario's
second test pins the state below the bound (8 rows, nothing dropped), which
is the negative case of "the sweep runs only at the bound", and its run
time (about 75 s) and rx4's mutant table stay as they are.

**How the host is read while it runs.** The view controller holds its bbolt
file exclusively and exports no family reader. The tests copy the file's
bytes and open the copy read-only (`readOpenViewLedger`): between two guest
actions nothing writes it, and that premise is what makes a sample
current. A copy taken during a commit would not fail: bbolt writes its meta
page last, so the copy opens cleanly as the previous committed state
(stale, no error). Only a corrupt copy fails to open; three reads in all
are tried. No product reader was added.

**`TestControlledReceivedActualLiveBoundSequential`.** 20 processes one
after another, each with its own VIEW_ACQUIRE, VIEW_RELEASE, two
VIEW_RETIREs and PROCESS_EXIT; the even ones exit while they hold their
lease, so the host creates their control family after the exit (the
lease-row exception of the dropped-family gate).

- Guest: both places held from the VIEW_ACQUIRE to the releasing round at
  every stage, and 0 held after each process. No `-ENOSPC`.
- Host rows of the session after each stage that changed them:
  `1 2 3 4 5 6 7 8 9 3 4 5 6 7 8 9 2 3 ... 9 2 3 ... 9 2 3 ... 9`. 40 rows
  created, 31 dropped in 4 sweeps, peak 9 = `LiveFamilies + 1`, 9 left (all
  retired, each with its receipt), no ticket or lease row, no identity
  charged. The first sweep runs at the fifth process's VIEW_RELEASE (its
  control family would be the tenth row) and drops 7 of the first four
  processes' 8 rows; the eighth is the latest VIEW_RETIRE's family.
- Every dropped row: its process has the provider's exit marker, its floor
  was at its last number, no ticket of the process is left, its receipt is
  gone from `Retirements`, and it was not `LastRetire` of the reading
  before.
- No refusal: every guest action returns 0 and the transport's ledger has
  no blocked cell, so no admission met `ErrFamilyBound`.

**`TestControlledReceivedActualLiveBoundConcurrent`.** Processes stay live
after their lease is released and retired and keep their families.

1. Four live processes hold 8 places. The fifth's lease: `-ENOSPC` from the
   guest, no cell sent, host rows unchanged, session not blocked. Its
   PROCESS_EXIT is answered and releases its record at once. A live process
   exits, and a new one takes its places.
2. The worst case the design's 3.7 counts with: a process exits holding its
   lease and is retired last, then another takes the freed places and is
   not retired. Guest: 8 places. Host: 9 rows, 8 of live processes and the
   exited process's control family, kept only by rule N; its acquisition
   family was dropped. Every exchange succeeded, which a bound of
   `LiveFamilies` rows could not give.
3. The guest is told to count against 10 (`PLACE_BOUND`, a guest that
   ignores its bound) and starts one more process. The host does not admit
   its VIEW_ACQUIRE and changes nothing (rows, tickets, identities).
   Since 6y4 the guest gets `-EPROTO` at once (the test allows 10 s, not
   the 30 s deadline) and blocks the session, and the run's only blocked
   cell is that VIEW_ACQUIRE's, class `NO_SPACE`. As 5y4 found it, **the
   guest got no error reply**: `ErrFamilyBound` was a plain `NoSpace`,
   which the host's lane worker retried every 10 ms; the guest waited out
   its 30 s deadline, returned `-ETIMEDOUT` and blocked, and the cell
   ended `pending` or, when Close raced a retry, blocked `PERMISSION`
   (both explained in the 6y4 section below).

**`TestControlledReceivedActualLiveBoundReplay`.** In the state of point 2
the exited process's own requests are sent again, byte for byte, through
the guest's `hfs_control` (`RUN`).

| Replayed request | Family | Answer |
|---|---|---|
| VIEW_RETIRE | control, kept by rule N | `RETIRED`, the stored receipt |
| VIEW_RELEASE number 1 | control, kept | `RETIRED_ID` |
| VIEW_ACQUIRE number 1 | acquisition, dropped | refused, `-EPROTO`, blocked cell `STALE`; the guest blocks |
| VIEW_RETIRE | acquisition, dropped | refused, `-EPROTO`, blocked cell `STALE` |

After all four the host's family rows, ticket rows and identity charge are
what they were. The VIEW_ACQUIRE is refused by the bridge (an exited
process, design 3.2's acquisition lane), the VIEW_RETIRE by the gate in
`retire`.

**What the rig cannot send: number 1 of a dropped control family.** That is
the request the controller's dropped-family gate in `admitNew` refuses. The
guest always retires a process's acquisition family first and its control
family last, so the control family is the one rule N keeps for as long as
the rig can still use the session. `TestDroppedFamilyRequestsRefused` and
`TestDroppedFamilyGateConditions` (`internal/viewcontrol`) and
`TestLiveFamiliesDropExitedLeaseProcesses` (`internal/controlledruntime`)
cover it on the host.

**Sweep.** `sweep.py` runs `controlled_received` with its default scenario
only, so its line is unchanged: 22 passed, 0 failed, 2 skipped.
`test_sweep.py` needs no change. `--scenario both` has one more stage.

**Mutants** (scratch copies; host mutants are Go edits in
`internal/viewcontrol`, the guest mutant an edit of a prepared tree, which
the consumer build compiles; no kernel was built).

| Mutant | Result |
|---|---|
| host: the sweep never drops a row | killed, Sequential: process 4's `RELEASE_START` = -110 (its control family is never admitted; the guest times out, as in point 3) |
| host: the sweep also drops the latest VIEW_RETIRE's family (rule N off) | killed, Sequential, at process 4's release: "the family of session 0's latest VIEW_RETIRE has no row any more (rule N)" |
| host: `familyRoom` bounds at `LiveFamilies`, not `LiveFamilies + 1` | killed twice: Sequential, "the host's rows peaked at 8 ... want LiveFamilies + 1 = 9"; Concurrent, the last live process's `RELEASE_START` = -110 in the worst case |
| host: the sweep does not ask for the exit marker | killed, Concurrent: "the host dropped a family of process ..., which has no exit marker" |
| host: no gate in `retire` | killed, Replay: the dropped family's VIEW_RETIRE is answered (code 0) |
| host: `droppedFamilyGate` admits everything | **survives** `live-bound` (see "What the rig cannot send"); the Go tests named there kill it |
| guest: `hfs_process_places_return` gives nothing back | killed, Sequential: process 0 after its releasing round holds 2 places, want 0 |

**Red first.** The scenario is a test of behaviour that already exists, so
red is the mutant table. Two expectations I had written first were wrong
and the product right or at least different: the family beyond the host's
bound is not refused `-EPROTO` but left unanswered (point 3), and the
guest's retirement order makes the dropped family the acquisition one, so
the replayed VIEW_RELEASE is answered `RETIRED_ID`.

**Proof** (2026-12-11, tree prepared from the unchanged series, 6 GiB cap,
`flock` on the shared harness lock):
- Before any change, on main `a67be66`: `--scenario live-families` passes
  (77 s) and `--scenario process-families` passes (61 s).
- `--scenario live-bound` passes twice in a row: 221 s and 243 s.
- `--scenario live-families` (74 s), `process-families` (66 s) and
  `provider` (41 s) pass with the change.
- The Python tests of `tools/integration/linux9p` (61
  tests) and the artifacts tests (64) pass; `go build ./...` and
  `go vet ./internal/...` pass. No Go package under `internal/` changed.
- Full sweep (all three inputs, `--timeout 1800`, 177 s): 22 passed, 0 failed,
  2 skipped.

**Gaps.**
- Number 1 of a dropped control family is not sent (above).
- The `NoSpace` class of the host's refusal is not read from the rig, and
  why a retried cell ends blocked with `PERMISSION` in some runs is open.
  (Both closed by 6y4, below.)
- `readOpenViewLedger` reads a copy of a file another handle has open. A
  copy taken during a commit would be stale, not an error, so the samples
  are current only because nothing writes between two guest actions (the
  controller commits synchronously before each reply, and an
  `ErrFamilyBound` refusal writes nothing). Concurrent and Replay sample only
  after steps that create two families (`hold()`, the worst-case steps), so there "at most L + 1"
  covers the sampled states only; Sequential samples after every creation.
- `--scenario both` was not run as a whole (about an hour); its new stage
  was run alone.
- No lab run, no kernel build: live mode is still enabled nowhere.

## What the guest sees at the host's family bound (`6y4`)

5y4's `live-bound` scenario (point 3 of
`TestControlledReceivedActualLiveBoundConcurrent`, a guest made to ignore
its bound with `PLACE_BOUND`) left three questions. Each was investigated
before any change.

**A. The `pending` or `PERMISSION` cell: a teardown race in the test.**
Instrumented scratch copy of `main` (log lines at `admitMapping`'s second
check, at `stopWorkers` and in `recordExecuteFailure`), six runs of the
concurrent test. In every run a 10 ms retry of the refused VIEW_ACQUIRE was
in flight when `requireRefusedLedger` called `Transport.Close`. In three
runs Close set `t.closed` before that retry reached the bridge's mapping
admission (`guestbridge/mapping.go` `admitMapping`, the check
`... || t.closed || ...`; every other condition held: invocation live, same
invocation, phase `executing`, transport not failed), which answered
`Permission`, and `recordExecuteFailure` (which does not look at `closed`)
recorded the cell blocked `PERMISSION`. In the other three the retry had
passed the admission and the controller answered NoSpace again, so the cell
stayed `pending`. Admission runs first in every dispatch
(`service_execute.go` `admitExecution`), so these are the only two outcomes.
For a real session this is harmless: the guest had given up 30 s before,
no worker starts a job on a closed transport (`beginJob`), and across a
restart neither phase survives differently, because restoration accepts
only `responded` cells (`restore.go`, `Suspend` and the restore inspection
refuse any other phase). What is wrong is only the diagnostic class: a
dispatch cut off by Close is recorded as an authorization refusal. Not
changed here; a closed transport could answer `Unavailable` instead (a
separate, optional change).

**B. VIEW_RETIRE `-EHOSTDOWN` (-112) after the timeout, not after
`-EPROTO`: by design.** Patch 0003: when an exchange reaches its 30 s
deadline, `hfs_transport_stop` sets `session->transport_failed` (zq3-r13:
after host loss the exporter answers AGAIN forever, so the deadline is the
only sign of it), and `hfs_session_poll_halt` then stops even exempt and
teardown traffic at its first retry or poll (the comments at
`hfs_session_poll_halt` and at the `transport_failed` field of `struct
hfs_session`: "never cleared within a session, by design"). An `-EPROTO`
block only sets `session->blocked`, which exempt operations such as
VIEW_RETIRE pass (`hfs_after_block_operation`). So the guest correctly took
the host's silence for a lost host; the fault was the silence (C).

**C. The refusal is now final for its cell.** `ErrFamilyBound` is wrapped
`guestbridge.Final` (`internal/viewcontrol/family_bound.go`), the mechanism
the controller already uses for refusals a retry cannot change
(`ack_reply.go`, `recall.go`). Reasons: only a guest that ignores its own
count reaches the bound (design 3.7), which already said the guest "gets an
exchange error and blocks"; in legacy mode no row ever goes, so a retry
cannot succeed; in live mode a retry could succeed only after another
process exits, long after the guest gave up, and would then admit a family
for an already blocked session; the retried silence made the guest declare
its host lost and stop its exempt VIEW_RETIREs (B); and the worker retried
every 10 ms until Close. NoSpace keeps its meaning everywhere else
(`ticketCapacity` and the rest stay retried). Nothing changes in the guest,
the protocol or the wire classes: the cell is `blocked` with class
`NO_SPACE`, a FETCH of it reads `fsapi.IO`, and the guest fails the
exchange `-EPROTO` and blocks, as for the `STALE` refusals of
`LiveBoundReplay`.

**D. The test is strict.** Point 3 now wants `-EPROTO` within 10 s (not
the 30 s deadline), a blocked session, and the run's only blocked cell to
be that VIEW_ACQUIRE with class `NO_SPACE`; `requireBlockedCells` lost its
`open` exception and phase map. With no retry left the race of A cannot
occur in this test.

**Tests** (`internal/viewcontrol/family_bound_reply_test.go`):
`TestFamilyBoundIsFinal` and `TestFamilyBoundAnsweredThroughTransport`
(legacy and live; the second through the real transport and lane worker)
and the negative `TestCapacityNoSpaceStaysTransient` (an identity-bound
NoSpace is neither final nor answered: the cell reads WouldBlock).

**Red first.** `TestFamilyBoundIsFinal` failed with "new family at the
legacy bound: NO_SPACE: session reached its view ticket family bound, want
ErrFamilyBound, a NoSpace wrapped as final" (and the same for live);
`TestFamilyBoundAnsweredThroughTransport` failed with "new family at the
legacy bound read WOULD_BLOCK after 5.003374966s, want IO (a blocked cell)
at once" (and the same for live). The negative test passed before and
after.

**Mutants** (scratch copies):

| Mutant | Result |
|---|---|
| `ErrFamilyBound` a plain NoSpace again (the 5y4 product) | killed by both new Go tests; in the harness, Concurrent fails "the VIEW_ACQUIRE of a family beyond LiveFamilies + 1 rows = -110, want -71" |
| the identity/ticket capacity NoSpace made final too | killed, `TestCapacityNoSpaceStaysTransient` |
| legacy site (`admitNew`) returns the unwrapped NoSpace | killed, legacy subtests and `TestFamilyBoundRefusesOnlyTheNewFamily` |
| live site (`liveNewFamily`) returns a plain NoSpace | killed, live subtests and `TestLiveFamilyBoundCountsRowsPresent` |

**Proof** (2026-12-11, owned `prepare.py` tree, 6 GiB caps, shared
harness lock):
- `go test ./internal/viewcontrol` passes (316 s); with `-race` the whole
  package exceeds Go's 600 s default timeout on this host, so `-race` ran
  on the family, live, dropped, sweep, retire and transport tests (347 s,
  pass). `go build ./...`, `go vet ./internal/...` and the vet of the
  harness test through its overlay pass; the `controlledruntime` family
  tests pass (14 s).
- `--scenario live-bound` passes twice (423 s under load, 256 s); a first
  run passed its three tests but was refused by the runner because I
  edited docs in the tree during it ("consumed inputs changed").
- `live-families` (121 s), `process-families` (59 s) and `provider` (56 s)
  pass.
- Full sweep (`--timeout 1800`, 166 s): 22 passed, 0 failed, 2 skipped.
- Python tests: `tools/integration/linux9p` 61 and
  `tools/integration/artifacts` 64 pass.

**Gaps.**
- A of this section is shown in the harness only; no Go test pins the
  `PERMISSION` class of a dispatch cut off by Close, and it was not changed.
- The guest's `transport_failed` is not visible from the rig, so B is read
  from the patch series, not run.
- No lab run, no kernel build; live mode is still enabled nowhere.

## The zq3 spec signs `LiveFamilies` 92 (`tx4`, vv4 step S6, repository part)

Paul chose L = 92 on 2026-12-11 (design Q1): the largest bound whose
`LedgerBytes` term fits the zq3 spec's unchanged `LedgerBytes`.
`internal/runtimeprep/testdata/zq3-spec.json` sets `Views.LiveFamilies`
92, and the bootstrap fixture (`tools/lab/retained9p/testdata/bootstrap/`)
was regenerated from it with `TestExportBootstrapFixture`, so its proposal
and signed enrollment carry `"LiveFamilies":92` last in `Bounds`. **Live
mode is now set in the zq3 spec and nowhere in the lab:** no candidate has
been built from it; r31 (`bf7cfd2`) stays legacy mode.

- **`mount_hello`** read the zq3 spec's `Views` as an eight-field Bounds
  and appended its own `LiveFamilies`; `run.py` now writes the zq3 row
  without the spec's field and the value as `ZQ3_SPEC_LIVE_FAMILIES`, and
  `enrollment-live-families` requires it to be 92, to fit the spec's
  `LedgerBytes` and to be accepted and stored by `hfs_go_bounds`. Not run
  here (no guest harness in this environment); the generated
  `bounds_fixtures.inc` row text is byte-identical to before.
- **Lab run (still open):** what the first live-mode run must observe, and
  which harness evidence it should match (`--scenario live-bound`,
  `TestLiveFamiliesDropExitedLeaseProcesses`), is in
  [`internal/runtimeprep/README.md`](../../../internal/runtimeprep/README.md#live-mode-in-the-lab-what-the-first-run-must-observe-vv4-s6).

## Every silent `-EAGAIN` exit has a line; a recall mid-syscall is waited for (`z25`)

zq3-r34 (R34-1, a release's payload `stat`) and zq3-r37 (R37-1, T1's
`create-exclusive`) each stopped on a guest `EAGAIN` with an empty guest
log. The cause is **unproven**; see
[`docs/lab/R34-1-release-eagain.md`](../../../docs/lab/R34-1-release-eagain.md#task-z25-the-kernel-line-the-exits-and-two-fixes-2026-12-15)
for the exits table and the ranking. z25 changes patches 0003 and 0004.

**The line (PM-1).** `hfs_eagain_note` in `hfs.h` prints, rate-limited:

```
9p-hfs: session <uuid> eagain-exit op=<OP> site=<site> number=<n> (-EAGAIN)
```

printk keeps the rate-limit state per expansion of the macro, not per
`site=` text. So every `site=` has exactly one expansion of its own: no site
is chosen by a ternary or a variable (review round 1).

Sites go by whom the failed step serves, not by its wire name (review round
2): the executor's `DIRTY_FREEZE` ticket polls with `VIEW_QUERY`, the same
name a syscall's lease round uses, and the executor retries it every 10 ms
without a bound. Its `DRAIN_WRITE` sends `ALLOCATE`, `CALL` and `QUERY`
too, but once per drain event.
- `hfs_cells_busy_note` (in `hfs_control_request`, which sees only the wire
  name) prints nothing for `VIEW_WAIT`, `VIEW_ACK`, `VIEW_ACQUIRE`,
  `VIEW_QUERY`, `ALLOCATE`, `CALL` and `QUERY`, and the `-internal` cell
  site for everything else.
- `hfs_view_round_note` prints a refused or `RETIRED_ID` round by
  `ticket->syscall`, which only `hfs_lease_acquire_ex` with `blocked` (the
  syscall observation) sets.
- `hfs_request_eagain_note` prints `hfs_request_run`'s five stages. For
  `DRAIN_WRITE`, which only the executor sends (through `hfs_request_drain`;
  `hfs_call` refuses the opcode at minor 2 and later), every stage prints
  `drain-write-internal`. It is not retried: `hfs_mmap_drains` stops the
  worker on an error.
- The cleanup opcodes print at the syscall sites, `hfs_call`'s fence sites
  included: `DESCRIPTION_CLOSE` is `close(2)`'s call (`hfs_flush`), and
  none of them is retried (review round 3; round 3's `hfs_opcode_internal`
  and `call-exit-internal` are gone).

The macro's first parameter
must not be named `session`: the preprocessor would also replace the
enrollment member of that name (the first build failed on exactly that).

**Two fixes.** A recall's STOP waits for admitted view tokens only, not for
a syscall that is past `hfs_begin`. Two later steps of such a syscall need
a LIVE view and returned `-EAGAIN` to userspace at once:

- `hfs_call_prepare`'s view stamp. It now returns the internal
  `-HFS_EVIEW`; `hfs_call_unit` drops the request, waits
  (`hfs_call_view_wait` → `hfs_view_live_wait`) and starts over
  (`hfs_call_again` holds this and et4's window retry).
- `hfs_inode_get`'s registration of a new inode, after the host committed.
  `hfs_inode_view_register` waits and registers again.

Both waits end at `HFS_VIEW_ENTER_WAIT_MS` (30 s) with `-ETIMEDOUT` and one
line. An UNBOUND view keeps `-EAGAIN`, now with a line; a fenced view is
`-ESTALE`.

**Tests.**
- `tests/controlled_received/z25_test.inc`: the actual `hfs_call` with the
  view in a recall that a thread reopens after 50 ms; the UNBOUND and
  fenced refusals; the bounded wait.
- `et4_test.inc`, inode sites: a LOOKUP whose new inode meets a view in a
  recall.
- `tests/controlled/consumer.c`: the uncertain-fence `-EAGAIN` prints
  exactly one `call-fence-uncertain` line with the owner's claim number.
- `tests/pressure/test.c`: the `RETIRED_ID` pass-through prints exactly one
  `observation-begin` line.

**Red first**, against the unfixed sources:
`z25 call during a recall gave -11 after 0 ms, want -12 after the reopen`,
`z25 call on a fenced view gave -11, want -116`, and (with only
`hfs_inode.c` unfixed) `et4 inode sites line 680: LOOKUP present gave -11,
want 0`.

**Round 2 tests.**
- `compat.h` of `controlled_received` models `pr_warn_ratelimited` as the
  kernel does: one static state per expansion, 10 lines per 5 s.
- `z25_site_limits`: with every cell in flight, 40 refused `VIEW_WAIT` and
  `VIEW_ACK` print nothing, and neither do `VIEW_QUERY`, `VIEW_ACQUIRE` and
  `ALLOCATE` at the cell layer; 40 refused `VIEW_RETIRE` print 10
  `control-cells-busy-internal` lines; `DIRTY_RESERVE` prints the ordinary
  one; after a burst of `call-exit`, each fence site still prints its line.
- Exact line format is asserted for `call-view-unbound` and
  `inode-register-unbound`.
- The et4 step asserts that the inode is on the view's recall inventory
  after the wait.
- Red first, against the round-1 patches: `z25_site_limits: Assertion
  'primitive_note_lines==lines' failed`: 80 refused `VIEW_WAIT` and
  `VIEW_ACK` printed 10 `control-cells-busy` lines and used up the limit
  that a syscall's `VIEW_QUERY` shared.

**Round 3 tests.**
- `z25_origin_limits` drives the actual `hfs_view_exchange_send`: 40
  refused `VIEW_QUERY` rounds of a `DIRTY_FREEZE` ticket print 10
  `view-round-refused-internal` lines, and the one round of a syscall's
  `VIEW_ACQUIRE` ticket after them still prints `view-round-refused`.
- `DRAIN_WRITE` refusals at four `hfs_request_run` stages print 10
  `drain-write-internal` lines (one site, one limit); a syscall's
  `allocate-refused`, `call-refused`, `call-rejected`, `query-refused` and
  `terminal-result` each still print, with the exact format asserted.
- The test starts every limit afresh (`primitive_note_epoch`), so its
  counts do not depend on what ran before it.
- Red first, against the round-2 patches (`931f2292`): `z25 a syscall's
  VIEW_QUERY round refused after a DIRTY_FREEZE ticket's retried rounds
  printed no line of its own`.
- `dirty/run.py` now defines `hfs_eagain_note` as an abort itself (no case
  there expects the line); the real macro left parameters unused under
  that harness's `pr_warn_ratelimited`.

**Round 4 tests.**
- `DESCRIPTION_CLOSE` under an earmarked fence prints
  `call-fence-earmarked` with the owner's claim; `DESCRIPTION_CLOSE` and
  `FORGET` print the stage sites. Red first, against the round-3 patches
  (`8af9a6d5`): `z25 close(2)'s DESCRIPTION_CLOSE under an earmarked fence
  did not print call-fence-earmarked with the owner's claim: ...
  site=call-exit-internal number=0`.
- `build.py` pins who sets `ticket->syscall`: exactly one assignment, in
  `hfs_lease_acquire_ex` from `blocked`, with `hfs_lease_acquire` passing
  `NULL` and one `hfs_mmap.c` caller of the `_ex` form. It is a source
  check, not a run: a real acquisition does not return with every cell in
  flight in this fixture (a first attempt at such a test hung).
- The round-3 case that called `hfs_call_eagain_note` for `DRAIN_WRITE`
  is removed: that path cannot happen.

**Harness upkeep.** `controlled`, `dirty` and `view --pressure` extract
code by span or name and needed the macro, `HFS_EVIEW` and a
`hfs_view_live_wait` stub; `view/run.py` ends its `hfs_inode_get_fail` span
before the new `hfs_inode_view_register`.

**Run (2026-12-15, workstation, 6 GiB cap, tarball pinned in
`source.json`; round 4).**
- `export.py --task z25`, then a fresh `prepare.py` tree: 78739 files
  verified, fuzz zero.
- `build.py --module-objects` (`make -j2`, `fs/9p/` and `net/9p/` in both
  configurations): exit 0, no warning. This compiles the module objects; it
  is not a full kernel image or a candidate.
- Full sweep with all three inputs (`--timeout 1800`): 22 passed, 0 failed,
  2 skipped (it includes `controlled`, `controlled_received` and
  `view-pressure`).
- `controlled_received --scenario et4` (the z25 inode steps): 8 tests pass.

**Gaps.**
- The cause of R34-1 and R37-1 is unproven; no lab access in this task.
- A fault's `READ` call prints at the syscall sites (`op=READ`), so a
  retried fault can still use up the limit of `call-exit` and the stage
  sites. Operations at one `-internal` site share its limit.
- The executor's `VIEW_ACK` retry is unbounded and has no line.
- No live-family test of an observation across a real recall: the tests put
  the view into a recall by hand.
- Not built as a kernel image, not booted. The next zq3 run needs a new
  candidate and a re-pinned fill.
- `hfs_inode_get` was already over 50 lines and was not split here.

**Follow-up c35 (2026-12-15): the UNBOUND-inode step's time bound.** The
r38 candidate's `controlled_received --scenario both` failed once at
`et4_test.inc`'s `assert(!inode&&!z25_inode_unbound&&jiffies-start<1000)`.
The assertion is now three named asserts, and the step prints
`et4 z25 unbound LOOKUP: -EAGAIN after N ms`. The time clause failed: the
span holds the real host LOOKUP through the `-race` Producer, about 400 ms
unloaded and 1,812 ms on a busy host, so the 1000 ms bound was only 2.5
times the unloaded time. The other two clauses follow from the output
(`hfs_lookup_once` hands back no inode on an error, and the
`inode-register-unbound` line needs the one-shot UNBOUND view). The bound
is now `HFS_VIEW_ENTER_WAIT_MS/3` (10 s): still far below the 30 s recall
wait, so it still means "fails at once". No kernel change.

## `controlled` and `controlled_received` compile again after f45 (`j45`)

f45 added `Hfs9pVerifier.protect_timing_cb` (lib9p `hfs9p.h`, now eight
fields) and the guest's recall timing records (`hfs_mmap.c`:
`hfs_mmap_timing_start`, `_attempt` and `_done` with their file-static
ring and histograms; `hfs_view.c`: the stop wait from `ktime_get_ns`). It
updated `tests/view` and `tests/pressure` only. Found by the d45 candidate's
suites (task j45).

**Red first**, on main `80288f37` with the candidate's prepared tree:
`controlled` failed to build, `consumer.c:700: error: missing initializer
for field 'protect_timing_cb' of 'Hfs9pVerifier'
[-Werror=missing-field-initializers]`; `controlled_received` and `mapped`
have the same seven-value initializer. With only those initializers fixed,
`controlled_received --scenario both` failed all 33 scenarios at their
userspace build: `hfs_view.c:981` implicit `ktime_get_ns`, and
`control.inc` implicit `ktime_get_real_ns`, `hfs_mmap_timing_start`,
`hfs_mmap_timing_attempt` and `hfs_mmap_timing_done`. The new
`test_harness_compat.py` fails nine subtests on the `80288f37` harness
files.

**Fix** (test files only, no guest or lib9p source): the eighth value
(`NULL`) in the three consumers; `controlled_received/compat.h` defines
`ktime_get_ns`, `ktime_get_real_ns` (real clocks, as `tests/view` does),
`NSEC_PER_USEC` and `div_u64`; `controlled_received/build.py` copies
`hfs_mmap.c`'s timing block (from its f45 comment to
`hfs_timing_show_histogram`, which the harness does not need) into
`control.inc`; the `controlled/consumer.c` pin in
`lib9p/owned-inputs.json` moved. None of these files is candidate package
content. Results are in the d45 evidence README
(`tools/integration/artifacts/evidence/xz3-20261217-d45/`).

**Prevention:** `test_harness_compat.py` (no kernel tree, no compiler)
checks every positional `Hfs9pVerifier` initializer against the struct and
`controlled_received`'s clock names and timing block against the series
text. It does not build anything; after a change to the guest patches or
to the lib9p `hfs9p*` sources, run it and then the sweep above.
