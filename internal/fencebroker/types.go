package fencebroker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Budgets of native-vm-stop-v1, measured on the injected clock. They equal
// the bounds bound into codec.PolicyDigest.
const (
	TotalBudget = codec.PolicyTotalMS * time.Millisecond
	RPCBudget   = codec.PolicyRPCMS * time.Millisecond
	Attempts    = codec.PolicyAttempts
	// PollInterval is the wait between two observations of a signalled VM.
	PollInterval = time.Second
)

var (
	// ErrConfig: the broker configuration is incomplete or inconsistent.
	ErrConfig = errors.New("fencebroker: invalid configuration")
	// ErrProfile: only the isolated native profile may stop a VM.
	ErrProfile = errors.New("fencebroker: profile not approved for native-vm-stop-v1")
	// ErrTarget: the target is not an enrolled, plan-eligible VM and node.
	ErrTarget = errors.New("fencebroker: target not enrolled or not eligible")
	// ErrBinding: run, recovery, plan, policy or authorization mismatch.
	ErrBinding = errors.New("fencebroker: request binding refused")
	// ErrCollateral: a volume or role on the VM is not enumerated by the plan.
	ErrCollateral = errors.New("fencebroker: collateral not enumerated")
	// ErrConflict: another request holds the target, nonce or launch.
	ErrConflict = errors.New("fencebroker: conflicting request")
	// ErrOpen: a look inside an operation was refused. The request is accepted and stays open for the
	// rest of its time, so the same bytes ask again and another request gets ErrConflict. The
	// launch may be revoked already. A request that was refused before it was accepted has no ErrOpen.
	ErrOpen = errors.New("fencebroker: the operation stays open, send the same request again")
	// ErrStopped: with ErrOpen, the guest has ended and its launch is revoked, but the look
	// before the proof was refused, so there is no proof yet.
	ErrStopped = errors.New("fencebroker: the guest has ended, not proven yet")
	// ErrIncident: durable guard state is missing or inconsistent; a manual
	// incident, never a fresh start.
	ErrIncident = errors.New("fencebroker: guard incident")
	// ErrInhibited: the launch is revoked or not the authorized recovery launch.
	ErrInhibited = errors.New("fencebroker: launch inhibited")
	// ErrHistory: the records do not hold what the asking node accepted before, or an end
	// was seen only after a later launch had been granted. It is no incident by itself.
	ErrHistory = errors.New("fencebroker: history does not support the answer")
	// ErrStanding: the host does not show that a launch of an earlier boot is gone. A person has to look.
	ErrStanding = errors.New("fencebroker: the host does not show that the guest is gone")
	// ErrUnproven: a recovery launch would lose the missing proof about the launch before.
	ErrUnproven = errors.New("fencebroker: the launch before is not proven to have ended")
	// ErrNewer: a whole audit record of a kind that only a newer build knows. It may forbid
	// a launch, so it refuses as much as damage does, but it is neither damage nor an incident.
	ErrNewer = errors.New("fencebroker: record written by a newer build")
	// ErrCorrupt: a durable broker record does not decode.
	ErrCorrupt = errors.New("fencebroker: corrupt broker record")
)

// Profile is the deployment profile the broker is configured for
// (Takeover.md "Profiles and reserved decisions").
type Profile uint8

const (
	// ProfileNative is native direct-FUSE clients inside an enrolled guest:
	// the only profile native-vm-stop-v1 approves.
	ProfileNative Profile = iota + 1
	// ProfileSharedCanary is the shared f3s canary or the Rocky/9p probe.
	ProfileSharedCanary
	// ProfileGuestPlusHost is the blocked guest-plus-host/9p deployment.
	ProfileGuestPlusHost
)

// RoleKind classifies one collateral role hosted by a VM.
type RoleKind uint8

const (
	// RoleSequencer: the VM's node is a volume's sequencer A.
	RoleSequencer RoleKind = iota + 1
	// RolePartner: the VM's node is a volume's partner B.
	RolePartner
	// RoleReplica: the VM's node holds a storage replica of a volume.
	RoleReplica
	// RoleEtcd: the VM runs a test etcd member (Subject is the member).
	RoleEtcd
	// RoleMount: a mount or view inside the VM (Subject is the view).
	RoleMount
	// RoleWorkload: a synthetic workload inside the VM.
	RoleWorkload
)

// Role is one volume, replica, etcd, mount or workload role on a VM. Volume
// roles carry the volume UUID as Subject.
type Role struct {
	Kind    RoleKind
	Subject record.UUID
}

func (r Role) valid() bool {
	return r.Kind >= RoleSequencer && r.Kind <= RoleWorkload && r.Subject.Valid()
}

// PlanTarget is one eligible VM of an approved plan and every role the plan
// enumerates on it, with its quorum consequences reviewed by the plan.
type PlanTarget struct {
	VM         record.UUID
	Collateral []Role
}

// Plan is one approved run the broker serves. Form 1 pins PlanSHA256, form 2
// pins Plan.
type Plan struct {
	Run, Recovery record.UUID
	Form          uint8
	PlanSHA256    record.Hash
	Plan          codec.ObjectRef
	Targets       []PlanTarget
}

// Call is one bounded management RPC about the exact launch of one
// enrolled VM. Deadline is the RPC bound on the broker clock; a reply that
// arrives later is discarded as lost.
type Call struct {
	Target   codec.EnrolledTarget
	Launch   codec.NodeLaunch
	Request  record.Hash
	Attempt  int
	Deadline time.Time
}

// Observation is the launch supervisor's authoritative answer. Only an
// observation with every flag set, of the exact launch and the pinned host
// boot, is positive completion.
type Observation struct {
	Launch        codec.NodeLaunch
	Exited        bool // the supervised bhyve launch was reaped
	NoDomain      bool // no vCPU or execution context remains
	NoReplacement bool // no replacement launch exists
	Continuous    bool // the supervisor observed the exit itself
	HostBoot      record.UUID
	Stopped       time.Time
}

// Executor performs the host actions. The real SSH/ACPI executor is
// sshexec.Executor; tests here use a fake. Every method must return by Call.Deadline (10 s RPC
// bound, capped by the total budget): the broker discards a later reply as
// lost but cannot interrupt a call, and it holds the inhibition lock while
// a call runs, so an executor that blocks stalls Submit and CheckLaunch.
type Executor interface {
	// Stop sends the graceful ACPI stop to the exact launch.
	Stop(context.Context, Call) error
	// Observe queries the launch supervisor under the inhibition lock.
	Observe(context.Context, Call) (Observation, error)
}

// Standing is what the host shows of one guest now, whichever launch it is in and whoever started it. Each flag says that something
// surely is not there, so a host that cannot tell leaves it unset, and the zero value refuses.
type Standing struct {
	HostBoot  record.UUID
	NoPermit  bool // nothing lies where the launch guard puts its permit, not even a link
	Closed    bool // the configuration is the enrolled one and lets nobody start the guest but the guard
	NoProcess bool // no process of the host names it
	NoContext bool // the kernel has no execution context of it
}

// Looker is an Executor whose host can also say how a guest stands when no launch of it is supervised, as after a restart of the host.
// It looks at the permit and the configuration first and at the processes after them: in the other order a start between the two
// looks would be in neither. An Executor that is no Looker proves no end by a restart of the host. It must return by
// the deadline, as every method of Executor.
type Looker interface {
	Look(ctx context.Context, t codec.EnrolledTarget, deadline time.Time) (Standing, error)
}

// Found is what one look at the inventory showed.
type Found struct {
	Roles []Role
	// Evidence names the documents it relied on by their digests, and who stands for
	// them. It goes into the audit record of the stop.
	Evidence string
}

// Collateral returns every role hosted on an enrolled VM in the launch that the
// request wants stopped. The allowlist says which guests there are. Any error refuses
// the request. The broker asks before it accepts a request, before its tombstone, before
// each stop and before it signs the proof, when the guest is down already. The real one is collateral.Source.
type Collateral interface {
	Roles(context.Context, codec.Allowlist, codec.EnrolledTarget, codec.Request) (Found, error)
	// Present returns the views of every enrolled guest, in the order of the allowlist,
	// each with the launch in which it was looked at now, and the evidence. The document
	// must be of this run. The target's node says how the cluster file is read.
	Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) ([]codec.GuestViews, string, error)
}

// Authorizer checks the request's controller authorization artifact, as often as
// Collateral is asked, and names what it relied on, as Found.Evidence does.
type Authorizer interface {
	Authorize(context.Context, codec.Request) (evidence string, err error)
}

// Clock is the injected broker clock. Sleep returns early only with the
// context's error.
type Clock interface {
	Now() time.Time
	Sleep(context.Context, time.Duration) error
}

// Outcome is the end of one stop operation.
type Outcome uint8

const (
	// Completed: positive completion, signed attestation available.
	Completed Outcome = iota + 1
	// Unknown: no positive completion; no attestation; activation blocked.
	Unknown
)

func (o Outcome) String() string {
	switch o {
	case Completed:
		return "COMPLETED"
	case Unknown:
		return "UNKNOWN"
	}
	return fmt.Sprintf("outcome(%d)", uint8(o))
}

// Result answers one Submit. Attestation and Ref are set only when Completed.
type Result struct {
	Outcome     Outcome
	Request     record.Hash
	Attestation []byte
	Ref         record.Hash
	Ordinal     uint64
	Reason      string
}
