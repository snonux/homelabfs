package fsservice

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"io/fs"
	"log"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// Reuse of the store across a restart (storage step S5, plan 3 items 8
// and 9, K3, K10). With Storage.Reuse off every start replays from genesis
// into the fresh workspace it is given, as before S5. With it on:
//
//   - an empty workspace (no store marker) is formatted by a replay from
//     genesis, as before;
//   - a workspace that holds a store is reused through apply.Recover,
//     which checks the index, the record's journal mark and the journal,
//     and redoes the suffix;
//   - a refusal (storage.ErrReuseRefused) while the floor is none falls
//     back to a replay from genesis into a new workspace from
//     Config.FreshWorkspace; the refused one is left as it is (preserved,
//     never deleted). Without FreshWorkspace the refusal fails closed.
//
// The serving generation (Workspace.ID) is the caller's and changes with
// every start even when the roots are reused: client handles of an
// earlier start must stay stale.

// ReuseStatus reports what the last start did with the kept store.
type ReuseStatus struct {
	// Enabled is Storage.Reuse.
	Enabled bool
	// Reused: the start served the kept store (R1-R9 passed).
	Reused bool
	// Refused is the reason a kept store was not reused ("" if none);
	// the start then rebuilt from genesis in a fresh workspace, or, with a
	// floor set or no FreshWorkspace, failed closed.
	Refused string
	// Fallbacks counts rebuilds after a refusal in this service (0 or 1).
	Fallbacks int
	// RedoUnverified counts the acceptance records of this start's
	// floored redo, all passes of its epoch (S6b rule 4): blocks the redo
	// merged without their sums. RedoRecords names each one.
	RedoUnverified uint64
	RedoRecords    []string
	// LastRedo is the last redo commit's report (Meta redo-unverified).
	LastRedo storage.LastRedo
}

// redoUnverified is the expvar counter of the last start's
// RedoUnverified (S6b rule 4).
var redoUnverified = expvar.NewInt("homelabfs_redo_unverified")

// logStart logs the start's reuse outcome, once per start with Reuse on
// (plan 3 item 9: a refusal is logged and shown in status). With Trim on
// a refusal leaves a volume that does not open (S6a: no torn-block
// exception); the line names the reason.
func (s *Service) logStart() {
	r := s.Reuse()
	logf := s.config.Logf
	if logf == nil {
		logf = log.Printf
	}
	logf("fsservice: start: reuse reused=%v refused=%q fallbacks=%d redo_unverified=%d last_redo_unverified=%d records=%v",
		r.Reused, r.Refused, r.Fallbacks, r.RedoUnverified, r.LastRedo.Total, r.RedoRecords)
}

// Reuse returns the reuse outcome of this service's start.
func (s *Service) Reuse() ReuseStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reuse
}

func (s *Service) replayOrReuse(ctx context.Context, held *heldJournal, ac apply.Config) (apply.Result, error) {
	w := s.config.Workspace
	s.mu.Lock()
	s.reuse.Enabled = s.config.Storage.Reuse
	s.mu.Unlock()
	if !s.config.Storage.Reuse {
		return apply.Replay(ctx, w.Data, w.Journal, w.Progress, held, s.selection, ac)
	}
	defer s.logStart()
	kept, err := holdsStore(ctx, w.Data)
	if err != nil {
		return apply.Result{}, err
	}
	if !kept {
		return apply.Replay(ctx, w.Data, w.Journal, w.Progress, held, s.selection, ac)
	}
	result, err := apply.Recover(ctx, w.Data, w.Journal, w.Progress, held, s.selection, ac)
	if err == nil {
		u := result.Store.RedoUnverified()
		s.mu.Lock()
		s.reuse.Reused = true
		s.reuse.RedoUnverified, s.reuse.RedoRecords, s.reuse.LastRedo = u.Total, u.Records, u.Last
		s.mu.Unlock()
		redoUnverified.Set(int64(u.Total))
		return result, nil
	}
	if !errors.Is(err, storage.ErrReuseRefused) || s.config.FreshWorkspace == nil || s.trimmedStart {
		// S6 (K3): with a floor set there is no genesis to rebuild from:
		// the start fails closed, and the start line names the reason.
		s.mu.Lock()
		s.reuse.Refused = err.Error()
		s.mu.Unlock()
		return apply.Result{}, err
	}
	s.mu.Lock()
	s.reuse.Refused, s.reuse.Fallbacks = err.Error(), s.reuse.Fallbacks+1
	s.mu.Unlock()
	fresh, ferr := s.config.FreshWorkspace(ctx)
	if ferr != nil {
		return apply.Result{}, fmt.Errorf("%w (fresh workspace for the rebuild: %v)", err, ferr)
	}
	if !fresh.ID.Valid() {
		return apply.Result{}, fmt.Errorf("%w: invalid fresh workspace", err)
	}
	// J0 again, now for the whole journal: startAnchor trusted the mark of
	// the record that was just refused (task gc5).
	if err := s.syncSuffix(ctx, index.Checkpoint{}); err != nil {
		return apply.Result{}, err
	}
	// What was held is let go: after J0 the journal is read from the disk again.
	*held = heldJournal{}
	if err := s.readHeld(ctx, held, func(segment.Entry) error { return nil }); err != nil {
		return apply.Result{}, err
	}
	s.config.Workspace = fresh
	ac.Workspace = fresh.ID
	return apply.Replay(ctx, fresh.Data, fresh.Journal, fresh.Progress, held, s.selection, ac)
}

// holdsStore reports whether a workspace data root holds a store (its
// format marker); an empty root is formatted by the replay.
func holdsStore(ctx context.Context, data storage.Filesystem) (bool, error) {
	_, err := data.Stat(ctx, "format.json")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// workspaceReady calls Config.WorkspaceReady before the first trim (task
// dc5). The start sweep's last commit may still run, and its trim follows
// it as soon as openTrim allows one. On an error it ends that commit and
// closes the writer and the store, so the caller can close the roots.
func (s *Service) workspaceReady(ctx context.Context) error {
	if s.config.WorkspaceReady == nil {
		return nil
	}
	err := s.config.WorkspaceReady(ctx)
	if err == nil {
		return nil
	}
	s.closeTrim()
	return errors.Join(fmt.Errorf("workspace ready: %w", err), s.writer.Close(), s.applied.Store.Abandon())
}
