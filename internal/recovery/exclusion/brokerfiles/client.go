package brokerfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/transport"
)

// lookPause is between two looks for an answer.
const lookPause = 200 * time.Millisecond

// Client is the node's side.
type Client struct {
	dir   string
	clock transport.Clock
}

var _ exclusion.Broker = (*Client)(nil)

// NewClient makes dir if it is not there. What an earlier launch of the daemon asked and nobody waits for goes.
func NewClient(ctx context.Context, dir string, clock transport.Clock) (*Client, error) {
	if clock == nil {
		return nil, errors.New("brokerfiles: no clock")
	}
	if err := prepare(dir); err != nil {
		return nil, err
	}
	for _, sub := range []string{askDir, answerDir} {
		old, err := names(ctx, filepath.Join(dir, sub))
		if err != nil {
			return nil, err
		}
		for _, name := range old {
			if err := os.Remove(filepath.Join(dir, sub, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
	}
	return &Client{dir: dir, clock: clock}, nil
}

// Submit implements exclusion.Broker.
func (c *Client) Submit(ctx context.Context, request []byte) (exclusion.Result, error) {
	a, err := c.call(ctx, kindSubmit, request)
	return exclusion.Result{Attestation: a.Signed, Unknown: a.Unknown, Reason: a.Reason}, err
}

// RecordedStop implements exclusion.Broker.
func (c *Client) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	body, err := codec.EncodeStopQuestion(q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", exclusion.ErrNotSent, err)
	}
	a, err := c.call(ctx, kindRecorded, body)
	if err == nil && a.NotStopped {
		return nil, fmt.Errorf("%w: %s", exclusion.ErrNotStopped, a.Reason)
	}
	return a.Signed, err
}

// Current implements exclusion.Broker.
func (c *Client) Current(ctx context.Context, vm record.UUID, launch codec.NodeLaunch, guard codec.GuardBinding) error {
	body, err := codec.EncodeGuardAsk(codec.GuardAsk{VM: vm, Launch: launch, Guard: guard})
	if err != nil {
		return err
	}
	_, err = c.call(ctx, kindCurrent, body)
	return err
}

// call waits for the answer until ctx ends. An answer that is refused is no answer: nobody writes a second one, so it is an error.
func (c *Client) call(ctx context.Context, kind string, body []byte) (a answer, err error) {
	name, err := newName(kind)
	if err != nil {
		return a, fmt.Errorf("%w: %w", exclusion.ErrNotSent, err)
	}
	asks, answers := filepath.Join(c.dir, askDir), filepath.Join(c.dir, answerDir)
	sent, named, err := write(asks, name, ask{Version: version, Name: name, Kind: kind, Body: body})
	if !named {
		return a, fmt.Errorf("%w: %w", exclusion.ErrNotSent, err)
	}
	defer func() {
		_ = os.Remove(filepath.Join(asks, name)) // what stays is removed at the next start
		_ = os.Remove(filepath.Join(answers, name))
	}()
	if err != nil {
		return a, err
	}
	for {
		_, err := read(answers, name, &a)
		if err == nil {
			err = a.check(kind, sent)
		}
		switch {
		case err == nil && a.Error != "":
			return answer{}, fmt.Errorf("the broker's host says: %s", a.Error)
		case err == nil:
			return a, nil
		case !errors.Is(err, fs.ErrNotExist):
			return answer{}, err
		}
		timer := c.clock.NewTimer(lookPause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return answer{}, fmt.Errorf("brokerfiles: nobody brought an answer to %s: %w", name, ctx.Err())
		case <-timer.C():
		}
	}
}
