package brokerfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// ErrLater is said by a broker that gives this ask no answer now. Nothing is written, so the ask lies there for the next call.
var ErrLater = errors.New("brokerfiles: not answered now")

// Ask is one that has no answer yet: the exact request, codec.EncodeStopQuestion or codec.EncodeGuardAsk.
type Ask struct {
	Name string
	Kind string // Submit, RecordedStop or Current
	Body []byte

	digest string // of its file
}

// The kinds of an Ask.
const (
	Submit       = kindSubmit
	RecordedStop = kindRecorded
	Current      = kindCurrent
)

// Waiting are the asks in dir without an answer, by their names. One that cannot be read is left alone and named in unread.
func Waiting(ctx context.Context, dir string) (asks []Ask, unread, err error) {
	if err := prepare(dir); err != nil {
		return nil, nil, err
	}
	all, err := names(ctx, filepath.Join(dir, askDir))
	if err != nil {
		return nil, nil, err
	}
	for _, name := range all {
		if err := ctx.Err(); err != nil {
			return asks, unread, err
		}
		if _, there := os.Lstat(filepath.Join(dir, answerDir, name)); !errors.Is(there, fs.ErrNotExist) {
			continue
		}
		var q ask
		raw, bad := read(filepath.Join(dir, askDir), name, &q)
		if errors.Is(bad, fs.ErrNotExist) {
			continue // the node waits no more
		}
		if bad == nil {
			bad = q.check(name)
		}
		if bad != nil {
			unread = errors.Join(unread, bad)
			continue
		}
		asks = append(asks, Ask{Name: name, Kind: q.Kind, Body: q.Body, digest: digest(raw)})
	}
	return asks, unread, nil
}

// Answer has b answer q, which is one of Waiting, and writes what it said, also an error of b other than ErrLater. said is that in words.
func Answer(ctx context.Context, dir string, q Ask, b exclusion.Broker) (said string, err error) {
	a, err := callOf(ctx, b, q)
	if ctx.Err() != nil {
		return "", ctx.Err() // an error of b can come from that
	}
	if err != nil {
		return "", err
	}
	a.Version, a.Ask = version, q.digest
	_, _, err = write(filepath.Join(dir, answerDir), q.Name, a)
	return a.words(), err
}

func (a answer) words() string {
	switch {
	case a.Error != "":
		return "an error: " + a.Error
	case a.Unknown:
		return "UNKNOWN: " + a.Reason
	case a.NotStopped:
		return "no stop is recorded"
	case a.Current:
		return "the guard still stands"
	}
	return "signed"
}

// Serve is the side of the broker's host: it answers each ask in dir that has no answer yet, one after the other, and returns how
// many. b is the broker with its errors as exclusion.Broker has them. An error of b is an answer too, and the node asks anew.
// An ask that cannot be read, or that b answers later, is left alone and named in err, behind all others.
func Serve(ctx context.Context, dir string, b exclusion.Broker) (answered int, err error) {
	asks, left, err := Waiting(ctx, dir)
	if err != nil {
		return 0, err
	}
	for _, q := range asks {
		_, err := Answer(ctx, dir, q, b)
		if errors.Is(err, ErrLater) {
			left = errors.Join(left, fmt.Errorf("%s: %w", q.Name, err))
			continue
		}
		if err != nil {
			return answered, err
		}
		answered++
	}
	return answered, left
}

// callOf is the call itself.
func callOf(ctx context.Context, b exclusion.Broker, q Ask) (a answer, err error) {
	switch q.Kind {
	case kindSubmit:
		var r exclusion.Result
		if r, err = b.Submit(ctx, q.Body); err == nil {
			a = answer{Signed: r.Attestation, Unknown: r.Unknown, Reason: cut(r.Reason)}
			if r.Unknown == (len(r.Attestation) > 0) {
				err = errors.New("the broker gave no result")
			}
		}
	case kindRecorded:
		var s codec.StopQuestion
		if s, err = codec.DecodeStopQuestion(q.Body); err == nil {
			a.Signed, err = b.RecordedStop(ctx, s)
		}
		if errors.Is(err, exclusion.ErrNotStopped) {
			return answer{NotStopped: true, Reason: cut(err.Error())}, nil
		}
	case kindCurrent:
		var g codec.GuardAsk
		if g, err = codec.DecodeGuardAsk(q.Body); err == nil {
			err = b.Current(ctx, g.VM, g.Launch, g.Guard)
		}
		a.Current = err == nil
	}
	if err == nil && len(a.Signed) == 0 && !a.Unknown && !a.Current {
		err = errors.New("the broker gave no result")
	}
	if errors.Is(err, ErrLater) {
		return answer{}, err
	}
	if err != nil {
		return answer{Error: cut(err.Error())}, nil
	}
	return a, nil
}
