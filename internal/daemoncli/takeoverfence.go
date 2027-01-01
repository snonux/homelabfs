package daemoncli

// What a whole takeover needs beside all_origin_takeover (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The keys"):
// two keys, on every node from its first start on or on none. With them this daemon keeps the join records, serves a successor,
// and its controller goes on behind D5 with the fence broker. Without them nothing here is made.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	fenceDirField   = "all_origin_takeover_fence_dir"
	guestField      = "all_origin_takeover_guest_launch"
	fenceApprovals  = "approval"  // below the directory, beside ask/ and answer/ of brokerfiles
	fenceAllowlist  = "allowlist" // the exact bytes of codec.EncodeAllowlist
	maxAllowlist    = 64 << 10
	guestMemory     = 2 << 30 // of a lab guest, if the system does not say how much it has
	memoryLimitName = "GOMEMLIMIT"
)

func hasFenceKey(c Config) bool {
	return c.AllOriginTakeoverFenceDir != "" || c.AllOriginTakeoverGuestLaunch != ""
}

// checkTakeoverFence opens no file. A mount of the lab NFS would go on under the successor, so such a node cannot serve one.
func checkTakeoverFence(c Config) error {
	switch {
	case !hasFenceKey(c):
		return nil
	case c.AllOriginTakeoverFenceDir == "" || c.AllOriginTakeoverGuestLaunch == "":
		return fmt.Errorf("%s and %s go together", fenceDirField, guestField)
	case !c.AllOriginTakeover || !c.AllOriginEtcdGate:
		return fmt.Errorf("%s requires all_origin_takeover and all_origin_etcd_gate", fenceDirField)
	case hasLabNFSKey(c) && !c.AllOriginNFSLabTakeover:
		return fmt.Errorf("%s excludes the all_origin_nfs_lab keys without all_origin_nfs_lab_takeover: a node with that mount alone serves no successor", fenceDirField)
	case inControlDir(c, c.AllOriginTakeoverFenceDir) || inControlDir(c, c.AllOriginTakeoverGuestLaunch):
		return fmt.Errorf("%s and %s have to be outside of control_dir: who puts that back from a copy would bring old approvals and an old guest launch", fenceDirField, guestField)
	}
	return errors.Join(checkKeyPath(c, fenceDirField, c.AllOriginTakeoverFenceDir), checkKeyPath(c, guestField, c.AllOriginTakeoverGuestLaunch))
}

func inControlDir(c Config, path string) bool {
	return containsPath(c.ControlDir, path) || containsPath(path, c.ControlDir)
}

// takeoverFence is what the keys name. A nil one is a daemon without them.
type takeoverFence struct {
	node    normalnode.FenceOptions
	broker  *brokerfiles.Client
	orders  *approvals.Orders
	base    func(ctx context.Context) ([]string, error)                // makes the file for a node that comes back
	newDisk func(ctx context.Context, base []string) ([]string, error) // adds what a new disk needs beside it
	settle  func(context.Context, normalnode.FloorWords) error
	lacks   func(ctx context.Context) ([]string, error) // the guests without a floor here
}

// openTakeoverFence comes behind the lock of the journal, as brokerfiles.NewClient removes what an earlier launch asked.
func (s *replicationServe) openTakeoverFence(ctx context.Context, c Config) (_ *takeoverFence, err error) {
	if !hasFenceKey(c) {
		return nil, nil
	}
	dir := c.AllOriginTakeoverFenceDir
	named := func(field string, err error) error { return fmt.Errorf("%s: %w", field, err) }
	if err := approvals.CheckDirectory(dir); err != nil {
		return nil, named(fenceDirField, err)
	}
	self, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		return nil, err
	}
	f := &takeoverFence{}
	f.node.Dir = dir
	if f.node.Allowlist, err = approvals.ReadPrivate(filepath.Join(dir, fenceAllowlist), maxAllowlist); err != nil {
		return nil, named(fenceDirField, err)
	}
	if _, err := codec.DecodeAllowlist(f.node.Allowlist); err != nil {
		return nil, named(fenceDirField, fmt.Errorf("%s: %w", fenceAllowlist, err))
	}
	if f.node.Guest, err = exclusion.ReadGuest(c.AllOriginTakeoverGuestLaunch, self); err != nil {
		return nil, named(guestField, err)
	}
	if f.orders, err = approvals.Open(filepath.Join(dir, fenceApprovals)); err != nil {
		return nil, named(fenceDirField, err)
	}
	if f.broker, err = brokerfiles.NewClient(ctx, dir, transport.WallClock()); err != nil {
		return nil, named(fenceDirField, err)
	}
	s.limitMemory()
	return f, nil
}

// over takes away what the attempt that ended still asks the broker for: a request that a person carries later would stop a guest for nothing.
func (f *takeoverFence) over() error {
	if f == nil {
		return nil
	}
	ctx, end := context.WithTimeout(context.Background(), asideTime)
	defer end()
	return f.broker.Clear(ctx)
}

// options are for normalnode.TakeoverOptions.
func (f *takeoverFence) options() *normalnode.FenceOptions {
	if f == nil {
		return nil
	}
	return &f.node
}

// limitMemory: a report has every frame of this node in memory for some seconds (docs/spec/Takeover/13-building-the-messages.md,
// "What a report takes"), up to 1.1 GiB of a guest that has 2. Without a limit the heap may grow to twice what is used before it is
// collected. The limit is a soft one, and one of the environment counts instead.
func (s *replicationServe) limitMemory() {
	if os.Getenv(memoryLimitName) != "" {
		return
	}
	all, err := physicalMemory()
	if err != nil || all == 0 {
		s.log.Warn("takeover: how much memory this system has is not known", "error", err, "assumed_bytes", int64(guestMemory))
		all = guestMemory
	}
	limit := int64(min(all/8*5, math.MaxInt64)) //nolint:gosec // bounded here
	debug.SetMemoryLimit(limit)
	s.log.Info("takeover: the memory of this daemon has a soft limit", "bytes", limit)
}

// servesSuccessors lets this daemon serve the successor of a takeover: the one place in the product that does. It changes nothing
// before a controller asks for V1 with an activation that this node reads in etcd itself.
func (s *replicationServe) servesSuccessors() error {
	if s.fence == nil {
		return nil
	}
	if _, err := s.node.SuccessorServer(s.reopening); err != nil {
		return fmt.Errorf("%s: %w", fenceDirField, err)
	}
	return nil
}

// behindD5 gives cfg what C1 to V1 need. Without the keys Config.Close stays nil, and an attempt stops behind D5.
func (t *takeoverControl) behindD5(s *replicationServe, cfg *takeover.Config) error {
	if s.fence == nil {
		return nil
	}
	route := normalnode.TakeoverRoute{Dial: s.dialTakeover, NewID: randomID}
	config := exclusion.Config{Asks: cfg.Asks, Broker: s.fence.broker, Allowlist: s.fence.node.Allowlist, Runs: s.node.TakeoverRuns(route), Creators: s.node.TakeoverCreators(), Ended: s.node.TakeoverEnded(route),
		Orders: s.fence.orders, Floors: s.node.TakeoverFloors(route), Clock: transport.WallClock()}
	if seam := s.opts.takeoverSeams.fence; seam != nil {
		seam(&config)
	}
	excluder, err := exclusion.New(config)
	if err != nil {
		return err
	}
	t.reports = &takeover.ReportSessions{Self: s.node.Identity().Node, Dial: s.dialTakeover, Clock: transport.WallClock(),
		Own: func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
			return s.node.AskReport(ctx, q.Authority, q.Closure, q.Ask)
		}}
	// While B lives, only B says that A had no client of its own. Behind a cold start it is that no sequencer serves one
	// (TestNoSequencerServesAClient).
	cfg.Close = &takeover.CloseConfig{Selected: s.node.TakeoverSelected, Exclusion: excluder.Exclusion(),
		Survey: &takeover.SurveyConfig{Ask: t.reports.Ask, Equivalents: takeover.Equivalents(true, s.node.TakeoverKept)}}
	return nil
}

// approval is what a person has to write now for the attempt that the status shows, nil if nothing is waited for.
func (f *takeoverFence) approval(at takeover.At) *admin.TakeoverApproval {
	if f == nil || at.Stand.Over || !at.Runs {
		return nil
	}
	w := f.orders.Wanted()
	if w == nil || w.Attempt != at.Stand.Attempt {
		return nil
	}
	t := approvals.TargetOf(w.Target)
	return &admin.TakeoverApproval{File: fenceApprovals + "/" + w.File, Number: w.Number, VM: t.VM, Node: t.Node, Incarnation: t.Incarnation, Launch: t.Launch, Stop: w.Stop, Refused: cutText(w.Refused)}
}
