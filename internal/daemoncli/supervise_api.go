package daemoncli

// The host API while the supervisor refuses (task 7c5, docs/spec/CSI-supervisor.md): the
// node can ask for Status, and end its publications and its stage, although there is no
// daemon. It runs only beside this process's own refuse-all server, under the records'
// lock. So it is the only server of the host API and the only writer of the records, and
// it is gone before that lock is given up for a daemon. Nothing it does serves a volume:
// its authority is not that of any front end, and Stage and Publish are refused.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/secevent"
)

// refusingAPI is that host API with the record store it writes to.
type refusingAPI struct {
	h       *csiHost
	server  *csihostapi.Server
	backend interface {
		csihostapi.Backend
		Run(context.Context)
		ClaimIO() (uint64, bool)
	}
	sink   *secevent.Sink
	cancel context.CancelFunc
	ended  chan struct{} // closed once nothing of it is left that could write a record
}

var errNotListening = errors.New("the refuse-all server does not listen, so another one may serve the volume")

// openAPI opens the records and makes the server, which listens only once it is run.
// listening says whether this process's refuse-all server has the export's port.
func (s *supervisor) openAPI(ctx context.Context, listening func() bool) (_ *refusingAPI, err error) {
	h := &csiHost{file: s.rec.file, cluster: s.rec.cluster}
	if f, cluster, err := loadCSI(s.c); err == nil && csiExport(f) == csiExport(h.file) && sameViewPorts(h.file, f) {
		h.file, h.cluster = f, cluster // with repaired certificate paths, if any
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, h.close())
		}
	}()
	if err := s.rec.unmoved(h.file.Dir); err != nil {
		return nil, err
	}
	records := filepath.Join(h.file.Dir, "records")
	if err := errors.Join(privateDir(h.file.Dir), privateDir(records), h.file.checkFiles()); err != nil {
		return nil, err
	}
	volume, err := fsapi.ParseUUID(s.c.VolumeID)
	if err != nil {
		return nil, err
	}
	if err := s.endableFile(ctx, h); err != nil {
		return nil, err
	}
	api, sink, err := h.apiConfig(s.n, volume, s.logger)
	if err != nil {
		return nil, err
	}
	if err := h.openRecords(ctx, records); err != nil {
		return nil, err
	}
	a := &refusingAPI{h: h, sink: sink, ended: make(chan struct{})}
	if a.backend, err = s.refusingHost(h, csirecord.ID(volume), listening); err != nil {
		return nil, err
	}
	api.Backend = a.backend
	a.server, err = csihostapi.New(api)
	return a, err
}

// endableFile makes the recorded view endable, whatever the nfs_csi file says now.
func (s *supervisor) endableFile(ctx context.Context, h *csiHost) error {
	view, readOnly, shared, err := s.endable(ctx, h.file.Dir)
	h.file.SharedReaders = shared
	if err != nil {
		return err
	}
	if len(h.file.Views) == 0 {
		h.file.View, h.file.ReadOnly = view, readOnly
		return nil
	}
	if view == h.file.View {
		h.file.ReadOnly = readOnly
		return nil
	}
	// Recovery may have borrowed the supervisor's last known configuration.
	h.file.Views = append([]csiView(nil), h.file.Views...)
	for i := range h.file.Views {
		if h.file.Views[i].View == view {
			h.file.Views[i].ReadOnly = readOnly
			return nil
		}
	}
	h.file.Views = append(h.file.Views, csiView{View: view, ReadOnly: readOnly})
	return nil
}

func (s *supervisor) refusingHost(h *csiHost, volume csirecord.ID, listening func() bool) (*csihost.Host, error) {
	var backends []*csihost.Backend
	for _, v := range h.file.views() {
		c := s.refusingBackend(h, volume, listening)
		c.View, c.ReadOnly = v.View, v.ReadOnly
		for _, p := range h.file.views() {
			if p.View != v.View {
				c.Peers = append(c.Peers, csihost.Peer{Name: p.View, ReadOnly: p.ReadOnly})
			}
		}
		b, err := csihost.New(c)
		if err != nil {
			return nil, err
		}
		backends = append(backends, b)
	}
	return csihost.NewHost(backends...)
}

// endable is the view that this API lets the node end: the recorded stage's, whatever the
// nfs_csi file says now, because that is what the guest has mounted. A key that was changed
// too early must not take the way to unstage. Without a stage it is the supervised one.
func (s *supervisor) endable(ctx context.Context, dir string) (view string, readOnly, shared bool, err error) {
	stages, err := readStages(ctx, dir)
	if err != nil || len(stages) == 0 {
		return s.rec.file.View, s.rec.file.ReadOnly, s.rec.file.SharedReaders, err
	}
	return stages[0].View, stages[0].ReadOnly, stages[0].SharedReaders, nil // csihost.New refuses records with others
}

func (s *supervisor) refusingBackend(h *csiHost, volume csirecord.ID, listening func() bool) csihost.Config {
	return csihost.Config{Volume: volume, View: h.file.View, ReadOnly: h.file.ReadOnly, Worker: h.file.Worker, Closure: refusingClosure(s.c.VolumeID),
		Records: h.records, Claims: h.claims, Gate: &csihost.Gate{}, Authority: nfsfront.NewAuthority(), Export: s.n.listen,
		RootFileID: 1, // required, but only a Stage would report it
		RefuseAll:  true, Stop: csihostapi.StopKilled, Retry: csiRetry, Log: s.logger,
		// The daemon was reaped before this process listened, so no answer of it is
		// left. That nothing else serves is known as long as this process has the port.
		Drop: func(context.Context) error {
			if !listening() {
				return errNotListening
			}
			return nil
		},
		Health: func() csihost.Health {
			if listening() {
				return csihost.Serving
			}
			return csihost.Recovering
		}}
}

// refusingClosure stands where a daemon names its closure authority: there is none.
func refusingClosure(volume string) string {
	sum := sha256.Sum256([]byte("homelabfs.csi-closure/1 refuse-all " + volume))
	return hex.EncodeToString(sum[:])
}

// discard gives up an API that was never run.
func (a *refusingAPI) discard() { _ = a.h.close() }

func (a *refusingAPI) run(ctx context.Context, s *supervisor) {
	ctx, a.cancel = context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() { a.backend.Run(ctx) })
	running.Go(func() { serveHostAPI(ctx, a.server.ListenAndServe, s.logger) }) // returns after the last call
	running.Go(func() { reportEvents(ctx, a.sink, 10*time.Second, s.logger) })
	go func() {
		running.Wait()
		if err := a.h.close(); err != nil {
			s.logger.Error("closing the refusing host API's records", "error", err)
		}
		close(a.ended)
	}()
}

// tendAPI runs the host API while the refuse-all server listens, and tries again every
// superviseReminder if it cannot start. A daemon that used other records may have a stage
// there, which this API would deny: then there is none.
func (r *refusal) tendAPI(ctx context.Context) {
	s := r.s
	if r.api != nil {
		select {
		case <-r.api.ended:
			r.api = nil
		default:
			return
		}
	}
	if !r.listening.Load() || s.rec == nil || s.elsewhere || time.Now().Before(r.apiNext) {
		return
	}
	// The slot is also that of markKilled, without which no daemon is started: so an
	// opening that hangs cannot write the records later under a daemon.
	a, err := within(&s.records, "opening the records for the host API", func() (*refusingAPI, error) { return s.openAPI(ctx, r.listening.Load) }, (*refusingAPI).discard)
	if err != nil {
		r.apiNext = time.Now().Add(superviseReminder)
		s.logger.Error("the host API does not run while refusing, so the node cannot unstage; trying again", "error", err)
		return
	}
	a.run(ctx, s)
	r.api = a
	s.logger.Info("the host API answers Status, Unpublish and Unstage while the export refuses")
}

// endAPI ends the host API and waits at most superviseCheck until it can write no
// record any more. An error means that it still might: then nobody else may open them.
func (r *refusal) endAPI() error {
	if r.api == nil {
		return nil
	}
	r.api.cancel()
	timer := time.NewTimer(superviseCheck)
	defer timer.Stop()
	select {
	case <-r.api.ended:
		r.api = nil
		return nil
	case <-timer.C:
		return fmt.Errorf("a call of the host API still runs after %s; send SIGHUP again later", superviseCheck)
	}
}
