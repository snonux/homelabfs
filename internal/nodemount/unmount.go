//go:build linux

package nodemount

import (
	"context"
	"log/slog"
	"time"
)

// umountArgv is the only umount command there is. Never add -f, -l or a helper
// that falls back to them (docs/spec/CSI.md "Unmounting", rule 1).
func (m *Manager) umountArgv(target string) []string { return []string{m.c.Umount, target} }

// Unmount unmounts what the record of target and id describes, by the bounded
// umount rule. It succeeds without effect if id is retired or older than the
// record. For a staged mount, success also means that no mount namespace of the
// guest lists the export any more and that its superblock is gone, so that the
// guest has no page left to write. Reason "no-record" means that nothing is
// mounted at target and nothing is known about it: the caller asks the host.
func (m *Manager) Unmount(ctx context.Context, target string, id Identity) (Record, error) {
	if checkPath(target) != nil || checkIdentity(id) != nil {
		return Record{}, fail(CodeInvalid, "request", "unmount %q of %+v", target, id)
	}
	e, err := m.acquire(ctx, target)
	if err != nil {
		return Record{}, err
	}
	defer e.release()
	m.mu.Lock()
	err = e.settle()
	m.mu.Unlock()
	if err != nil {
		return m.get(e), err
	}
	r := m.get(e)
	switch {
	case r.Phase == "":
		here, err := m.one(target)
		if err != nil {
			return r, err
		}
		if here != nil {
			return r, fail(CodeRefused, "unknown-mount", "%s on %s is in no record; it is preserved", here.Source, target)
		}
		return r, fail(CodeRefused, "no-record", "%s", target)
	case r.bind() != (id.Publication != 0) || r.ID.Volume != id.Volume || r.ID.View != id.View:
		return r, fail(CodeRefused, "target-conflict", "%s belongs to %+v", target, r.ID)
	case r.ID.older(id):
		return r, fail(CodeRefused, "unknown-generation", "%+v is newer than the recorded %+v", id, r.ID)
	case id.older(r.ID) || r.Phase.retired():
		return r, nil
	}
	// The intent is durable before anything is waited for: from here on the
	// generation only ends, whatever becomes of this call.
	if r, err = m.update(e, func(r *Record) error {
		if !r.bind() {
			for t, o := range m.entries {
				if o.rec.Holds() && o.rec.Staged == r.Target {
					return fail(CodeRefused, "live-publications", "%s still binds %s", t, r.Target)
				}
			}
		}
		r.Retiring = true
		if r.Child != "mount" {
			r.Phase = PhaseUnmounting
		}
		return nil
	}); err != nil {
		return r, err
	}
	if r.Child == "mount" { // never umount beside a running mount
		if _, r, err = m.join(ctx, e); err != nil {
			return r, err
		}
		if r, err = m.update(e, func(r *Record) error { r.Phase = PhaseUnmounting; return nil }); err != nil {
			return r, err
		}
	}
	return m.detach(ctx, e, PhaseUnmounted)
}

// detach applies the umount rule to a record in PhaseUnmounting and moves it to
// final once the mount is gone. The caller holds the turn.
func (m *Manager) detach(ctx context.Context, e *entry, final Phase) (Record, error) {
	if e.stat != nil {
		// Our own blocked stat would keep the mount busy.
		if err := wait(ctx, e.stat.done); err != nil {
			return m.get(e), fail(CodeDeadline, "identity-check-running", "stat of the target has not returned")
		}
		e.stat = nil
	}
	began := m.sys.boottime()
	attempted := m.get(e).Child == "umount" && e.child != nil // joining counts as this call's attempt
	for {
		c, r, err := m.joinUmount(ctx, e)
		if err != nil {
			return r, err
		}
		here, err := m.one(r.Target)
		if err != nil {
			return r, err
		}
		if here == nil {
			return m.finish(ctx, e, c, final, began)
		}
		if err := m.ours(r, *here); err != nil {
			return r, err
		}
		if attempted {
			switch {
			case !c.busy():
				return m.giveUp(e, OutcomeFailed, c)
			case !retryable(r, m.sys.boottime()):
				return m.giveUp(e, OutcomeBusy, c)
			case m.sys.boottime()-began >= window:
				return r, fail(CodeDeadline, "umount-retrying", "the window of %s is still open", r.Target)
			}
			if err := pause(ctx, retryEvery); err != nil {
				return r, fail(CodeDeadline, "umount-retrying", "%s: %w", r.Target, err)
			}
		}
		if err := m.attempt(ctx, e, *here); err != nil {
			return m.get(e), err
		}
		attempted = true
	}
}

// joinUmount joins a running attempt and records if it does not return.
func (m *Manager) joinUmount(ctx context.Context, e *entry) (*child, Record, error) {
	c, r, err := m.join(ctx, e)
	if err == nil || r.Child == "" || len(r.Waits) == 0 {
		return c, r, err
	}
	// A caller with a short deadline does not end the window: the next call
	// joins the same attempt.
	if w := r.Waits[len(r.Waits)-1]; w.GaveUp > 0 || m.sys.boottime()-w.First < window {
		return c, r, err
	}
	r, uerr := m.update(e, func(r *Record) error {
		w := &r.Waits[len(r.Waits)-1]
		w.Outcome, w.GaveUp = OutcomeBlocked, m.sys.boottime()-w.First
		if w.Window {
			w.overrun(w.GaveUp-w.Unattended >= window)
		}
		return nil
	})
	if uerr != nil {
		return c, r, uerr
	}
	m.report(r, slog.LevelError)
	return c, r, err
}

// retryable reports whether the current wait's window allows one more attempt a
// retry interval from now.
func retryable(r Record, now time.Duration) bool {
	w := r.Waits[len(r.Waits)-1]
	return w.Window && now+retryEvery <= w.First+window
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// attempt starts one normal umount, if the export answers. The wait, and with
// it the start of the window, is durable before the child exists.
func (m *Manager) attempt(ctx context.Context, e *entry, here mountEntry) error {
	r := m.get(e)
	state, err := m.export(ctx, r.ID)
	if err != nil {
		return err
	}
	if state.Answer != AnswerServing && state.Answer != AnswerRefusing {
		return fail(CodeUnavailable, "not-answering", "the export answers %q: a umount could block", state.Answer)
	}
	superseded := false
	r, err = m.start(e, "umount", m.umountArgv(r.Target), func(r *Record) error {
		if r.Observed == nil {
			r.Observed = observe(here)
		}
		now := m.sys.boottime()
		if n := len(r.Waits); n > 0 {
			r.Waits[n-1].unconfirm() // the mount is still there: nobody can say whether it ran
		}
		current := -1
		for i, w := range r.Waits {
			if w.Mount == r.Mounts && w.Authority == state.Authority {
				current = i
			}
		}
		if current < 0 || current != len(r.Waits)-1 {
			if n := len(r.Waits); n > 0 && r.Waits[n-1].Outcome == OutcomePending {
				w := &r.Waits[n-1]
				w.Outcome, w.GaveUp = OutcomeSuperseded, m.sys.boottime()-w.First
				superseded = true
			}
			w := m.newWait(*r, state)
			w.Window = w.Window && current < 0 // an authority that came back had its window
			r.Waits = append(r.Waits, w)
		} else if w := &r.Waits[current]; now-w.Last > 2*retryEvery {
			w.Unattended += now - w.Last - retryEvery
		}
		w := &r.Waits[len(r.Waits)-1]
		w.Attempts++
		w.Starting, w.Last = true, now
		return nil
	})
	if superseded && len(r.Waits) > 1 {
		m.reportWait(r, r.Waits[len(r.Waits)-2], slog.LevelWarn)
	}
	return err
}

func (m *Manager) newWait(r Record, s ExportState) Wait {
	return Wait{Mount: r.Mounts, Authority: s.Authority, Window: s.Authority != r.MountAuthority, Stop: s.Stop,
		First: m.sys.boottime(), FirstWall: time.Now().UTC(), Outcome: OutcomePending}
}

// finish records that the mount is gone. c is the child that ended last, nil if
// this process saw none.
func (m *Manager) finish(ctx context.Context, e *entry, c *child, final Phase, began time.Duration) (Record, error) {
	r, err := m.umountEnded(e, c)
	if err != nil {
		return r, err
	}
	// Nothing at the target is not enough for a staged mount: a copy in
	// another mount namespace still has the page cache and can still write.
	if !r.bind() && r.Mounts > 0 {
		err := m.absent(r, "mounted-elsewhere")
		for reasonOf(err) == "superblock-alive" && m.sys.boottime()-began < window && pause(ctx, lockPoll) == nil {
			err = m.absent(r, "mounted-elsewhere") // the last pages are being written: normally a moment
		}
		if err != nil {
			return r, err
		}
	}
	r, err = m.update(e, func(r *Record) error {
		r.Phase = final
		w := r.openWait()
		if w == nil {
			// Nothing had to be unmounted; a wait of 0 is recorded too.
			r.Waits = append(r.Waits, Wait{Mount: r.Mounts, Authority: r.MountAuthority, Stop: StopUnknown,
				First: m.sys.boottime(), FirstWall: time.Now().UTC(), Outcome: OutcomeUnmounted})
			return nil
		}
		w.Outcome = OutcomeUnmounted
		if !r.bind() {
			w.Gone = max(m.sys.boottime()-w.First, w.Done)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	level := slog.LevelInfo
	if w := r.Waits[len(r.Waits)-1]; w.Overrun || w.Defect != "" {
		level = slog.LevelError
	}
	m.report(r, level)
	return r, nil
}

// umountEnded records when the umount ended, before anything waits for the
// superblock: a later call or driver could not tell the two apart any more.
// A fault that this shows is reported at once: the superblock can outlive the
// driver and even end with the guest. The complete wait is reported at its end.
func (m *Manager) umountEnded(e *entry, c *child) (Record, error) {
	r := m.get(e)
	w := r.openWait()
	if w == nil || w.Done > 0 {
		return r, nil
	}
	before := *w
	r, err := m.update(e, func(r *Record) error {
		w := r.openWait()
		w.Starting = false // the free target is the proof that it ran
		end := m.sys.boottime()
		if c != nil && c.finished >= w.First {
			end = c.finished
		} else {
			w.UpperBound = true
		}
		w.Done = max(end-w.First, 1)
		if w.Window && w.Done > window {
			w.overrun(!w.UpperBound && w.Done-w.Unattended > window)
		}
		w.Defect = defect(*w)
		return nil
	})
	if err != nil || r.bind() {
		return r, err // for a publication this is the end of the wait
	}
	if w := r.openWait(); w.Overrun != before.Overrun || w.OverrunUnproven != before.OverrunUnproven || w.Defect != before.Defect {
		m.report(r, slog.LevelError)
	}
	return r, nil
}

// defect applies gate G8: after a clean stop the first attempt must work.
func defect(w Wait) string {
	if w.Window && w.Stop == StopClean && (w.Attempts > 1 || w.GaveUp > 0) {
		return DefectRetryAfterCleanStop
	}
	return ""
}

// giveUp ends this call's effort. The mount, the record and, at the caller, the
// claim and the export all stay. Only the first time is reported and timed;
// later calls make one attempt each.
func (m *Manager) giveUp(e *entry, why Outcome, c *child) (Record, error) {
	first := false
	r, err := m.update(e, func(r *Record) error {
		w := &r.Waits[len(r.Waits)-1]
		if first = w.GaveUp == 0; first {
			w.GaveUp = max(m.sys.boottime()-w.First, 1)
			w.Overrun = w.Window && why == OutcomeBusy
		}
		if w.Overrun && why == OutcomeBusy {
			w.overrun(true) // an attempt at or after the end of the window found it busy
		}
		w.Outcome = why
		w.Defect = defect(*w)
		return nil
	})
	if err != nil {
		return r, err
	}
	if first {
		m.report(r, slog.LevelError)
	}
	return r, fail(CodeInternal, "umount-"+string(why), "%s after %d attempts: %s", r.Target, r.Waits[len(r.Waits)-1].Attempts, c)
}

func (m *Manager) report(r Record, level slog.Level) {
	m.reportWait(r, r.Waits[len(r.Waits)-1], level)
}

func (m *Manager) reportWait(r Record, w Wait, level slog.Level) {
	m.c.Log.Log(context.Background(), level, "nfs umount wait", "volume", r.ID.Volume, "view", r.ID.View,
		"stage", r.ID.Stage, "publication", r.ID.Publication, "target", r.Target, "attempts", w.Attempts,
		"outcome", string(w.Outcome), "done_seconds", w.Done.Seconds(), "gone_seconds", w.Gone.Seconds(), "gave_up_seconds", w.GaveUp.Seconds(),
		"window", w.Window, "server_stop", string(w.Stop), "overrun", w.Overrun, "overrun_unproven", w.OverrunUnproven,
		"unattended_seconds", w.Unattended.Seconds(), "upper_bound", w.UpperBound, "unconfirmed_attempts", w.Unconfirmed, "defect", w.Defect)
	if m.c.Observe != nil {
		m.c.Observe(r, w)
	}
}
