package csihostapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/secevent"
)

var errNotCanonical = errors.New("csihostapi: not canonical JSON")

// decode accepts only the exact bytes that encoding/json writes for T, so an
// unknown, missing, duplicate, reordered or respelled field is refused.
func decode[T any](data []byte) (T, error) {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return v, err
	}
	again, err := json.Marshal(v)
	if err == nil && !bytes.Equal(again, data) {
		err = errNotCanonical
	}
	return v, err
}

// answer authorizes and runs one request.
func (s *Server) answer(ctx context.Context, body []byte) (any, *Error) {
	q, err := decode[Request](body)
	if err != nil || q.Version != Version {
		return nil, s.refuse(secevent.HostAPIRequestMalformed, "", csirecord.ID{}, CodeInvalid, "malformed-request")
	}
	b := s.c.Backend
	switch q.Operation {
	case OpStatus:
		return run(ctx, s, q, viewOf, s.status)
	case OpStage:
		return run(ctx, s, q, func(r csirecord.StageRequest) viewKey { return viewKey{r.Volume, r.View} }, s.stage)
	case OpUnstage:
		return run(ctx, s, q, func(r UnstageRequest) viewKey { return refOf(r.StageRef) }, func(ctx context.Context, r UnstageRequest) (any, error) {
			return Empty{}, b.Unstage(ctx, r.StageRef, r.Authority)
		})
	case OpPublish:
		return run(ctx, s, q, func(r csirecord.PublishRequest) viewKey { return refOf(r.StageRef) }, func(ctx context.Context, r csirecord.PublishRequest) (any, error) {
			g, err := b.Publish(ctx, r)
			return PublishResult{g}, err
		})
	case OpUnpublish:
		return run(ctx, s, q, func(r UnpublishRequest) viewKey { return refOf(r.StageRef) }, func(ctx context.Context, r UnpublishRequest) (any, error) {
			return Empty{}, b.Unpublish(ctx, r.PublishRequest, r.Publication)
		})
	case OpClaimStatus:
		return run(ctx, s, q, viewOf, s.claim)
	case OpRequestExclusion:
		// run refuses it (D5a) before this function could be called.
		return run(ctx, s, q, targetOf, func(context.Context, ExclusionRequest) (any, error) { return nil, errors.New("unreachable") })
	case OpExclusionStatus:
		// Nothing was ever requested, so this never says that a guest is
		// excluded, and no Backend is asked.
		return run(ctx, s, q, targetOf, func(context.Context, ExclusionRequest) (any, error) { return ExclusionResult{ExclusionNone}, nil })
	}
	return nil, s.refuse(secevent.HostAPIOperationRefused, "", csirecord.ID{}, CodeDenied, "unknown-operation")
}

func viewOf(r ViewRequest) viewKey        { return viewKey{r.Volume, r.View} }
func refOf(r csirecord.StageRef) viewKey  { return viewKey{r.Volume, r.View} }
func targetOf(r ExclusionRequest) viewKey { return viewKey{r.Volume, r.View} }

// run is the one way to the Backend: decode, allowlist, form, decisions that
// always refuse, deadline, then do.
func run[T interface{ Check() error }](ctx context.Context, s *Server, q Request, key func(T) viewKey, do func(context.Context, T) (any, error)) (any, *Error) {
	o := q.Operation
	r, err := decode[T](q.Request)
	if err != nil {
		return nil, s.refuse(secevent.HostAPIRequestMalformed, o, csirecord.ID{}, CodeInvalid, "malformed-request")
	}
	k := key(r)
	view, ok := s.views[k]
	if !ok {
		// The same answer whether or not the volume or view exists.
		return nil, s.refuse(secevent.HostAPIViewRefused, o, k.volume, CodeDenied, ReasonViewNotAllowed)
	}
	if err := r.Check(); err != nil {
		e, _ := wireError(err)
		return nil, s.refuse(secevent.HostAPIRequestMalformed, o, k.volume, e.Code, e.Reason)
	}
	switch {
	case o == OpRequestExclusion:
		return nil, s.refuse(secevent.HostAPIOperationRefused, o, k.volume, CodeRefused, "exclusion-unavailable")
	case view.refuses(r) != "":
		return nil, s.refuse(secevent.HostAPIOperationRefused, o, k.volume, CodeRefused, view.refuses(r))
	case ctx.Err() != nil:
		return nil, s.refuse(secevent.HostAPIRequestExpired, o, k.volume, CodeDeadline, "request-expired")
	}
	result, err := do(ctx, r)
	if err != nil {
		e, known := wireError(err)
		if !known {
			s.log(o, err)
		}
		return nil, e
	}
	return result, nil
}

// refuses returns why the view is never staged or published as r asks, or nothing. Every
// other request passes: what is recorded must be possible to end.
func (v View) refuses(r any) string {
	var mode csirecord.Mode
	switch r := r.(type) {
	case csirecord.StageRequest:
		mode = r.Mode
	case csirecord.PublishRequest:
		mode = r.Mode
	default:
		return ""
	}
	switch {
	case v.Subtree, mode.ReadOnly() && !v.ReadOnly:
		return string(ReasonEnforcement)
	case v.ReadOnly && !mode.ReadOnly():
		return ReasonModeRefused
	}
	return ""
}

func (s *Server) status(ctx context.Context, r ViewRequest) (any, error) {
	st, err := s.c.Backend.Status(ctx, r.Volume, r.View)
	if err != nil {
		return nil, err
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	if st.Stage != nil && (st.Stage.Volume != r.Volume || st.Stage.View != r.View) {
		st.Stage = nil // another view's; the caller did not ask for that one
	}
	// The export is what enforces the view, so it must be of the kind that the allowlist
	// says, and so must the stage.
	if ro := s.views[viewOf(r)].ReadOnly; st.ReadOnly != ro || st.Stage != nil && st.Stage.ReadOnly != ro {
		return nil, fmt.Errorf("the export or its stage is not of the view's kind (read-only %t)", ro)
	}
	return st, nil
}

func (s *Server) stage(ctx context.Context, r csirecord.StageRequest) (any, error) {
	st, err := s.c.Backend.Stage(ctx, r)
	if err != nil {
		return nil, err
	}
	// The guest mounts what this says, so it can only be this host.
	if st.Stage == 0 || st.RootFileID == 0 || st.Export.Addr() != s.c.Listen.Addr() || st.Export.Port() == 0 || st.Export == s.c.Listen {
		return nil, errors.New("backend returned an incomplete or foreign export")
	}
	return st, nil
}

func (s *Server) claim(ctx context.Context, r ViewRequest) (any, error) {
	c, err := s.c.Backend.Claim(ctx, r.Volume)
	if err != nil {
		return nil, err
	}
	if c.Volume != r.Volume {
		return nil, errors.New("backend returned another volume's claim")
	}
	worker, stage, unproven, readers := c.Summary()
	return ClaimResult{Worker: worker, Stage: stage, Unproven: unproven, Readers: readers}, nil
}
