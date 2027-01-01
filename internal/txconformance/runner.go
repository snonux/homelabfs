package txconformance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Status is one case verdict.
type Status string

// Case verdicts. A skip always carries its reason and is never a pass.
const (
	Pass Status = "PASS"
	Fail Status = "FAIL"
	Skip Status = "SKIP"
)

// Result is one case outcome.
type Result struct {
	Case, Family string
	Status       Status
	Detail       string
}

// Case is one conformance check. Run returns ErrSkip (wrapped with a reason)
// when the target lacks a capability the case needs.
type Case struct {
	Name string
	Run  func(*Env) error
}

// Family returns the case family: the name up to its first slash.
func (c Case) Family() string { family, _, _ := strings.Cut(c.Name, "/"); return family }

// ErrSkip marks a case the target cannot run.
var ErrSkip = errors.New("skip")

// Run executes every case against a fresh target from factory, seeded with
// DefaultFixture, and checks the final visible state against the oracle.
func Run(factory Factory, cases []Case) []Result {
	results := make([]Result, 0, len(cases))
	for _, c := range cases {
		results = append(results, runCase(factory, c))
	}
	return results
}

func runCase(factory Factory, c Case) Result {
	result := Result{Case: c.Name, Family: c.Family(), Status: Pass}
	err := func() error {
		env, err := newEnv(factory, DefaultFixture())
		if err != nil {
			return fmt.Errorf("setup: %w", err)
		}
		if err := c.Run(env); err != nil {
			if b, ok := env.Target.(interface{ Broken() error }); ok {
				err = errors.Join(err, b.Broken())
			}
			return err
		}
		return env.Check()
	}()
	switch {
	case errors.Is(err, ErrSkip):
		result.Status, result.Detail = Skip, err.Error()
	case err != nil:
		result.Status, result.Detail = Fail, err.Error()
	}
	return result
}

// waitBudget bounds every completion wait, unless the target is a Slow one. A held completion is checked
// without waiting.
const waitBudget = 2 * time.Second

// Env is one case's target, oracle and anchored session.
type Env struct {
	Target  Target
	Oracle  *Oracle
	fixture Fixture
	session fsapi.SessionRequest
	next    uint64
	budget  time.Duration
}

// Slow is a target that says how long one completion may take.
type Slow interface{ Budget() time.Duration }

// Narrow is a target that cannot be asked everything. Says returns ErrSkip, wrapped with the reason, for a request that it has no words for.
type Narrow interface {
	Says(fsapi.TransactionSpec, fsapi.Cred) error
}

func newEnv(factory Factory, fx Fixture) (*Env, error) {
	target, err := factory(fx)
	if err != nil {
		return nil, err
	}
	initial, err := target.Snapshot()
	if err != nil {
		return nil, err
	}
	oracle, err := NewOracle(fx, initial)
	if err != nil {
		return nil, err
	}
	session, err := fsapi.NewSessionRequest(fsapi.SessionID{
		Principal: fsapi.Principal{Realm: Realm, Subject: "native:uid-1000"},
		Anchor:    AnchorVolume, Nonce: SessionNonce,
	}, User)
	if err != nil {
		return nil, err
	}
	env := &Env{Target: target, Oracle: oracle, fixture: fx, session: session, budget: waitBudget}
	if slow, ok := target.(Slow); ok {
		env.budget = slow.Budget()
	}
	out, err := wait(env, target.RegisterSession(session))
	if err != nil {
		return nil, err
	}
	if out.State != fsapi.SessionReady {
		return nil, fmt.Errorf("register session: state %d", out.State)
	}
	return env, nil
}

func wait[T fsapi.Reply[T]](e *Env, c *fsapi.Completion[T]) (T, error) {
	ctx, cancel := context.WithTimeout(context.Background(), e.budget)
	defer cancel()
	out, err := c.Wait(ctx)
	if err != nil {
		return out, fmt.Errorf("no completion within %s: %w", e.budget, err)
	}
	return out, nil
}

// Faults returns the target's fault capability or a skip.
func (e *Env) Faults() (Faults, error) {
	faults, ok := e.Target.(Faults)
	if !ok {
		return nil, fmt.Errorf("%w: target has no fault injection", ErrSkip)
	}
	return faults, nil
}

// Aliases returns the target's alias capability or a skip.
func (e *Env) Aliases() (AliasOps, error) {
	aliases := e.Target.Aliases()
	if aliases == nil {
		return nil, fmt.Errorf("%w: target has no ordinary alias operations", ErrSkip)
	}
	return aliases, nil
}

// Session returns the case's anchored session request.
func (e *Env) Session() fsapi.SessionRequest { return e.session }

// Rooted is a target whose requests may have all rights, whatever a file's mode says. AllRights is ErrSkip then, wrapped with the reason.
type Rooted interface{ AllRights() error }

// Path is shorthand for a VolumePath.
func Path(volume fsapi.UUID, path string) VolumePath { return VolumePath{volume, path} }

// Spec builds a version-1 request with the next request number, through the
// read-write views of both endpoint volumes.
func (e *Env) Spec(op fsapi.NamespaceOperation, src, dst VolumePath, replacement fsapi.ReplacementPolicy) fsapi.TransactionSpec {
	e.next++
	return fsapi.TransactionSpec{
		Version:     fsapi.TransactionVersion,
		ID:          fsapi.TransactionID{Session: e.session.Session(), Number: e.next},
		Operation:   op,
		Source:      e.endpoint(src, false),
		Destination: e.endpoint(dst, false),
		Replacement: replacement,
	}
}

// ReadOnly switches an endpoint to its volume's read-only view.
func (e *Env) ReadOnly(endpoint *fsapi.Endpoint) {
	volume, _ := e.fixture.Volume(endpoint.Volume)
	endpoint.View = volume.ROView
}

func (e *Env) endpoint(p VolumePath, readOnly bool) fsapi.Endpoint {
	volume, _ := e.fixture.Volume(p.Volume)
	view := volume.RWView
	if readOnly {
		view = volume.ROView
	}
	return fsapi.Endpoint{Volume: p.Volume, View: view, Components: strings.Split(p.Path, "/")}
}

// Submit sends one request without waiting.
func (e *Env) Submit(spec fsapi.TransactionSpec, cred fsapi.Cred) (*fsapi.Completion[fsapi.TransactionOutcome], fsapi.OriginalRequest, error) {
	if narrow, ok := e.Target.(Narrow); ok {
		if err := narrow.Says(spec, cred); err != nil {
			return nil, fsapi.OriginalRequest{}, err
		}
	}
	original, err := fsapi.NewOriginalRequest(spec)
	if err != nil {
		return nil, original, err
	}
	request, err := fsapi.NewExecuteRequest(original, cred)
	if err != nil {
		return nil, original, err
	}
	e.Oracle.Submitted(original)
	return e.Target.Execute(request), original, nil
}

// Await waits for a submitted request and has the oracle check the reply.
func (e *Env) Await(c *fsapi.Completion[fsapi.TransactionOutcome], original fsapi.OriginalRequest) (fsapi.TransactionOutcome, error) {
	out, err := wait(e, c)
	if err != nil {
		return out, err
	}
	return out, e.Oracle.Observe(original, out)
}

// Execute submits, waits and checks one request.
func (e *Env) Execute(spec fsapi.TransactionSpec, cred fsapi.Cred) (fsapi.TransactionOutcome, error) {
	c, original, err := e.Submit(spec, cred)
	if err != nil {
		return fsapi.TransactionOutcome{}, err
	}
	return e.Await(c, original)
}

// Status queries one identity; spec names the bytes originally sent for it.
func (e *Env) Status(spec fsapi.TransactionSpec) (fsapi.TransactionOutcome, error) {
	return e.identity(spec, e.Target.GetStatus)
}

// Cancel requests abort of one identity.
func (e *Env) Cancel(spec fsapi.TransactionSpec) (fsapi.TransactionOutcome, error) {
	return e.identity(spec, e.Target.Cancel)
}

func (e *Env) identity(spec fsapi.TransactionSpec, call func(fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome]) (fsapi.TransactionOutcome, error) {
	original, err := fsapi.NewOriginalRequest(spec)
	if err != nil {
		return fsapi.TransactionOutcome{}, err
	}
	request, err := fsapi.NewIdentityRequest(e.session, spec.ID.Number)
	if err != nil {
		return fsapi.TransactionOutcome{}, err
	}
	out, err := wait(e, call(request))
	if err != nil {
		return out, err
	}
	return out, e.Oracle.Observe(original, out)
}

// Check compares the target's visible snapshot with the oracle.
func (e *Env) Check() error {
	snapshot, err := e.Target.Snapshot()
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	return e.Oracle.Check(snapshot)
}

// Expect fails unless out has the wanted state and code.
func Expect(out fsapi.TransactionOutcome, state fsapi.OutcomeState, code fsapi.TransactionCode) error {
	if out.State != state || out.Code != code {
		return fmt.Errorf("request %d: got %s, want state %d code %d", out.ID.Number, describe(out), state, code)
	}
	return nil
}
