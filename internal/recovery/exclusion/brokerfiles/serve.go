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

// Serve is the side of the broker's host: it answers each ask in dir that has no answer yet, one after the other, and returns how
// many. b is the broker with its errors as exclusion.Broker has them. An error of b is an answer too, and the node asks anew.
// An ask that cannot be read is left alone and named in err, behind all others.
func Serve(ctx context.Context, dir string, b exclusion.Broker) (answered int, err error) {
	if err := prepare(dir); err != nil {
		return 0, err
	}
	asks, answers := filepath.Join(dir, askDir), filepath.Join(dir, answerDir)
	all, err := names(ctx, asks)
	if err != nil {
		return 0, err
	}
	for _, name := range all {
		if err := ctx.Err(); err != nil {
			return answered, err
		}
		if _, there := os.Lstat(filepath.Join(answers, name)); !errors.Is(there, fs.ErrNotExist) {
			continue
		}
		var q ask
		raw, bad := read(asks, name, &q)
		if errors.Is(bad, fs.ErrNotExist) {
			continue // the node waits no more
		}
		if bad == nil && (q.Version != version || fileName.FindStringSubmatch(name)[1] != q.Kind) {
			bad = fmt.Errorf("%w: %s is no ask of this version", ErrInvalid, name)
		}
		if bad != nil {
			err = errors.Join(err, bad)
			continue
		}
		a := callOf(ctx, b, q)
		if ctx.Err() != nil {
			return answered, ctx.Err() // an error of b can come from that
		}
		a.Version, a.Ask = version, digest(raw)
		if _, _, werr := write(answers, name, a); werr != nil {
			return answered, werr
		}
		answered++
	}
	return answered, err
}

// callOf is the call itself.
func callOf(ctx context.Context, b exclusion.Broker, q ask) (a answer) {
	var err error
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
			return answer{NotStopped: true, Reason: cut(err.Error())}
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
	if err != nil {
		return answer{Error: cut(err.Error())}
	}
	return a
}
