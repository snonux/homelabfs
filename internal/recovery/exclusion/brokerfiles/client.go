package brokerfiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/transport"
)

// notUnderstood is what a broker of every build says to a question whose form it does not know, word for word: it cannot say more, as it was built before
// that form. Only the whole text counts, so no other refusal is taken for it.
const notUnderstood = "fencecodec: malformed artefact: question about a stop"

// lookPause is between two looks for an answer.
const lookPause = 200 * time.Millisecond

// Client is the node's side.
type Client struct {
	dir   string
	clock transport.Clock

	mu    sync.Mutex
	calls map[string]int       // the asks that a call waits for now, by their names
	named map[record.Hash]bool // each question and request that had a name once, by its bytes
}

var _ exclusion.Broker = (*Client)(nil)

// NewClient makes dir if it is not there. What an earlier launch of the daemon asked goes: its attempt is over, a later one asks with
// other bytes, and nobody shall stop a guest for the old one any more.
func NewClient(ctx context.Context, dir string, clock transport.Clock) (*Client, error) {
	if clock == nil {
		return nil, errors.New("brokerfiles: no clock")
	}
	if err := prepare(dir); err != nil {
		return nil, err
	}
	c := &Client{dir: dir, clock: clock, calls: map[string]int{}, named: map[record.Hash]bool{}}
	return c, c.Clear(ctx)
}

// Clear takes away every ask that no call waits for, with what came to it. It is for the end of an attempt.
func (c *Client) Clear(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clear(ctx, "")
}

// clear leaves the ask but. The caller holds mu.
func (c *Client) clear(ctx context.Context, but string) error {
	for _, sub := range []string{askDir, answerDir} {
		old, err := names(ctx, filepath.Join(c.dir, sub))
		if err != nil {
			return err
		}
		for _, name := range old {
			if name == but || c.calls[name] > 0 {
				continue
			}
			if err := os.Remove(filepath.Join(c.dir, sub, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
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
//
// A question or a request that has no answer by the deadline stays, and the next call with the same bytes goes on with it: a carrier
// may take any time. Of a guard only the word to this very call counts, and a caller that leaves before the deadline wants nothing any more.
func (c *Client) call(ctx context.Context, kind string, body []byte) (a answer, err error) {
	name, sent, err := c.begin(ctx, kind, body)
	if name == "" {
		return a, err
	}
	stays := false
	defer func() { c.end(name, stays) }()
	if err != nil {
		return a, err
	}
	a, err = c.answered(ctx, kind, name, sent)
	if stays = err != nil && kind != kindCurrent && errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, ctx.Err()); stays {
		err = fmt.Errorf("%w: %w", exclusion.ErrStillAsked, err)
	}
	return a, err
}

// begin gives the ask that lies with these bytes, or puts a new one there. One question or request is open at a time, so another one that
// lies there is asked by nobody any more. The word about a guard is wanted beside one. Without a name nothing was asked by this call; that is ErrNotSent only if no earlier call asked it either.
func (c *Client) begin(ctx context.Context, kind string, body []byte) (name string, sent []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	of := digestOf(kind, body)
	notSent := func(err error) (string, []byte, error) {
		if c.named[of] {
			return "", nil, err
		}
		return "", nil, fmt.Errorf("%w: %w", exclusion.ErrNotSent, err)
	}
	if name, sent, err = c.lies(ctx, kind, body); err != nil {
		return notSent(err)
	}
	if kind != kindCurrent {
		if err = c.clear(ctx, name); err != nil {
			return notSent(err)
		}
	}
	if name == "" {
		if name, err = newName(kind); err != nil {
			return notSent(err)
		}
		var named bool
		if sent, named, err = write(filepath.Join(c.dir, askDir), name, ask{Version: version, Name: name, Kind: kind, Body: body}); !named {
			return notSent(err)
		}
		if kind != kindCurrent {
			c.named[of] = true
		}
	}
	c.calls[name]++
	return name, sent, err
}

// lies looks for the ask of an earlier call. Of a guard there is none.
func (c *Client) lies(ctx context.Context, kind string, body []byte) (string, []byte, error) {
	if kind == kindCurrent {
		return "", nil, nil
	}
	asks := filepath.Join(c.dir, askDir)
	all, err := names(ctx, asks)
	if err != nil {
		return "", nil, err
	}
	for _, name := range all {
		var q ask
		if raw, err := read(asks, name, &q); err == nil && q.check(name) == nil && q.Kind == kind && bytes.Equal(q.Body, body) {
			return name, raw, nil
		}
	}
	return "", nil, nil
}

func (c *Client) end(name string, stays bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls[name]--; c.calls[name] > 0 {
		return
	}
	delete(c.calls, name)
	if !stays {
		_ = os.Remove(filepath.Join(c.dir, askDir, name)) // what is left goes with the next call
		_ = os.Remove(filepath.Join(c.dir, answerDir, name))
	}
}

func (c *Client) answered(ctx context.Context, kind, name string, sent []byte) (a answer, err error) {
	for {
		_, err := read(filepath.Join(c.dir, answerDir), name, &a)
		if err == nil {
			err = a.check(kind, sent)
		}
		switch {
		case err == nil && kind == kindRecorded && a.Error == notUnderstood:
			return answer{}, fmt.Errorf("%w: %w: %s", exclusion.ErrRefused, exclusion.ErrNotUnderstood, a.Error)
		case err == nil && a.Error != "":
			return answer{}, fmt.Errorf("%w: the broker's host says: %s", exclusion.ErrRefused, a.Error)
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
