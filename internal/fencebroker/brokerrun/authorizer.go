package brokerrun

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
)

// Authorizer implements fencebroker.Authorizer with the approvals of a person: the very file that the person wrote for the node, brought
// to this host by a person too. Read gives a file by its name, anew at each look: so a file that is taken away stops nothing more.
type Authorizer struct {
	Read  func(name string) ([]byte, error)
	Store fencebroker.Reader
}

var _ fencebroker.Authorizer = Authorizer{}

// Authorize says yes if the request names exactly the file that is there, everything in that is what the request says, and no other
// request was ever accepted under it, whatever became of that one.
func (a Authorizer) Authorize(ctx context.Context, req codec.Request) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	n := approvals.NumberOf(req.Authorization)
	if req.Form != codec.Form1 || n == 0 {
		return "", errors.New("the request names no approval of a person")
	}
	name := approvals.FileName(req.Recovery, n)
	raw, err := a.Read(name)
	if err != nil {
		return "", fmt.Errorf("approval %s: %w", name, err)
	}
	p, err := approvals.Read(raw, req.Recovery, n)
	if err != nil {
		return "", fmt.Errorf("approval %s: %w", name, err)
	}
	switch {
	case p.Authorization != req.Authorization:
		err = errors.New("the request names other bytes than those here")
	case p.Run != req.Run:
		err = fmt.Errorf("it is for run %v, and the request for %v", p.Run, req.Run)
	case p.Plan != req.Form1.PlanSHA256:
		err = errors.New("it is for another plan than the request")
	case p.Target != req.Target:
		err = fmt.Errorf("it is for launch %v of VM %v, and the request for launch %v of VM %v", p.Target.Launch.Launch, p.Target.VM, req.Target.Launch.Launch, req.Target.VM)
	default:
		err = a.unused(req, n)
	}
	if err != nil {
		return "", fmt.Errorf("approval %s: %w", name, err)
	}
	// Short, so that it fits beside the inventory into one audit record. The whole digest is in the request.
	return fmt.Sprintf("approval=%d/%s", n, hex.EncodeToString(p.Authorization.SHA256[:16])), nil
}

// unused refuses a number of the attempt under which another request was accepted, also if the file had other bytes then.
func (a Authorizer) unused(req codec.Request, n int) error {
	all, err := fencebroker.Requests(a.Store)
	if err != nil {
		return err
	}
	for _, r := range all {
		if r.Recovery == req.Recovery && approvals.NumberOf(r.Authorization) == n && r.Nonce != req.Nonce {
			return errors.New("another request has used it: one approval is for one stop")
		}
	}
	return nil
}
