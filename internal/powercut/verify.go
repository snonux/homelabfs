package powercut

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// onlyOneUnlink is why a first trim is no sample behind its first unlink.
const onlyOneUnlink = "the start found no second segment left of the first trim, so its point did not lie between two unlinks"

// after is how many further commands a recovered volume must take and keep.
const after = 20

// Verify opens what the cut left of a round and compares it with the script.
// It is the first opener after the cut, except for a job marked Left, which it
// does not touch: the next round's start job opens that one, and after the last
// round VerifyLeft. The writers must be gone.
func Verify(ctx context.Context, r Round, a *Acks) ([]Result, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	var out []Result
	for _, j := range r.Jobs {
		if j.Left {
			continue
		}
		if j.Kind == KindFrames {
			res, err := verifyFrames(j, a)
			if err != nil {
				return out, err
			}
			out = append(out, res)
			continue
		}
		n := a.Count[j.Name]
		if j.Kind == KindStart {
			out = append(out, verifyStart(ctx, j, n))
			continue
		}
		if j.Resume {
			n = j.Logged
		}
		if j.Kind == KindDaemon {
			out = append(out, verifyDaemon(ctx, j, n))
			continue
		}
		out = append(out, verifyVolume(ctx, j, n))
	}
	return out, nil
}

// VerifyLeft opens the volume that the last round of a run left behind. It was
// cut like the others, and no later round starts it.
func VerifyLeft(ctx context.Context, r Round, a *Acks) (Result, error) {
	if err := r.Validate(); err != nil {
		return Result{}, err
	}
	i := slices.IndexFunc(r.Jobs, func(j Job) bool { return j.Left })
	if i < 0 {
		return Result{}, fmt.Errorf("powercut: round %d leaves no volume", r.Number)
	}
	return verifyVolume(ctx, r.Jobs[i], a.Count[r.Jobs[i].Name]), nil
}

func verifyFrames(j Job, a *Acks) (Result, error) {
	r := Result{Job: j.Name, Outcome: OutcomeOK}
	for i, key := range j.Keys() {
		s, err := ReadStream(streamPath(j.Dir, i), j.Seed, i, j.FrameBytes)
		if err != nil {
			return r, err
		}
		s.Key, s.Logged = key, a.Count[key]
		if s.Whole < s.Logged && !j.NoSync {
			r.Outcome = OutcomeLost
		}
		r.Streams = append(r.Streams, s)
	}
	return r, nil
}

// verifyVolume opens the volume as its job did. If the start refuses half a
// frame or zeros at the journal's end, the volume stays as it is and a copy
// without that tail shows whether everything acknowledged is in front of it.
func verifyVolume(ctx context.Context, j Job, logged int) Result {
	r := Result{Job: j.Name, Outcome: OutcomeRefused, Logged: logged, At: -1}
	err := r.check(ctx, j)
	if err == nil {
		return r
	}
	refusal := err
	var tail *Tail
	var torn *segment.TornTail
	if errors.As(err, &torn) {
		tail = &Tail{File: torn.Name, At: torn.Boundary, Size: torn.Size}
		r.Tail = tail
	} else if tail = zeros(j.Dir, err); tail == nil {
		r.Outcome, r.Error = OutcomeRefused, err.Error()
		return r
	}
	if j.Dir, err = copyWithoutTail(j.Dir, *tail); err == nil {
		err = r.check(ctx, j)
	}
	switch {
	case err != nil:
		r.Outcome, r.Error = OutcomeRefused, errors.Join(refusal, err).Error()
	case r.Outcome != OutcomeOK:
	case torn != nil:
		r.Outcome = OutcomeTorn
	default:
		r.Outcome, r.Error, r.Zeros = OutcomeRefused, refusal.Error(), tail
	}
	return r
}

// refusedAt finds the place in the text of a start that was refused for bytes
// that are no frame; the journal reader has no typed error for it.
var refusedAt = regexp.MustCompile(`(segments/\S+-open\.hfj) at (\d+): journal format`)

// zeros returns the tail for which a start was refused if it is only zeros.
func zeros(dir string, refusal error) *Tail {
	m := refusedAt.FindStringSubmatch(refusal.Error())
	if m == nil {
		return nil
	}
	at, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "source", m[1]))
	if err != nil || at >= int64(len(raw)) || len(bytes.Trim(raw[at:], "\x00")) > 0 {
		return nil
	}
	return &Tail{File: m[1], At: at, Size: int64(len(raw))}
}

// severalUnlinks reports that a first trim had a second segment to unlink behind its first
// one. first is the first frame of the journal after the cut, removed how many segments the
// start then took. The cut can bring the first segment back, whose unlink was not synced;
// it is one of removed then, and says nothing of a second.
func severalUnlinks(first uint64, removed int) bool {
	return removed >= 2 || removed == 1 && first > 1
}

// check opens the volume, finds its state, runs further commands and starts
// it once more. Its error is about opening or using the volume; a state that
// is lost or wrong is an outcome.
func (r *Result) check(ctx context.Context, j Job) error {
	kept := keptWorkspace(j.Dir)
	first, err := firstFrame(j.Dir)
	if err != nil && j.Case == CaseFirstTrim {
		return err
	}
	c, err := openVolume(ctx, j, nfsdev.GateOptions{})
	if err != nil {
		return err
	}
	st := c.v.Service.Reuse()
	r.Reused, r.Fallback, r.Unverified = st.Reused, st.Refused, st.RedoUnverified
	r.Block = examine(j, kept, st.Refused, j.Resume && j.Point == string(failpoint.RecoverRedoWrite))
	if j.Fill {
		if r.Journal, err = journalEnd(j.Dir); err != nil {
			r.Unmeasured = err.Error()
		}
	}
	if j.Case == CaseFirstTrim && !severalUnlinks(first, c.v.Service.Trim().Removed) {
		r.Unmeasured = onlyOneUnlink
	}
	got, err := c.snapshot()
	if err != nil {
		return errors.Join(err, c.v.Close())
	}
	r.At, r.Outcome, r.Error = FindState(j.script(), r.Logged, got)
	if r.Outcome != OutcomeOK {
		return c.v.Close()
	}
	s := j.script()
	for range r.At {
		s.Next()
	}
	for i := range after {
		if err := c.run(s.Next()); err != nil {
			return errors.Join(fmt.Errorf("command %d after the recovery: %w", i+1, err), c.v.Close())
		}
	}
	if err := c.v.Close(); err != nil {
		return fmt.Errorf("stop after the recovery: %w", err)
	}
	return r.again(ctx, j, s.Model())
}

// again starts a recovered and cleanly stopped volume once more. Nothing excuses a
// rebuild then, so it goes into Fallback under words that no harmless reason has.
func (r *Result) again(ctx context.Context, j Job, want map[string][]byte) error {
	c, err := openVolume(ctx, j, nfsdev.GateOptions{})
	if err != nil {
		return fmt.Errorf("second start: %w", err)
	}
	if st := c.v.Service.Reuse(); st.Refused != "" {
		r.Fallback = strings.TrimPrefix(r.Fallback+"; after a clean stop: "+st.Refused, "; ")
	}
	got, err := c.snapshot()
	if err == nil {
		if d := diff(got, want); d != "" {
			err = fmt.Errorf("second start: %s", d)
		}
	}
	return errors.Join(err, c.v.Close())
}

// copyWithoutTail copies a volume and cuts the half frame off in the copy.
func copyWithoutTail(dir string, t Tail) (string, error) {
	to := dir + "-notail"
	if !filepath.IsLocal(t.File) {
		return to, fmt.Errorf("powercut: tail in %q", t.File)
	}
	if err := os.CopyFS(to, os.DirFS(dir)); err != nil {
		return to, fmt.Errorf("copy: %w", err)
	}
	if err := private(to); err != nil {
		return to, err
	}
	return to, os.Truncate(filepath.Join(to, "source", t.File), t.At)
}

// private gives a copied tree the modes a volume has: CopyFS widens them.
func private(dir string) error {
	return filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	})
}
