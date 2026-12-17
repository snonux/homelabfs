//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"sort"
	"time"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// lifecycleEvidenceVersion names the closed observation record below.
const lifecycleEvidenceVersion = "homelabfs-controlled-evidence/2"

// lifecycleErrorBytes bounds every error text copied into evidence, so a
// pathological error chain cannot grow a reply beyond its funded size.
const lifecycleErrorBytes = 512

// lifecycleEvidence is one inert observation of the actual current owners. It
// carries no acceptance flag: Complete only says every section was captured
// without error. Publication is always null. An external reply oracle must
// correlate these records; nothing here proves native/guest behavior.
type lifecycleEvidence struct {
	Version     string                `json:"version"`
	Runtime     string                `json:"runtime"`
	Epoch       uint64                `json:"epoch"`
	Cut         string                `json:"cut"`
	Stage       string                `json:"stage"`
	Publication any                   `json:"publication"`
	Complete    bool                  `json:"complete"`
	Supervisor  supervisorEvidence    `json:"supervisor"`
	Admissions  []admissionEvidence   `json:"admissions"`
	Service     serviceEvidence       `json:"service"`
	Providers   []providerEvidence    `json:"providers"`
	Controller  controllerEvidence    `json:"controller"`
	Transport   transportEvidence     `json:"transport"`
	Restart     *lifecycleRestartView `json:"restart,omitempty"`
	// LostReply is the armed response-exposure fixture record (v24), if any.
	LostReply *lostReplyView `json:"lost_reply,omitempty"`
	// Endpoint is the control endpoint's own accept health. Only OBSERVE
	// replies carry it (the serving worker owns those counters); it does not
	// affect Complete, because a retried transient failure loses no owner.
	Endpoint *endpointEvidence `json:"endpoint,omitempty"`
}

// endpointEvidence counts accept failures of the lifecycle endpoint since
// READY. Transient failures were retried with bounded backoff; a permanent one
// ends the runtime and is reported by its exit error instead.
type endpointEvidence struct {
	AcceptErrors    uint64 `json:"accept_errors"`
	LastAcceptError string `json:"last_accept_error,omitempty"`
}

type supervisorEvidence struct {
	Stage       string               `json:"stage"`
	Process     string               `json:"process"`
	Controller  string               `json:"controller"`
	Endpoint    guestbridge.Endpoint `json:"endpoint"`
	Live        bool                 `json:"live"`
	Error       string               `json:"error,omitempty"`
	Diagnostics *ExporterDiagnostics `json:"diagnostics,omitempty"`
}

type admissionEvidence struct {
	RefreshError  string                   `json:"refresh_error,omitempty"`
	Fenced        bool                     `json:"fenced"`
	BootID        string                   `json:"boot_id"`
	ProviderNonce string                   `json:"provider_nonce"`
	KernelBuildID string                   `json:"kernel_build_id"`
	Physical      string                   `json:"physical"`
	Domains       []domainObservationProof `json:"domains"`
	// ProbeRetries counts refreshes whose first phase probe failed without
	// an observation and whose single retry then committed (task cy4);
	// LastProbeRetry is the latest such first failure's class. Both are
	// omitted while zero, so evidence without a recovered retry keeps its
	// bytes.
	ProbeRetries   uint64 `json:"probe_retries,omitempty"`
	LastProbeRetry string `json:"last_probe_retry,omitempty"`
	// Probes counts the phase probes this admission ran since it was
	// constructed (this OBSERVE's own included) and ProbeMicros their total
	// time in microseconds (task c45, docs/lab/T5-lab-timing.md). Both are
	// omitted while zero; they are additive diagnostics.
	Probes      uint64 `json:"probes,omitempty"`
	ProbeMicros int64  `json:"probe_us,omitempty"`
	// With the persistent observer channel (task r45): the sessions it opened,
	// their total opening time (ssh start, key exchange, authentication,
	// remote program start) and the guest-measured probe work of all its
	// replies, so probe_us splits into opening, guest work and the rest
	// (request transport). All omitted while zero: without the channel the
	// evidence keeps its bytes.
	ChannelOpens      uint64 `json:"channel_opens,omitempty"`
	ChannelOpenMicros int64  `json:"channel_open_us,omitempty"`
	ChannelWorkMicros int64  `json:"channel_work_us,omitempty"`
}

type domainObservationProof struct {
	Session  string `json:"session"`
	Phase    string `json:"phase"`
	Revision uint64 `json:"revision"`
	Fence    uint64 `json:"fence"`
}

type serviceEvidence struct {
	Error         string           `json:"error,omitempty"`
	State         string           `json:"state"`
	Journal       string           `json:"journal,omitempty"`
	Owner         string           `json:"owner,omitempty"`
	Generation    string           `json:"generation,omitempty"`
	Configuration string           `json:"configuration,omitempty"`
	Through       *record.FrameRef `json:"through,omitempty"`
	Applied       *fsapi.Position  `json:"applied,omitempty"`
	Visibility    string           `json:"visibility,omitempty"`
	StateHash     string           `json:"state_hash,omitempty"`
	StateBytes    int              `json:"state_bytes,omitempty"`
}

type providerEvidence struct {
	Session string                               `json:"session"`
	Error   string                               `json:"error,omitempty"`
	Ledger  *controlledvalidation.LedgerEvidence `json:"ledger,omitempty"`
}

// controllerEvidence is the view controller section. Recalls (task ce4) is
// the controller's bounded in-memory recall history: trigger, scope,
// participants, wall-clock UTC start, phase starts and accepted ACKs with
// their observation waits, as microsecond offsets, and (task 2h4, itself
// omitempty) the BLOCKED decisions by reason, expected-target mismatch or
// capacity with the bound, with ticket, domain, opcode and UTC time. It is an
// additive optional field of evidence /2 (like nc4's Transport.Failure):
// decoders that predate it ignore it, and it is reported even when the ledger
// read fails, because a closed or poisoned controller still holds its history.
type controllerEvidence struct {
	Error   string                      `json:"error,omitempty"`
	Ledger  *viewcontrol.LedgerEvidence `json:"ledger,omitempty"`
	Recalls *viewcontrol.RecallHistory  `json:"recalls,omitempty"`
	// Timings is the recall history's timings section (task c45), sized by
	// attachTimings to what the outcome bound leaves; absent until then.
	Timings *viewcontrol.RecallTimings `json:"recall_timings,omitempty"`

	timings timingSource // the controller that captureController read
}

// timingSource is the controller's timings read (viewcontrol.Controller).
type timingSource interface {
	Timings(ctx context.Context, budget int) (viewcontrol.RecallTimings, error)
}

// timingKeyBytes is what adding the timings section costs besides its own
// encoding: the separating comma and the quoted key with its colon.
const timingKeyBytes = len(`,"recall_timings":`)

// attachTimings adds the controller's timings section to e, sized so that
// encode's result grows to at most lifecycleOutcomeBytes: encode returns
// the complete outcome that will carry e (the OBSERVE reply or the RESTART
// view), measured once without the section. The section is diagnostics
// only; when nothing is left, or the read fails, it is left out.
func attachTimings(ctx context.Context, e *lifecycleEvidence, encode func() ([]byte, error)) {
	if e.Controller.timings == nil {
		return
	}
	raw, err := encode()
	if err != nil {
		return
	}
	budget := lifecycleOutcomeBytes - len(raw) - timingKeyBytes
	if budget <= 0 {
		return
	}
	if t, err := e.Controller.timings.Timings(ctx, budget); err == nil {
		e.Controller.Timings = &t
	}
}

// transportEvidence is the compact C8 index. Scope bodies and cell bytes are
// deliberately omitted; Digest covers the complete protected rows.
type transportEvidence struct {
	Error      string            `json:"error,omitempty"`
	Controller string            `json:"controller,omitempty"`
	Session    string            `json:"fuse_session,omitempty"`
	High       uint64            `json:"high"`
	Cells      int               `json:"cells"`
	Ordinary   int               `json:"ordinary"`
	Control    int               `json:"control"`
	Workspace  bool              `json:"workspace"`
	Terminal   int               `json:"terminal"`
	Hellos     int               `json:"hellos"`
	GuestHigh  map[string]uint64 `json:"guest_high,omitempty"`
	Digest     string            `json:"digest,omitempty"`
	// Failure says why a fenced transport stopped (nc4): Error alone only
	// reports the resulting Unavailable. It is bounded and content-free.
	Failure *guestbridge.TransportFailure `json:"failure,omitempty"`
}

// evidenceError truncates error text to its funded bound.
func evidenceError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > lifecycleErrorBytes {
		text = text[:lifecycleErrorBytes]
	}
	return text
}

func serviceStateName(s fsservice.State) string {
	switch s {
	case fsservice.Recovering:
		return "RECOVERING"
	case fsservice.Serving:
		return "SERVING"
	case fsservice.Blocked:
		return "BLOCKED"
	default:
		return "UNKNOWN"
	}
}

// captureSupervisor reads the actual supervisor issuance record, its live
// check (which includes the child's own liveness) and the bounded s24
// diagnostics snapshot under one supervisor lock hold, so all three describe
// the same moment. It never kills or waits.
func captureSupervisor(s *Supervisor) supervisorEvidence {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := supervisorEvidence{Stage: s.record.Stage, Process: s.record.ProcessID.String(), Controller: s.record.Controller.String(), Endpoint: s.record.Endpoint}
	err := s.checkLive()
	e.Live, e.Error = err == nil, evidenceError(err)
	if diagnostics, ok := s.diagnosticsLocked(); ok {
		e.Diagnostics = &diagnostics
	}
	return e
}

// captureAdmission refreshes one actual Admission through its pinned observer
// and then reports the resulting installed inventory. A failed refresh fences
// that Admission exactly as any other refresh would; beyond Refresh's own
// single retry of a probe that did not run (task cy4), nothing is retried here.
func captureAdmission(ctx context.Context, a *Admission) admissionEvidence {
	refreshErr := a.Refresh(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	installed := a.installed
	e := admissionEvidence{RefreshError: evidenceError(refreshErr), Fenced: a.fenced, BootID: installed.BootID, ProviderNonce: installed.Admission.ProviderNonce, KernelBuildID: installed.KernelBuildID, ProbeRetries: a.probeRetries, LastProbeRetry: a.lastProbeRetry, Probes: a.probes, ProbeMicros: a.probeTime.Microseconds()}
	if c := a.channel; c != nil {
		e.ChannelOpens, e.ChannelOpenMicros, e.ChannelWorkMicros = c.opens.Load(), time.Duration(c.openTime.Load()).Microseconds(), time.Duration(c.workTime.Load()).Microseconds()
	}
	if raw, err := canonicalJSON(installed.Admission); err == nil {
		e.Physical = hashBytes(raw)
	}
	for _, row := range installed.Admission.Observations {
		e.Domains = append(e.Domains, domainObservationProof{Session: row.Scope.Session, Phase: row.Phase, Revision: row.Revision, Fence: row.Fence})
	}
	return e
}

// captureService takes the actual service journal identity and a fresh
// complete view source on the service worker, bounded by sourceBytes.
func captureService(ctx context.Context, service *fsservice.Service, sourceBytes int64) serviceEvidence {
	if service == nil {
		return serviceEvidence{State: "ABSENT", Error: "service owner absent"}
	}
	e := serviceEvidence{State: serviceStateName(service.State())}
	info := service.FrontendInfo()
	journal, err := service.ControlledJournalInfo(ctx, info.Validation)
	if err != nil {
		e.Error = evidenceError(err)
		return e
	}
	e.Journal, e.Owner = journal.Incarnation.String(), journal.Owner.String()
	e.Generation, e.Configuration = journal.Stream.Generation.String(), journal.Stream.Configuration.String()
	err = service.Controlled(ctx, info.Validation, func(ctx context.Context, cut *fsservice.ControlledCut) error {
		source, err := cut.ViewSource(ctx, sourceBytes)
		if err != nil {
			return err
		}
		through, applied := source.Through, source.Applied
		e.Through, e.Applied, e.Visibility = &through, &applied, source.Visibility.String()
		e.StateHash, e.StateBytes = hashBytes(source.State), len(source.State)
		return nil
	})
	e.Error = evidenceError(err)
	return e
}

// captureProviders reads every actual provider ledger in stable session order.
func captureProviders(ctx context.Context, providers map[string]*controlledvalidation.Provider, sessions []string) []providerEvidence {
	out := make([]providerEvidence, 0, len(sessions))
	for _, session := range sessions {
		row := providerEvidence{Session: session}
		p := providers[session]
		if p == nil {
			row.Error = "provider owner absent"
		} else if ledger, err := p.LedgerEvidence(ctx); err != nil {
			row.Error = evidenceError(err)
		} else {
			row.Ledger = &ledger
		}
		out = append(out, row)
	}
	return out
}

// captureController reads the controller's protected ledger evidence and,
// independently, its recall history; a history error (only a cancelled
// context) just leaves Recalls out. The two reads take the controller mutex
// separately, so a recall transition between them can make them disagree
// momentarily (for example Ledger.Recall true while the newest history
// record is already COMPLETED, or the reverse).
func captureController(ctx context.Context, c *viewcontrol.Controller) controllerEvidence {
	if c == nil {
		return controllerEvidence{Error: "controller owner absent"}
	}
	var e controllerEvidence
	if ledger, err := c.LedgerEvidence(ctx); err != nil {
		e.Error = evidenceError(err)
	} else {
		e.Ledger = &ledger
	}
	if history, err := c.History(ctx); err == nil {
		e.Recalls = &history
	}
	e.timings = c
	return e
}

func captureTransport(t *guestbridge.Transport) transportEvidence {
	if t == nil {
		return transportEvidence{Error: "transport owner absent"}
	}
	state, err := t.ProtectedEvidence()
	if err != nil {
		e := transportEvidence{Error: evidenceError(err)}
		if failure, ok := t.Failure(); ok {
			e.Failure = &failure
		}
		return e
	}
	return transportEvidence{Controller: state.Controller.String(), Session: state.Endpoint.FuseSession, High: state.High, Cells: len(state.Cells), Ordinary: state.Ordinary, Control: state.Control, Workspace: state.Workspace, Terminal: len(state.Terminal), Hellos: len(state.RuntimeHellos), GuestHigh: state.GuestHigh, Digest: state.Digest}
}

// complete reports whether every captured section is free of errors.
func (e *lifecycleEvidence) complete() bool {
	if e.Supervisor.Error != "" || e.Service.Error != "" || e.Controller.Error != "" || e.Transport.Error != "" {
		return false
	}
	for _, a := range e.Admissions {
		if a.RefreshError != "" || a.Fenced {
			return false
		}
	}
	for _, p := range e.Providers {
		if p.Error != "" {
			return false
		}
	}
	return true
}

func sortedSessions(e viewcontrol.Enrollment) []string {
	sessions := make([]string, 0, len(e.Domains))
	for _, d := range e.Domains {
		sessions = append(sessions, d.Scope.Session)
	}
	sort.Strings(sessions)
	return sessions
}
