package retention

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// nextLifetime opens the own stream of H's next lifetime, which writes a new
// journal, and returns the configuration of its trim of the old one.
func (f *trimFixture) nextLifetime(read func(context.Context, record.NormalRef) ([]byte, error)) TrimConfig {
	f.t.Helper()
	next := trimStream
	next.Journal = uid(0x66)
	mkdirAll(f.t, f.sim, segment.OriginDirectory(next))
	own, err := segment.OpenRollingOriginSource(f.ctx, f.sim, next, f.limit)
	if err != nil {
		f.t.Fatal(err)
	}
	open := record.NormalRecord{Stream: next, Sequence: 1, Operation: uid(7), Creator: trimSelf, Payload: record.OriginOpen{Segment: uid(9), MaximumBytes: 1024}}
	b, err := record.EncodeNormal(open)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := own.Append(f.ctx, b); err != nil {
		f.t.Fatal(err)
	}
	cfg := f.config(f.sim)
	cfg.Own, cfg.OwnStream, cfg.OtherRelease = own, next, read
	return cfg
}

// A trim that a crash cut at any step is finished by the next lifetime, whose
// own stream is another one. Where the anchor's instance has lost its frames,
// only the release in the old stream tells what the anchor stands for.
func TestTrimFinishedByNextLifetime(t *testing.T) {
	needed := 0
	for k := 0; ; k++ {
		f := newTrimFixture(t, vfs.Lose)
		faulty := newFaultFS(f.sim, -1)
		f.src = f.open(faulty)
		*faulty.left = k
		_, err := Trim(f.ctx, f.config(faulty))
		if err == nil {
			break
		}
		if !errors.Is(err, errInjected) {
			t.Fatalf("step %d: %v", k, err)
		}
		f.sim.Crash()
		f.src = f.open(f.sim)
		if len(f.src.Anchors()) > 0 {
			if _, err := Trim(f.ctx, f.nextLifetime(nil)); err != nil {
				needed++
			}
			f.src = f.open(f.sim)
		}
		if _, err := Trim(f.ctx, f.nextLifetime(f.src.Read)); err != nil {
			t.Fatalf("step %d: the next lifetime: %v", k, err)
		}
		f.sim.Crash()
		s := f.open(f.sim)
		if as := s.Anchors(); len(as) != 1 || as[0].First != 7 || len(s.LowerInstances()) != 0 {
			t.Fatalf("step %d: anchors %+v, lower %+v", k, as, s.LowerInstances())
		}
	}
	if needed == 0 {
		t.Fatal("no step needed the release of the other stream")
	}
}

// A release that does not name exactly the anchor's stream and end proves
// nothing about it, wherever it was read.
func TestTrimRefusesOtherReleaseThatDiffers(t *testing.T) {
	for name, change := range map[string]func(*record.SourceRelease){
		"stream": func(p *record.SourceRelease) {
			p.Stream, p.Last.Stream, p.Last.Creator.Node = copyStream, copyStream, copyStream.Origin
		},
		"through": func(p *record.SourceRelease) { p.Through, p.Last.Sequence = 5, 5 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTrimFixture(t, vfs.Lose)
			f.cutBehindLastFrame()
			cfg := f.nextLifetime(func(ctx context.Context, ref record.NormalRef) ([]byte, error) {
				b, err := f.src.Read(ctx, ref)
				if err != nil {
					return nil, err
				}
				r, err := record.DecodeNormal(b)
				if err != nil {
					return nil, err
				}
				p := r.Payload.(record.SourceRelease)
				change(&p)
				r.Payload = p
				b, err = record.EncodeNormal(r)
				if err != nil {
					t.Errorf("the changed release is no frame: %v", err)
				}
				return b, err
			})
			if res, err := Trim(f.ctx, cfg); !errors.Is(err, ErrGrant) || res.Changed {
				t.Fatalf("trim on a foreign release: %+v %v", res, err)
			}
		})
	}
}

// cutBehindLastFrame leaves a trim whose last instance has lost its last frame
// but not its seal.
func (f *trimFixture) cutBehindLastFrame() {
	f.t.Helper()
	faulty := newFaultFS(f.sim, -1)
	last := segment.OriginDirectory(trimStream) + "/" + segmentFrameName(6)
	faulty.before = func() {
		if ops := *faulty.ops; len(ops) > 0 && ops[len(ops)-1] == "syncdir "+segment.OriginDirectory(trimStream) && !f.exists(segmentFrameName(6)) {
			*faulty.left = 0
		}
	}
	f.src = f.open(faulty)
	if _, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) {
		f.t.Fatalf("the trim was not cut behind %s: %v", last, err)
	}
	f.src = f.open(f.sim)
}
